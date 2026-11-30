// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import { createClassComponent } from "svelte/legacy";
import SessionItem from "./SessionItem.svelte";
import { sessions } from "../../stores/sessions.svelte.js";
import { sessionEndMarks } from "../../stores/sessionEndMarks.svelte.js";
import { starred } from "../../stores/starred.svelte.js";

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  sessions.machineLabels = {};
});

describe("SessionItem identity", () => {
  const baseSession = {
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
    id: "session",
    project: "project",
    machine: "local",
    agent: "claude",
    first_message: "Inspect the issue",
    started_at: "2024-01-01T00:00:00Z",
    ended_at: "2024-01-01T00:01:00Z",
    created_at: "2024-01-01T00:00:00Z",
    message_count: 1,
    user_message_count: 1,
  };

  function mountSession(overrides: Record<string, unknown> = {}, props = {}) {
    component = mount(SessionItem, {
      target: document.body,
      props: {
        session: { ...baseSession, ...overrides },
        ...props,
      },
    });
    flushSync();
  }

  it("renders the session label and entrypoint badge", () => {
    sessions.machineLabels = { "installation-a": "Workstation A" };
    mountSession({
      id: "custom-label",
      display_name: "A session with a long title",
      agent_label: "Claude Triage",
      entrypoint: "sdk-cli",
      machine: "installation-a",
    });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Claude Triage");
    expect(agentTag?.title).toBe("Claude Triage");
    expect(document.querySelector(".entrypoint-tag")?.textContent).toBe("sdk-cli");
    expect(document.querySelector<HTMLElement>(".session-name")?.title).toBe(
      "A session with a long title",
    );
    expect(document.querySelector<HTMLElement>(".session-project")?.title).toBe("project");
    expect(document.querySelector<HTMLElement>(".entrypoint-tag")?.title).toBe("sdk-cli");
    expect(document.querySelector(".machine-tag")?.textContent).toBe("Workstation A");
  });

  it("uses the registry label when no override exists", () => {
    mountSession({ agent: "qwen" });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Qwen Code");
    expect(agentTag?.title).toBe("Qwen Code");
  });

  it("uses the registry label for a whitespace-only override", () => {
    mountSession({ agent: "qwen", agent_label: "   " });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Qwen Code");
    expect(agentTag?.title).toBe("Qwen Code");
  });

  it("updates the visible label and title when the session prop changes", () => {
    const session = { ...baseSession, agent: "qwen", agent_label: "Initial Label" };
    const legacyComponent = createClassComponent({
      component: SessionItem,
      target: document.body,
      props: { session },
    });
    component = legacyComponent as unknown as ReturnType<typeof mount>;
    flushSync();

    legacyComponent.$set({
      session: { ...session, agent_label: "Updated Label" },
    });
    flushSync();

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Updated Label");
    expect(agentTag?.title).toBe("Updated Label");
  });

  it("suppresses the default cli entrypoint badge", () => {
    mountSession({ id: "default-entrypoint", entrypoint: "cli" });

    expect(document.querySelector(".agent-tag")?.textContent).toBe("Claude");
    expect(document.querySelector(".entrypoint-tag")).toBeNull();
  });

  it("preserves compact and grouped metadata visibility", () => {
    mountSession({ machine: "remote" }, { compact: true });
    expect(document.querySelector(".agent-tag")).toBeNull();
    expect(document.querySelector(".machine-tag")).toBeNull();
    expect(document.querySelector(".session-item")?.classList.contains("compact")).toBe(true);

    unmount(component!);
    component = undefined;
    document.body.innerHTML = "";

    mountSession({ machine: "remote", agent_label: "Grouped Label" }, { hideAgent: true });
    expect(document.querySelector(".agent-tag")).toBeNull();
    expect(document.querySelector(".machine-tag")?.textContent).toBe("remote");
  });
});

describe("SessionItem end mark", () => {
  const root = {
    id: "root",
    project: "project",
    machine: "local",
    agent: "claude",
    first_message: "Refactor the exporter",
    started_at: "2024-01-01T00:00:00Z",
    ended_at: "2024-01-01T01:00:00Z",
    created_at: "2024-01-01T00:00:00Z",
    termination_status: "truncated",
    message_count: 4,
    user_message_count: 2,
  };
  const continuation = {
    ...root,
    id: "continuation",
    started_at: "2024-01-01T02:00:00Z",
    ended_at: "2024-01-01T03:00:00Z",
  };

  afterEach(() => {
    sessionEndMarks.marks = new Map();
    sessionEndMarks.editable = false;
    vi.restoreAllMocks();
  });

  function mountRow(props: Record<string, unknown> = {}) {
    component = mount(SessionItem, {
      target: document.body,
      props: { session: root, ...props },
    });
    flushSync();
  }

  function openContextMenu() {
    document
      .querySelector(".session-item")!
      .dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 10, clientY: 10 }));
    flushSync();
  }

  function menuItem(label: string): HTMLButtonElement | undefined {
    return [...document.querySelectorAll<HTMLButtonElement>(".context-menu-item")].find(
      (button) => button.textContent?.trim() === label,
    );
  }

  it("fills the end button while the mark holds and leaves the title alone", () => {
    sessionEndMarks.editable = true;
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountRow();

    const slot = document.querySelector<HTMLElement>(".end-slot");
    expect(slot?.classList.contains("ended")).toBe(true);
    expect(slot?.querySelector("button")?.getAttribute("aria-label")).toBe("Unmark as ended");
    // The unclean row sorts as quiet once ended, and its dot says so.
    expect(document.querySelector(".status-slot svg")).toBeNull();
    expect(document.querySelector(".status-slot .kit-status-dot--quiet")).not.toBeNull();
  });

  it("shows the mark in the end button's place when marks cannot change", () => {
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountRow();

    const mark = document.querySelector<HTMLElement>(".end-slot.ended [role='img']");
    expect(mark?.getAttribute("aria-label")).toBe("Marked as ended");
    expect(document.querySelector(".end-slot button")).toBeNull();
    expect(document.querySelector(".status-slot svg")).toBeNull();
  });

  it("shows the live status again once the row has newer activity", () => {
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountRow({ groupSessions: [root, continuation], statusSession: continuation });

    expect(document.querySelector(".end-slot")).toBeNull();
    expect(document.querySelector(".status-slot .kit-status-dot--unclean")).not.toBeNull();
  });

  it("marks and unmarks the row from its context menu", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const unmark = vi.spyOn(sessionEndMarks, "unmark").mockResolvedValue();
    mountRow({ groupSessions: [continuation, root], statusSession: continuation });

    openContextMenu();
    menuItem("Mark as ended")!.click();
    flushSync();
    expect(mark).toHaveBeenCalledWith([root, continuation], "row", "done");
    expect(document.querySelector(".context-menu")).toBeNull();

    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T03:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    flushSync();
    openContextMenu();
    expect(menuItem("Mark as ended")).toBeUndefined();
    menuItem("Unmark as ended")!.click();
    expect(unmark).toHaveBeenCalledWith([root, continuation], "row", "done");
  });

  it("leaves marking to the parent row on child rows", () => {
    sessionEndMarks.editable = true;
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountRow({ compact: true, depth: 1 });

    expect(document.querySelector(".end-slot")).toBeNull();
    openContextMenu();
    expect(menuItem("Mark as ended")).toBeUndefined();
    expect(menuItem("Unmark as ended")).toBeUndefined();
  });

  it("hides the menu item when marks cannot change", () => {
    mountRow();
    openContextMenu();

    expect(menuItem("Mark as ended")).toBeUndefined();
  });

  function rowButton(label: string): HTMLButtonElement | null {
    return document.querySelector<HTMLButtonElement>(`.session-item button[aria-label="${label}"]`);
  }

  it("marks and unmarks the row from its hover button without opening it", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const unmark = vi.spyOn(sessionEndMarks, "unmark").mockResolvedValue();
    const select = vi.spyOn(sessions, "selectSession").mockImplementation(() => {});
    mountRow({ groupSessions: [continuation, root], statusSession: continuation });

    const slot = document.querySelector<HTMLElement>(".end-slot")!;
    expect(rowButton("Unmark as ended")).toBeNull();
    expect(slot.classList.contains("ended")).toBe(false);
    rowButton("Mark as ended")!.click();
    expect(mark).toHaveBeenCalledWith([root, continuation], "row", "done");

    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T03:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    flushSync();
    expect(rowButton("Mark as ended")).toBeNull();
    expect(slot.classList.contains("ended")).toBe(true);
    rowButton("Unmark as ended")!.click();
    expect(unmark).toHaveBeenCalledWith([root, continuation], "row", "done");
    expect(select).not.toHaveBeenCalled();
  });

  it("leaves out the hover button when marks cannot change and on child rows", () => {
    mountRow();
    expect(rowButton("Mark as ended")).toBeNull();

    void unmount(component!);
    component = undefined;
    sessionEndMarks.editable = true;
    mountRow({ compact: true, depth: 1 });
    expect(rowButton("Mark as ended")).toBeNull();
    expect(document.querySelector(".star-btn")).toBeNull();
  });

  it("puts a row's mark on the group's root when a filter shows another session", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    // A starred-only filter left only the continuation to show.
    mountRow({
      session: continuation,
      endMarkGroup: [continuation, root],
      endMarkRoot: root,
    });

    rowButton("Mark as ended")!.click();
    expect(mark).toHaveBeenCalledWith([root, continuation], "row", "done");
  });

  it("puts the later button before the end and star buttons", () => {
    sessionEndMarks.editable = true;
    mountRow();

    const order = [
      ...document.querySelectorAll<HTMLElement>(".later-slot, .end-slot, .star-btn"),
    ].map((el) => el.className.split(" ")[0]);
    expect(order).toEqual(["later-slot", "end-slot", "star-btn"]);
  });

  it("marks and unmarks the row later from its hover button", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const unmark = vi.spyOn(sessionEndMarks, "unmark").mockResolvedValue();
    const hold = vi.spyOn(sessionEndMarks, "holdSortPlace");
    const select = vi.spyOn(sessions, "selectSession").mockImplementation(() => {});
    mountRow({ groupSessions: [continuation, root], statusSession: continuation });

    rowButton("Mark to do later")!.click();
    expect(mark).toHaveBeenCalledWith([root, continuation], "row", "later");
    expect(hold).toHaveBeenCalledWith([root, continuation]);

    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T03:00:00Z", kind: "row" as const, state: "later" as const }],
    ]);
    flushSync();
    expect(document.querySelector(".later-slot")?.classList.contains("later")).toBe(true);
    rowButton("Unmark to do later")!.click();
    expect(unmark).toHaveBeenCalledWith([root, continuation], "row", "later");
    expect(select).not.toHaveBeenCalled();
  });

  it("lights only the later button and keeps the live status for a later mark", () => {
    sessionEndMarks.editable = true;
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "later" as const }],
    ]);
    mountRow();

    expect(document.querySelector(".later-slot")?.classList.contains("later")).toBe(true);
    expect(document.querySelector(".end-slot")?.classList.contains("ended")).toBe(false);
    expect(rowButton("Mark as ended")).not.toBeNull();
    // Unlike a done mark, a later mark leaves the unclean row's dot alone.
    expect(document.querySelector(".status-slot .kit-status-dot--quiet")).toBeNull();
  });

  it("keeps a later mark lit after newer activity in the row", () => {
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "later" as const }],
    ]);
    mountRow({ groupSessions: [root, continuation], statusSession: continuation });

    const mark = document.querySelector<HTMLElement>(".later-slot.later [role='img']");
    expect(mark?.getAttribute("aria-label")).toBe("Marked to come back to later");
    expect(document.querySelector(".later-slot button")).toBeNull();
  });

  it("marks the row later from its context menu", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    mountRow();

    openContextMenu();
    menuItem("Mark to do later")!.click();
    flushSync();
    expect(mark).toHaveBeenCalledWith([root], "row", "later");
    expect(document.querySelector(".context-menu")).toBeNull();
  });
});

describe("SessionItem branch row marks", () => {
  const root = {
    id: "root",
    project: "project",
    machine: "local",
    agent: "claude",
    first_message: "Refactor the exporter",
    started_at: "2024-01-01T00:00:00Z",
    ended_at: "2024-01-01T01:00:00Z",
    created_at: "2024-01-01T00:00:00Z",
    termination_status: "truncated",
    message_count: 4,
    user_message_count: 2,
  };
  const fork = {
    ...root,
    id: "fork",
    parent_session_id: "root",
    relationship_type: "fork",
    first_message: "Try the other exporter",
    started_at: "2024-01-01T01:10:00Z",
    ended_at: "2024-01-01T01:30:00Z",
  };
  const forkSub = {
    ...root,
    id: "forksub",
    parent_session_id: "fork",
    relationship_type: "subagent",
    started_at: "2024-01-01T01:15:00Z",
    ended_at: "2024-01-01T01:40:00Z",
  };
  const sibling = {
    ...root,
    id: "sibling",
    parent_session_id: "root",
    relationship_type: "fork",
    started_at: "2024-01-01T02:00:00Z",
    ended_at: "2024-01-01T03:00:00Z",
  };
  const group = [root, fork, forkSub, sibling];

  afterEach(() => {
    sessionEndMarks.marks = new Map();
    sessionEndMarks.editable = false;
    starred.ids = new Set();
    vi.restoreAllMocks();
  });

  function mountChild(props: Record<string, unknown> = {}) {
    component = mount(SessionItem, {
      target: document.body,
      props: { session: fork, compact: true, depth: 1, endMarkGroup: group, ...props },
    });
    flushSync();
  }

  function rowButton(label: string): HTMLButtonElement | null {
    return document.querySelector<HTMLButtonElement>(`.session-item button[aria-label="${label}"]`);
  }

  it("marks and unmarks a fork's own branch from its row", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const unmark = vi.spyOn(sessionEndMarks, "unmark").mockResolvedValue();
    const hold = vi.spyOn(sessionEndMarks, "holdSortPlace");
    mountChild({ branch: true });

    rowButton("Mark as ended")!.click();
    expect(mark).toHaveBeenCalledWith([fork, forkSub], "branch", "done");
    expect(hold).not.toHaveBeenCalled();

    sessionEndMarks.marks = new Map([
      ["fork", { at: "2024-01-01T01:40:00Z", kind: "branch" as const, state: "done" as const }],
    ]);
    flushSync();
    expect(document.querySelector(".end-slot")?.classList.contains("ended")).toBe(true);
    expect(document.querySelector(".status-slot .kit-status-dot--quiet")).not.toBeNull();
    rowButton("Unmark as ended")!.click();
    expect(unmark).toHaveBeenCalledWith([fork, forkSub], "branch", "done");
  });

  it("marks a fork's own branch later from its row", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    mountChild({ branch: true });

    rowButton("Mark to do later")!.click();
    expect(mark).toHaveBeenCalledWith([fork, forkSub], "branch", "later");
  });

  it("reads only the fork's branch mark, not its row's", () => {
    sessionEndMarks.editable = true;
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T03:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountChild({ branch: true });

    expect(document.querySelector(".end-slot")?.classList.contains("ended")).toBe(false);
    expect(rowButton("Mark as ended")).not.toBeNull();
  });

  it("stars and unstars a fork from its row", () => {
    const toggle = vi.spyOn(starred, "toggle").mockImplementation(() => {});
    const select = vi.spyOn(sessions, "selectSession").mockImplementation(() => {});
    mountChild({ branch: true });

    rowButton("Star session")!.click();
    expect(toggle).toHaveBeenCalledWith("fork");
    expect(select).not.toHaveBeenCalled();

    starred.ids = new Set(["fork"]);
    flushSync();
    expect(document.querySelector(".star-btn")?.classList.contains("starred")).toBe(true);
    expect(rowButton("Unstar session")).not.toBeNull();
  });

  it("gives subagent rows neither a star nor an end mark", () => {
    sessionEndMarks.editable = true;
    sessionEndMarks.marks = new Map([
      ["forksub", { at: "2024-01-01T01:40:00Z", kind: "branch" as const, state: "done" as const }],
    ]);
    starred.ids = new Set(["forksub"]);
    mountChild({ session: forkSub, depth: 2 });

    expect(document.querySelector(".star-btn")).toBeNull();
    expect(document.querySelector(".end-slot")).toBeNull();
    expect(document.querySelector(".later-slot")).toBeNull();
    expect(document.querySelector(".status-slot .kit-status-dot--quiet")).toBeNull();
  });
});
