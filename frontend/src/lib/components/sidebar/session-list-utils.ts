import { recencyKey } from "../../stores/sessionStatus.svelte.js";
import type { SessionGroup, SessionGroupInput } from "../../stores/sessionGroups.js";
import { folderChildren } from "../../utils/folder-tree.js";
import { sessionAncestryMatcher } from "../../utils/session-ancestry.js";
import { selectLiveId, selectPrimaryId } from "../../utils/session-primary.js";
import { Setting } from "@kenn-io/kit-ui";
import { flagCodec } from "../../utils/settings.js";

export const ITEM_HEIGHT = 42;
// A row showing years carries its timestamp on a third line.
const YEAR_ITEM_HEIGHT = 56;
const CHILD_ITEM_HEIGHT = 34;
const YEAR_CHILD_ITEM_HEIGHT = 50;
const TEAM_HEADER_HEIGHT = 28;
export const HEADER_HEIGHT = 28;
export const FOLDER_HEADER_HEIGHT = 28;
export const FOLDER_GAP_HEIGHT = 10;
export const OVERSCAN = 10;
/** Cap visual indent and guide columns so deep chains keep readable titles in
 *  narrow sidebars while keeping TreeGuides aligned with padding-left. */
export const MAX_VISUAL_TREE_DEPTH = 4;

export function visualTreeDepth(depth: number | undefined): number {
  if (!depth || depth <= 0) return 0;
  return Math.min(depth, MAX_VISUAL_TREE_DEPTH);
}
const STORAGE_KEY = "agentsview-group-by-agent";
export const STORAGE_KEY_GROUP = "agentsview-group-mode";

export type GroupMode = "none" | "agent" | "project";

/**
 * Keeps the sessions of each group that `keep` accepts and drops groups left
 * empty. Each group keeps its full session list for ancestry walks, and its
 * row and live sessions are re-chosen among the kept sessions when a filter
 * removed them, by the same rules the store groups with.
 */
export function filterGroupSessions(
  groups: SessionGroup[],
  keep: (session: SessionGroupInput) => boolean,
): SessionGroup[] {
  return groups
    .map((g) => {
      const filtered = g.sessions.filter(keep);
      if (filtered.length === g.sessions.length) return g;
      const all = g.allSessions ?? g.sessions;
      return {
        ...g,
        sessions: filtered,
        allSessions: all,
        primarySessionId: filtered.some((s) => s.id === g.primarySessionId)
          ? g.primarySessionId
          : selectPrimaryId(filtered, g.key, all),
        liveSessionId: filtered.some((s) => s.id === g.liveSessionId)
          ? g.liveSessionId
          : selectLiveId(filtered, g.key, all),
      };
    })
    .filter((g) => g.sessions.length > 0);
}

export interface GroupSection {
  label: string;
  groups: SessionGroup[];
}

/** @deprecated Use GroupSection */
export type AgentSection = GroupSection;

/** A sidebar folder that groups one project's sessions. */
export interface SidebarFolder {
  id: number;
  project: string;
  name: string;
  /** The folder that holds this one; absent at the project's top level. */
  parent_id?: number;
}

/**
 * Where folders apply. In "project" mode every project section shows its
 * folders; otherwise only a list filtered to one project does.
 */
export interface FolderView {
  /** The filtered project when the list shows a single project. */
  project: string | null;
  /** Folders of each project, sorted the way siblings list. */
  foldersByProject: ReadonlyMap<string, readonly SidebarFolder[]>;
  /** Folder of each filed session group, keyed by group key. */
  groupFolder: ReadonlyMap<string, number>;
  /** Folders whose sessions are shown. */
  expanded: ReadonlySet<number>;
}

export interface DisplayItem {
  id: string;
  type: "header" | "folder" | "gap" | "session" | "team-group" | "subagent-group";
  label: string;
  count: number;
  group?: SessionGroup;
  /** The folder a "folder" row stands for. */
  folder?: SidebarFolder;
  /** Extra indent levels: one for each folder around the row. A folder
   *  row is indented by the folders around it, not by itself. */
  inset?: number;
  /** Drop target for dragged sessions: a folder ID, or null for the
   *  project's top level. Undefined where folders do not apply. */
  dropFolderId?: number | null;
  /** Project of the drop target, so a drop from another project is refused. */
  dropProject?: string;
  /** Session groups represented by a collapsible section header. */
  sectionGroups?: SessionGroup[];
  /** Sessions represented by a collapsible child-group header or a collapsed
   *  collapsible child session row. */
  memberSessionIds?: string[];
  /** Sessions in a collapsible child row's subtree (including the row itself).
   *  Present on child session rows that have nested levels beneath them. */
  subtreeSessions?: SessionGroupInput[];
  /** The expandedGroups key that opens a Subagents header, Team header, or
   *  collapsible child session row. */
  expandKey?: string;
  /** For child items within an expanded continuation chain. */
  session?: SessionGroupInput;
  /** True when this is a child session inside an expanded group. */
  isChild?: boolean;
  /** True for a child row that is a branch of its group's tree, a fork or
   *  a continuation, rather than a subagent or teammate. A branch row holds
   *  its own star and end mark. */
  branch?: boolean;
  /** True when this child row is linked via a manual logical continuation
   *  rather than a native parent_session_id. */
  logicalContinuation?: boolean;
  /** Nesting depth: 0 = root, 1 = child or sub-group header, 2 = sub-group
   *  member or a branch row's Subagents header, 3 = a branch's subagent.
   *  A run that a listed subagent launched sits one level below it. */
  depth?: number;
  /** Tree lines to the left of a row below a group's row, one entry per
   *  level from 1 to `depth`. Below the row's own level, an entry says
   *  whether that level's line runs past the row; at its own level, whether
   *  a sibling follows, so the row joins with ├ rather than └. */
  guides?: boolean[];
  height: number;
  top: number;
}

/**
 * Read the legacy grouping flag as a fallback for the current setting.
 */
export function getLegacyGroupMode(): GroupMode {
  return new Setting(STORAGE_KEY, false, flagCodec).value ? "agent" : "none";
}

/**
 * Find the folder of each session group. A group follows the folder of its
 * primary session, else of the first filed member. Folders of another
 * project are ignored, so a session moved to a new project leaves its old
 * project's folder.
 */
export function assignGroupFolders(
  groups: SessionGroup[],
  folderIdBySession: ReadonlyMap<string, number>,
  folderProjects: ReadonlyMap<number, string>,
): Map<string, number> {
  const out = new Map<string, number>();
  if (folderIdBySession.size === 0) return out;
  for (const g of groups) {
    const members = g.allSessions ?? g.sessions;
    const primary = members.find((s) => s.id === g.primarySessionId) ?? g.sessions[0];
    if (!primary) continue;
    const candidates = [primary, ...members.filter((s) => s !== primary)];
    for (const s of candidates) {
      const folderId = folderIdBySession.get(s.id);
      if (folderId !== undefined && folderProjects.get(folderId) === primary.project) {
        out.set(g.key, folderId);
        break;
      }
    }
  }
  return out;
}

/** Same head and status rules as buildSessionGroups. */
export { selectLiveId, selectPrimaryId } from "../../utils/session-primary.js";

/** The session a group's row shows, which also names its section. */
export function groupPrimary(g: SessionGroup): SessionGroupInput | undefined {
  return g.sessions.find((s) => s.id === g.primarySessionId) ?? g.sessions[0];
}

/**
 * Build grouped sections from flat session groups.
 * Groups by agent name or project depending on mode.
 * Returns empty array when mode is "none".
 */
export function buildGroupSections(groups: SessionGroup[], mode: GroupMode): GroupSection[] {
  if (mode === "none") return [];
  const map = new Map<string, SessionGroup[]>();
  for (const g of groups) {
    const primary = groupPrimary(g);
    if (!primary) continue;
    const key = mode === "agent" ? primary.agent : primary.project;
    let list = map.get(key);
    if (!list) {
      list = [];
      map.set(key, list);
    }
    list.push(g);
  }
  // Sort by count descending (most sessions first).
  return Array.from(map.entries())
    .sort((a, b) => b[1].length - a[1].length)
    .map(([label, groups]) => ({ label, groups }));
}

/** Check if a session is a teammate (received a <teammate-message>). */
function isTeammateByMessage(s: SessionGroupInput): boolean {
  return s.is_teammate ?? s.first_message?.includes("<teammate-message") ?? false;
}

/**
 * Check if a session is a subagent (has relationship_type === "subagent").
 * Continuation/fork sessions are NOT subagents.
 */
function isSubagent(s: SessionGroupInput): boolean {
  return s.relationship_type === "subagent";
}

/**
 * Check if a session is a subagent descendant — either it has
 * relationship_type === "subagent" itself, or one of its ancestors
 * in the group does.  This ensures that continuations/forks of a
 * subagent stay under the "Subagents" group header instead of
 * being miscategorised as plain continuations.
 */
export function subagentDescendantMatcher(
  groupSessions: SessionGroupInput[],
): (session: SessionGroupInput) => boolean {
  return sessionAncestryMatcher(groupSessions, isSubagent);
}

interface SessionTree {
  parentOf: Map<string, string>;
  childrenOf: Map<string, SessionGroupInput[]>;
}

function byRecencyDesc(a: SessionGroupInput, b: SessionGroupInput): number {
  const ka = recencyKey(a);
  const kb = recencyKey(b);
  return ka > kb ? -1 : ka < kb ? 1 : 0;
}

/**
 * Map each subagent's visible launcher ("" for the group root) to its
 * children, keeping the input's sibling order. A run whose launcher
 * this group doesn't show stays at the root, and a run that would
 * nest under its own descendant stays at the root too.
 */
function subagentTree(subagents: SessionGroupInput[]): SessionTree {
  const byId = new Map<string, SessionGroupInput>();
  for (const s of subagents) {
    if (!byId.has(s.id)) byId.set(s.id, s);
  }
  const unique = [...byId.values()];
  const parentOf = new Map<string, string>();
  for (const s of unique) {
    let parent = "";
    const parents = s.parent_session_id ? [s.parent_session_id] : (s.parent_session_ids ?? []);
    for (let i = parents.length - 1; i >= 0; i--) {
      const candidate = byId.get(parents[i]!);
      if (candidate && candidate.id !== s.id) {
        parent = candidate.id;
        break;
      }
    }
    for (let id = parent; id; id = parentOf.get(id) ?? "") {
      if (id === s.id) {
        parent = "";
        break;
      }
    }
    parentOf.set(s.id, parent);
  }
  const childrenOf = new Map<string, SessionGroupInput[]>();
  for (const s of unique) {
    const parent = parentOf.get(s.id)!;
    let list = childrenOf.get(parent);
    if (!list) {
      list = [];
      childrenOf.set(parent, list);
    }
    list.push(s);
  }
  return { parentOf, childrenOf };
}

/**
 * Map each branch session (fork, native continuation, or manual logical
 * continuation) to its visible parent in the group ("" for level-1 children),
 * preserving input sibling order and breaking cycles up front so every branch
 * is reachable from "".
 */
function continuationTree(continuations: SessionGroupInput[]): SessionTree {
  const byId = new Map<string, SessionGroupInput>();
  for (const s of continuations) {
    if (!byId.has(s.id)) byId.set(s.id, s);
  }
  const unique = [...byId.values()];
  const parentOf = new Map<string, string>();
  for (const s of unique) {
    const effectiveParent = s.parent_session_id || s.logical_parent_id;
    const candidates = effectiveParent ? [effectiveParent] : (s.parent_session_ids ?? []);
    let parent = "";
    for (const cand of candidates) {
      if (cand !== s.id && byId.has(cand)) {
        parent = cand;
        break;
      }
    }
    for (let id = parent; id; id = parentOf.get(id) ?? "") {
      if (id === s.id) {
        parent = "";
        break;
      }
    }
    parentOf.set(s.id, parent);
  }
  const childrenOf = new Map<string, SessionGroupInput[]>();
  for (const s of unique) {
    const parent = parentOf.get(s.id)!;
    let list = childrenOf.get(parent);
    if (!list) {
      list = [];
      childrenOf.set(parent, list);
    }
    list.push(s);
  }
  return { parentOf, childrenOf };
}

/**
 * Whether a session is a branch of its group's tree: a fork or a
 * continuation that the sidebar lists inline below the group's row, not the
 * row's own session and not a subagent or teammate.
 */
export function isBranchChild(s: SessionGroupInput, g: SessionGroup): boolean {
  if (s.id === g.primarySessionId) return false;
  const ancestryPool = g.allSessions ?? g.sessions;
  return (
    !subagentDescendantMatcher(ancestryPool)(s) &&
    !sessionAncestryMatcher(ancestryPool, isTeammateByMessage)(s)
  );
}

interface GroupChildren {
  /** Subagents listed under the group's row: its own, and those whose
   *  caller has no row of its own in the group. */
  subagents: SessionGroupInput[];
  /** Subagents listed under a branch row, keyed by the ID of the branch
   *  that started them. */
  branchSubagents: Map<string, SessionGroupInput[]>;
  teammates: SessionGroupInput[];
  continuations: SessionGroupInput[];
}

/** The expandedGroups key that opens a group row's Subagents header, or
 *  the one under the branch row `branchId`. */
function subagentGroupKey(groupKey: string, branchId?: string): string {
  return branchId === undefined ? `subagent:${groupKey}` : `subagent:${groupKey}:${branchId}`;
}

/** The expandedGroups key that opens a collapsible child session row inside
 *  group `groupKey`. */
export function childNodeKey(groupKey: string, sessionId: string): string {
  return `child:${groupKey}:${sessionId}`;
}

/**
 * Find the session that started a subagent: its nearest ancestor that is
 * neither a subagent nor a branch of one, so a subagent that another
 * subagent started belongs to the same caller. Returns undefined when that
 * ancestor is not loaded or a session on the way has several loaded
 * parents.
 */
function subagentCaller(
  s: SessionGroupInput,
  byId: ReadonlyMap<string, SessionGroupInput>,
  isSubagentChild: (session: SessionGroupInput) => boolean,
): SessionGroupInput | undefined {
  const seen = new Set([s.id]);
  let current = s;
  for (;;) {
    const effectiveParent = current.parent_session_id || current.logical_parent_id;
    const parentIds = new Set(
      effectiveParent ? [effectiveParent] : (current.parent_session_ids ?? []),
    );
    const parents = [...parentIds].flatMap((id) => byId.get(id) ?? []);
    if (parents.length !== 1) return undefined;
    const parent = parents[0]!;
    if (seen.has(parent.id)) return undefined;
    if (!isSubagentChild(parent)) return parent;
    seen.add(parent.id);
    current = parent;
  }
}

/**
 * Separate a group's children into subagents, teammates, and
 * continuations. Use allSessions (unfiltered) for ancestry
 * classification so that filtered-out ancestors don't break the
 * parent-chain walk. A subagent that a listed fork or continuation
 * started goes with that branch row, as in the session tree; the rest
 * stay under the group's row.
 */
function classifyChildren(g: SessionGroup): GroupChildren {
  const ancestryPool = g.allSessions ?? g.sessions;
  const isSubagentChild = subagentDescendantMatcher(ancestryPool);
  const isTeammateChild = sessionAncestryMatcher(ancestryPool, isTeammateByMessage);
  const out: GroupChildren = {
    subagents: [],
    branchSubagents: new Map(),
    teammates: [],
    continuations: [],
  };
  const subagents: SessionGroupInput[] = [];
  for (const s of g.sessions) {
    if (s.id === g.primarySessionId) continue;
    if (isSubagentChild(s)) {
      subagents.push(s);
    } else if (isTeammateChild(s)) {
      out.teammates.push(s);
    } else {
      // Keep in step with isBranchChild.
      out.continuations.push(s);
    }
  }
  if (subagents.length === 0) return out;
  const byId = new Map<string, SessionGroupInput>();
  for (const s of ancestryPool) {
    if (!byId.has(s.id)) byId.set(s.id, s);
  }
  const branchIds = new Set(out.continuations.map((s) => s.id));
  for (const s of subagents) {
    const caller = subagentCaller(s, byId, isSubagentChild);
    if (!caller || !branchIds.has(caller.id)) {
      out.subagents.push(s);
      continue;
    }
    const members = out.branchSubagents.get(caller.id);
    if (members) members.push(s);
    else out.branchSubagents.set(caller.id, [s]);
  }
  return out;
}

/** The expandedGroups keys of the Subagents headers under the group's
 *  branch rows. */
export function branchSubagentGroupKeys(g: SessionGroup): string[] {
  return [...classifyChildren(g).branchSubagents.keys()].map((id) => subagentGroupKey(g.key, id));
}

/** The expandedGroups key of the Subagents header that lists a session, or
 *  undefined when no Subagents header lists it. */
export function subagentGroupKeyOf(g: SessionGroup, sessionId: string): string | undefined {
  const { subagents, branchSubagents } = classifyChildren(g);
  if (subagents.some((s) => s.id === sessionId)) return subagentGroupKey(g.key);
  for (const [branchId, members] of branchSubagents) {
    if (members.some((s) => s.id === sessionId)) return subagentGroupKey(g.key, branchId);
  }
  return undefined;
}

/**
 * The expandedGroups keys that "Expand all" adds for a group: the group
 * itself, every branch node that has child branches beneath it, and the Team
 * sub-group. Subagents are left out, so a group or branch whose only children
 * are subagents stays closed and each Subagents sub-group keeps its state.
 */
export function bulkExpandKeys(g: SessionGroup): string[] {
  const { teammates, continuations } = classifyChildren(g);
  const keys: string[] = [];
  if (continuations.length > 0 || teammates.length > 0) {
    keys.push(g.key);
  }
  if (continuations.length > 0) {
    continuations.sort(byRecencyDesc);
    const { childrenOf } = continuationTree(continuations);
    const visit = (parentId: string) => {
      for (const s of childrenOf.get(parentId) ?? []) {
        if ((childrenOf.get(s.id)?.length ?? 0) > 0) {
          keys.push(childNodeKey(g.key, s.id));
          visit(s.id);
        }
      }
    };
    visit("");
  }
  if (teammates.length > 0) {
    keys.push(`team:${g.key}`);
  }
  return keys;
}

/**
 * The expandedGroups keys needed to reveal `sessionId` inside group `g`:
 * the group key itself, every collapsible ancestor node along the path to
 * `sessionId`, and the Team or Subagents header if `sessionId` lives inside
 * one. Returns [] when `sessionId` is not in `g` or is already its primary
 * row.
 */
export function expandKeysToReveal(g: SessionGroup, sessionId: string): string[] {
  if (sessionId === g.primarySessionId) return [];
  if (!g.sessions.some((s) => s.id === sessionId)) return [];
  const { subagents, branchSubagents, teammates, continuations } = classifyChildren(g);
  if (teammates.some((s) => s.id === sessionId)) {
    return [g.key, `team:${g.key}`];
  }

  continuations.sort(byRecencyDesc);
  const { parentOf: contParentOf } = continuationTree(continuations);
  const branchPathKeys = (id: string, includeSelf: boolean): string[] => {
    const ids: string[] = [];
    if (includeSelf) ids.push(id);
    for (let cur = contParentOf.get(id) ?? ""; cur; cur = contParentOf.get(cur) ?? "") {
      ids.push(cur);
    }
    ids.reverse();
    return ids.map((aid) => childNodeKey(g.key, aid));
  };

  if (continuations.some((s) => s.id === sessionId)) {
    return [g.key, ...branchPathKeys(sessionId, false)];
  }

  const subagentAncestorKeys = (members: SessionGroupInput[], id: string): string[] => {
    const sorted = [...members].sort(byRecencyDesc);
    const { parentOf } = subagentTree(sorted);
    const ids: string[] = [];
    for (let cur = parentOf.get(id) ?? ""; cur; cur = parentOf.get(cur) ?? "") {
      ids.push(cur);
    }
    ids.reverse();
    return ids.map((aid) => childNodeKey(g.key, aid));
  };

  if (subagents.some((s) => s.id === sessionId)) {
    return [g.key, subagentGroupKey(g.key), ...subagentAncestorKeys(subagents, sessionId)];
  }

  for (const [branchId, members] of branchSubagents) {
    if (members.some((s) => s.id === sessionId)) {
      return [
        g.key,
        ...branchPathKeys(branchId, true),
        subagentGroupKey(g.key, branchId),
        ...subagentAncestorKeys(members, sessionId),
      ];
    }
  }

  return [g.key];
}

export type ExpandTarget =
  | { kind: "group" }
  | { kind: "child"; sessionId: string }
  | { kind: "subagent-group"; expandKey: string; memberSessionIds?: readonly string[] }
  | { kind: "team-group"; expandKey: string };

/**
 * Toggle a single level in `expandedGroups`.
 *
 * Expanding a row opens only its own direct level (plus its own direct
 * Subagents/Team synthetic headers when present), leaving deeper nested child
 * rows collapsed. Collapsing a row also clears open keys for descendants below
 * it so reopening starts cleanly at one level again.
 */
export function toggleExpandInSet(
  expandedGroups: ReadonlySet<string>,
  g: SessionGroup,
  target: ExpandTarget,
): Set<string> {
  const next = new Set(expandedGroups);
  if (target.kind === "team-group") {
    if (next.has(target.expandKey)) next.delete(target.expandKey);
    else next.add(target.expandKey);
    return next;
  }

  if (target.kind === "subagent-group") {
    if (next.has(target.expandKey)) {
      next.delete(target.expandKey);
      for (const id of target.memberSessionIds ?? []) {
        next.delete(childNodeKey(g.key, id));
      }
    } else {
      next.add(target.expandKey);
    }
    return next;
  }

  const { subagents, branchSubagents, teammates, continuations } = classifyChildren(g);

  if (target.kind === "group") {
    if (next.has(g.key)) {
      next.delete(g.key);
      next.delete(subagentGroupKey(g.key));
      next.delete(`team:${g.key}`);
      for (const branchId of branchSubagents.keys()) {
        next.delete(subagentGroupKey(g.key, branchId));
      }
      for (const s of g.allSessions ?? g.sessions) {
        if (s.id !== g.primarySessionId) {
          next.delete(childNodeKey(g.key, s.id));
        }
      }
    } else {
      next.add(g.key);
      if (subagents.length > 0) next.add(subagentGroupKey(g.key));
      if (teammates.length > 0) next.add(`team:${g.key}`);
    }
    return next;
  }

  const key = childNodeKey(g.key, target.sessionId);
  if (next.has(key)) {
    next.delete(key);
    if (continuations.some((s) => s.id === target.sessionId)) {
      continuations.sort(byRecencyDesc);
      const { childrenOf } = continuationTree(continuations);
      const clearBranch = (branchId: string) => {
        next.delete(subagentGroupKey(g.key, branchId));
        for (const sub of branchSubagents.get(branchId) ?? []) {
          next.delete(childNodeKey(g.key, sub.id));
        }
        for (const child of childrenOf.get(branchId) ?? []) {
          next.delete(childNodeKey(g.key, child.id));
          clearBranch(child.id);
        }
      };
      clearBranch(target.sessionId);
    } else {
      for (const members of [subagents, ...branchSubagents.values()]) {
        if (!members.some((s) => s.id === target.sessionId)) continue;
        const sorted = [...members].sort(byRecencyDesc);
        const { childrenOf } = subagentTree(sorted);
        const clearSub = (subId: string) => {
          for (const child of childrenOf.get(subId) ?? []) {
            next.delete(childNodeKey(g.key, child.id));
            clearSub(child.id);
          }
        };
        clearSub(target.sessionId);
        break;
      }
    }
  } else {
    next.add(key);
    if (branchSubagents.has(target.sessionId)) {
      next.add(subagentGroupKey(g.key, target.sessionId));
    }
  }
  return next;
}

/**
 * Emit a "Subagents (N)" header at `depth` and, when its key is in
 * expandedGroups, its members below it. `branchId` names the branch row
 * the header sits under; without it the header belongs to the group's
 * row. A run that a listed subagent launched, such as `claude -p` or
 * `codex exec`, nests under that subagent one level deeper.
 */
function emitSubagentGroup(
  g: SessionGroup,
  label: string,
  members: SessionGroupInput[],
  depth: number,
  branchId: string | undefined,
  expandedGroups: Set<string>,
  items: DisplayItem[],
  y: { value: number },
  childHeight: number,
): void {
  const expandKey = subagentGroupKey(g.key, branchId);
  items.push({
    id: branchId === undefined ? `subagent-group:${g.key}` : `subagent-group:${g.key}:${branchId}`,
    type: "subagent-group",
    label: "Subagents",
    count: members.length,
    group: g,
    memberSessionIds: members.map((session) => session.id),
    expandKey,
    depth,
    height: TEAM_HEADER_HEIGHT,
    top: y.value,
  });
  y.value += TEAM_HEADER_HEIGHT;

  if (!expandedGroups.has(expandKey)) return;
  const { childrenOf } = subagentTree(members);
  const collectSubtree = (node: SessionGroupInput, out: SessionGroupInput[]) => {
    out.push(node);
    for (const child of childrenOf.get(node.id) ?? []) {
      collectSubtree(child, out);
    }
  };
  const emit = (parentId: string, level: number) => {
    for (const s of childrenOf.get(parentId) ?? []) {
      const kids = childrenOf.get(s.id) ?? [];
      const hasNested = kids.length > 0;
      const nodeKey = hasNested ? childNodeKey(g.key, s.id) : undefined;
      const isNodeExpanded = nodeKey !== undefined && expandedGroups.has(nodeKey);
      let subtreeSessions: SessionGroupInput[] | undefined;
      if (hasNested) {
        subtreeSessions = [];
        collectSubtree(s, subtreeSessions);
      }
      items.push({
        id: `child:${g.key}:${s.id}`,
        type: "session",
        label,
        count: 0,
        group: g,
        session: s,
        isChild: true,
        expandKey: nodeKey,
        subtreeSessions,
        memberSessionIds:
          subtreeSessions && !isNodeExpanded
            ? subtreeSessions.map((member) => member.id)
            : undefined,
        depth: level,
        height: childHeight,
        top: y.value,
      });
      y.value += childHeight;
      if (isNodeExpanded) {
        emit(s.id, level + 1);
      }
    }
  };
  emit("", depth + 1);
}

/**
 * Emit display items for a single SessionGroup, expanding
 * child sessions when the group key is in expandedGroups.
 *
 * When a group contains teammate sessions, they are placed
 * under a synthetic "Team (N)" expandable node at depth 1,
 * and the teammates themselves render at depth 2. Subagents
 * list under a "Subagents (N)" node of the session that
 * started them. This gives the tree:
 *   Session (depth 0) > Subagents (depth 1) > Subagent (depth 2)
 *   Session (depth 0) > Team (depth 1) > Teammate (depth 2)
 *   Session (depth 0) > Fork (depth 1) > Subagents (depth 2) > Subagent (depth 3)
 */
function emitGroupItems(
  g: SessionGroup,
  label: string,
  expandedGroups: Set<string>,
  items: DisplayItem[],
  y: { value: number },
  alwaysShowYear: boolean,
): void {
  const hasChildren = g.sessions.length > 1;
  const itemHeight = alwaysShowYear ? YEAR_ITEM_HEIGHT : ITEM_HEIGHT;
  const childHeight = alwaysShowYear ? YEAR_CHILD_ITEM_HEIGHT : CHILD_ITEM_HEIGHT;
  const isExpanded = hasChildren && expandedGroups.has(g.key);

  // Primary session (depth 0)
  items.push({
    id: label ? `session:${label}:${g.primarySessionId}` : `session:${g.primarySessionId}`,
    type: "session",
    label,
    count: 0,
    group: g,
    depth: 0,
    height: itemHeight,
    top: y.value,
  });
  y.value += itemHeight;

  if (!isExpanded) return;

  const { subagents, branchSubagents, teammates, continuations } = classifyChildren(g);

  // Sort each child group most-recent-first so the sidebar
  // matches the main session list ordering convention.
  continuations.sort(byRecencyDesc);
  subagents.sort(byRecencyDesc);
  teammates.sort(byRecencyDesc);
  for (const members of branchSubagents.values()) members.sort(byRecencyDesc);

  // Build parent -> children tree over continuations (forks, native
  // continuations, and logical continuations) in O(N). Siblings at every level
  // preserve the most-recent-first order from `byRecencyDesc`.
  const { childrenOf: contChildren } = continuationTree(continuations);
  const collectBranchSubtree = (node: SessionGroupInput, out: SessionGroupInput[]) => {
    out.push(node);
    for (const child of contChildren.get(node.id) ?? []) {
      collectBranchSubtree(child, out);
    }
    for (const sub of branchSubagents.get(node.id) ?? []) {
      out.push(sub);
    }
  };

  const emitContinuation = (s: SessionGroupInput, level: number) => {
    const logicalContinuation = !s.parent_session_id && !!s.logical_parent_id;
    const branchKids = contChildren.get(s.id) ?? [];
    const branchMembers = branchSubagents.get(s.id);
    const hasNested =
      branchKids.length > 0 || (branchMembers !== undefined && branchMembers.length > 0);
    const nodeKey = hasNested ? childNodeKey(g.key, s.id) : undefined;
    const isNodeExpanded = nodeKey !== undefined && expandedGroups.has(nodeKey);
    let subtreeSessions: SessionGroupInput[] | undefined;
    if (hasNested) {
      subtreeSessions = [];
      collectBranchSubtree(s, subtreeSessions);
    }
    items.push({
      id: `child:${g.key}:${s.id}`,
      type: "session",
      label,
      count: 0,
      group: g,
      session: s,
      isChild: true,
      branch: true,
      logicalContinuation,
      expandKey: nodeKey,
      subtreeSessions,
      memberSessionIds:
        subtreeSessions && !isNodeExpanded ? subtreeSessions.map((member) => member.id) : undefined,
      depth: level,
      height: childHeight,
      top: y.value,
    });
    y.value += childHeight;

    if (!isNodeExpanded) return;

    for (const child of branchKids) {
      emitContinuation(child, level + 1);
    }

    if (branchMembers) {
      emitSubagentGroup(
        g,
        label,
        branchMembers,
        level + 1,
        s.id,
        expandedGroups,
        items,
        y,
        childHeight,
      );
    }
  };
  for (const s of contChildren.get("") ?? []) {
    emitContinuation(s, 1);
  }

  // Emit "Subagents (N)" group header + children at depth 2.
  if (subagents.length > 0) {
    emitSubagentGroup(g, label, subagents, 1, undefined, expandedGroups, items, y, childHeight);
  }

  // Emit "Team (N)" group header + children at depth 2.
  if (teammates.length > 0) {
    const teamKey = `team:${g.key}`;
    const teamExpanded = expandedGroups.has(teamKey);

    items.push({
      id: `team-group:${g.key}`,
      type: "team-group",
      label: "Team",
      count: teammates.length,
      group: g,
      memberSessionIds: teammates.map((session) => session.id),
      expandKey: teamKey,
      depth: 1,
      height: TEAM_HEADER_HEIGHT,
      top: y.value,
    });
    y.value += TEAM_HEADER_HEIGHT;

    if (teamExpanded) {
      for (let i = 0; i < teammates.length; i++) {
        const s = teammates[i]!;
        items.push({
          id: `child:${g.key}:${s.id}`,
          type: "session",
          label,
          count: 0,
          group: g,
          session: s,
          isChild: true,
          depth: 2,
          height: childHeight,
          top: y.value,
        });
        y.value += childHeight;
      }
    }
  }
}

/**
 * Set the tree lines of every row below a group's row. Walking up from the
 * end, `follows[level]` records whether a row at that level comes later
 * with no shallower row between, which is when that level's line runs on.
 * Rows without a depth, such as section headers and folders, end every
 * line, as a group's own row does.
 */
function withGuides(items: DisplayItem[]): DisplayItem[] {
  const follows: boolean[] = [];
  for (let i = items.length - 1; i >= 0; i--) {
    const item = items[i]!;
    const depth = visualTreeDepth(item.depth);
    if (depth > 0) {
      item.guides = Array.from({ length: depth }, (_, k) => follows[k + 1] ?? false);
    }
    follows.length = depth;
    follows[depth] = true;
  }
  return items;
}

/**
 * Build a flat list of DisplayItems for virtual scrolling.
 * When mode is "none", produces a simple flat list.
 * Otherwise, interleaves header rows and session rows,
 * respecting collapsed groups. Continuation chains expand
 * inline when their group key is in expandedGroups. Where folders
 * apply, a project's folders come first, each followed when expanded by
 * its subfolders and then its own sessions, then the project's unfiled
 * sessions. At every level, a gap row separates an open last folder's
 * rows from the sessions that follow it. Rows below a group's row carry
 * the tree lines that join them to their parent.
 */
export function buildDisplayItems(
  groups: SessionGroup[],
  sections: GroupSection[],
  mode: GroupMode,
  collapsed: Set<string>,
  expandedGroups: Set<string>,
  folders?: FolderView,
  alwaysShowYear = false,
): DisplayItem[] {
  const y = { value: 0 };

  if (mode === "none") {
    const items: DisplayItem[] = [];
    if (folders?.project) {
      emitFolderedGroups(
        groups,
        folders.project,
        "",
        folders,
        expandedGroups,
        items,
        y,
        alwaysShowYear,
      );
      return withGuides(items);
    }
    for (const g of groups) {
      emitGroupItems(g, "", expandedGroups, items, y, alwaysShowYear);
    }
    return withGuides(items);
  }

  const items: DisplayItem[] = [];
  for (const section of sections) {
    items.push({
      id: `header:${section.label}`,
      type: "header",
      label: section.label,
      count: section.groups.length,
      sectionGroups: section.groups,
      height: HEADER_HEIGHT,
      top: y.value,
    });
    y.value += HEADER_HEIGHT;

    if (!collapsed.has(section.label)) {
      if (mode === "project" && folders) {
        emitFolderedGroups(
          section.groups,
          section.label,
          section.label,
          folders,
          expandedGroups,
          items,
          y,
          alwaysShowYear,
        );
        continue;
      }
      for (const g of section.groups) {
        emitGroupItems(g, section.label, expandedGroups, items, y, alwaysShowYear);
      }
    }
  }
  return withGuides(items);
}

/** Placement of a session group's rows in a folder-aware list. */
interface FolderPlace {
  inset?: number;
  dropFolderId: number | null;
  dropProject: string;
}

function emitPlacedGroupItems(
  g: SessionGroup,
  label: string,
  expandedGroups: Set<string>,
  items: DisplayItem[],
  y: { value: number },
  place: FolderPlace,
  alwaysShowYear: boolean,
): void {
  const start = items.length;
  emitGroupItems(g, label, expandedGroups, items, y, alwaysShowYear);
  for (let i = start; i < items.length; i++) Object.assign(items[i]!, place);
}

function emitFolderedGroups(
  groups: SessionGroup[],
  project: string,
  label: string,
  view: FolderView,
  expandedGroups: Set<string>,
  items: DisplayItem[],
  y: { value: number },
  alwaysShowYear: boolean,
): void {
  const projectFolders = view.foldersByProject.get(project) ?? [];
  const children = folderChildren(projectFolders);
  const byFolder = new Map<number, SessionGroup[]>(projectFolders.map((f) => [f.id, []]));
  const unfiled: SessionGroup[] = [];
  for (const g of groups) {
    const folderId = view.groupFolder.get(g.key);
    const bucket = folderId === undefined ? undefined : byFolder.get(folderId);
    if (bucket) bucket.push(g);
    else unfiled.push(g);
  }

  // The session groups of each folder and of every folder inside it, which
  // its row counts and a collapsed row stands for.
  const contents = new Map<number, SessionGroup[]>();
  const collect = (folder: SidebarFolder): SessionGroup[] => {
    const out = [...byFolder.get(folder.id)!];
    for (const child of children.get(folder.id) ?? []) out.push(...collect(child));
    contents.set(folder.id, out);
    return out;
  };
  for (const folder of children.get(null) ?? []) collect(folder);

  const emitLevel = (parentId: number | null, depth: number) => {
    const inset = depth > 0 ? depth : undefined;
    let lastFolderShown = false;
    for (const folder of children.get(parentId) ?? []) {
      const folderGroups = contents.get(folder.id)!;
      const start = items.length;
      items.push({
        id: `folder:${folder.id}`,
        type: "folder",
        label: folder.name,
        count: folderGroups.length,
        folder,
        sectionGroups: folderGroups,
        inset,
        dropFolderId: folder.id,
        dropProject: project,
        height: FOLDER_HEADER_HEIGHT,
        top: y.value,
      });
      y.value += FOLDER_HEADER_HEIGHT;
      if (view.expanded.has(folder.id)) emitLevel(folder.id, depth + 1);
      lastFolderShown = items.length > start + 1;
    }

    const direct = parentId === null ? unfiled : byFolder.get(parentId)!;
    // Without the gap, the open last folder's indented rows run straight
    // into the sessions of this level. It belongs to this level, so a drop
    // on it files a session here.
    if (lastFolderShown && direct.length > 0) {
      items.push({
        id: parentId === null ? `folder-gap:${project}` : `folder-gap:${project}:${parentId}`,
        type: "gap",
        label,
        count: 0,
        inset,
        dropFolderId: parentId,
        dropProject: project,
        height: FOLDER_GAP_HEIGHT,
        top: y.value,
      });
      y.value += FOLDER_GAP_HEIGHT;
    }

    for (const g of direct) {
      emitPlacedGroupItems(
        g,
        label,
        expandedGroups,
        items,
        y,
        { inset, dropFolderId: parentId, dropProject: project },
        alwaysShowYear,
      );
    }
  };
  emitLevel(null, 0);
}

function displaySessionId(item: DisplayItem): string | null {
  if (item.type !== "session") return null;
  if (item.isChild) return item.session?.id ?? null;
  return item.group?.primarySessionId ?? null;
}

/**
 * Find the next rendered session row. When a collapsed lineage or section
 * hides the active session, treat its visible representative as the current
 * position.
 */
export function adjacentVisibleSessionId(
  displayItems: DisplayItem[],
  activeSessionId: string | null,
  delta: number,
): string | null {
  if (!activeSessionId) return null;

  let current = displayItems.findIndex((item) => displaySessionId(item) === activeSessionId);
  if (current < 0) {
    current = displayItems.findIndex(
      (item) =>
        item.type === "session" && item.isChild && item.memberSessionIds?.includes(activeSessionId),
    );
  }
  if (current < 0) {
    current = displayItems.findIndex((item) => item.memberSessionIds?.includes(activeSessionId));
  }
  if (current < 0) {
    current = displayItems.findIndex(
      (item) =>
        item.type === "session" &&
        item.group?.sessions.some((session) => session.id === activeSessionId),
    );
  }
  if (current < 0) {
    current = displayItems.findIndex(
      (item) =>
        (item.type === "header" || item.type === "folder") &&
        item.sectionGroups?.some((group) =>
          group.sessions.some((session) => session.id === activeSessionId),
        ),
    );
  }

  if (current < 0) {
    const rows = displayItems.filter((item) => item.type === "session");
    const edge = delta > 0 ? rows[0] : rows[rows.length - 1];
    return edge ? displaySessionId(edge) : null;
  }

  for (let next = current + delta; next >= 0 && next < displayItems.length; next += delta) {
    const id = displaySessionId(displayItems[next]!);
    if (id) return id;
  }
  return null;
}

/**
 * Compute total pixel height of the display items list.
 */
export function computeTotalSize(displayItems: DisplayItem[]): number {
  if (displayItems.length === 0) return 0;
  const last = displayItems[displayItems.length - 1]!;
  return last.top + last.height;
}

/**
 * Binary search for the index of the first visible item given
 * scrollY position.  Accounts for OVERSCAN rows before the
 * viewport.
 */
export function findStart(displayItems: DisplayItem[], scrollY: number): number {
  const target = scrollY - OVERSCAN * ITEM_HEIGHT;
  let lo = 0;
  let hi = displayItems.length - 1;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (displayItems[mid]!.top + displayItems[mid]!.height <= target) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  return Math.max(0, lo);
}
