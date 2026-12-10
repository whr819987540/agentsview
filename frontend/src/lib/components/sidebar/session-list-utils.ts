import type { SessionGroup, SessionGroupInput } from "../../stores/sessionGroups.js";
import { folderChildren } from "../../utils/folder-tree.js";
import { sessionAncestryMatcher } from "../../utils/session-ancestry.js";
import { selectLiveId, selectPrimaryId } from "../../utils/session-primary.js";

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
  /** Sessions represented by a collapsible child-group header. */
  memberSessionIds?: string[];
  /** The expandedGroups key that opens a Subagents or Team header. */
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
 * Read persisted group mode from localStorage, migrating the
 * legacy boolean key if needed.
 */
export function getInitialGroupMode(): GroupMode {
  if (typeof localStorage === "undefined") return "none";
  const stored = localStorage.getItem(STORAGE_KEY_GROUP);
  if (stored === "agent" || stored === "project") return stored;
  // Legacy migration
  if (localStorage.getItem(STORAGE_KEY) === "true") return "agent";
  return "none";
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

/**
 * Build grouped sections from flat session groups.
 * Groups by agent name or project depending on mode.
 * Returns empty array when mode is "none".
 */
export function buildGroupSections(groups: SessionGroup[], mode: GroupMode): GroupSection[] {
  if (mode === "none") return [];
  const map = new Map<string, SessionGroup[]>();
  for (const g of groups) {
    const primary = g.sessions.find((s) => s.id === g.primarySessionId) ?? g.sessions[0];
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

/**
 * Map each subagent's visible launcher ("" for the group root) to its
 * children, keeping the input's sibling order. A run whose launcher
 * this group doesn't show stays at the root, and a run that would
 * nest under its own descendant stays at the root too.
 */
function subagentTree(subagents: SessionGroupInput[]): Map<string, SessionGroupInput[]> {
  const byId = new Map<string, SessionGroupInput>();
  for (const s of subagents) {
    if (!byId.has(s.id)) byId.set(s.id, s);
  }
  const parentOf = new Map<string, string>();
  for (const s of subagents) {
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
  for (const s of subagents) {
    const parent = parentOf.get(s.id)!;
    let list = childrenOf.get(parent);
    if (!list) {
      list = [];
      childrenOf.set(parent, list);
    }
    list.push(s);
  }
  return childrenOf;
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
 * The expandedGroups keys that "Expand all" adds for a group: the
 * group itself and its Team sub-group. Subagents are left out, so a
 * group whose only children are subagents stays closed and the
 * Subagents sub-group keeps its state.
 */
export function bulkExpandKeys(g: SessionGroup): string[] {
  const { teammates, continuations } = classifyChildren(g);
  if (teammates.length > 0) return [g.key, `team:${g.key}`];
  return continuations.length > 0 ? [g.key] : [];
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
  const childrenOf = subagentTree(members);
  const emit = (parentId: string, level: number) => {
    for (const s of childrenOf.get(parentId) ?? []) {
      items.push({
        id: `child:${g.key}:${s.id}`,
        type: "session",
        label,
        count: 0,
        group: g,
        session: s,
        isChild: true,
        depth: level,
        height: childHeight,
        top: y.value,
      });
      y.value += childHeight;
      emit(s.id, level + 1);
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
  const byRecencyDesc = (a: SessionGroupInput, b: SessionGroupInput) => {
    const ka = a.ended_at ?? a.started_at ?? a.created_at;
    const kb = b.ended_at ?? b.started_at ?? b.created_at;
    return ka > kb ? -1 : ka < kb ? 1 : 0;
  };
  continuations.sort(byRecencyDesc);
  subagents.sort(byRecencyDesc);
  teammates.sort(byRecencyDesc);
  for (const members of branchSubagents.values()) members.sort(byRecencyDesc);

  // Build parent -> children tree over continuations (forks, native
  // continuations, and logical continuations) in O(N). Siblings at every level
  // preserve the most-recent-first order from `byRecencyDesc`.
  const contById = new Map<string, SessionGroupInput>();
  for (const s of continuations) {
    if (!contById.has(s.id)) contById.set(s.id, s);
  }
  const contChildren = new Map<string, SessionGroupInput[]>();
  for (const s of continuations) {
    const effectiveParent = s.parent_session_id || s.logical_parent_id;
    const candidates = effectiveParent ? [effectiveParent] : (s.parent_session_ids ?? []);
    let parentId = "";
    for (const cand of candidates) {
      if (cand !== s.id && contById.has(cand)) {
        parentId = cand;
        break;
      }
    }
    let list = contChildren.get(parentId);
    if (!list) {
      list = [];
      contChildren.set(parentId, list);
    }
    list.push(s);
  }

  const emittedCont = new Set<string>();
  const emitContinuation = (s: SessionGroupInput, level: number) => {
    if (emittedCont.has(s.id)) return;
    emittedCont.add(s.id);
    const logicalContinuation = !s.parent_session_id && !!s.logical_parent_id;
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
      depth: level,
      height: childHeight,
      top: y.value,
    });
    y.value += childHeight;

    for (const child of contChildren.get(s.id) ?? []) {
      emitContinuation(child, level + 1);
    }

    const branchMembers = branchSubagents.get(s.id);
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
  // Cycle guard fallback: emit any unvisited cycle members directly under root.
  for (const s of continuations) {
    if (!emittedCont.has(s.id)) {
      emitContinuation(s, 1);
    }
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
