import { getSessionStatus, recencyKey } from "./sessionStatus.svelte.js";
import {
  branchSessions,
  rowSessions,
  sessionEndMarks,
  type EndMarkTarget,
} from "./sessionEndMarks.svelte.js";
import { selectLiveId, selectPrimaryId } from "../utils/session-primary.js";

export interface SessionGroupInput {
  id: string;
  parent_session_id?: string | null;
  parent_session_ids?: string[];
  logical_parent_id?: string | null;
  relationship_type?: string | null;
  project: string;
  project_assigned?: boolean;
  machine: string;
  source_machines?: string[];
  agent: string;
  agent_label?: string | null;
  entrypoint?: string | null;
  /** How the transcript started, such as "bg" for a Claude Code
   *  background handoff. */
  session_kind?: string | null;
  first_message?: string | null;
  display_name?: string | null;
  started_at: string | null;
  ended_at: string | null;
  created_at: string;
  termination_status?: string | null;
  message_count: number;
  user_message_count?: number;
  transcript_revision?: string;
  is_automated?: boolean;
  is_teammate?: boolean;
  is_index_only?: boolean;
  /** Set by groupSessions on a teammate session without a parent, and on its
   *  descendants, when it lists them under another session of the project.
   *  The archive holds no link between the two. */
  adopted?: boolean;
}

export interface SessionGroup {
  key: string;
  project: string;
  sessions: SessionGroupInput[];
  /** Unfiltered session list for ancestry classification.
   *  Set when a filter (e.g. starred) removes sessions from the group. */
  allSessions?: SessionGroupInput[];
  /** The session the group's row shows: its root, unless a filter
   *  removed it. */
  primarySessionId: string;
  /** The session whose status the group's row shows and sorts by: the
   *  newest session on the root's main line. */
  liveSessionId: string;
  totalMessages: number;
  startedAt: string | null;
  endedAt: string | null;
}

function maxString(a: string | null, b: string | null): string | null {
  if (a == null) return b;
  if (b == null) return a;
  return a > b ? a : b;
}

function minString(a: string | null, b: string | null): string | null {
  if (a == null) return b;
  if (b == null) return a;
  return a < b ? a : b;
}

/**
 * Walk parent_session_id chains to find the root session.
 * If a link is missing from the loaded set, the walk stops
 * there, forming a separate group for each disconnected
 * subchain.
 */
function findRoot(
  id: string,
  byId: Map<string, SessionGroupInput>,
  rootCache: Map<string, string>,
): string {
  const cached = rootCache.get(id);
  if (cached !== undefined) return cached;

  // Walk up, capping at set size to guard cycles.
  const visited = new Set<string>();
  let cur = id;
  while (true) {
    if (visited.has(cur)) break; // cycle guard
    visited.add(cur);
    const s = byId.get(cur);
    const parent = s?.parent_session_id || s?.logical_parent_id;
    if (!parent) break;
    if (!byId.has(parent)) break; // missing link
    cur = parent;
  }

  // cur is the root — cache for every node we visited.
  for (const v of visited) {
    rootCache.set(v, cur);
  }
  return cur;
}

// A hosted equal-content child may belong to several proven parent cohorts.
// Keep every reachable loaded root, without choosing a representative parent.
function findPublicRoots(id: string, byId: Map<string, SessionGroupInput>): string[] {
  const pending = [id];
  const visited = new Set<string>();
  const roots = new Set<string>();
  while (pending.length) {
    const current = pending.pop()!;
    if (visited.has(current)) continue;
    visited.add(current);
    const row = byId.get(current);
    const effectiveParent = row?.parent_session_id || row?.logical_parent_id;
    const parents = (
      row?.parent_session_ids?.length
        ? row.parent_session_ids
        : effectiveParent
          ? [effectiveParent]
          : []
    ).filter((parent) => byId.has(parent));
    if (!parents.length) roots.add(current);
    else pending.push(...parents);
  }
  return [...roots].sort();
}

function isTeammateSession(s: SessionGroupInput): boolean {
  return s.is_teammate ?? s.first_message?.includes("<teammate-message") ?? false;
}

/**
 * What the end mark of a group's row covers, for the sidebar row and the
 * session header alike. `root` is the session that heads the row and `group`
 * every session in it.
 *
 * A fork or continuation heads a row of its own while its parent is not
 * listed, for example when it was opened from search. A row mark there would
 * cover the parent's whole tree, so the mark covers the branch instead. If the
 * row already holds a row mark, that one still counts and can be removed.
 */
export function rowEndMarkTarget(
  root: SessionGroupInput,
  group: SessionGroupInput[] = [root],
): EndMarkTarget {
  const sessions = rowSessions(root, group);
  const parent = root.parent_session_id || root.logical_parent_id;
  const detachedBranch =
    !!parent &&
    root.relationship_type !== "subagent" &&
    !isTeammateSession(root) &&
    !sessions.some((s) => s.id === parent);
  if (detachedBranch && !sessionEndMarks.hasRowMark(sessions)) {
    return { sessions: branchSessions(root, group), kind: "branch" };
  }
  return { sessions, kind: "row" };
}

export function buildSessionGroups(sessions: SessionGroupInput[]): SessionGroup[] {
  const groups = groupSessions(sessions);
  return orderSessionGroups(groups, statusTiers(groups));
}

export function groupSessions(sessions: SessionGroupInput[]): SessionGroup[] {
  const byId = new Map<string, SessionGroupInput>();
  for (const s of sessions) {
    byId.set(s.id, s);
  }

  const rootCache = new Map<string, string>();
  const groupMap = new Map<string, SessionGroup>();
  const insertionOrder: string[] = [];

  const pluralParents = sessions.some((s) => s.parent_session_ids?.length);
  for (const s of sessions) {
    const roots = pluralParents ? findPublicRoots(s.id, byId) : [findRoot(s.id, byId, rootCache)];
    if (!roots.length) roots.push(findRoot(s.id, byId, rootCache));
    for (const root of roots) {
      // Sessions without a parent_session_id that aren't
      // pointed to by anyone get root == their own id, so
      // they form a single-session group naturally.
      const key = root;

      let group = groupMap.get(key);
      if (!group) {
        group = {
          key,
          project: s.project,
          sessions: [],
          primarySessionId: s.id,
          liveSessionId: s.id,
          totalMessages: 0,
          startedAt: null,
          endedAt: null,
        };
        groupMap.set(key, group);
        insertionOrder.push(key);
      }

      group.sessions.push(s);
      group.totalMessages += s.message_count;
      group.startedAt = minString(group.startedAt, s.started_at);
      group.endedAt = maxString(group.endedAt, s.ended_at);
    }
  }

  // Adopt orphaned teammate sessions so they NEVER appear at root level.
  // A session with <teammate-message in first_message is always a child;
  // if parent_session_id is missing, adopt it into the nearest non-teammate
  // root group in the same project (no time limit).
  const keysToRemove = new Set<string>();

  // Build a per-project index of non-teammate root groups for adoption.
  const adoptTargets = new Map<string, string[]>(); // project -> group keys
  for (const [key, group] of groupMap) {
    // A valid adoption target is any group whose root session is NOT a teammate.
    const root = group.sessions.find((s) => s.id === key) ?? group.sessions[0]!;
    if (!isTeammateSession(root)) {
      let list = adoptTargets.get(group.project);
      if (!list) {
        list = [];
        adoptTargets.set(group.project, list);
      }
      list.push(key);
    }
  }

  // Collect all orphaned teammate groups (including multi-session ones
  // where the root itself is a teammate, e.g. a teammate that spawned
  // subagents).
  const orphanGroups: Array<{ key: string; group: SessionGroup; time: number }> = [];
  for (const [key, group] of groupMap) {
    const root = group.sessions.find((s) => s.id === key) ?? group.sessions[0]!;
    if (!isTeammateSession(root)) continue;
    if (root.parent_session_id || root.logical_parent_id) continue; // linked but parent not loaded — leave as-is
    orphanGroups.push({
      key,
      group,
      time: new Date(root.started_at ?? root.created_at ?? "1970-01-01").getTime(),
    });
  }

  // Pass 1: adopt orphans into the nearest non-teammate group in same project.
  for (const orphan of orphanGroups) {
    const candidates = adoptTargets.get(orphan.group.project);
    if (!candidates || candidates.length === 0) continue;

    let bestKey: string | null = null;
    let bestDist = Infinity;
    for (const ck of candidates) {
      const cg = groupMap.get(ck)!;
      const primary = cg.sessions.find((ss) => ss.id === ck) ?? cg.sessions[0]!;
      const cTime = new Date(primary.started_at ?? primary.created_at ?? "1970-01-01").getTime();
      const dist = Math.abs(orphan.time - cTime);
      if (dist < bestDist) {
        bestDist = dist;
        bestKey = ck;
      }
    }

    if (bestKey) {
      const target = groupMap.get(bestKey)!;
      for (const s of orphan.group.sessions) {
        target.sessions.push({ ...s, adopted: true });
        target.totalMessages += s.message_count;
        target.startedAt = minString(target.startedAt, s.started_at);
        target.endedAt = maxString(target.endedAt, s.ended_at);
      }
      keysToRemove.add(orphan.key);
    }
  }

  // Pass 2: any remaining orphan teammates (project has no non-teammate
  // root group) — cluster all from same project into one group.
  const stillOrphaned = new Map<string, string[]>(); // project -> orphan keys
  for (const orphan of orphanGroups) {
    if (keysToRemove.has(orphan.key)) continue;
    let list = stillOrphaned.get(orphan.group.project);
    if (!list) {
      list = [];
      stillOrphaned.set(orphan.group.project, list);
    }
    list.push(orphan.key);
  }
  for (const [, keys] of stillOrphaned) {
    if (keys.length < 2) continue;
    const targetKey = keys[0]!;
    const target = groupMap.get(targetKey)!;
    for (let i = 1; i < keys.length; i++) {
      const src = groupMap.get(keys[i]!)!;
      for (const s of src.sessions) {
        target.sessions.push({ ...s, adopted: true });
        target.totalMessages += s.message_count;
        target.startedAt = minString(target.startedAt, s.started_at);
        target.endedAt = maxString(target.endedAt, s.ended_at);
      }
      keysToRemove.add(keys[i]!);
    }
  }

  // Remove adopted orphan groups from the map and insertion order.
  for (const key of keysToRemove) {
    groupMap.delete(key);
  }

  for (const group of groupMap.values()) {
    if (group.sessions.length > 1) {
      group.sessions.sort((a, b) => {
        const ta = a.started_at ?? "";
        const tb = b.started_at ?? "";
        return ta < tb ? -1 : ta > tb ? 1 : 0;
      });
    }

    // The row shows the family's original session, which the session
    // tree also puts on top; its status follows the newest transcript on
    // the original's main line.
    group.primarySessionId = selectPrimaryId(group.sessions, group.key);
    group.liveSessionId = selectLiveId(group.sessions, group.key);
  }

  return insertionOrder.filter((k) => !keysToRemove.has(k)).map((k) => groupMap.get(k)!);
}

export function statusTiers(groups: SessionGroup[]): string {
  return groups.map(statusSortKey).join("");
}

export function orderSessionGroups(groups: SessionGroup[], tiers: string): SessionGroup[] {
  // Each group's keys are computed once, not on every comparison.
  const ordered = groups.map((group, i) => ({
    group,
    tier: Number(tiers[i]),
    start: groupStart(group),
    freshness: groupFreshness(group),
  }));

  // Two-key sort:
  //   1. status priority — working → waiting → idle → stale →
  //      inactive. Awaiting-user rows sit above idle even when
  //      older. Every row idle for an hour or more shares the
  //      inactive tier, quiet or unclean (stopped mid tool call)
  //      alike, so the rest of the list reads newest first and a
  //      recently interrupted session does not sink below days-old
  //      ones; its status dot still marks it. A group the user
  //      marked ended sorts as inactive until it has new activity.
  //   2. group freshness — within a tier, the group whose
  //      newest member was written most recently wins. Mirrors
  //      the time-since-last-update order the sidebar had before
  //      the status sort was added. Working groups are the
  //      exception: they all wrote within the last minute, and
  //      ordering them by the last write would swap two running
  //      agents on every message. The group that started last
  //      leads instead, so a working group keeps its place.
  ordered.sort((a, b) => {
    if (a.tier !== b.tier) return a.tier - b.tier;
    if (a.tier === WORKING_SORT_KEY) {
      if (a.start !== b.start) return a.start > b.start ? -1 : 1;
      return a.group.key < b.group.key ? -1 : a.group.key > b.group.key ? 1 : 0;
    }
    if (a.freshness > b.freshness) return -1;
    if (a.freshness < b.freshness) return 1;
    return 0;
  });
  return ordered.map(({ group }) => group);
}

const WORKING_SORT_KEY = 0;

/** Rows that stopped being active, ordered among themselves by recency. */
const INACTIVE_SORT_KEY = 4;

function statusSortKey(group: SessionGroup): number {
  const root = group.sessions.find((s) => s.id === group.key) ?? group.sessions[0]!;
  const endMark = rowEndMarkTarget(root, group.sessions);
  if (sessionEndMarks.sortsAsEnded(endMark.sessions, endMark.kind)) return INACTIVE_SORT_KEY;
  const live = group.sessions.find((s) => s.id === group.liveSessionId) ?? group.sessions[0]!;
  const status = getSessionStatus(live, group.sessions);
  switch (status) {
    case "working":
      return WORKING_SORT_KEY;
    case "waiting":
      return 1;
    case "idle":
      return 2;
    case "stale":
      return 3;
    case "quiet":
    case "unclean":
      return INACTIVE_SORT_KEY;
  }
  return 5;
}

/** When the group's first session started; later starts sort first. */
function groupStart(group: SessionGroup): string {
  return group.startedAt ?? group.sessions[0]?.created_at ?? "";
}

function groupFreshness(group: SessionGroup): string {
  // The freshest activity across any member of the group. A
  // subagent child's recent write counts as the group's
  // freshness so a parent waiting on a running child is sorted
  // by the child's activity.
  let best = "";
  for (const s of group.sessions) {
    const k = recencyKey(s);
    if (k > best) best = k;
  }
  return best;
}
