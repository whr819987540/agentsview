import { SessionContinuationsService, type DbSessionContinuation } from "../api/generated/index";

export type SessionContinuation = DbSessionContinuation;

export interface SessionLinkNode {
  id: string;
  parent_session_id?: string | null;
  logical_parent_id?: string | null;
  relationship_type?: string | null;
}

/** Effective single parent of a session: native parent takes precedence over
 *  logical predecessor. */
export function effectiveParentId(
  session: Pick<SessionLinkNode, "parent_session_id" | "logical_parent_id">,
): string | null {
  return session.parent_session_id || session.logical_parent_id || null;
}

/** Build combined parent and child lookup maps across native and logical links. */
export function buildCombinedLinkGraph(
  sessions: readonly SessionLinkNode[],
  previousBySession: ReadonlyMap<string, string>,
): {
  byId: Map<string, SessionLinkNode>;
  parentById: Map<string, string>;
  childrenById: Map<string, string[]>;
} {
  const byId = new Map<string, SessionLinkNode>();
  const parentById = new Map<string, string>();
  const childrenById = new Map<string, string[]>();

  for (const s of sessions) {
    if (!byId.has(s.id)) byId.set(s.id, s);
  }
  for (const s of byId.values()) {
    const parent = s.parent_session_id || s.logical_parent_id || previousBySession.get(s.id) || "";
    if (!parent || parent === s.id) continue;
    parentById.set(s.id, parent);
    let children = childrenById.get(parent);
    if (!children) {
      children = [];
      childrenById.set(parent, children);
    }
    children.push(s.id);
  }
  // Include logical edges whose child is not currently loaded in `sessions` so
  // cycle detection still sees loaded ancestors/descendants accurately.
  for (const [childId, parentId] of previousBySession) {
    if (!childId || !parentId || childId === parentId) continue;
    if (parentById.has(childId)) continue;
    parentById.set(childId, parentId);
    let children = childrenById.get(parentId);
    if (!children) {
      children = [];
      childrenById.set(parentId, children);
    }
    children.push(childId);
  }
  return { byId, parentById, childrenById };
}

/** Strict ancestors of `id` walking `parentById` upward (cycle-safe). */
export function ancestorIds(id: string, parentById: ReadonlyMap<string, string>): Set<string> {
  const out = new Set<string>();
  let cur = parentById.get(id);
  while (cur && cur !== id && !out.has(cur)) {
    out.add(cur);
    cur = parentById.get(cur);
  }
  return out;
}

/** `id` and every descendant reachable through `childrenById` (cycle-safe). */
export function subtreeIds(
  id: string,
  childrenById: ReadonlyMap<string, readonly string[]>,
): Set<string> {
  const out = new Set<string>([id]);
  const stack = [id];
  while (stack.length > 0) {
    const current = stack.pop()!;
    for (const child of childrenById.get(current) ?? []) {
      if (out.has(child)) continue;
      out.add(child);
      stack.push(child);
    }
  }
  return out;
}

/** Reports whether `id` or any ancestor along `parentById` is a subagent. */
export function isSubagentHierarchy(
  id: string,
  byId: ReadonlyMap<string, Pick<SessionLinkNode, "relationship_type">>,
  parentById: ReadonlyMap<string, string>,
): boolean {
  const seen = new Set<string>();
  let cur: string | undefined = id;
  while (cur && !seen.has(cur)) {
    seen.add(cur);
    if (byId.get(cur)?.relationship_type === "subagent") return true;
    cur = parentById.get(cur);
  }
  return false;
}

function sameContinuations(
  a: readonly SessionContinuation[],
  b: readonly SessionContinuation[],
): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a[i]!;
    const y = b[i]!;
    if (
      x.session_id !== y.session_id ||
      x.previous_session_id !== y.previous_session_id ||
      x.created_at !== y.created_at ||
      x.updated_at !== y.updated_at
    ) {
      return false;
    }
  }
  return true;
}

/**
 * User-specified logical continuation links between independent sessions.
 * Stored only in local SQLite; replicas report editable = false.
 */
class SessionContinuationsStore {
  continuations: SessionContinuation[] = $state([]);
  /** False on replicas and read-only archives: links cannot change. */
  editable: boolean = $state(false);
  /** Incremented whenever the stored edges change so chain panels refresh. */
  revision: number = $state(0);

  private reading: Promise<void> | null = null;
  private readWanted = false;
  private loaded = false;
  /** Bumped on every local mutation so an in-flight list read cannot
   *  overwrite a newer optimistic edit. */
  private version = 0;
  private writesInFlight = 0;
  private deferredRefresh: Promise<void> | null = null;
  private resolveDeferredRefresh: (() => void) | null = null;

  /** Map from child session_id -> previous_session_id. */
  previousBySession: Map<string, string> = $derived.by(() => {
    const map = new Map<string, string>();
    for (const c of this.continuations) {
      map.set(c.session_id, c.previous_session_id);
    }
    return map;
  });

  /** Map from previous_session_id -> direct child session_ids. */
  nextBySession: Map<string, string[]> = $derived.by(() => {
    const map = new Map<string, string[]>();
    for (const c of this.continuations) {
      let list = map.get(c.previous_session_id);
      if (!list) {
        list = [];
        map.set(c.previous_session_id, list);
      }
      list.push(c.session_id);
    }
    return map;
  });

  load(): Promise<void> {
    if (this.loaded) return Promise.resolve();
    if (this.reading) return this.reading;
    return this.refresh();
  }

  /** Re-read logical continuations from the server. A call while a read is in
   *  flight queues one follow-up read, and a call while a local mutation is in
   *  flight waits until writes settle so optimistic edits are not clobbered. */
  refresh(): Promise<void> {
    this.readWanted = true;
    if (this.writesInFlight > 0) {
      if (!this.deferredRefresh) {
        this.deferredRefresh = new Promise<void>((resolve) => {
          this.resolveDeferredRefresh = resolve;
        });
      }
      return this.deferredRefresh;
    }
    return this.startRead();
  }

  private startRead(): Promise<void> {
    this.reading ??= this.readLoop().finally(() => {
      this.reading = null;
    });
    return this.reading;
  }

  private async readLoop(): Promise<void> {
    while (this.readWanted && this.writesInFlight === 0) {
      this.readWanted = false;
      const version = this.version;
      try {
        const res = await SessionContinuationsService.getApiV1SessionContinuations();
        this.loaded = true;
        if (this.version !== version || this.writesInFlight > 0) {
          if (this.writesInFlight > 0) {
            this.readWanted = true;
          }
          continue;
        }
        const next = res?.continuations ?? [];
        this.editable = res?.editable ?? false;
        if (!sameContinuations(this.continuations, next)) {
          this.continuations = next;
          this.revision++;
        }
      } catch {
        // Tolerate older servers or transient errors: keep current state.
        return;
      }
    }
  }

  private flushAfterWrite(): Promise<void> {
    if (this.writesInFlight > 0) return Promise.resolve();
    const resolve = this.resolveDeferredRefresh;
    this.deferredRefresh = null;
    this.resolveDeferredRefresh = null;
    if (!this.readWanted) {
      resolve?.();
      return Promise.resolve();
    }
    const p = this.startRead();
    if (resolve) {
      void p.finally(() => resolve());
    }
    return p;
  }

  hasRelation(id: string): boolean {
    return this.previousBySession.has(id) || (this.nextBySession.get(id)?.length ?? 0) > 0;
  }

  previousOf(id: string): string | undefined {
    return this.previousBySession.get(id);
  }

  nextOf(id: string): string[] {
    return this.nextBySession.get(id) ?? [];
  }

  /** Link `sessionId` as a logical continuation of `previousSessionId`. */
  async setPrevious(sessionId: string, previousSessionId: string): Promise<SessionContinuation> {
    const version = ++this.version;
    this.writesInFlight++;
    const now = new Date().toISOString();
    const existing = this.continuations.find((c) => c.session_id === sessionId);
    const optimistic: SessionContinuation = {
      session_id: sessionId,
      previous_session_id: previousSessionId,
      created_at: existing?.created_at ?? now,
      updated_at: now,
    };
    this.continuations = existing
      ? this.continuations.map((c) => (c.session_id === sessionId ? optimistic : c))
      : [...this.continuations, optimistic];
    this.revision++;

    try {
      const saved = await SessionContinuationsService.putApiV1SessionsByIdContinuation(
        { id: sessionId },
        { previous_session_id: previousSessionId },
      );
      if (this.version === version) {
        this.continuations = this.continuations.map((c) =>
          c.session_id === sessionId ? saved : c,
        );
        this.revision++;
      }
      this.writesInFlight = Math.max(0, this.writesInFlight - 1);
      void this.flushAfterWrite();
      return saved;
    } catch (error) {
      this.writesInFlight = Math.max(0, this.writesInFlight - 1);
      if (this.version === version) {
        this.version++;
        this.readWanted = true;
      }
      await this.flushAfterWrite();
      throw error;
    }
  }

  /** Remove the logical predecessor of `sessionId`. */
  async clearPrevious(sessionId: string): Promise<void> {
    const version = ++this.version;
    this.writesInFlight++;
    this.continuations = this.continuations.filter((c) => c.session_id !== sessionId);
    this.revision++;

    try {
      await SessionContinuationsService.deleteApiV1SessionsByIdContinuation({ id: sessionId });
      this.writesInFlight = Math.max(0, this.writesInFlight - 1);
      void this.flushAfterWrite();
    } catch (error) {
      this.writesInFlight = Math.max(0, this.writesInFlight - 1);
      if (this.version === version) {
        this.version++;
        this.readWanted = true;
      }
      await this.flushAfterWrite();
      throw error;
    }
  }
}

export function createSessionContinuationsStore(): SessionContinuationsStore {
  return new SessionContinuationsStore();
}

export const sessionContinuations = createSessionContinuationsStore();
