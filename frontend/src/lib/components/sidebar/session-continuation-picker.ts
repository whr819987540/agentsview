import {
  ancestorIds,
  buildCombinedLinkGraph,
  isSubagentHierarchy,
  subtreeIds,
  type SessionLinkNode,
} from "../../stores/sessionContinuations.svelte.js";

export type ContinuationPickerMode = "set-previous" | "add-next";
export type ContinuationPickerScope = "project" | "all";

export interface ContinuationCandidateInput extends SessionLinkNode {
  project: string;
  agent: string;
  agent_label?: string | null;
  display_name?: string | null;
  first_message?: string | null;
  started_at?: string | null;
  ended_at?: string | null;
  created_at?: string;
  deleted_at?: string | null;
  is_index_only?: boolean;
}

export interface ContinuationCandidate<T extends ContinuationCandidateInput> {
  session: T;
  title: string;
  isCurrent: boolean;
}

function recencyKey(
  s: Pick<ContinuationCandidateInput, "ended_at" | "started_at" | "created_at">,
): string {
  return s.ended_at ?? s.started_at ?? s.created_at ?? "";
}

/**
 * Filter and rank candidate sessions for linking a manual logical continuation.
 *
 * Enforces the same structural constraints as the backend:
 * - Never links to self, soft-deleted sessions, or any subagent hierarchy.
 * - Prevents cycles across every native and stored logical edge, including
 *   logical links that are inactive because their session gained a native
 *   parent or became a subagent.
 * - In `add-next` mode, excludes sessions that already have a native parent or
 *   another logical predecessor so picking one never silently steals it.
 */
export function filterContinuationCandidates<T extends ContinuationCandidateInput>(params: {
  anchor: T;
  mode: ContinuationPickerMode;
  sessions: readonly T[];
  previousBySession: ReadonlyMap<string, string>;
  scope: ContinuationPickerScope;
  query: string;
  titleOf: (session: T) => string;
}): ContinuationCandidate<T>[] {
  const { anchor, mode, sessions, previousBySession, scope, titleOf } = params;
  const query = params.query.trim().toLowerCase();
  const currentPrevId = previousBySession.get(anchor.id);

  const { byId, parentById, parentsById, childrenById } = buildCombinedLinkGraph(
    sessions,
    previousBySession,
  );
  const anchorSubtree = subtreeIds(anchor.id, childrenById);
  const anchorAncestors = ancestorIds(anchor.id, parentsById);

  const filtered: ContinuationCandidate<T>[] = [];
  for (const s of sessions) {
    if (s.id === anchor.id) continue;
    if (s.deleted_at) continue;
    if (scope === "project" && s.project !== anchor.project) continue;
    if (isSubagentHierarchy(s.id, byId, parentById)) continue;

    if (mode === "set-previous") {
      if (anchorSubtree.has(s.id)) continue;
    } else {
      if (s.parent_session_id) continue;
      if (previousBySession.has(s.id)) continue;
      if (anchorAncestors.has(s.id) || anchorSubtree.has(s.id)) continue;
    }

    const title = titleOf(s);
    if (query) {
      const haystacks = [
        title,
        s.display_name ?? "",
        s.first_message ?? "",
        s.id,
        s.project,
        s.agent,
        s.agent_label ?? "",
      ];
      if (!haystacks.some((h) => h.toLowerCase().includes(query))) continue;
    }

    filtered.push({
      session: s,
      title,
      isCurrent: mode === "set-previous" && currentPrevId === s.id,
    });
  }

  const anchorTime = recencyKey(anchor);
  filtered.sort((a, b) => {
    const ta = recencyKey(a.session);
    const tb = recencyKey(b.session);
    const aPreferred = mode === "set-previous" ? ta <= anchorTime : ta >= anchorTime;
    const bPreferred = mode === "set-previous" ? tb <= anchorTime : tb >= anchorTime;
    if (aPreferred !== bPreferred) return aPreferred ? -1 : 1;
    if (ta !== tb) return ta > tb ? -1 : 1;
    return a.session.id > b.session.id ? -1 : a.session.id < b.session.id ? 1 : 0;
  });

  return filtered;
}
