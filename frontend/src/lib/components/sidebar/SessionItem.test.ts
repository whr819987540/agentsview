// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi, onTestFinished } from "vite-plus/test";
import { flushSync, mount, unmount, tick } from "svelte";
import { createClassComponent } from "svelte/legacy";
import SessionItem from "./SessionItem.svelte";
import { sessions } from "../../stores/sessions.svelte.js";
import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
import { sessionEndMarks } from "../../stores/sessionEndMarks.svelte.js";
import { starred } from "../../stores/starred.svelte.js";
import { ui } from "../../stores/ui.svelte.js";
import { formatTimestamp } from "../../utils/format.js";
import { registerShortcuts } from "../../utils/keyboard.js";

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  ui.alwaysShowYear = false;
  sessions.sessions = [];
  sessions.machines = [];
  sessions.machineLabels = {};
  sessions.machineAliases = {};
  sessions.details.clear();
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
    peak_context_tokens: 0,
    total_output_tokens: 0,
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

  it.each([false, true])(
    "updates the date and keeps the full hover time in compact=%s",
    (compact) => {
      const ended = "2024-06-01T12:00:00Z";
      mountSession({ ended_at: ended }, { compact });
      const time = () => document.querySelector<HTMLElement>(".session-time")!;
      expect(time().title).toBe(formatTimestamp(ended, true));
      expect(time().textContent).not.toContain("2024");
      ui.alwaysShowYear = true;
      flushSync();
      expect(time().textContent).toContain("2024");
      ui.alwaysShowYear = false;
      flushSync();
      expect(time().textContent).not.toContain("2024");
    },
  );

  it("updates a mounted row when its title arrives", () => {
    mountSession({ first_message: null, is_index_only: true });
    const row = document.querySelector(".session-item");
    sessions.details.set("session", {
      ...baseSession,
      is_automated: false,
      first_message: "Loaded title",
    });
    flushSync();
    expect(document.querySelector(".session-item")).toBe(row);
    expect(document.querySelector(".session-name")?.textContent).toBe("Loaded title");
  });

  it("renders the session label with its entrypoint in the tooltip and machine when multi-machine", () => {
    sessions.machines = ["installation-a", "installation-b"];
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
    expect(agentTag?.title).toBe("Claude Triage · sdk-cli");
    expect(document.querySelector(".entrypoint-tag")).toBeNull();
    expect(document.querySelector<HTMLElement>(".session-name")?.title).toBe(
      "A session with a long title",
    );
    expect(document.querySelector<HTMLElement>(".session-project")?.title).toBe("project");
    expect(document.querySelector(".machine-tag")?.textContent).toBe("Workstation A");
  });

  it("hides the hostname when only a single machine is configured", () => {
    sessions.machines = ["installation-a"];
    sessions.machineLabels = { "installation-a": "my-host.local" };
    mountSession({ id: "single-host", machine: "installation-a" });
    expect(document.querySelector(".machine-tag")).toBeNull();

    // Legacy "local" plus the local installation ID still represent one machine
    // when machine_aliases maps local -> installation-a.
    sessions.machines = ["local", "installation-a"];
    sessions.machineAliases = { local: "installation-a" };
    flushSync();
    expect(document.querySelector(".machine-tag")).toBeNull();

    // Adding a second canonical machine reveals the compact hostname with full tooltip.
    sessions.machines = ["local", "installation-a", "installation-b"];
    flushSync();
    const tag = document.querySelector<HTMLElement>(".machine-tag");
    expect(tag?.textContent).toBe("my-host");
    expect(tag?.title).toBe("my-host.local (installation-a)");
  });

  it("uses compact agent labels in the row while preserving the full name in the tooltip", () => {
    mountSession({
      id: "agy-cli",
      agent: "antigravity-cli",
      entrypoint: "sdk-cli",
    });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Agy CLI");
    expect(agentTag?.title).toBe("Antigravity CLI · sdk-cli");
  });

  it("explains the message count on hover", () => {
    mountSession({ id: "count", user_message_count: 1200 });
    const count = document.querySelector<HTMLElement>(".session-count");
    // The fork keeps the row's plain count rather than the compact "1.2K".
    expect(count?.textContent).toBe("1200");
    expect(count?.title).toBe("1,200 user messages");
  });

  it("hides the inline row actions while the title is being renamed", () => {
    mountSession({ id: "rename-star" });
    expect(document.querySelector(".star-btn")).not.toBeNull();

    document
      .querySelector<HTMLElement>(".session-name")!
      .dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    flushSync();

    // Line 2 metadata and actions unmount while renaming so the input and any
    // inline error message stay clear across the full row width.
    expect(document.querySelector(".rename-input")).not.toBeNull();
    expect(document.querySelector(".row-actions")).toBeNull();
  });

  it("focuses the rename input with its text selected", () => {
    mountSession({ id: "rename-focus", display_name: "Current name" });

    document
      .querySelector<HTMLElement>(".session-name")!
      .dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    flushSync();

    const input = document.querySelector<HTMLInputElement>(".rename-input")!;
    expect(document.activeElement).toBe(input);
    expect(input.value).toBe("Current name");
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe("Current name".length);
  });

  function openRename() {
    document
      .querySelector<HTMLElement>(".session-name")!
      .dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    flushSync();
    return document.querySelector<HTMLInputElement>(".rename-input")!;
  }

  function type(input: HTMLInputElement, value: string) {
    input.value = value;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }

  it.each([
    ["an agent title", { display_name: "Agent title" }],
    ["a first message", { display_name: null, first_message: "Fix the  parser\nand its tests" }],
    [
      "a teammate task",
      {
        display_name: null,
        is_teammate: true,
        first_message:
          '<teammate-message from="lead">You are a teammate on "x". Task #2: Align docs</teammate-message>',
      },
    ],
    ["no title at all", { display_name: null, first_message: null }],
  ])("does not pin %s when the rename changes nothing", (_name, overrides) => {
    const rename = vi.spyOn(sessions, "renameSession").mockResolvedValue();
    onTestFinished(() => rename.mockRestore());
    mountSession(overrides);

    openRename().blur();
    flushSync();
    expect(document.querySelector(".rename-input")).toBeNull();

    openRename().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    flushSync();
    expect(document.querySelector(".rename-input")).toBeNull();
    expect(rename).not.toHaveBeenCalled();
  });

  it("saves an edited or emptied name on blur", () => {
    const rename = vi.spyOn(sessions, "renameSession").mockResolvedValue();
    onTestFinished(() => rename.mockRestore());
    mountSession({ display_name: "Agent title" });

    let input = openRename();
    type(input, "My title");
    input.blur();
    flushSync();
    expect(rename).toHaveBeenLastCalledWith("session", "My title");

    input = openRename();
    type(input, " ");
    input.blur();
    flushSync();
    expect(rename).toHaveBeenLastCalledWith("session", null);
    expect(rename).toHaveBeenCalledTimes(2);
  });

  it.each([{ isComposing: true }, { keyCode: 229 }])(
    "leaves Enter and Escape to an input method that is composing (%o)",
    (composing) => {
      const rename = vi.spyOn(sessions, "renameSession").mockResolvedValue();
      const outside = vi.fn();
      window.addEventListener("keydown", outside);
      onTestFinished(() => {
        rename.mockRestore();
        window.removeEventListener("keydown", outside);
      });
      mountSession({ display_name: "Old title" });
      const input = openRename();
      type(input, "ceshi");

      for (const key of ["Enter", "Escape"]) {
        const event = new KeyboardEvent("keydown", {
          key,
          bubbles: true,
          cancelable: true,
          ...composing,
        });
        input.dispatchEvent(event);
        expect(event.defaultPrevented).toBe(false);
      }
      flushSync();
      expect(document.querySelector(".rename-input")).toBe(input);
      expect(rename).not.toHaveBeenCalled();
      // The global Escape shortcut must not leave the session either.
      expect(outside).not.toHaveBeenCalled();

      type(input, "测试");
      input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
      expect(rename).toHaveBeenCalledExactlyOnceWith("session", "测试");
    },
  );

  it("renames only on a double-click of the title, not the rest of the row", () => {
    mountSession({ id: "rename-meta" });

    document
      .querySelector<HTMLElement>(".session-count")!
      .dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    flushSync();

    expect(document.querySelector(".rename-input")).toBeNull();
  });

  it("starts a focused rename from the context menu", () => {
    mountSession({ id: "rename-menu", display_name: "Menu name" });

    document
      .querySelector<HTMLElement>(".session-info-link")!
      .dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    flushSync();
    Array.from(document.querySelectorAll<HTMLButtonElement>(".context-menu-item"))
      .find((button) => button.textContent?.trim() === "Rename")!
      .click();
    flushSync();

    const input = document.querySelector<HTMLInputElement>(".rename-input")!;
    expect(document.activeElement).toBe(input);
    expect(document.querySelector(".context-menu")).toBeNull();
  });

  it("keeps a context menu opened near the viewport corner fully on screen", () => {
    vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
    vi.spyOn(window, "innerHeight", "get").mockReturnValue(600);
    const rect = HTMLElement.prototype.getBoundingClientRect;
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.classList.contains("context-menu")
        ? DOMRect.fromRect({ width: 150, height: 190 })
        : rect.call(this);
    });
    mountSession({ id: "menu-edge" });

    document.querySelector<HTMLElement>(".session-info-link")!.dispatchEvent(
      new MouseEvent("contextmenu", {
        bubbles: true,
        cancelable: true,
        clientX: 780,
        clientY: 565,
      }),
    );
    flushSync();

    const menu = document.querySelector<HTMLElement>(".context-menu")!;
    expect(menu.style.left).toBe(`${800 - 4 - 150}px`);
    expect(menu.style.top).toBe(`${600 - 4 - 190}px`);
    vi.restoreAllMocks();
  });

  it("lets keyboard users open, navigate, and dismiss the context menu without closing the transcript", () => {
    const prevActive = sessions.activeSessionId;
    sessions.activeSessionId = "menu-kb";
    const deselect = vi.spyOn(sessions, "deselectSession").mockImplementation(() => {});
    const unregister = registerShortcuts({
      navigateMessage: () => {},
      navigateUserPrompt: () => {},
    });
    onTestFinished(() => {
      unregister();
      deselect.mockRestore();
      sessions.activeSessionId = prevActive;
    });

    mountSession({ id: "menu-kb" }, { continuationCount: 2, onToggleExpand: vi.fn() });
    const link = document.querySelector<HTMLAnchorElement>(".session-info-link")!;
    link.focus();

    // Keyboard-triggered contextmenu fires with (0, 0) coordinates.
    link.dispatchEvent(
      new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 0, clientY: 0 }),
    );
    flushSync();

    const menu = document.querySelector<HTMLElement>('.context-menu[role="menu"]')!;
    expect(menu).not.toBeNull();
    const items = Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
    expect(items.length).toBeGreaterThanOrEqual(4);
    expect(document.activeElement).toBe(items[0]);

    menu.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
    expect(document.activeElement).toBe(items[1]);

    menu.dispatchEvent(new KeyboardEvent("keydown", { key: "End", bubbles: true }));
    expect(document.activeElement).toBe(items[items.length - 1]);

    menu.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
    expect(document.activeElement).toBe(items[0]);

    const escape = new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    });
    menu.dispatchEvent(escape);
    flushSync();
    expect(escape.defaultPrevented).toBe(true);
    expect(document.querySelector(".context-menu")).toBeNull();
    expect(document.activeElement).toBe(link);
    expect(deselect).not.toHaveBeenCalled();
  });

  it("lets keyboard users expand a continuation chain and reports its state", () => {
    const onToggleExpand = vi.fn();
    mountSession({}, { continuationCount: 3, onToggleExpand, expanded: false });
    const toggle = document.querySelector<HTMLButtonElement>(".tree-toggle")!;

    expect(toggle.tabIndex).toBe(0);
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    toggle.focus();
    toggle.click();
    expect(onToggleExpand).toHaveBeenCalledOnce();
  });

  it("keeps a rejected rename for retry", async () => {
    const rename = vi
      .spyOn(sessions, "renameSession")
      .mockRejectedValueOnce(new Error("retry shortly"))
      .mockResolvedValueOnce(undefined);
    onTestFinished(() => rename.mockRestore());
    mountSession();
    document
      .querySelector<HTMLElement>(".session-name")!
      .dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    await tick();
    const input = document.querySelector<HTMLInputElement>(".rename-input")!;
    input.value = "My new name";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await tick();
    await tick();
    expect(document.querySelector<HTMLInputElement>(".rename-input")?.value).toBe("My new name");
    expect(document.querySelector('[role="alert"]')?.textContent).toContain("retry shortly");
    expect(rename).toHaveBeenCalledTimes(1);
    document
      .querySelector<HTMLInputElement>(".rename-input")!
      .dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await tick();
    await tick();
    expect(rename).toHaveBeenLastCalledWith("session", "My new name");
    expect(document.querySelector(".rename-input")).toBeNull();
  });
  it("uses the singular for one message", () => {
    mountSession({ id: "count-one", user_message_count: 1 });
    expect(document.querySelector<HTMLElement>(".session-count")?.title).toBe("1 user message");
  });

  it("uses the registry short label when no override exists and keeps full label in tooltip", () => {
    mountSession({ agent: "qwen" });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Qwen");
    expect(agentTag?.title).toBe("Qwen Code");
  });

  it("shows all hosted source devices instead of the projection machine", () => {
    sessions.machineLabels = { "raw-device:61": "Laptop", "raw-device:62": "Desktop" };
    mountSession({ machine: "hosted", source_machines: ["raw-device:61", "raw-device:62"] });

    const badge = document.querySelector<HTMLElement>(".machine-tag");
    expect(badge?.textContent).toBe("Laptop, Desktop");
  });

  it("uses the registry short label for a whitespace-only override", () => {
    mountSession({ agent: "qwen", agent_label: "   " });

    const agentTag = document.querySelector<HTMLElement>(".agent-tag");
    expect(agentTag?.textContent).toBe("Qwen");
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
    sessions.machines = ["local", "remote"];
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

  it("shows a read-only inline mark indicator when marks cannot change", () => {
    sessionEndMarks.marks = new Map([
      ["root", { at: "2024-01-01T01:00:00Z", kind: "row" as const, state: "done" as const }],
    ]);
    mountRow();

    const mark = document.querySelector<HTMLElement>(
      ".session-meta .row-actions .end-slot.ended .end-indicator[role='img']",
    );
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

  it("marks and unmarks the row from its inline button without opening it", () => {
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

  it("leaves out the end button when marks cannot change and on child rows", () => {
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

  it("marks and unmarks the row later from its inline button", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const unmark = vi.spyOn(sessionEndMarks, "unmark").mockResolvedValue();
    const hold = vi.spyOn(sessionEndMarks, "holdSortPlace");
    const select = vi.spyOn(sessions, "selectSession").mockImplementation(() => {});
    mountRow({ groupSessions: [continuation, root], statusSession: continuation });

    rowButton("Mark to do later")!.click();
    expect(mark).toHaveBeenCalledWith([root, continuation], "row", "later");
    expect(hold).toHaveBeenCalledWith([root, continuation], "row");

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

    const mark = document.querySelector<HTMLElement>(
      ".session-meta .row-actions .later-slot.later .end-indicator[role='img']",
    );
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

  it("places tool tags and inline action buttons together at the right end of line 2", () => {
    sessionEndMarks.editable = true;
    sessions.machines = ["local", "workstation"];
    starred.ids = new Set();
    onTestFinished(() => {
      starred.ids = new Set();
    });

    // Multi-machine root row places machine and agent tags right before the
    // permanent inline action buttons on Line 2, outside the Line 1 link.
    mountRow({ session: { ...root, machine: "workstation" } });
    const metaRight = Array.from(
      document.querySelectorAll<HTMLElement>(
        ".session-meta > .meta-end, .session-meta > .row-actions",
      ),
    ).map((el) => el.className.split(" ")[0]);
    expect(metaRight).toEqual(["meta-end", "row-actions"]);
    const metaEndChildren = Array.from(
      document.querySelectorAll<HTMLElement>(".session-meta .meta-end > *"),
    ).map((el) => el.className.split(" ")[0]);
    expect(metaEndChildren).toEqual(["machine-tag", "agent-tag"]);
    const actionChildren = Array.from(
      document.querySelectorAll<HTMLElement>(".session-meta .row-actions > *"),
    ).map((el) => el.className.split(" ")[0]);
    expect(actionChildren).toEqual(["later-slot", "end-slot", "star-btn"]);
    expect(document.querySelector(".row-actions")?.closest("a")).toBeNull();
    expect(document.querySelector(".session-name-row .row-actions")).toBeNull();

    // Agent-grouped single-machine rows omit .meta-end and flush the inline
    // actions to the right edge of Line 2.
    unmount(component!);
    component = undefined;
    document.body.innerHTML = "";
    sessions.machines = ["local"];
    mountRow({ hideAgent: true });
    expect(document.querySelector(".session-meta .meta-end")).toBeNull();
    expect(document.querySelector(".session-meta .row-actions.row-actions--flush")).not.toBeNull();
    expect(rowButton("Mark to do later")).not.toBeNull();
    expect(rowButton("Mark as ended")).not.toBeNull();
    expect(rowButton("Star session")).not.toBeNull();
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

  it("marks the branch of a fork that heads a row without its parent", () => {
    sessionEndMarks.editable = true;
    const mark = vi.spyOn(sessionEndMarks, "mark").mockResolvedValue();
    const hold = vi.spyOn(sessionEndMarks, "holdSortPlace");
    onTestFinished(() => sessionEndMarks.releaseSortHolds());
    const own = [fork, forkSub];
    mountChild({ compact: false, depth: 0, endMarkGroup: own, endMarkRoot: fork });

    rowButton("Mark as ended")!.click();
    expect(mark).toHaveBeenLastCalledWith(own, "branch", "done");
    expect(hold).toHaveBeenCalledWith(own, "branch");
    rowButton("Mark to do later")!.click();
    expect(mark).toHaveBeenLastCalledWith(own, "branch", "later");

    sessionEndMarks.marks = new Map([
      ["fork", { at: "2024-01-01T01:40:00Z", kind: "branch" as const, state: "done" as const }],
    ]);
    flushSync();
    expect(rowButton("Unmark as ended")).not.toBeNull();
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
    expect(
      document.querySelector(".session-meta .row-actions.row-actions--flush .star-btn.starred"),
    ).not.toBeNull();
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

describe("SessionItem logical continuations", () => {
  const plan = {
    id: "plan",
    project: "alpha",
    machine: "local",
    agent: "claude",
    display_name: "Plan",
    first_message: "Plan the work",
    started_at: "2026-10-01T10:00:00Z",
    ended_at: "2026-10-01T10:30:00Z",
    created_at: "2026-10-01T10:00:00Z",
    message_count: 6,
    user_message_count: 3,
  };
  const exec = {
    ...plan,
    id: "exec",
    agent: "codex",
    display_name: "Execute",
    logical_parent_id: "plan",
    started_at: "2026-10-01T11:00:00Z",
    ended_at: "2026-10-01T11:30:00Z",
  };
  const nativeFork = {
    ...plan,
    id: "native-fork",
    parent_session_id: "plan",
    relationship_type: "fork",
  };

  afterEach(() => {
    sessionContinuations.editable = false;
    sessionContinuations.continuations = [];
    vi.restoreAllMocks();
  });

  function openMenu() {
    document.querySelector<HTMLElement>(".session-item")!.dispatchEvent(
      new MouseEvent("contextmenu", {
        bubbles: true,
        cancelable: true,
        clientX: 20,
        clientY: 20,
      }),
    );
    flushSync();
  }

  function menuLabels(): string[] {
    return Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).map(
      (b) => b.textContent?.trim() ?? "",
    );
  }

  it("renders a distinct logical continuation mark, cross-agent tag, and capped indent", () => {
    component = mount(SessionItem, {
      target: document.body,
      props: {
        session: exec,
        compact: true,
        branch: true,
        logicalContinuation: true,
        alignSession: plan,
        depth: 6,
        guides: [false, false, false, false],
      },
    });
    flushSync();

    expect(document.querySelector(".continuation-mark")).not.toBeNull();
    expect(document.querySelector(".fork-mark")).toBeNull();
    expect(document.querySelector(".meta-end--cross-agent .agent-tag")?.textContent).toBe("Codex");
    // Depth 6 caps at visual depth 4: 8 + 4 * 16 = 72px.
    expect(document.querySelector<HTMLElement>(".session-item")!.style.paddingLeft).toBe("72px");
  });

  it("shows logical continuation menu items based on editability and native parent rules", () => {
    // Non-editable archive hides all continuation menu actions.
    sessionContinuations.editable = false;
    component = mount(SessionItem, { target: document.body, props: { session: plan } });
    flushSync();
    openMenu();
    expect(menuLabels()).not.toContain("Set continued from…");
    expect(menuLabels()).not.toContain("Add follow-up session…");

    // Editable top-level session without predecessor shows Set continued from + Add follow-up.
    unmount(component);
    document.body.innerHTML = "";
    sessionContinuations.editable = true;
    component = mount(SessionItem, { target: document.body, props: { session: plan } });
    flushSync();
    openMenu();
    expect(menuLabels()).toContain("Set continued from…");
    expect(menuLabels()).toContain("Add follow-up session…");
    expect(menuLabels()).not.toContain("Unlink continuation");

    // Editable native fork can add a follow-up but cannot set a logical predecessor.
    unmount(component);
    document.body.innerHTML = "";
    component = mount(SessionItem, {
      target: document.body,
      props: { session: nativeFork, compact: true, branch: true, depth: 1 },
    });
    flushSync();
    openMenu();
    expect(menuLabels()).not.toContain("Set continued from…");
    expect(menuLabels()).toContain("Add follow-up session…");

    // Editable linked session shows Change previous + Unlink continuation and invokes clearPrevious.
    unmount(component);
    document.body.innerHTML = "";
    sessionContinuations.continuations = [
      {
        session_id: "exec",
        previous_session_id: "plan",
        created_at: "2026-10-01T11:00:00Z",
        updated_at: "2026-10-01T11:00:00Z",
      },
    ];
    const clearSpy = vi.spyOn(sessionContinuations, "clearPrevious").mockResolvedValue();
    component = mount(SessionItem, {
      target: document.body,
      props: { session: exec, compact: true, branch: true, logicalContinuation: true, depth: 1 },
    });
    flushSync();
    openMenu();
    expect(menuLabels()).toContain("Change previous session…");
    expect(menuLabels()).toContain("Unlink continuation");
    const unlinkBtn = Array.from(
      document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'),
    ).find((b) => b.textContent?.trim() === "Unlink continuation")!;
    unlinkBtn.click();
    expect(clearSpy).toHaveBeenCalledWith("exec");
  });

  it("offers to unlink a link that is inactive because the session gained a native parent", () => {
    sessionContinuations.editable = true;
    sessionContinuations.continuations = [
      {
        session_id: "native-fork",
        previous_session_id: "exec",
        created_at: "2026-10-01T11:00:00Z",
        updated_at: "2026-10-01T11:00:00Z",
      },
    ];
    const clearSpy = vi.spyOn(sessionContinuations, "clearPrevious").mockResolvedValue();
    component = mount(SessionItem, {
      target: document.body,
      props: { session: nativeFork, compact: true, branch: true, depth: 1 },
    });
    flushSync();
    openMenu();
    expect(menuLabels()).not.toContain("Change previous session…");
    const unlinkBtn = Array.from(
      document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'),
    ).find((b) => b.textContent?.trim() === "Unlink continuation");
    expect(unlinkBtn).toBeDefined();
    unlinkBtn!.click();
    expect(clearSpy).toHaveBeenCalledWith("native-fork");
  });

  it("stops the tree elbow before the chevron on collapsible child rows and reaches the status dot on leaves", () => {
    component = mount(SessionItem, {
      target: document.body,
      props: {
        session: nativeFork,
        compact: true,
        branch: true,
        depth: 1,
        guides: [true],
        continuationCount: 3,
        expanded: false,
        onToggleExpand: () => {},
      },
    });
    flushSync();

    // Collapsible child row: reach=3 -> elbow width 8 + 3 = 11px (stops before chevron).
    expect(document.querySelector(".tree-toggle")).not.toBeNull();
    expect(document.querySelector<HTMLElement>(".tree-guide.elbow")?.style.width).toBe("11px");

    unmount(component);
    document.body.innerHTML = "";
    component = mount(SessionItem, {
      target: document.body,
      props: {
        session: nativeFork,
        compact: true,
        branch: true,
        depth: 1,
        guides: [true],
      },
    });
    flushSync();

    // Leaf child row: reach=18 -> elbow width 8 + 18 = 26px (reaches before status dot).
    expect(document.querySelector(".tree-toggle")).toBeNull();
    expect(document.querySelector<HTMLElement>(".tree-guide.elbow")?.style.width).toBe("26px");
  });
});
