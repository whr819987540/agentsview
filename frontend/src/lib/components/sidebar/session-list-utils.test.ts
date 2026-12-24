import { describe, it, expect } from "vite-plus/test";
import type { Session } from "../../api/types.js";
import { buildSessionGroups, type SessionGroup } from "../../stores/sessionGroups.js";
import {
  ITEM_HEIGHT,
  HEADER_HEIGHT,
  FOLDER_GAP_HEIGHT,
  MAX_VISUAL_TREE_DEPTH,
  adjacentVisibleSessionId,
  assignGroupFolders,
  buildGroupSections,
  branchSubagentGroupKeys,
  buildDisplayItems,
  bulkExpandKeys,
  childNodeKey,
  computeTotalSize,
  expandKeysToReveal,
  filterGroupSessions,
  findStart,
  isBranchChild,
  selectLiveId,
  subagentDescendantMatcher,
  selectPrimaryId,
  subagentGroupKeyOf,
  toggleExpandInSet,
  visualTreeDepth,
} from "./session-list-utils.js";
import type { DisplayItem, FolderView, SidebarFolder } from "./session-list-utils.js";
import { branchSessions } from "../../stores/sessionEndMarks.svelte.js";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function makeSession(overrides: Partial<Session> = {}): Session {
  return {
    compaction_count: 0,
    consecutive_failure_max: 0,
    edit_churn_count: 0,
    ended_with_role: "",
    final_failure_streak: 0,
    has_peak_context_tokens: false,
    has_total_output_tokens: false,
    mid_task_compaction_count: 0,
    outcome: "",
    outcome_confidence: "",
    secret_leak_count: 0,
    tool_failure_signal_count: 0,
    tool_retry_count: 0,
    id: overrides.id ?? crypto.randomUUID(),
    project: "test-project",
    machine: "localhost",
    agent: "claude",
    first_message: "hello",
    started_at: "2025-01-01T00:00:00Z",
    ended_at: "2025-01-01T01:00:00Z",
    message_count: 10,
    user_message_count: 5,
    total_output_tokens: 0,
    peak_context_tokens: 0,
    is_automated: false,
    created_at: "2025-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeGroup(agent: string, sessionCount = 1, idPrefix?: string): SessionGroup {
  const prefix = idPrefix ?? agent;
  const sessions: Session[] = [];
  for (let i = 0; i < sessionCount; i++) {
    sessions.push(
      makeSession({
        id: `${prefix}-session-${i}`,
        agent,
      }),
    );
  }
  return {
    key: sessions[0]!.id,
    project: "test-project",
    sessions,
    primarySessionId: sessions[0]!.id,
    liveSessionId: sessions[0]!.id,
    totalMessages: sessions.reduce((s, x) => s + x.message_count, 0),
    startedAt: sessions[0]!.started_at,
    endedAt: sessions[sessions.length - 1]!.ended_at,
  };
}

// ---------------------------------------------------------------------------
// buildGroupSections
// ---------------------------------------------------------------------------

describe("buildGroupSections", () => {
  it("returns empty array when mode is none", () => {
    const groups = [makeGroup("claude"), makeGroup("gpt")];
    const result = buildGroupSections(groups, "none");
    expect(result).toEqual([]);
  });

  it("groups session groups by agent name", () => {
    const groups = [
      makeGroup("claude", 1, "c1"),
      makeGroup("gpt", 1, "g1"),
      makeGroup("claude", 1, "c2"),
    ];
    const result = buildGroupSections(groups, "agent");

    expect(result).toHaveLength(2);
    const claudeSection = result.find((s) => s.label === "claude");
    const gptSection = result.find((s) => s.label === "gpt");
    expect(claudeSection).toBeDefined();
    expect(gptSection).toBeDefined();
    expect(claudeSection!.groups).toHaveLength(2);
    expect(gptSection!.groups).toHaveLength(1);
  });

  it("sorts sections by count descending", () => {
    const groups = [
      makeGroup("gpt", 1, "g1"),
      makeGroup("claude", 1, "c1"),
      makeGroup("claude", 1, "c2"),
      makeGroup("claude", 1, "c3"),
      makeGroup("gpt", 1, "g2"),
    ];
    const result = buildGroupSections(groups, "agent");

    expect(result[0]!.label).toBe("claude");
    expect(result[0]!.groups).toHaveLength(3);
    expect(result[1]!.label).toBe("gpt");
    expect(result[1]!.groups).toHaveLength(2);
  });

  it("uses primary session to determine agent", () => {
    const session = makeSession({ id: "primary-1", agent: "gemini" });
    const group: SessionGroup = {
      key: "primary-1",
      project: "test",
      sessions: [session],
      primarySessionId: "primary-1",
      liveSessionId: "primary-1",
      totalMessages: 10,
      startedAt: "2025-01-01T00:00:00Z",
      endedAt: "2025-01-01T01:00:00Z",
    };
    const result = buildGroupSections([group], "agent");

    expect(result).toHaveLength(1);
    expect(result[0]!.label).toBe("gemini");
  });

  it("skips groups with no sessions", () => {
    const emptyGroup: SessionGroup = {
      key: "empty",
      project: "test",
      sessions: [],
      primarySessionId: "nonexistent",
      liveSessionId: "nonexistent",
      totalMessages: 0,
      startedAt: null,
      endedAt: null,
    };
    const result = buildGroupSections([emptyGroup], "agent");
    expect(result).toEqual([]);
  });

  it("groups by project when mode is project", () => {
    const groups = [makeGroup("claude", 1, "c1"), makeGroup("gpt", 1, "g1")];
    // Both groups have project "test-project" from makeGroup.
    const result = buildGroupSections(groups, "project");
    expect(result).toHaveLength(1);
    expect(result[0]!.label).toBe("test-project");
    expect(result[0]!.groups).toHaveLength(2);
  });
});

// ---------------------------------------------------------------------------
// buildDisplayItems — ungrouped mode
// ---------------------------------------------------------------------------

describe("buildDisplayItems (ungrouped)", () => {
  it("creates flat session items with correct ids", () => {
    const groups = [makeGroup("claude", 1, "a"), makeGroup("gpt", 1, "b")];
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set());

    expect(items).toHaveLength(2);
    expect(items[0]!.type).toBe("session");
    expect(items[1]!.type).toBe("session");
    expect(items[0]!.id).toBe(`session:${groups[0]!.primarySessionId}`);
    expect(items[1]!.id).toBe(`session:${groups[1]!.primarySessionId}`);
  });

  it("assigns consecutive top positions using ITEM_HEIGHT", () => {
    const groups = [
      makeGroup("claude", 1, "a"),
      makeGroup("gpt", 1, "b"),
      makeGroup("gemini", 1, "c"),
    ];
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set());

    for (let i = 0; i < items.length; i++) {
      expect(items[i]!.top).toBe(i * ITEM_HEIGHT);
      expect(items[i]!.height).toBe(ITEM_HEIGHT);
    }
  });

  it("reserves room for timestamps when years are shown", () => {
    const groups = [makeGroup("claude", 2, "a"), makeGroup("gpt", 1, "b")];
    const expanded = new Set(["a-session-0"]);
    const items = buildDisplayItems(groups, [], "none", new Set(), expanded, undefined, true);
    expect(items.map((item) => [item.top, item.height])).toEqual([
      [0, 56],
      [56, 50],
      [106, 56],
    ]);
  });

  it("attaches correct group reference", () => {
    const groups = [makeGroup("claude", 2, "a")];
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set());

    expect(items).toHaveLength(1);
    expect(items[0]!.group).toBe(groups[0]);
  });

  it("returns empty array for no groups", () => {
    const items = buildDisplayItems([], [], "none", new Set(), new Set());
    expect(items).toEqual([]);
  });
});

// ---------------------------------------------------------------------------
// buildDisplayItems — grouped mode
// ---------------------------------------------------------------------------

describe("buildDisplayItems (grouped)", () => {
  function setup(opts?: { collapsed?: string[] }) {
    const groups = [
      makeGroup("claude", 1, "c1"),
      makeGroup("claude", 1, "c2"),
      makeGroup("gpt", 1, "g1"),
    ];
    const sections = buildGroupSections(groups, "agent");
    const collapsed = new Set(opts?.collapsed ?? []);
    const items = buildDisplayItems(groups, sections, "agent", collapsed, new Set());
    return { groups, sections, items };
  }

  it("interleaves headers and session items", () => {
    const { items } = setup();

    // claude section: 1 header + 2 sessions = 3
    // gpt section: 1 header + 1 session = 2
    expect(items).toHaveLength(5);
    expect(items[0]!.type).toBe("header");
    expect(items[0]!.label).toBe("claude");
    expect(items[1]!.type).toBe("session");
    expect(items[2]!.type).toBe("session");
    expect(items[3]!.type).toBe("header");
    expect(items[3]!.label).toBe("gpt");
    expect(items[4]!.type).toBe("session");
  });

  it("headers use HEADER_HEIGHT and sessions use ITEM_HEIGHT", () => {
    const { items } = setup();
    const headers = items.filter((i) => i.type === "header");
    const sessions = items.filter((i) => i.type === "session");

    for (const h of headers) {
      expect(h.height).toBe(HEADER_HEIGHT);
    }
    for (const s of sessions) {
      expect(s.height).toBe(ITEM_HEIGHT);
    }
  });

  it("top positions are calculated cumulatively", () => {
    const { items } = setup();

    let expectedTop = 0;
    for (const item of items) {
      expect(item.top).toBe(expectedTop);
      expectedTop += item.height;
    }
  });

  it("header items have correct count", () => {
    const { items } = setup();
    const claudeHeader = items.find((i) => i.type === "header" && i.label === "claude");
    const gptHeader = items.find((i) => i.type === "header" && i.label === "gpt");

    expect(claudeHeader!.count).toBe(2);
    expect(gptHeader!.count).toBe(1);
  });

  it("collapsed agents omit session items", () => {
    const { items } = setup({ collapsed: ["claude"] });

    // claude: header only (collapsed) = 1
    // gpt: header + 1 session = 2
    expect(items).toHaveLength(3);
    expect(items[0]!.type).toBe("header");
    expect(items[0]!.label).toBe("claude");
    expect(items[1]!.type).toBe("header");
    expect(items[1]!.label).toBe("gpt");
    expect(items[2]!.type).toBe("session");
  });

  it("collapsing all agents leaves only headers", () => {
    const { items } = setup({ collapsed: ["claude", "gpt"] });

    expect(items).toHaveLength(2);
    expect(items.every((i) => i.type === "header")).toBe(true);
  });

  it("collapsed agents still show correct header count", () => {
    const { items } = setup({ collapsed: ["claude"] });

    const claudeHeader = items.find((i) => i.type === "header" && i.label === "claude");
    expect(claudeHeader!.count).toBe(2);
  });

  it("all ids are unique across the entire array", () => {
    const { items } = setup();
    const ids = items.map((i) => i.id);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("header ids differ from session ids with same agent", () => {
    const { items } = setup();
    const claudeHeader = items.find((i) => i.type === "header" && i.label === "claude");
    const claudeSessions = items.filter((i) => i.type === "session" && i.label === "claude");

    expect(claudeHeader!.id).toMatch(/^header:/);
    for (const s of claudeSessions) {
      expect(s.id).toMatch(/^session:/);
      expect(s.id).not.toBe(claudeHeader!.id);
    }
  });

  it("session ids in grouped mode include label prefix for uniqueness", () => {
    const { items } = setup();
    const sessionItems = items.filter((i) => i.type === "session");
    for (const s of sessionItems) {
      // Format: session:<label>:<primarySessionId>
      const parts = s.id.split(":");
      expect(parts.length).toBeGreaterThanOrEqual(3);
      expect(parts[0]).toBe("session");
      expect(parts[1]).toBe(s.label);
    }
  });
});

describe("adjacentVisibleSessionId", () => {
  it("follows grouped display order instead of source order", () => {
    const groups = [
      makeGroup("gpt", 1, "g1"),
      makeGroup("claude", 1, "c1"),
      makeGroup("claude", 1, "c2"),
    ];
    const sections = buildGroupSections(groups, "agent");
    const items = buildDisplayItems(groups, sections, "agent", new Set(), new Set());

    expect(adjacentVisibleSessionId(items, groups[2]!.primarySessionId, 1)).toBe(
      groups[0]!.primarySessionId,
    );
  });

  it("maps a hidden child to its collapsed lineage row", () => {
    const root = makeSession({ id: "root" });
    const child = makeSession({
      id: "child",
      parent_session_id: "root",
    });
    const lineage: SessionGroup = {
      key: root.id,
      project: root.project,
      sessions: [root, child],
      primarySessionId: root.id,
      liveSessionId: root.id,
      totalMessages: root.message_count + child.message_count,
      startedAt: root.started_at,
      endedAt: child.ended_at,
    };
    const next = makeGroup("gpt", 1, "next");
    const items = buildDisplayItems([lineage, next], [], "none", new Set(), new Set());

    expect(adjacentVisibleSessionId(items, child.id, 1)).toBe(next.primarySessionId);
  });

  it.each([
    {
      name: "subagent",
      child: {
        relationship_type: "subagent" as const,
      },
    },
    {
      name: "teammate",
      child: {
        first_message: "<teammate-message>hi</teammate-message>",
      },
    },
  ])("skips a collapsed $name group in both directions", ({ child }) => {
    const root = makeSession({ id: "root" });
    const continuation = makeSession({
      id: "continuation",
      parent_session_id: root.id,
    });
    const hidden = makeSession({
      id: "hidden",
      parent_session_id: root.id,
      ...child,
    });
    const lineage: SessionGroup = {
      key: root.id,
      project: root.project,
      sessions: [root, continuation, hidden],
      primarySessionId: root.id,
      liveSessionId: root.id,
      totalMessages: 30,
      startedAt: root.started_at,
      endedAt: hidden.ended_at,
    };
    const next = makeGroup("gpt", 1, "next");
    const items = buildDisplayItems([lineage, next], [], "none", new Set(), new Set([lineage.key]));

    expect(adjacentVisibleSessionId(items, hidden.id, -1)).toBe(continuation.id);
    expect(adjacentVisibleSessionId(items, hidden.id, 1)).toBe(next.primarySessionId);
  });

  it("moves from a collapsed section to the next visible session", () => {
    const claude = makeGroup("claude", 1, "collapsed");
    const gpt = makeGroup("gpt", 1, "visible");
    const groups = [claude, gpt];
    const sections = buildGroupSections(groups, "agent");
    const items = buildDisplayItems(groups, sections, "agent", new Set(["claude"]), new Set());

    expect(adjacentVisibleSessionId(items, claude.primarySessionId, 1)).toBe(gpt.primarySessionId);
  });

  it("uses the visible edge when the active session is filtered out", () => {
    const first = makeGroup("claude", 1, "first");
    const last = makeGroup("gpt", 1, "last");
    const items = buildDisplayItems([first, last], [], "none", new Set(), new Set());

    expect(adjacentVisibleSessionId(items, "filtered", 1)).toBe(first.primarySessionId);
    expect(adjacentVisibleSessionId(items, "filtered", -1)).toBe(last.primarySessionId);
  });
});

// ---------------------------------------------------------------------------
// computeTotalSize
// ---------------------------------------------------------------------------

describe("computeTotalSize", () => {
  it("returns 0 for empty array", () => {
    expect(computeTotalSize([])).toBe(0);
  });

  it("returns correct size for flat list", () => {
    const groups = [makeGroup("claude", 1, "a"), makeGroup("gpt", 1, "b")];
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set());
    expect(computeTotalSize(items)).toBe(2 * ITEM_HEIGHT);
  });

  it("accounts for mixed header and session heights", () => {
    const groups = [makeGroup("claude", 1, "c1"), makeGroup("gpt", 1, "g1")];
    const sections = buildGroupSections(groups, "agent");
    const items = buildDisplayItems(groups, sections, "agent", new Set(), new Set());
    // claude: HEADER_HEIGHT + ITEM_HEIGHT
    // gpt:    HEADER_HEIGHT + ITEM_HEIGHT
    expect(computeTotalSize(items)).toBe(2 * HEADER_HEIGHT + 2 * ITEM_HEIGHT);
  });

  it("smaller total when agents are collapsed", () => {
    const groups = [
      makeGroup("claude", 1, "c1"),
      makeGroup("claude", 1, "c2"),
      makeGroup("gpt", 1, "g1"),
    ];
    const sections = buildGroupSections(groups, "agent");
    const expanded = buildDisplayItems(groups, sections, "agent", new Set(), new Set());
    const collapsed = buildDisplayItems(groups, sections, "agent", new Set(["claude"]), new Set());

    expect(computeTotalSize(collapsed)).toBeLessThan(computeTotalSize(expanded));
    // Difference should be exactly the two collapsed claude sessions.
    expect(computeTotalSize(expanded) - computeTotalSize(collapsed)).toBe(2 * ITEM_HEIGHT);
  });
});

// ---------------------------------------------------------------------------
// findStart (binary search)
// ---------------------------------------------------------------------------

describe("findStart", () => {
  function flatItems(count: number): DisplayItem[] {
    const groups: SessionGroup[] = [];
    for (let i = 0; i < count; i++) {
      groups.push(makeGroup("claude", 1, `g${i}`));
    }
    return buildDisplayItems(groups, [], "none", new Set(), new Set());
  }

  it("returns 0 when scrolled to top", () => {
    const items = flatItems(100);
    expect(findStart(items, 0)).toBe(0);
  });

  it("returns 0 for negative scroll (clamped)", () => {
    const items = flatItems(100);
    expect(findStart(items, -100)).toBe(0);
  });

  it("returns index near the visible area", () => {
    const items = flatItems(100);
    // Scroll to row 50 (top = 50 * ITEM_HEIGHT)
    const scrollY = 50 * ITEM_HEIGHT;
    const start = findStart(items, scrollY);
    // Should be at most OVERSCAN rows before row 50.
    expect(start).toBeLessThanOrEqual(50);
    expect(start).toBeGreaterThanOrEqual(50 - 10); // OVERSCAN=10
  });

  it("returns last valid index when scrolled to end", () => {
    const items = flatItems(20);
    const scrollY = 20 * ITEM_HEIGHT;
    const start = findStart(items, scrollY);
    // Start should be within valid bounds.
    expect(start).toBeLessThan(items.length);
    expect(start).toBeGreaterThanOrEqual(0);
  });

  it("handles single-item list", () => {
    const items = flatItems(1);
    expect(findStart(items, 0)).toBe(0);
    expect(findStart(items, 1000)).toBe(0);
  });

  it("handles empty list", () => {
    // Edge case: empty items array.
    expect(findStart([], 0)).toBe(0);
  });

  it("works correctly with mixed-height items (grouped mode)", () => {
    const groups = [
      makeGroup("claude", 1, "c1"),
      makeGroup("claude", 1, "c2"),
      makeGroup("claude", 1, "c3"),
      makeGroup("gpt", 1, "g1"),
      makeGroup("gpt", 1, "g2"),
    ];
    const sections = buildGroupSections(groups, "agent");
    const items = buildDisplayItems(groups, sections, "agent", new Set(), new Set());

    // Scroll to where the gpt header would be visible.
    const start = findStart(items, 148);
    // Should return an index before 148 accounting for overscan.
    expect(start).toBeLessThanOrEqual(4);
    expect(start).toBeGreaterThanOrEqual(0);
  });
});

// ---------------------------------------------------------------------------
// Unique id stability
// ---------------------------------------------------------------------------

describe("DisplayItem id stability", () => {
  it("ungrouped ids are deterministic from primarySessionId", () => {
    const groups = [makeGroup("claude", 1, "x"), makeGroup("gpt", 1, "y")];
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set());

    expect(items[0]!.id).toBe("session:x-session-0");
    expect(items[1]!.id).toBe("session:y-session-0");
  });

  it("grouped ids are deterministic from label + primarySessionId", () => {
    const groups = [makeGroup("claude", 1, "c1")];
    const sections = buildGroupSections(groups, "agent");
    const items = buildDisplayItems(groups, sections, "agent", new Set(), new Set());

    const sessionItem = items.find((i) => i.type === "session");
    expect(sessionItem!.id).toBe("session:claude:c1-session-0");
  });
});

// ---------------------------------------------------------------------------
// Starred-only count derivation
// ---------------------------------------------------------------------------

describe("starred-only session count", () => {
  it("counts individual sessions, not groups", () => {
    const groups = [makeGroup("claude", 3, "c"), makeGroup("gpt", 3, "g")];

    const starred = new Set(["c-session-0", "c-session-2", "g-session-1"]);
    const filtered = filterGroupSessions(groups, (s) => starred.has(s.id));

    const count = filtered.reduce((n, g) => n + g.sessions.length, 0);
    expect(count).toBe(3);
    expect(filtered).toHaveLength(2);
  });

  it("excludes groups with no starred sessions", () => {
    const groups = [makeGroup("claude", 2, "c"), makeGroup("gpt", 2, "g")];

    const starred = new Set(["c-session-0"]);
    const filtered = filterGroupSessions(groups, (s) => starred.has(s.id));

    expect(filtered.map((g) => g.sessions.map((s) => s.id))).toEqual([["c-session-0"]]);
  });

  it("preserves ancestry classification via allSessions when parent is unstarred", () => {
    // root -> teammate (unstarred) -> continuation (starred)
    // The continuation should still be classified as a teammate
    // because allSessions preserves the full session list.
    const root = makeSession({ id: "root", agent: "claude" });
    const teammate = makeSession({
      id: "tm",
      agent: "claude",
      parent_session_id: "root",
      first_message: "<teammate-message>hi</teammate-message>",
    });
    const cont = makeSession({
      id: "cont",
      agent: "claude",
      parent_session_id: "tm",
    });

    const fullSessions = [root, teammate, cont];
    const starred = new Set(["root", "cont"]); // teammate is NOT starred
    const filtered = fullSessions.filter((s) => starred.has(s.id));

    const group: SessionGroup = {
      key: "root",
      project: "test",
      sessions: filtered,
      allSessions: fullSessions, // full list for ancestry
      primarySessionId: "root",
      liveSessionId: "root",
      totalMessages: 30,
      startedAt: "2025-01-01T00:00:00Z",
      endedAt: "2025-01-01T01:00:00Z",
    };

    // Expand so children are emitted.
    const expanded = new Set(["root", `team:root`]);
    const items = buildDisplayItems([group], [], "none", new Set(), expanded);

    // cont should be classified as a teammate (under "Team"),
    // NOT as a continuation, because allSessions lets the
    // ancestry walk find the teammate parent.
    const teamHeader = items.find((i) => i.type === "team-group");
    expect(teamHeader).toBeDefined();
    expect(teamHeader!.label).toBe("Team");

    const contItem = items.find((i) => i.session?.id === "cont");
    expect(contItem).toBeDefined();
    expect(contItem!.depth).toBe(2);
  });
});

describe("starred-only head and live session", () => {
  it("recomputes the head and the live session when the root is unstarred", () => {
    // Root session s0 heads the group, children s1 and s2 are starred.
    // Both sit one step below the root, so the earlier s1 heads the
    // filtered group, while the more recent s2 is its live session.
    const root = makeSession({ id: "s0", agent: "claude" });
    const child1 = makeSession({
      id: "s1",
      agent: "claude",
      parent_session_id: "s0",
      ended_at: "2025-01-01T01:00:00Z",
    });
    const child2 = makeSession({
      id: "s2",
      agent: "claude",
      parent_session_id: "s0",
      ended_at: "2025-01-02T01:00:00Z",
    });
    const group: SessionGroup = {
      key: "s0",
      project: "test",
      sessions: [root, child1, child2],
      primarySessionId: "s0",
      liveSessionId: "s0",
      totalMessages: 30,
      startedAt: "2025-01-01T00:00:00Z",
      endedAt: "2025-01-02T01:00:00Z",
    };

    // Only children are starred, not the root.
    const starred = new Set(["s1", "s2"]);
    const filtered = filterGroupSessions([group], (s) => starred.has(s.id));

    expect(filtered).toHaveLength(1);
    expect(filtered[0]!.primarySessionId).toBe("s1");
    expect(filtered[0]!.liveSessionId).toBe("s2");
  });
});

describe("ancestry classification across a group", () => {
  it("keeps continuations, subagent descendants, and teammate descendants in their sections", () => {
    const chain = Array.from({ length: 100 }, (_, i) =>
      makeSession({
        id: `session-${i}`,
        parent_session_id: i ? `session-${i - 1}` : undefined,
        relationship_type: i === 50 ? "subagent" : i ? "continuation" : undefined,
      }),
    );
    const teammate = makeSession({
      id: "teammate",
      parent_session_id: "session-0",
      first_message: "<teammate-message>hello</teammate-message>",
    });
    const continuation = makeSession({
      id: "team-continuation",
      parent_session_id: "teammate",
      relationship_type: "continuation",
    });
    const groups = buildSessionGroups([...chain, teammate, continuation]);
    const expanded = new Set([
      ...bulkExpandKeys(groups[0]!),
      childNodeKey("session-0", "session-49"),
    ]);
    const items = buildDisplayItems(groups, [], "none", new Set(), expanded);
    expect(
      items.filter((item) => item.isChild && item.branch).map((item) => item.session?.id),
    ).toEqual(chain.slice(1, 50).map((session) => session.id));
    expect(items.filter((item) => item.isChild && item.branch).map((item) => item.depth)).toEqual(
      Array.from({ length: 49 }, (_, i) => i + 1),
    );
    expect(
      items
        .filter((item) => item.isChild)
        .every((item) => (item.guides?.length ?? 0) <= MAX_VISUAL_TREE_DEPTH),
    ).toBe(true);
    expect(items.find((item) => item.type === "subagent-group")?.memberSessionIds).toEqual(
      chain.slice(50).map((session) => session.id),
    );
    expect(items.find((item) => item.type === "team-group")?.memberSessionIds).toEqual([
      "teammate",
      "team-continuation",
    ]);
  });

  it("classifies a shared child using each group's own ancestry pool", () => {
    const a = makeSession({ id: "a", relationship_type: "subagent" });
    const b = makeSession({ id: "b" });
    const child = makeSession({ id: "shared", parent_session_ids: ["a", "b"] });
    const groups = [a, b].map((root) => ({
      ...makeGroup("claude"),
      key: root.id,
      primarySessionId: root.id,
      sessions: [root, child],
    }));
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(["a", "b"]));
    expect(
      items
        .filter((item) => item.type === "subagent-group")
        .map((item) => [item.group?.key, item.memberSessionIds]),
    ).toEqual([["a", ["shared"]]]);
    expect(
      items
        .filter((item) => item.isChild)
        .map((item) => [item.group?.key, item.session?.id, item.depth]),
    ).toEqual([["b", "shared", 1]]);
  });
});

// ---------------------------------------------------------------------------
// Child classification: subagent precedence over teammate
// ---------------------------------------------------------------------------

describe("child classification precedence", () => {
  it.each([
    ["subagent", "continuation", "subagent-group"],
    ["subagent", "fork", "subagent-group"],
    ["teammate", "continuation", "team-group"],
    ["teammate", "fork", "team-group"],
  ] as const)("keeps a shared %s %s under its ancestors' section", (kind, relation, section) => {
    const roots = [makeSession({ id: "root-a" }), makeSession({ id: "root-b" })];
    const parents = roots.map((root, i) =>
      makeSession({
        id: `parent-${i}`,
        parent_session_id: root.id,
        relationship_type: kind === "subagent" ? "subagent" : undefined,
        first_message: kind === "teammate" ? "<teammate-message>hello</teammate-message>" : "hello",
      }),
    );
    const child = makeSession({
      id: "shared-child",
      relationship_type: relation,
      parent_session_ids: ["parent-0", "parent-1"],
    });
    const groups = buildSessionGroups([...roots, ...parents, child]);
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(["root-a", "root-b"]));
    expect(
      items
        .filter((item) => item.memberSessionIds?.includes("shared-child"))
        .map((item) => [item.group?.key, item.type]),
    ).toEqual([
      ["root-a", section],
      ["root-b", section],
    ]);
    expect(items.some((item) => item.session?.id === "shared-child")).toBe(false);
  });

  it("subagent child of teammate is classified as subagent", () => {
    // root -> teammate -> subagent
    const root = makeSession({ id: "root", agent: "claude" });
    const teammate = makeSession({
      id: "tm",
      agent: "claude",
      parent_session_id: "root",
      first_message: "<teammate-message>hi</teammate-message>",
    });
    const subagent = makeSession({
      id: "sub",
      agent: "claude",
      parent_session_id: "tm",
      relationship_type: "subagent",
    });
    const group: SessionGroup = {
      key: "root",
      project: "test",
      sessions: [root, teammate, subagent],
      primarySessionId: "root",
      liveSessionId: "root",
      totalMessages: 30,
      startedAt: "2025-01-01T00:00:00Z",
      endedAt: "2025-01-01T01:00:00Z",
    };

    // Expand the group so children are emitted.
    const expanded = new Set([group.key]);
    const items = buildDisplayItems([group], [], "none", new Set(), expanded);

    // The subagent should appear under "Subagents", not "Team".
    const subagentHeader = items.find((i) => i.type === "subagent-group");
    expect(subagentHeader).toBeDefined();
    expect(subagentHeader!.label).toBe("Subagents");

    // The subagent session should be a child at depth 2 under
    // the subagent group (when expanded).
    const subKey = `subagent:${group.key}`;
    const expandedWithSub = new Set([group.key, subKey]);
    const items2 = buildDisplayItems([group], [], "none", new Set(), expandedWithSub);
    const subItem = items2.find((i) => i.session?.id === "sub");
    expect(subItem).toBeDefined();
    expect(subItem!.depth).toBe(2);

    // The teammate should be under "Team", not subagents.
    const teamHeader = items2.find((i) => i.type === "team-group");
    expect(teamHeader).toBeDefined();
    expect(teamHeader!.label).toBe("Team");
  });

  it("children are sorted most-recent-first within sub-groups", () => {
    const root = makeSession({ id: "root", agent: "claude" });
    const sub1 = makeSession({
      id: "sub-old",
      agent: "claude",
      parent_session_id: "root",
      relationship_type: "subagent",
      ended_at: "2025-01-01T01:00:00Z",
    });
    const sub2 = makeSession({
      id: "sub-mid",
      agent: "claude",
      parent_session_id: "root",
      relationship_type: "subagent",
      ended_at: "2025-01-02T01:00:00Z",
    });
    const sub3 = makeSession({
      id: "sub-new",
      agent: "claude",
      parent_session_id: "root",
      relationship_type: "subagent",
      ended_at: "2025-01-03T01:00:00Z",
    });
    const group: SessionGroup = {
      key: "root",
      project: "test",
      // Insert in ascending order (as buildSessionGroups does).
      sessions: [root, sub1, sub2, sub3],
      primarySessionId: "root",
      liveSessionId: "root",
      totalMessages: 40,
      startedAt: "2025-01-01T00:00:00Z",
      endedAt: "2025-01-03T01:00:00Z",
    };

    const expanded = new Set(["root", `subagent:root`]);
    const items = buildDisplayItems([group], [], "none", new Set(), expanded);

    const childItems = items.filter((i) => i.session && i.depth === 2);
    expect(childItems).toHaveLength(3);
    // Most recent first.
    expect(childItems[0]!.session!.id).toBe("sub-new");
    expect(childItems[1]!.session!.id).toBe("sub-mid");
    expect(childItems[2]!.session!.id).toBe("sub-old");
  });

  it("sorts children that ended within the same second by their fraction", () => {
    const fork = (id: string, ended_at: string) =>
      makeSession({
        id,
        parent_session_id: "root",
        relationship_type: "fork",
        started_at: "2025-01-01T00:30:00Z",
        ended_at,
      });
    // As plain text ".31Z" sorts after ".319Z", although it ended first.
    const [group] = buildSessionGroups([
      makeSession({ id: "root" }),
      fork("earlier", "2025-01-01T02:00:00.31Z"),
      fork("later", "2025-01-01T02:00:00.319Z"),
    ]);
    const items = buildDisplayItems([group!], [], "none", new Set(), new Set([group!.key]));

    expect(items.filter((it) => it.isChild).map((it) => it.session?.id)).toEqual([
      "later",
      "earlier",
    ]);
  });

  it("flags only forks and continuations as branch rows", () => {
    const root = makeSession({ id: "root" });
    const fork = makeSession({ id: "fork", parent_session_id: "root", relationship_type: "fork" });
    const cont = makeSession({
      id: "cont",
      parent_session_id: "root",
      relationship_type: "continuation",
    });
    const forkSub = makeSession({
      id: "forksub",
      parent_session_id: "fork",
      relationship_type: "subagent",
    });
    const teammate = makeSession({
      id: "tm",
      parent_session_id: "root",
      first_message: "<teammate-message>hi</teammate-message>",
    });
    const [group] = buildSessionGroups([root, fork, cont, forkSub, teammate]);
    const expanded = new Set([
      "root",
      childNodeKey("root", "fork"),
      "subagent:root",
      "subagent:root:fork",
      "team:root",
    ]);
    const items = buildDisplayItems([group!], [], "none", new Set(), expanded);

    const rows = items
      .filter((i) => i.isChild)
      .map((i) => [i.session!.id, i.branch ?? false] as const)
      .sort(([a], [b]) => a.localeCompare(b));
    expect(rows).toEqual([
      ["cont", true],
      ["fork", true],
      ["forksub", false],
      ["tm", false],
    ]);
    for (const [id, branch] of rows) {
      const s = group!.sessions.find((x) => x.id === id)!;
      expect(isBranchChild(s, group!), id).toBe(branch);
    }
    expect(isBranchChild(root, group!)).toBe(false);
  });

  describe("subagents follow the session that started them", () => {
    // A root with two forks. The root ran two subagents; fork-b ran one,
    // which ran one of its own.
    const family = () => [
      makeSession({ id: "root", ended_at: "2026-11-27T03:06:10Z" }),
      makeSession({
        id: "fork-a",
        parent_session_id: "root",
        relationship_type: "fork",
        ended_at: "2026-11-27T02:35:44Z",
      }),
      makeSession({
        id: "root-sub-1",
        parent_session_id: "root",
        relationship_type: "subagent",
        ended_at: "2026-11-27T03:04:33Z",
      }),
      makeSession({
        id: "root-sub-2",
        parent_session_id: "root",
        relationship_type: "subagent",
        ended_at: "2026-11-27T03:04:17Z",
      }),
      makeSession({
        id: "fork-b",
        parent_session_id: "root",
        relationship_type: "fork",
        ended_at: "2026-11-27T04:17:59Z",
      }),
      makeSession({
        id: "fork-b-sub",
        parent_session_id: "fork-b",
        relationship_type: "subagent",
        ended_at: "2026-11-27T03:17:04Z",
      }),
      makeSession({
        id: "fork-b-sub-sub",
        parent_session_id: "fork-b-sub",
        relationship_type: "subagent",
        ended_at: "2026-11-27T03:16:00Z",
      }),
    ];

    const layout = (items: DisplayItem[]) =>
      items.map((i) =>
        i.type === "subagent-group"
          ? ["subagents", i.memberSessionIds!.join(","), i.depth]
          : [i.type, i.session?.id ?? i.group?.primarySessionId, i.depth],
      );

    it("lists a fork's subagents under the fork, not under the group's row", () => {
      const [group] = buildSessionGroups(family());
      const expanded = new Set([
        "root",
        childNodeKey("root", "fork-b"),
        "subagent:root",
        "subagent:root:fork-b",
        childNodeKey("root", "fork-b-sub"),
      ]);
      const items = buildDisplayItems([group!], [], "none", new Set(), expanded);

      // Inside the header, a subagent that another subagent started sits
      // one level below it.
      expect(layout(items)).toEqual([
        ["session", "root", 0],
        ["session", "fork-b", 1],
        ["subagents", "fork-b-sub,fork-b-sub-sub", 2],
        ["session", "fork-b-sub", 3],
        ["session", "fork-b-sub-sub", 4],
        ["session", "fork-a", 1],
        ["subagents", "root-sub-1,root-sub-2", 1],
        ["session", "root-sub-1", 2],
        ["session", "root-sub-2", 2],
      ]);
    });

    it("opens a fork's Subagents group on its own key", () => {
      const [group] = buildSessionGroups(family());
      const items = buildDisplayItems(
        [group!],
        [],
        "none",
        new Set(),
        new Set(["root", childNodeKey("root", "fork-b"), "subagent:root"]),
      );

      expect(layout(items)).toEqual([
        ["session", "root", 0],
        ["session", "fork-b", 1],
        ["subagents", "fork-b-sub,fork-b-sub-sub", 2],
        ["session", "fork-a", 1],
        ["subagents", "root-sub-1,root-sub-2", 1],
        ["session", "root-sub-1", 2],
        ["session", "root-sub-2", 2],
      ]);
      expect(items.filter((i) => i.type === "subagent-group").map((i) => i.expandKey)).toEqual([
        "subagent:root:fork-b",
        "subagent:root",
      ]);
    });

    it("keeps subagents under the group's row when their caller is not listed", () => {
      // A filter hid fork-b, so its subagents have no row to sit under.
      const [group] = buildSessionGroups(family());
      const [filtered] = filterGroupSessions([group!], (s) => s.id !== "fork-b");
      const expanded = new Set([
        "root",
        "subagent:root",
        "subagent:root:fork-b",
        childNodeKey("root", "fork-b-sub"),
      ]);
      const items = buildDisplayItems([filtered!], [], "none", new Set(), expanded);

      expect(layout(items)).toEqual([
        ["session", "root", 0],
        ["session", "fork-a", 1],
        ["subagents", "fork-b-sub,fork-b-sub-sub,root-sub-1,root-sub-2", 1],
        ["session", "fork-b-sub", 2],
        ["session", "fork-b-sub-sub", 3],
        ["session", "root-sub-1", 2],
        ["session", "root-sub-2", 2],
      ]);
    });

    it("reports the Subagents group that lists a session", () => {
      const [group] = buildSessionGroups(family());

      expect(subagentGroupKeyOf(group!, "fork-b-sub-sub")).toBe("subagent:root:fork-b");
      expect(subagentGroupKeyOf(group!, "root-sub-1")).toBe("subagent:root");
      expect(subagentGroupKeyOf(group!, "fork-b")).toBeUndefined();
      expect(branchSubagentGroupKeys(group!)).toEqual(["subagent:root:fork-b"]);
    });

    it("gives each row the guide lines that join it to its parent", () => {
      // An entry per level from 1 to the row's depth: below the row's own
      // level, whether that level's line runs past the row; at its own
      // level, whether a sibling follows (├) or not (└).
      const [group] = buildSessionGroups(family());
      const expanded = new Set([
        "root",
        childNodeKey("root", "fork-b"),
        "subagent:root",
        "subagent:root:fork-b",
        childNodeKey("root", "fork-b-sub"),
      ]);
      const items = buildDisplayItems([group!], [], "none", new Set(), expanded);

      expect(
        items.map((i) => [i.session?.id ?? i.memberSessionIds?.join(",") ?? "row", i.guides]),
      ).toEqual([
        ["row", undefined],
        ["fork-b", [true]],
        ["fork-b-sub,fork-b-sub-sub", [true, false]],
        ["fork-b-sub", [true, false, false]],
        ["fork-b-sub-sub", [true, false, false, false]],
        ["fork-a", [true]],
        ["root-sub-1,root-sub-2", [false]],
        ["root-sub-1", [false, true]],
        ["root-sub-2", [false, false]],
      ]);
    });

    it("ends a group's last line at its own last row", () => {
      // The next group's rows start a new tree.
      const [group] = buildSessionGroups(family());
      const other = buildSessionGroups([
        makeSession({ id: "other" }),
        makeSession({ id: "other-fork", parent_session_id: "other", relationship_type: "fork" }),
      ])[0]!;
      const items = buildDisplayItems(
        [group!, other],
        [],
        "none",
        new Set(),
        new Set(["root", childNodeKey("root", "fork-b"), "other"]),
      );

      expect(items.map((i) => [i.session?.id ?? i.type, i.guides])).toEqual([
        ["session", undefined],
        ["fork-b", [true]],
        ["subagent-group", [true, false]],
        ["fork-a", [true]],
        ["subagent-group", [false]],
        ["session", undefined],
        ["other-fork", [false]],
      ]);
    });
  });

  it("subagentDescendantMatcher returns true for child of subagent", () => {
    const subagent = makeSession({
      id: "sub",
      relationship_type: "subagent",
    });
    const child = makeSession({
      id: "child",
      parent_session_id: "sub",
    });
    expect(subagentDescendantMatcher([subagent, child])(child)).toBe(true);
  });
});

// ---------------------------------------------------------------------------
// bulkExpandKeys
// ---------------------------------------------------------------------------

describe("bulkExpandKeys", () => {
  const root = () => makeSession({ id: "root" });
  const continuation = () =>
    makeSession({ id: "cont", parent_session_id: "root", relationship_type: "continuation" });
  const fork = () =>
    makeSession({ id: "fork", parent_session_id: "root", relationship_type: "fork" });
  const subagent = () =>
    makeSession({ id: "sub", parent_session_id: "root", relationship_type: "subagent" });
  const subagentContinuation = () =>
    makeSession({ id: "sub-cont", parent_session_id: "sub", relationship_type: "continuation" });
  const teammate = () =>
    makeSession({
      id: "tm",
      parent_session_id: "root",
      first_message: "<teammate-message>hi</teammate-message>",
    });

  it.each([
    ["a single session", [root()], []],
    ["a continuation", [root(), continuation()], ["root"]],
    ["a fork", [root(), fork()], ["root"]],
    ["only subagents", [root(), subagent()], []],
    ["a subagent and its continuation", [root(), subagent(), subagentContinuation()], []],
    ["a teammate", [root(), teammate()], ["root", "team:root"]],
    ["a continuation and a subagent", [root(), continuation(), subagent()], ["root"]],
  ])("opens a group with %s", (_name, members, want) => {
    const groups = buildSessionGroups(members);
    expect(groups).toHaveLength(1);
    expect(bulkExpandKeys(groups[0]!)).toEqual(want);
  });
});

// ---------------------------------------------------------------------------
// selectPrimaryId
// ---------------------------------------------------------------------------

describe("selectPrimaryId", () => {
  it("returns groupKey for empty sessions", () => {
    expect(selectPrimaryId([], "key")).toBe("key");
  });

  it("keeps the root on top of newer continuations and forks", () => {
    const root = makeSession({ id: "root", ended_at: "2025-01-01T00:00:00Z" });
    const cont = makeSession({
      id: "cont",
      parent_session_id: "root",
      relationship_type: "continuation",
      ended_at: "2025-01-02T00:00:00Z",
    });
    const fork = makeSession({
      id: "fork",
      parent_session_id: "root",
      relationship_type: "fork",
      ended_at: "2025-01-03T00:00:00Z",
    });
    expect(selectPrimaryId([root, cont, fork], "root")).toBe("root");
  });

  it("picks the session closest to a filtered-out root", () => {
    // root -> first -> second; a filter kept only second and a
    // continuation of the root that started later.
    const root = makeSession({ id: "root" });
    const first = makeSession({
      id: "first",
      parent_session_id: "root",
      relationship_type: "continuation",
    });
    const second = makeSession({
      id: "second",
      parent_session_id: "first",
      relationship_type: "continuation",
    });
    const later = makeSession({
      id: "later",
      parent_session_id: "root",
      relationship_type: "continuation",
    });
    expect(selectPrimaryId([second, later], "root", [root, first, second, later])).toBe("later");
  });

  it("counts filtered-out ancestors toward the distance from the root", () => {
    // second reaches the root only through the filtered-out first; the
    // adopted session has no link to the root at all.
    const root = makeSession({ id: "root" });
    const first = makeSession({
      id: "first",
      parent_session_id: "root",
      relationship_type: "continuation",
    });
    const second = makeSession({
      id: "second",
      parent_session_id: "first",
      relationship_type: "continuation",
    });
    const adopted = makeSession({ id: "adopted" });
    expect(selectPrimaryId([adopted, second], "root", [root, first, second, adopted])).toBe(
      "second",
    );
  });

  it("picks the earlier of two sessions at the same distance from the root", () => {
    const root = makeSession({ id: "root" });
    const a = makeSession({ id: "a", parent_session_id: "root", relationship_type: "fork" });
    const b = makeSession({
      id: "b",
      parent_session_id: "root",
      relationship_type: "continuation",
    });
    expect(selectPrimaryId([a, b], "root", [root, a, b])).toBe("a");
  });

  it("keeps the root on top of a Claude background handoff", () => {
    const root = makeSession({ id: "root", agent: "claude" });
    const handoff = makeSession({
      id: "handoff",
      agent: "claude",
      parent_session_id: "root",
      relationship_type: "continuation",
      session_kind: "bg",
      started_at: "2026-11-25T02:53:20Z",
    });
    expect(selectPrimaryId([root, handoff], "root")).toBe("root");
  });
});

// ---------------------------------------------------------------------------
// selectLiveId
// ---------------------------------------------------------------------------

describe("selectLiveId", () => {
  it("returns groupKey for empty sessions", () => {
    expect(selectLiveId([], "key")).toBe("key");
  });

  it("selects the most recent session by ended_at", () => {
    const old = makeSession({
      id: "old",
      ended_at: "2025-01-01T00:00:00Z",
    });
    const recent = makeSession({
      id: "recent",
      ended_at: "2025-01-03T00:00:00Z",
    });
    const mid = makeSession({
      id: "mid",
      ended_at: "2025-01-02T00:00:00Z",
    });
    expect(selectLiveId([old, mid, recent], "key")).toBe("recent");
  });

  it("prefers root session when group has subagents", () => {
    const root = makeSession({
      id: "root",
      ended_at: "2025-01-01T00:00:00Z",
    });
    const sub = makeSession({
      id: "sub",
      ended_at: "2025-01-05T00:00:00Z",
      relationship_type: "subagent",
    });
    // Despite sub being more recent, root should be chosen
    // because it matches the groupKey.
    expect(selectLiveId([root, sub], "root")).toBe("root");
  });

  it("falls back to first session when root is missing from subagent group", () => {
    const sub = makeSession({
      id: "sub",
      relationship_type: "subagent",
    });
    const other = makeSession({ id: "other" });
    expect(selectLiveId([sub, other], "missing")).toBe("sub");
  });

  it("walks filtered-out ancestors to keep a fork's descendant off the main line", () => {
    const root = makeSession({ id: "root", ended_at: "2025-01-01T00:00:00Z" });
    const cont = makeSession({
      id: "cont",
      parent_session_id: "root",
      relationship_type: "continuation",
      ended_at: "2025-01-02T00:00:00Z",
    });
    const fork = makeSession({
      id: "fork",
      parent_session_id: "root",
      relationship_type: "fork",
      ended_at: "2025-01-03T00:00:00Z",
    });
    const forkCont = makeSession({
      id: "fork-cont",
      parent_session_id: "fork",
      relationship_type: "continuation",
      ended_at: "2025-01-04T00:00:00Z",
    });
    // A starred-only filter kept cont and fork-cont but dropped the fork.
    expect(selectLiveId([cont, forkCont], "root", [root, cont, fork, forkCont])).toBe("cont");
  });

  it("uses started_at when ended_at is missing", () => {
    const a = makeSession({
      id: "a",
      started_at: "2025-01-01T00:00:00Z",
      ended_at: undefined,
    });
    const b = makeSession({
      id: "b",
      started_at: "2025-01-05T00:00:00Z",
      ended_at: undefined,
    });
    expect(selectLiveId([a, b], "key")).toBe("b");
  });
});

// ---------------------------------------------------------------------------
// Folders
// ---------------------------------------------------------------------------

function projectGroup(id: string, project: string, extra: Session[] = []): SessionGroup {
  const root = makeSession({ id, project });
  const sessions = [root, ...extra];
  return {
    key: id,
    project,
    sessions,
    primarySessionId: id,
    liveSessionId: id,
    totalMessages: 0,
    startedAt: root.started_at,
    endedAt: root.ended_at,
  };
}

function folderView(
  folders: SidebarFolder[],
  groupFolder: Record<string, number>,
  options: { project?: string | null; expanded?: number[] } = {},
): FolderView {
  const foldersByProject = new Map<string, SidebarFolder[]>();
  for (const f of folders) {
    foldersByProject.set(f.project, [...(foldersByProject.get(f.project) ?? []), f]);
  }
  return {
    project: options.project ?? null,
    foldersByProject,
    groupFolder: new Map(Object.entries(groupFolder)),
    expanded: new Set(options.expanded ?? []),
  };
}

/** Rows as short strings: "folder:Name(count)", "gap" or "session:id+inset". */
function rowSummary(items: DisplayItem[]): string[] {
  return items.map((item) => {
    if (item.type === "folder") return `folder:${item.label}(${item.count})`;
    if (item.type === "header") return `header:${item.label}`;
    if (item.type === "gap") return "gap";
    return `session:${item.group?.primarySessionId}+${item.inset ?? 0}`;
  });
}

describe("assignGroupFolders", () => {
  const folderProjects = new Map([
    [1, "alpha"],
    [2, "alpha"],
    [3, "beta"],
  ]);

  it("places a group by its primary session before other members", () => {
    const child = makeSession({ id: "a1-cont", project: "alpha" });
    const groups = [projectGroup("a1", "alpha", [child])];
    const bySession = new Map([
      ["a1-cont", 2],
      ["a1", 1],
    ]);
    expect(assignGroupFolders(groups, bySession, folderProjects)).toEqual(new Map([["a1", 1]]));
  });

  it("falls back to a filed member when the primary is unfiled", () => {
    const child = makeSession({ id: "a1-cont", project: "alpha" });
    const groups = [projectGroup("a1", "alpha", [child])];
    expect(assignGroupFolders(groups, new Map([["a1-cont", 2]]), folderProjects)).toEqual(
      new Map([["a1", 2]]),
    );
  });

  it("ignores a folder from another project", () => {
    const groups = [projectGroup("a1", "alpha")];
    expect(assignGroupFolders(groups, new Map([["a1", 3]]), folderProjects)).toEqual(new Map());
  });
});

describe("buildDisplayItems (folders)", () => {
  const docs: SidebarFolder = { id: 1, project: "alpha", name: "Docs" };
  const empty: SidebarFolder = { id: 2, project: "alpha", name: "Empty" };
  const betaNotes: SidebarFolder = { id: 3, project: "beta", name: "Notes" };

  it("lists a filtered project's folders before its unfiled sessions", () => {
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("a3", "alpha"),
    ];
    const view = folderView([docs, empty], { a2: 1 }, { project: "alpha" });

    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

    expect(rowSummary(items)).toEqual([
      "folder:Docs(1)",
      "folder:Empty(0)",
      "session:a1+0",
      "session:a3+0",
    ]);
    expect(items.map((i) => i.dropFolderId)).toEqual([1, 2, null, null]);
    expect(items.map((i) => i.dropProject)).toEqual(["alpha", "alpha", "alpha", "alpha"]);
    expect(items.map((i) => i.top)).toEqual([0, 28, 56, 56 + ITEM_HEIGHT]);
  });

  it("shows an expanded folder's sessions indented inside it", () => {
    const child = makeSession({ id: "a2-cont", project: "alpha" });
    const groups = [projectGroup("a1", "alpha"), projectGroup("a2", "alpha", [child])];
    const view = folderView([docs], { a2: 1 }, { project: "alpha", expanded: [1] });

    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(["a2"]), view);

    expect(items.map((i) => [i.id, i.inset ?? 0, i.dropFolderId])).toEqual([
      ["folder:1", 0, 1],
      ["session:a2", 1, 1],
      ["child:a2:a2-cont", 1, 1],
      ["folder-gap:alpha", 0, null],
      ["session:a1", 0, null],
    ]);
  });

  it("puts each project's own folders inside its section", () => {
    const groups = [projectGroup("a1", "alpha"), projectGroup("b1", "beta")];
    const sections = buildGroupSections(groups, "project");
    const view = folderView([docs, betaNotes], { a1: 1, b1: 3 }, { expanded: [3] });

    const items = buildDisplayItems(
      groups,
      sections,
      "project",
      new Set(["alpha"]),
      new Set(),
      view,
    );

    expect(rowSummary(items)).toEqual([
      "header:alpha",
      "header:beta",
      "folder:Notes(1)",
      "session:b1+1",
    ]);
  });

  it("leaves agent sections and an unfiltered list without folders", () => {
    const groups = [projectGroup("a1", "alpha")];
    const view = folderView([docs], { a1: 1 });

    const flat = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);
    expect(rowSummary(flat)).toEqual(["session:a1+0"]);
    expect(flat[0]!.dropFolderId).toBeUndefined();

    const sections = buildGroupSections(groups, "agent");
    const byAgent = buildDisplayItems(groups, sections, "agent", new Set(), new Set(), view);
    expect(rowSummary(byAgent)).toEqual(["header:claude", "session:a1+0"]);
  });

  it("separates an open last folder from the unfiled sessions below it", () => {
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("a3", "alpha"),
    ];
    const view = folderView([empty, docs], { a2: 1 }, { project: "alpha", expanded: [1] });

    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

    expect(rowSummary(items)).toEqual([
      "folder:Empty(0)",
      "folder:Docs(1)",
      "session:a2+1",
      "gap",
      "session:a1+0",
      "session:a3+0",
    ]);
    const gap = items[3]!;
    expect(gap.height).toBe(FOLDER_GAP_HEIGHT);
    expect([gap.dropFolderId, gap.dropProject]).toEqual([null, "alpha"]);
    expect(items[4]!.top).toBe(56 + ITEM_HEIGHT + FOLDER_GAP_HEIGHT);
    expect(adjacentVisibleSessionId(items, "a2", 1)).toBe("a1");
    expect(adjacentVisibleSessionId(items, "a1", -1)).toBe("a2");
  });

  it("separates an open last folder inside its project section", () => {
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("b1", "beta"),
    ];
    const sections = buildGroupSections(groups, "project");
    const view = folderView([docs], { a2: 1 }, { expanded: [1] });

    const items = buildDisplayItems(groups, sections, "project", new Set(), new Set(), view);

    expect(rowSummary(items)).toEqual([
      "header:alpha",
      "folder:Docs(1)",
      "session:a2+1",
      "gap",
      "session:a1+0",
      "header:beta",
      "session:b1+0",
    ]);
  });

  it.each<{
    when: string;
    folders: SidebarFolder[];
    filed: Record<string, number>;
    expanded: number[];
  }>([
    { when: "the project has no folders", folders: [], filed: {}, expanded: [] },
    { when: "the last folder is closed", folders: [docs], filed: { a2: 1 }, expanded: [] },
    {
      when: "the open last folder is empty",
      folders: [docs, empty],
      filed: { a2: 1 },
      expanded: [1, 2],
    },
    {
      when: "every session is in a folder",
      folders: [docs],
      filed: { a1: 1, a2: 1, a3: 1 },
      expanded: [1],
    },
  ])("adds no gap when $when", ({ folders, filed, expanded }) => {
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("a3", "alpha"),
    ];
    const view = folderView(folders, filed, { project: "alpha", expanded });

    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

    expect(rowSummary(items)).not.toContain("gap");
    expect(computeTotalSize(items)).toBe(items.reduce((sum, item) => sum + item.height, 0));
  });

  describe("nested folders", () => {
    // Work > Bugs > Triage. a1 is in Triage, a2 in Work, a3 in no folder.
    const work: SidebarFolder = { id: 1, project: "alpha", name: "Work" };
    const bugs: SidebarFolder = { id: 2, project: "alpha", name: "Bugs", parent_id: 1 };
    const triage: SidebarFolder = { id: 3, project: "alpha", name: "Triage", parent_id: 2 };
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("a3", "alpha"),
    ];
    const filed = { a1: 3, a2: 1 };

    it("counts a closed folder's sessions at every level inside it", () => {
      const view = folderView([bugs, triage, work], filed, { project: "alpha" });

      const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

      expect(rowSummary(items)).toEqual(["folder:Work(2)", "session:a3+0"]);
      expect(adjacentVisibleSessionId(items, "a1", 1)).toBe("a3");
    });

    it("indents each level and separates it from the sessions that follow", () => {
      const view = folderView([bugs, triage, work], filed, {
        project: "alpha",
        expanded: [1, 2, 3],
      });

      const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

      expect(items.map((i) => [i.id, i.inset ?? 0, i.dropFolderId])).toEqual([
        ["folder:1", 0, 1],
        ["folder:2", 1, 2],
        ["folder:3", 2, 3],
        ["session:a1", 3, 3],
        ["folder-gap:alpha:1", 1, 1],
        ["session:a2", 1, 1],
        ["folder-gap:alpha", 0, null],
        ["session:a3", 0, null],
      ]);
      expect(rowSummary(items).slice(0, 3)).toEqual([
        "folder:Work(2)",
        "folder:Bugs(1)",
        "folder:Triage(1)",
      ]);
      expect(computeTotalSize(items)).toBe(items.reduce((sum, item) => sum + item.height, 0));
    });

    it("lists subfolders before the folder's own sessions and hides a closed subfolder", () => {
      const view = folderView([bugs, triage, work], filed, { project: "alpha", expanded: [1] });

      const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

      expect(rowSummary(items)).toEqual([
        "folder:Work(2)",
        "folder:Bugs(1)",
        "session:a2+1",
        "gap",
        "session:a3+0",
      ]);
      expect(adjacentVisibleSessionId(items, "a1", 1)).toBe("a2");
    });
  });

  it("steps from a session hidden in a collapsed folder to the next row", () => {
    const groups = [
      projectGroup("a1", "alpha"),
      projectGroup("a2", "alpha"),
      projectGroup("a3", "alpha"),
    ];
    const view = folderView([docs], { a1: 1, a2: 1 }, { project: "alpha" });
    const items = buildDisplayItems(groups, [], "none", new Set(), new Set(), view);

    expect(adjacentVisibleSessionId(items, "a2", 1)).toBe("a3");
  });
});

describe("nested subagent rows", () => {
  // A launches B and D; B launches C. D is the most recent sibling.
  function launchedTree(): Session[] {
    const sub = (id: string, parent: string, ended: string) =>
      makeSession({
        id,
        parent_session_id: parent,
        relationship_type: "subagent",
        ended_at: ended,
      });
    return [
      makeSession({ id: "a" }),
      sub("b", "a", "2025-01-02T00:00:00Z"),
      sub("c", "b", "2025-01-02T01:00:00Z"),
      sub("d", "a", "2025-01-03T00:00:00Z"),
    ];
  }

  // The fork draws tree lines instead of upstream's isLastChild flag; the
  // last guide entry says whether a sibling follows, so a row is its
  // parent's last child when that entry is false.
  function rows(group: SessionGroup, extraKeys: string[] = []) {
    const expanded = new Set(["a", "subagent:a", ...extraKeys]);
    return buildDisplayItems([group], [], "none", new Set(), expanded)
      .filter((item) => item.isChild)
      .map((item) => [item.session!.id, item.depth, item.guides?.at(-1) === false]);
  }

  it.each([
    {
      name: "each run under its launcher at its depth",
      run: () => {
        const [group] = buildSessionGroups(launchedTree());
        return rows(group!, [childNodeKey("a", "b")]);
      },
      expected: [
        ["d", 2, false],
        ["b", 2, true],
        ["c", 3, true],
      ],
    },
    {
      name: "a shared run under the launcher each group shows",
      run: () => {
        const sub = (id: string, parents: string[]) =>
          makeSession({ id, parent_session_ids: parents, relationship_type: "subagent" });
        const groups = buildSessionGroups([
          makeSession({ id: "a1" }),
          makeSession({ id: "a2" }),
          sub("b1", ["a1"]),
          sub("b3", ["a1"]),
          sub("b2", ["a2"]),
          sub("c", ["b1", "b3", "b2"]),
        ]);
        return [
          ["a1", "b3"],
          ["a2", "b2"],
        ].map(([key, launcher]) => {
          const group = groups.find((g) => g.key === key)!;
          const expanded = new Set([key!, `subagent:${key}`, childNodeKey(key!, launcher!)]);
          return buildDisplayItems([group], [], "none", new Set(), expanded)
            .filter((item) => item.isChild)
            .map((item) => [item.session!.id, item.depth]);
        });
      },
      expected: [
        [
          ["b1", 2],
          ["b3", 2],
          ["c", 3],
        ],
        [
          ["b2", 2],
          ["c", 3],
        ],
      ],
    },
    {
      name: "a run at the root when a filter hides its launcher",
      run: () => {
        const [full] = buildSessionGroups(launchedTree());
        return rows({
          ...full!,
          sessions: full!.sessions.filter((s) => s.id !== "b"),
          allSessions: full!.sessions,
        });
      },
      expected: [
        ["d", 2, false],
        ["c", 2, true],
      ],
    },
  ])("renders $name", ({ run, expected }) => {
    expect(run()).toEqual(expected);
  });
});

// ---------------------------------------------------------------------------
// Logical continuations
// ---------------------------------------------------------------------------

describe("logical continuations in sidebar grouping and display tree", () => {
  it("nests multi-hop logical chains, sorts siblings newest-first, and distinguishes forks", () => {
    const plan = makeSession({
      id: "plan",
      agent: "claude",
      ended_at: "2026-10-01T10:00:00Z",
    });
    const fork = makeSession({
      id: "plan-fork",
      agent: "claude",
      parent_session_id: "plan",
      relationship_type: "fork",
      ended_at: "2026-10-01T10:30:00Z",
    });
    const execOld = {
      ...makeSession({
        id: "exec-old",
        agent: "codex",
        ended_at: "2026-10-01T11:00:00Z",
      }),
      logical_parent_id: "plan",
    };
    const execNew = {
      ...makeSession({
        id: "exec-new",
        agent: "gemini",
        ended_at: "2026-10-01T12:00:00Z",
      }),
      logical_parent_id: "plan",
    };
    const execFollowup = {
      ...makeSession({
        id: "exec-followup",
        agent: "codex",
        ended_at: "2026-10-01T13:00:00Z",
      }),
      logical_parent_id: "exec-old",
    };
    const execSub = makeSession({
      id: "exec-sub",
      agent: "codex",
      parent_session_id: "exec-old",
      relationship_type: "subagent",
      ended_at: "2026-10-01T11:30:00Z",
    });

    const groups = buildSessionGroups([plan, fork, execOld, execNew, execFollowup, execSub]);
    expect(groups).toHaveLength(1);
    const group = groups[0]!;
    expect(group.primarySessionId).toBe("plan");
    expect(bulkExpandKeys(group)).toEqual(["plan", childNodeKey("plan", "exec-old")]);

    const expanded = new Set(["plan", childNodeKey("plan", "exec-old"), "subagent:plan:exec-old"]);
    const items = buildDisplayItems([group], [], "none", new Set(), expanded);

    expect(
      items.map((i) => ({
        id:
          i.type === "subagent-group" ? i.expandKey : (i.session?.id ?? i.group?.primarySessionId),
        depth: i.depth,
        logical: i.logicalContinuation ?? false,
      })),
    ).toEqual([
      { id: "plan", depth: 0, logical: false },
      { id: "exec-new", depth: 1, logical: true },
      { id: "exec-old", depth: 1, logical: true },
      { id: "exec-followup", depth: 2, logical: true },
      { id: "subagent:plan:exec-old", depth: 2, logical: false },
      { id: "exec-sub", depth: 3, logical: false },
      { id: "plan-fork", depth: 1, logical: false },
    ]);
  });

  it("treats logical continuations as main-line for liveSessionId while forks stay off-main-line", () => {
    const plan = makeSession({ id: "plan", ended_at: "2026-10-01T10:00:00Z" });
    const exec = {
      ...makeSession({ id: "exec", ended_at: "2026-10-01T11:00:00Z" }),
      logical_parent_id: "plan",
    };
    const fork = makeSession({
      id: "fork",
      parent_session_id: "plan",
      relationship_type: "fork",
      ended_at: "2026-10-01T12:00:00Z",
    });
    const [group] = buildSessionGroups([plan, exec, fork]);
    expect(group!.primarySessionId).toBe("plan");
    expect(group!.liveSessionId).toBe("exec");
  });

  it("caps visual tree depth and guide columns on deep logical chains", () => {
    const chain = Array.from({ length: 7 }, (_, i) => ({
      ...makeSession({
        id: `s${i}`,
        ended_at: `2026-10-01T1${i}:00:00Z`,
      }),
      ...(i > 0 ? { logical_parent_id: `s${i - 1}` } : {}),
    }));
    const [group] = buildSessionGroups(chain);
    const items = buildDisplayItems(
      [group!],
      [],
      "none",
      new Set(),
      new Set(bulkExpandKeys(group!)),
    );
    const children = items.filter((i) => i.isChild);
    expect(children.map((c) => c.depth)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(children.map((c) => visualTreeDepth(c.depth))).toEqual([1, 2, 3, 4, 4, 4]);
    expect(children.map((c) => c.guides)).toEqual([
      [false],
      [false, false],
      [false, false, false],
      [false, false, false, true],
      [false, false, false, true],
      [false, false, false, false],
    ]);
  });

  it("keeps logical groups in the primary session's folder and includes logical descendants in branchSessions", () => {
    const plan = makeSession({ id: "plan", project: "alpha", ended_at: "2026-10-01T10:00:00Z" });
    const exec1 = {
      ...makeSession({ id: "exec1", project: "alpha", ended_at: "2026-10-01T11:00:00Z" }),
      logical_parent_id: "plan",
    };
    const exec2 = {
      ...makeSession({ id: "exec2", project: "alpha", ended_at: "2026-10-01T12:00:00Z" }),
      logical_parent_id: "exec1",
    };
    const [group] = buildSessionGroups([plan, exec1, exec2]);
    const assigned = assignGroupFolders([group!], new Map([["plan", 7]]), new Map([[7, "alpha"]]));
    expect(assigned.get("plan")).toBe(7);

    const listed = group!.sessions.find((s) => s.id === "exec1")!;
    expect(branchSessions(listed, group!.sessions).map((s) => s.id)).toEqual(["exec1", "exec2"]);
  });
});

// ---------------------------------------------------------------------------
// Recursive collapsible child levels
// ---------------------------------------------------------------------------

describe("recursive collapsible child levels", () => {
  // Mirrors a deep multi-branch tree with colon-prefixed IDs:
  //   root
  //   ├── fork-a
  //   │   └── cont-a1
  //   │       └── cont-a2
  //   ├── fork-leaf
  //   ├── fork-b
  //   │   ├── cont-b1
  //   │   │   ├── cont-b2
  //   │   │   └── fork-b2
  //   │   └── Subagents (fork-b-sub1 -> fork-b-sub2)
  //   ├── fork-sub-only
  //   │   └── Subagents (sub-only-1)
  //   └── Subagents (root-sub1 -> root-sub2)
  function deepTree() {
    const root = makeSession({
      id: "antigravity-cli:root",
      ended_at: "2026-12-09T09:00:00Z",
    });
    const forkA = makeSession({
      id: "antigravity-cli:fork-a",
      parent_session_id: root.id,
      relationship_type: "fork",
      ended_at: "2026-12-09T14:00:00Z",
    });
    const contA1 = {
      ...makeSession({ id: "antigravity-cli:cont-a1", ended_at: "2026-12-09T14:30:00Z" }),
      logical_parent_id: forkA.id,
    };
    const contA2 = {
      ...makeSession({ id: "antigravity-cli:cont-a2", ended_at: "2026-12-09T15:00:00Z" }),
      logical_parent_id: contA1.id,
    };
    const forkLeaf = makeSession({
      id: "antigravity-cli:fork-leaf",
      parent_session_id: root.id,
      relationship_type: "fork",
      ended_at: "2026-12-09T13:00:00Z",
    });
    const forkB = makeSession({
      id: "antigravity-cli:fork-b",
      parent_session_id: root.id,
      relationship_type: "fork",
      ended_at: "2026-12-09T12:00:00Z",
    });
    const contB1 = {
      ...makeSession({ id: "antigravity-cli:cont-b1", ended_at: "2026-12-09T12:30:00Z" }),
      logical_parent_id: forkB.id,
    };
    const contB2 = {
      ...makeSession({ id: "antigravity-cli:cont-b2", ended_at: "2026-12-09T12:50:00Z" }),
      logical_parent_id: contB1.id,
    };
    const forkB2 = makeSession({
      id: "antigravity-cli:fork-b2",
      parent_session_id: contB1.id,
      relationship_type: "fork",
      ended_at: "2026-12-09T12:40:00Z",
    });
    const forkBSub1 = makeSession({
      id: "antigravity-cli:fork-b-sub1",
      parent_session_id: forkB.id,
      relationship_type: "subagent",
      ended_at: "2026-12-09T12:10:00Z",
    });
    const forkBSub2 = makeSession({
      id: "antigravity-cli:fork-b-sub2",
      parent_session_id: forkBSub1.id,
      relationship_type: "subagent",
      ended_at: "2026-12-09T12:15:00Z",
    });
    const forkSubOnly = makeSession({
      id: "antigravity-cli:fork-sub-only",
      parent_session_id: root.id,
      relationship_type: "fork",
      ended_at: "2026-12-09T11:00:00Z",
    });
    const subOnly1 = makeSession({
      id: "antigravity-cli:sub-only-1",
      parent_session_id: forkSubOnly.id,
      relationship_type: "subagent",
      ended_at: "2026-12-09T11:05:00Z",
    });
    const rootSub1 = makeSession({
      id: "antigravity-cli:root-sub1",
      parent_session_id: root.id,
      relationship_type: "subagent",
      ended_at: "2026-12-09T10:00:00Z",
    });
    const rootSub2 = makeSession({
      id: "antigravity-cli:root-sub2",
      parent_session_id: rootSub1.id,
      relationship_type: "subagent",
      ended_at: "2026-12-09T10:10:00Z",
    });
    const [group] = buildSessionGroups([
      root,
      forkA,
      contA1,
      contA2,
      forkLeaf,
      forkB,
      contB1,
      contB2,
      forkB2,
      forkBSub1,
      forkBSub2,
      forkSubOnly,
      subOnly1,
      rootSub1,
      rootSub2,
    ]);
    return group!;
  }

  it("expands one level at a time and populates subtree metadata only on collapsible rows", () => {
    const group = deepTree();
    const gKey = group.key;

    // Level 0 -> open root: only direct level-1 children and root's Subagents header appear.
    let expanded = toggleExpandInSet(new Set(), group, { kind: "group" });
    expect([...expanded]).toEqual([gKey, `subagent:${gKey}`]);

    let items = buildDisplayItems([group], [], "none", new Set(), expanded);
    expect(
      items.map((i) => ({
        id:
          i.type === "subagent-group" ? i.expandKey : (i.session?.id ?? i.group?.primarySessionId),
        depth: i.depth,
        collapsible: Boolean(i.expandKey),
      })),
    ).toEqual([
      { id: gKey, depth: 0, collapsible: false },
      { id: "antigravity-cli:fork-a", depth: 1, collapsible: true },
      { id: "antigravity-cli:fork-leaf", depth: 1, collapsible: false },
      { id: "antigravity-cli:fork-b", depth: 1, collapsible: true },
      { id: "antigravity-cli:fork-sub-only", depth: 1, collapsible: true },
      { id: `subagent:${gKey}`, depth: 1, collapsible: true },
      { id: "antigravity-cli:root-sub1", depth: 2, collapsible: true },
    ]);

    const collapsedForkB = items.find((i) => i.session?.id === "antigravity-cli:fork-b")!;
    expect(collapsedForkB.memberSessionIds).toEqual([
      "antigravity-cli:fork-b",
      "antigravity-cli:cont-b1",
      "antigravity-cli:cont-b2",
      "antigravity-cli:fork-b2",
      "antigravity-cli:fork-b-sub2",
      "antigravity-cli:fork-b-sub1",
    ]);

    // Level 1 -> open fork-b: reveals cont-b1 (still collapsed) and fork-b's Subagents (open, fork-b-sub1 collapsed).
    expanded = toggleExpandInSet(expanded, group, {
      kind: "child",
      sessionId: "antigravity-cli:fork-b",
    });
    items = buildDisplayItems([group], [], "none", new Set(), expanded);
    const openForkB = items.find((i) => i.session?.id === "antigravity-cli:fork-b")!;
    expect(openForkB.memberSessionIds).toBeUndefined();
    expect(
      items.filter((i) => i.isChild).map((i) => [i.session!.id, i.depth, Boolean(i.expandKey)]),
    ).toEqual([
      ["antigravity-cli:fork-a", 1, true],
      ["antigravity-cli:fork-leaf", 1, false],
      ["antigravity-cli:fork-b", 1, true],
      ["antigravity-cli:cont-b1", 2, true],
      ["antigravity-cli:fork-b-sub1", 3, true],
      ["antigravity-cli:fork-sub-only", 1, true],
      ["antigravity-cli:root-sub1", 2, true],
    ]);

    // Level 2 -> open cont-b1 and fork-b-sub1.
    expanded = toggleExpandInSet(expanded, group, {
      kind: "child",
      sessionId: "antigravity-cli:cont-b1",
    });
    expanded = toggleExpandInSet(expanded, group, {
      kind: "child",
      sessionId: "antigravity-cli:fork-b-sub1",
    });
    items = buildDisplayItems([group], [], "none", new Set(), expanded);
    expect(
      items.filter((i) => i.isChild).map((i) => [i.session!.id, i.depth, Boolean(i.expandKey)]),
    ).toEqual([
      ["antigravity-cli:fork-a", 1, true],
      ["antigravity-cli:fork-leaf", 1, false],
      ["antigravity-cli:fork-b", 1, true],
      ["antigravity-cli:cont-b1", 2, true],
      ["antigravity-cli:cont-b2", 3, false],
      ["antigravity-cli:fork-b2", 3, false],
      ["antigravity-cli:fork-b-sub1", 3, true],
      ["antigravity-cli:fork-b-sub2", 4, false],
      ["antigravity-cli:fork-sub-only", 1, true],
      ["antigravity-cli:root-sub1", 2, true],
    ]);

    // Collapsing fork-b clears its descendants' keys while keeping fork-a/root-sub untouched.
    expanded = toggleExpandInSet(expanded, group, {
      kind: "child",
      sessionId: "antigravity-cli:fork-a",
    });
    expanded = toggleExpandInSet(expanded, group, {
      kind: "child",
      sessionId: "antigravity-cli:fork-b",
    });
    expect(expanded.has(childNodeKey(gKey, "antigravity-cli:fork-a"))).toBe(true);
    expect(expanded.has(childNodeKey(gKey, "antigravity-cli:fork-b"))).toBe(false);
    expect(expanded.has(childNodeKey(gKey, "antigravity-cli:cont-b1"))).toBe(false);
    expect(expanded.has(`subagent:${gKey}:antigravity-cli:fork-b`)).toBe(false);
    expect(expanded.has(childNodeKey(gKey, "antigravity-cli:fork-b-sub1"))).toBe(false);

    // Collapsing root clears all nested branch and subagent keys in the group.
    expanded = toggleExpandInSet(expanded, group, { kind: "group" });
    expect([...expanded]).toEqual([]);
  });

  it("bulkExpandKeys expands all nested branch levels while skipping subagent-only branches and subagents", () => {
    const group = deepTree();
    const gKey = group.key;

    expect(bulkExpandKeys(group)).toEqual([
      gKey,
      childNodeKey(gKey, "antigravity-cli:fork-a"),
      childNodeKey(gKey, "antigravity-cli:cont-a1"),
      childNodeKey(gKey, "antigravity-cli:fork-b"),
      childNodeKey(gKey, "antigravity-cli:cont-b1"),
    ]);
  });

  it("expandKeysToReveal opens the exact ancestor path for deeply nested branches and subagents", () => {
    const group = deepTree();
    const gKey = group.key;

    expect(expandKeysToReveal(group, gKey)).toEqual([]);
    expect(expandKeysToReveal(group, "antigravity-cli:missing")).toEqual([]);
    expect(expandKeysToReveal(group, "antigravity-cli:cont-b2")).toEqual([
      gKey,
      childNodeKey(gKey, "antigravity-cli:fork-b"),
      childNodeKey(gKey, "antigravity-cli:cont-b1"),
    ]);
    expect(expandKeysToReveal(group, "antigravity-cli:fork-b-sub2")).toEqual([
      gKey,
      childNodeKey(gKey, "antigravity-cli:fork-b"),
      `subagent:${gKey}:antigravity-cli:fork-b`,
      childNodeKey(gKey, "antigravity-cli:fork-b-sub1"),
    ]);
    expect(expandKeysToReveal(group, "antigravity-cli:root-sub2")).toEqual([
      gKey,
      `subagent:${gKey}`,
      childNodeKey(gKey, "antigravity-cli:root-sub1"),
    ]);
  });

  it("adjacentVisibleSessionId uses the collapsed child row as the active session's representative", () => {
    const group = deepTree();
    const gKey = group.key;

    // fork-b is open, cont-b1 is collapsed hiding cont-b2.
    const expanded = new Set([gKey, childNodeKey(gKey, "antigravity-cli:fork-b")]);
    const items = buildDisplayItems([group], [], "none", new Set(), expanded);

    expect(adjacentVisibleSessionId(items, "antigravity-cli:cont-b2", 1)).toBe(
      "antigravity-cli:fork-sub-only",
    );
    expect(adjacentVisibleSessionId(items, "antigravity-cli:cont-b2", -1)).toBe(
      "antigravity-cli:fork-b",
    );

    // Subagents header is open, root-sub1 is collapsed hiding root-sub2.
    const subExpanded = new Set([gKey, `subagent:${gKey}`]);
    const subItems = buildDisplayItems([group], [], "none", new Set(), subExpanded);
    expect(adjacentVisibleSessionId(subItems, "antigravity-cli:root-sub2", -1)).toBe(
      "antigravity-cli:fork-sub-only",
    );
    expect(adjacentVisibleSessionId(subItems, "antigravity-cli:root-sub2", 1)).toBeNull();
  });
});
