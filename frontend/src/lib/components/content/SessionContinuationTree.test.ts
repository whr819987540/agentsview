// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { DbSessionContinuationChain } from "../../api/generated/index.js";
import * as chainApi from "../../api/continuationChain.js";
import SessionContinuationTree from "./SessionContinuationTree.svelte";
import { router } from "../../stores/router.svelte.js";
import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";

async function settle(): Promise<void> {
  for (let i = 0; i < 3; i++) {
    await new Promise((r) => setTimeout(r, 0));
    flushSync();
  }
}

let component: ReturnType<typeof mount> | undefined;

beforeEach(() => {
  sessionContinuations.editable = false;
  sessionContinuations.continuations = [];
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("SessionContinuationTree", () => {
  it("makes no request and renders nothing when the session has no logical relation", async () => {
    const fetchSpy = vi.spyOn(chainApi, "fetchSessionContinuationChain");
    component = mount(SessionContinuationTree, {
      target: document.body,
      props: { sessionId: "isolated" },
    });
    await settle();

    expect(fetchSpy).not.toHaveBeenCalled();
    expect(document.querySelector(".continuation-tree")).toBeNull();
  });

  it("fetches and renders the logical continuation tree, navigates on click, and exposes edit actions when editable", async () => {
    sessionContinuations.editable = true;
    sessionContinuations.continuations = [
      {
        session_id: "exec-1",
        previous_session_id: "plan-1",
        created_at: "2026-10-01T11:00:00Z",
        updated_at: "2026-10-01T11:00:00Z",
      },
    ];
    const chain: DbSessionContinuationChain = {
      active_session_id: "exec-1",
      root: {
        id: "plan-1",
        project: "alpha",
        agent: "claude",
        display_name: "Plan",
        message_count: 10,
        created_at: "2026-10-01T10:00:00Z",
        depth: 0,
        is_active: false,
        children: [
          {
            id: "exec-1",
            project: "alpha",
            agent: "codex",
            display_name: "Execute",
            message_count: 5,
            created_at: "2026-10-01T11:00:00Z",
            previous_session_id: "plan-1",
            depth: 1,
            is_active: true,
            children: [],
          },
        ],
      },
      next: [],
    };
    const fetchSpy = vi.spyOn(chainApi, "fetchSessionContinuationChain").mockResolvedValue(chain);
    const navSpy = vi.spyOn(router, "navigateToSession").mockImplementation(() => {});
    const clearSpy = vi.spyOn(sessionContinuations, "clearPrevious").mockResolvedValue();

    component = mount(SessionContinuationTree, {
      target: document.body,
      props: {
        sessionId: "exec-1",
        session: {
          id: "exec-1",
          project: "alpha",
          machine: "local",
          agent: "codex",
          display_name: "Execute",
          started_at: "2026-10-01T11:00:00Z",
          ended_at: "2026-10-01T11:30:00Z",
          created_at: "2026-10-01T11:00:00Z",
          message_count: 5,
        },
      },
    });
    await settle();

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const nodes = Array.from(document.querySelectorAll<HTMLAnchorElement>("a.tree-node"));
    expect(nodes.map((n) => n.querySelector(".tree-title")?.textContent)).toEqual([
      "Plan",
      "Execute",
    ]);
    expect(nodes[1]!.classList.contains("active")).toBe(true);

    nodes[0]!.click();
    expect(navSpy).toHaveBeenCalledWith("plan-1");

    const unlinkBtn = document.querySelector<HTMLButtonElement>(
      'button[aria-label="Unlink current session from previous"]',
    )!;
    unlinkBtn.click();
    expect(clearSpy).toHaveBeenCalledWith("exec-1");
  });
});
