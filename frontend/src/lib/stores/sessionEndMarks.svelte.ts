import { SessionEndMarksService } from "../api/generated/index";

/** The fields of a session that an end mark is compared with. */
export interface EndMarkSession {
  id: string;
  parent_session_id?: string | null;
  logical_parent_id?: string | null;
  ended_at?: string | null;
  started_at?: string | null;
  created_at?: string;
  /** The sidebar alone put the session in its row; see SessionGroupInput. */
  adopted?: boolean;
}

/**
 * What an end mark covers. A row mark covers a whole sidebar row: the
 * session tree under its root. A branch mark covers one child row of that
 * tree, such as a fork: the session and its descendants. Each kind is read
 * and changed on its own, so marking a fork leaves its row unmarked.
 */
export type EndMarkKind = "row" | "branch";

/**
 * What a mark means. A done mark says the sessions ended and stops counting
 * once they have newer activity. A later mark says to come back to them and
 * stays until it is removed. A session holds one mark, so setting one state
 * replaces the other.
 */
export type EndMarkState = "done" | "later";

/** A mark as the store holds it. */
export interface EndMark {
  /** The covered sessions' latest activity when the mark was set. */
  at: string;
  kind: EndMarkKind;
  state: EndMarkState;
}

/** The sessions an end mark covers, the marked one first, and its kind. */
export interface EndMarkTarget {
  sessions: EndMarkSession[];
  kind: EndMarkKind;
}

function otherState(state: EndMarkState): EndMarkState {
  return state === "done" ? "later" : "done";
}

/** Delays before retrying a failed read of the marks. */
const RETRY_DELAYS_MS = [2_000, 4_000, 8_000];

function timeMs(at: string): number {
  const ms = Date.parse(at);
  return Number.isNaN(ms) ? -Infinity : ms;
}

/** A session's last activity, as the sidebar orders sessions: its end,
 *  else its start, else its creation. Empty times count as missing. */
function activityAt(s: EndMarkSession): string {
  return s.ended_at || s.started_at || s.created_at || "";
}

/** The sessions a sidebar row stands for, the one it shows first. */
export function rowSessions<T extends EndMarkSession>(shown: T, group?: T[]): T[] {
  if (!group) return [shown];
  return [shown, ...group.filter((s) => s.id !== shown.id)];
}

/** The sessions a branch mark on `shown` covers: the session first, then
 *  its descendants in `group` through parent_session_id and logical
 *  continuation links, as the server walks them. */
export function branchSessions<T extends EndMarkSession>(shown: T, group?: T[]): T[] {
  if (!group) return [shown];
  const children = new Map<string, T[]>();
  for (const s of group) {
    const parent = s.parent_session_id || s.logical_parent_id;
    if (!parent || s.id === shown.id) continue;
    const list = children.get(parent);
    if (list) list.push(s);
    else children.set(parent, [s]);
  }
  const out = [shown];
  const seen = new Set([shown.id]);
  for (let i = 0; i < out.length; i++) {
    for (const child of children.get(out[i]!.id) ?? []) {
      if (seen.has(child.id)) continue;
      seen.add(child.id);
      out.push(child);
    }
  }
  return out;
}

/** The sessions a row mark on `holder` covers. The server follows links
 *  between sessions, so it leaves out the teammates the sidebar adopted into
 *  the row without one, unless the mark is on such a teammate. */
function linkedSessions<T extends EndMarkSession>(holder: T, row: T[]): T[] {
  return holder.adopted ? row : row.filter((s) => !s.adopted);
}

/** The sessions of `row` whose activity can end a done row mark on
 *  `holder`, as the server judges it: the whole row, unless the holder's
 *  own tree joined the row through a logical continuation link or was
 *  adopted into it. The server keeps a mark below a link through activity
 *  above the link, so undoing the link gives the holder its mark back; only
 *  the holder's tree counts. */
function rowMarkSessions<T extends EndMarkSession>(holder: T, row: T[]): T[] {
  const byId = new Map(row.map((s) => [s.id, s]));
  let top = holder;
  const seen = new Set<string>();
  while (!seen.has(top.id)) {
    seen.add(top.id);
    const parent = top.parent_session_id ? byId.get(top.parent_session_id) : undefined;
    if (!parent) break;
    top = parent;
  }
  const ownTree = top.adopted || (top.logical_parent_id && byId.has(top.logical_parent_id));
  return ownTree ? branchSessions(top, row) : linkedSessions(holder, row);
}

/** The latest activity across sessions. */
export function lastActivity(sessions: EndMarkSession[]): string {
  let latest = "";
  let latestMs = -Infinity;
  for (const s of sessions) {
    const at = activityAt(s);
    const ms = timeMs(at);
    if (latest === "" || ms > latestMs) {
      latest = at;
      latestMs = ms;
    }
  }
  return latest;
}

/**
 * Sidebar rows the user marked as ended or as ones to come back to later. A
 * mark holds its sessions' latest activity when it was set. A done mark
 * stops counting once they have newer activity, so a resumed session no
 * longer shows as ended; a later mark stays. A session holds at most one
 * mark, of either kind and either state.
 */
class SessionEndMarksStore {
  /** The mark on each marked session: the server's marks with this
   *  client's unfinished changes applied. */
  marks: Map<string, EndMark> = $state(new Map<string, EndMark>());
  /** False on read-only servers: marks cannot change. */
  editable: boolean = $state(false);
  /** Rows toggled from their sidebar button, by shown session, with
   *  whether each sorted as ended before. The sidebar keeps their place
   *  until the pointer and focus leave it, so another row's button does
   *  not slide under the pointer. */
  sortHolds: Map<string, boolean> = $state(new Map<string, boolean>());
  /** The server's marks as last read or written. */
  private confirmed = new Map<string, EndMark>();
  /** Each session's latest change whose request has not finished: the
   *  mark, or null to remove it. */
  private intents = new Map<string, EndMark | null>();
  /** Each session's request chain, so its requests reach the server in
   *  the order the user made them. */
  private queues = new Map<string, Promise<void>>();
  /** Counts finished requests, so a read that overlapped one is not
   *  trusted: it may predate the change. */
  private writes = 0;
  /** The outlived done marks the last sidebar load found, each keyed with
   *  the activity that outlived it, so syncWithRows reads again only for a
   *  mark that is newly outlived. */
  private outlived = new Set<string>();
  private reading: Promise<void> | null = null;
  private readWanted = false;
  private loaded = false;
  private retries = 0;
  private retryTimer: ReturnType<typeof setTimeout> | null = null;

  /** Read the marks unless a read already succeeded. */
  load(): Promise<void> {
    if (this.loaded) return Promise.resolve();
    return this.refresh();
  }

  /** Read the marks again. A call during a read starts one more read
   *  after it, so the result reflects everything before the call. */
  refresh(): Promise<void> {
    this.readWanted = true;
    this.reading ??= this.read().finally(() => {
      this.reading = null;
    });
    return this.reading;
  }

  private async read(): Promise<void> {
    while (this.readWanted) {
      this.readWanted = false;
      const writes = this.writes;
      let marks: Map<string, EndMark>;
      let editable: boolean;
      try {
        const res = await SessionEndMarksService.getApiV1SessionEndMarks();
        marks = new Map(
          res.marks.map((mark) => [
            mark.session_id,
            {
              at: mark.activity_at,
              // A server from before kinds sends none; all its marks cover a row.
              kind: mark.kind === "branch" ? "branch" : "row",
              // A server from before states sends none; all its marks mean done.
              state: mark.state === "later" ? "later" : "done",
            },
          ]),
        );
        editable = res.editable;
      } catch {
        // A failed request or a malformed answer keeps the current marks;
        // sessions still show their live status.
        this.scheduleRetry();
        return;
      }
      this.loaded = true;
      this.retries = 0;
      this.editable = editable;
      // A request that finished meanwhile reads again when it is the last.
      if (this.writes !== writes) continue;
      this.confirmed = marks;
      this.show();
    }
  }

  /**
   * Read the marks again after the sidebar loaded these rows, when the
   * first read never succeeded or when a done mark is newly outlived by the
   * sessions that can end it. The server deletes an outlived mark; keeping
   * it here would bring the check back if the newer session left the row,
   * such as into the trash. The server keeps a mark that only activity from
   * before a logical continuation link outlived, so a mark outlived by the
   * same activity is not read again on every load. Later marks are never
   * outlived.
   */
  syncWithRows(rows: EndMarkSession[][]): void {
    if (!this.loaded) {
      void this.refresh();
      return;
    }
    const outlived = new Set<string>();
    if (this.marks.size > 0) {
      for (const row of rows) {
        for (const s of row) {
          const mark = this.marks.get(s.id);
          if (mark?.state !== "done") continue;
          const covered = mark.kind === "branch" ? branchSessions(s, row) : rowMarkSessions(s, row);
          const markMs = timeMs(mark.at);
          if (covered.some((c) => timeMs(activityAt(c)) > markMs)) {
            outlived.add(`${s.id} ${mark.kind} ${mark.at} ${lastActivity(covered)}`);
          }
        }
      }
    }
    const fresh = [...outlived].some((key) => !this.outlived.has(key));
    this.outlived = outlived;
    if (fresh) void this.refresh();
  }

  private scheduleRetry() {
    if (this.retryTimer !== null || this.retries >= RETRY_DELAYS_MS.length) return;
    const delay = RETRY_DELAYS_MS[this.retries++]!;
    this.retryTimer = setTimeout(() => {
      this.retryTimer = null;
      void this.refresh();
    }, delay);
  }

  private show() {
    const next = new Map(this.confirmed);
    for (const [id, mark] of this.intents) {
      if (mark === null) next.delete(id);
      else next.set(id, mark);
    }
    this.marks = next;
  }

  /** Whether a session holds a mark of this kind and state. */
  private holds(id: string, kind: EndMarkKind, state: EndMarkState): boolean {
    const mark = this.marks.get(id);
    return mark?.kind === kind && mark.state === state;
  }

  /** The sessions whose marks of this kind count for a row or branch: any
   *  session of a row, only the first session of a branch. */
  private candidates(sessions: EndMarkSession[], kind: EndMarkKind): EndMarkSession[] {
    return kind === "branch" ? sessions.slice(0, 1) : sessions;
  }

  /** Whether any of these sessions holds a row mark, in either state. */
  hasRowMark(sessions: EndMarkSession[]): boolean {
    return this.marks.size > 0 && sessions.some((s) => this.marks.get(s.id)?.kind === "row");
  }

  /**
   * Whether a row standing for these sessions shows as ended. A row is
   * ended when one of its sessions holds a done row mark and none that the
   * newest one covers has activity after it. A branch, listed by
   * branchSessions, is ended when its first session holds a done branch mark
   * and none of its sessions has activity after it. Marks of the other kind,
   * and later marks, do not count.
   */
  isEnded(sessions: EndMarkSession[], kind: EndMarkKind = "row"): boolean {
    if (this.marks.size === 0) return false;
    let holder: EndMarkSession | undefined;
    let markMs = -Infinity;
    for (const s of this.candidates(sessions, kind)) {
      const mark = this.marks.get(s.id);
      if (mark?.kind !== kind || mark.state !== "done") continue;
      const ms = timeMs(mark.at);
      if (!holder || ms > markMs) {
        holder = s;
        markMs = ms;
      }
    }
    if (!holder) return false;
    return linkedSessions(holder, sessions).every((s) => timeMs(activityAt(s)) <= markMs);
  }

  /**
   * Whether a row or branch standing for these sessions is marked to come
   * back to later: one of the sessions whose marks count, as for isEnded,
   * holds a later mark of the kind. Activity after the mark does not matter.
   */
  isLater(sessions: EndMarkSession[], kind: EndMarkKind = "row"): boolean {
    if (this.marks.size === 0) return false;
    return this.candidates(sessions, kind).some((s) => this.holds(s.id, kind, "later"));
  }

  /** Keep the row's place in the sidebar order until releaseSortHolds. */
  holdSortPlace(sessions: EndMarkSession[], kind: EndMarkKind = "row") {
    const first = sessions[0];
    if (!first || this.sortHolds.has(first.id)) return;
    this.sortHolds = new Map(this.sortHolds).set(first.id, this.isEnded(sessions, kind));
  }

  releaseSortHolds() {
    if (this.sortHolds.size > 0) this.sortHolds = new Map();
  }

  /** Whether the sidebar sorts a row as ended. A held row sorts as it did
   *  before the user toggled it. */
  sortsAsEnded(sessions: EndMarkSession[], kind: EndMarkKind = "row"): boolean {
    if (this.sortHolds.size > 0) {
      for (const s of sessions) {
        const held = this.sortHolds.get(s.id);
        if (held !== undefined) return held;
      }
    }
    return this.isEnded(sessions, kind);
  }

  /** Mark the row or branch done if it is not ended, else remove its done
   *  marks. Marking it done replaces a later mark. */
  toggle(sessions: EndMarkSession[], kind: EndMarkKind = "row"): Promise<void> {
    return this.isEnded(sessions, kind)
      ? this.unmark(sessions, kind, "done")
      : this.mark(sessions, kind, "done");
  }

  /** Mark the row or branch to come back to later if it is not, else
   *  remove its later marks. Marking it later replaces a done mark. */
  toggleLater(sessions: EndMarkSession[], kind: EndMarkKind = "row"): Promise<void> {
    return this.isLater(sessions, kind)
      ? this.unmark(sessions, kind, "later")
      : this.mark(sessions, kind, "later");
  }

  /** Mark a row's or branch's sessions as ended or as ones to come back to.
   *  The mark goes on the first session, replacing a mark of the other kind
   *  or state there, and the server stamps it with the covered sessions'
   *  latest activity, including sessions this client has not loaded. A
   *  row's other sessions lose their row marks of the other state, so the
   *  row shows one state. */
  mark(
    sessions: EndMarkSession[],
    kind: EndMarkKind = "row",
    state: EndMarkState = "done",
  ): Promise<void> {
    const first = sessions[0];
    if (!first) return Promise.resolve();
    const at = lastActivity(linkedSessions(first, sessions));
    const marked = this.change(first.id, { at, kind, state }, async () => {
      const mark = await SessionEndMarksService.putApiV1SessionsByIdEnded(
        { id: first.id },
        { kind, state },
      );
      this.confirmed.set(mark.session_id, { at: mark.activity_at, kind, state });
    });
    if (kind === "branch") return marked;
    const cleared = this.unmark(sessions.slice(1), kind, otherState(state));
    return Promise.all([marked, cleared]).then(() => undefined);
  }

  /** Remove a row's row marks, or a branch's mark on its first session, in
   *  the given state. Marks of the other kind or state stay. */
  async unmark(
    sessions: EndMarkSession[],
    kind: EndMarkKind = "row",
    state: EndMarkState = "done",
  ): Promise<void> {
    const ids = this.candidates(sessions, kind)
      .map((s) => s.id)
      .filter((id) => this.holds(id, kind, state));
    await Promise.all(
      ids.map((id) =>
        this.change(id, null, async () => {
          await SessionEndMarksService.deleteApiV1SessionsByIdEnded({ id }, { kind, state });
          this.confirmed.delete(id);
        }),
      ),
    );
  }

  /**
   * Show a session's change at once and send its request after the
   * session's earlier ones. Once a session's last request finishes, it
   * shows the server's state, so a failed change does not linger. Once no
   * request is left, the marks are read again to catch any other drift.
   */
  private change(id: string, intent: EndMark | null, request: () => Promise<void>): Promise<void> {
    this.intents.set(id, intent);
    this.show();
    const sent = (this.queues.get(id) ?? Promise.resolve()).then(request);
    const settled: Promise<void> = sent.then(
      () => this.finish(id, settled),
      () => this.finish(id, settled),
    );
    this.queues.set(id, settled);
    return sent;
  }

  private finish(id: string, settled: Promise<void>) {
    this.writes++;
    if (this.queues.get(id) === settled) {
      this.queues.delete(id);
      this.intents.delete(id);
    }
    this.show();
    if (this.queues.size === 0) void this.refresh();
  }
}

export function createSessionEndMarksStore(): SessionEndMarksStore {
  return new SessionEndMarksStore();
}

export const sessionEndMarks = createSessionEndMarksStore();
