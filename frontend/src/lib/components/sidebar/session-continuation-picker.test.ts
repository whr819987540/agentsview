import { describe, expect, it } from "vite-plus/test";
import {
  filterContinuationCandidates,
  type ContinuationCandidateInput,
  type ContinuationPickerMode,
} from "./session-continuation-picker.js";

function sess(
  overrides: Partial<ContinuationCandidateInput> & { id: string },
): ContinuationCandidateInput {
  return {
    project: "alpha",
    agent: "claude",
    display_name: overrides.id,
    started_at: "2026-10-01T10:00:00Z",
    ended_at: "2026-10-01T10:00:00Z",
    created_at: "2026-10-01T10:00:00Z",
    ...overrides,
  };
}

describe("filterContinuationCandidates", () => {
  const plan = sess({
    id: "plan",
    ended_at: "2026-10-01T09:00:00Z",
    display_name: "Plan architecture",
  });
  const earlier = sess({
    id: "earlier",
    ended_at: "2026-10-01T08:00:00Z",
    display_name: "Earlier prep",
  });
  const anchor = sess({
    id: "anchor",
    ended_at: "2026-10-01T10:00:00Z",
    display_name: "Anchor session",
  });
  const later = sess({
    id: "later",
    ended_at: "2026-10-01T11:00:00Z",
    display_name: "Later window",
  });
  const nativeForkOfPlan = sess({
    id: "fork-of-plan",
    parent_session_id: "plan",
    relationship_type: "fork",
    ended_at: "2026-10-01T09:30:00Z",
  });
  const childOfAnchor = sess({
    id: "child-of-anchor",
    ended_at: "2026-10-01T10:30:00Z",
  });
  const nativeChildOfAnchor = sess({
    id: "native-child-of-anchor",
    parent_session_id: "anchor",
    relationship_type: "fork",
    ended_at: "2026-10-01T10:40:00Z",
  });
  const sub = sess({
    id: "sub",
    parent_session_id: "plan",
    relationship_type: "subagent",
    ended_at: "2026-10-01T09:10:00Z",
  });
  const forkOfSub = sess({
    id: "fork-of-sub",
    parent_session_id: "sub",
    relationship_type: "fork",
    ended_at: "2026-10-01T09:20:00Z",
  });
  const trashed = sess({
    id: "trashed",
    deleted_at: "2026-10-01T12:00:00Z",
    ended_at: "2026-10-01T09:45:00Z",
  });
  const otherProject = sess({
    id: "beta-exec",
    project: "beta",
    agent: "codex",
    ended_at: "2026-10-01T11:30:00Z",
    display_name: "Cross project work",
  });
  const alreadyLinked = sess({
    id: "already-linked",
    ended_at: "2026-10-01T11:15:00Z",
  });

  const pool = [
    plan,
    earlier,
    anchor,
    later,
    nativeForkOfPlan,
    childOfAnchor,
    nativeChildOfAnchor,
    sub,
    forkOfSub,
    trashed,
    otherProject,
    alreadyLinked,
  ];
  const previousBySession = new Map<string, string>([
    ["anchor", "plan"],
    ["child-of-anchor", "anchor"],
    ["already-linked", "earlier"],
  ]);

  it("filters ineligible sessions and orders earlier-first in set-previous mode", () => {
    const out = filterContinuationCandidates({
      anchor,
      mode: "set-previous",
      sessions: pool,
      previousBySession,
      scope: "project",
      query: "",
      titleOf: (s) => s.display_name ?? s.id,
    });

    // Excludes self, trashed, beta project, subagent & fork-of-sub, and anchor's
    // own descendants (child-of-anchor, native-child-of-anchor) to prevent cycles.
    // Includes nativeForkOfPlan (a non-subagent fork is a valid predecessor).
    // Earlier sessions come first (recency DESC), then later sessions (recency DESC).
    expect(out.map((c) => [c.session.id, c.isCurrent])).toEqual([
      ["fork-of-plan", false],
      ["plan", true],
      ["earlier", false],
      ["already-linked", false],
      ["later", false],
    ]);
  });

  it("filters native/already-linked children and ancestors and orders later-first in add-next mode", () => {
    const out = filterContinuationCandidates({
      anchor,
      mode: "add-next",
      sessions: pool,
      previousBySession,
      scope: "all",
      query: "",
      titleOf: (s) => s.display_name ?? s.id,
    });

    // Excludes self, trashed, subagents, anchor ancestors (plan), anchor descendants,
    // native children (fork-of-plan), and already-linked sessions (already-linked).
    // Later sessions come first (recency DESC), then earlier sessions.
    expect(out.map((c) => c.session.id)).toEqual(["beta-exec", "later", "earlier"]);
  });

  it("matches search queries across title, project, agent, and id", () => {
    const out = filterContinuationCandidates({
      anchor,
      mode: "add-next",
      sessions: pool,
      previousBySession,
      scope: "all",
      query: "codex",
      titleOf: (s) => s.display_name ?? s.id,
    });
    expect(out.map((c) => c.session.id)).toEqual(["beta-exec"]);
  });
});

describe("filterContinuationCandidates with an inactive link", () => {
  // b's stored link to a is inactive: a sync gave b the native parent n. c
  // continues b.
  const pool = [
    sess({ id: "a" }),
    sess({ id: "b", parent_session_id: "n", relationship_type: "continuation" }),
    sess({ id: "c" }),
    sess({ id: "n" }),
  ];
  const previousBySession = new Map([
    ["b", "a"],
    ["c", "b"],
  ]);

  function candidateIds(anchorId: string, mode: ContinuationPickerMode): string[] {
    return filterContinuationCandidates({
      anchor: pool.find((s) => s.id === anchorId)!,
      mode,
      sessions: pool,
      previousBySession,
      scope: "all",
      query: "",
      titleOf: (s) => s.id,
    }).map((c) => c.session.id);
  }

  it("does not offer a previous session that reaches the anchor through the inactive link", () => {
    expect(candidateIds("a", "set-previous")).toEqual(["n"]);
  });

  it("does not offer a follow-up that the anchor reaches through the inactive link", () => {
    expect(candidateIds("c", "add-next")).toEqual([]);
  });
});
