// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
// @ts-ignore
import SessionList from "./SessionList.svelte";
import { SessionFoldersService } from "../../api/generated/index";
import type { Session } from "../../api/types.js";
import { sessions } from "../../stores/sessions.svelte.js";
import { sessionFolders, type SessionFolder } from "../../stores/sessionFolders.svelte.js";
import { starred } from "../../stores/starred.svelte.js";
import { ui } from "../../stores/ui.svelte.js";
import { m, setLocale } from "../../i18n/index.js";
import { ITEM_HEIGHT, STORAGE_KEY_GROUP } from "./session-list-utils.js";

vi.mock("../../api/generated/index", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/generated/index")>()),
  SessionFoldersService: {
    getApiV1SessionFolders: vi.fn(),
    postApiV1SessionFolders: vi.fn(),
    patchApiV1SessionFoldersById: vi.fn(),
    deleteApiV1SessionFoldersById: vi.fn(),
    putApiV1SessionFoldersByIdSessions: vi.fn(),
    putApiV1SessionFoldersByIdParent: vi.fn(),
    postApiV1SessionFoldersRemoveSessions: vi.fn(),
  },
}));

const folderService = SessionFoldersService as unknown as Record<
  | "getApiV1SessionFolders"
  | "postApiV1SessionFolders"
  | "patchApiV1SessionFoldersById"
  | "putApiV1SessionFoldersByIdSessions"
  | "putApiV1SessionFoldersByIdParent"
  | "postApiV1SessionFoldersRemoveSessions",
  ReturnType<typeof vi.fn>
>;

class ResizeObserverMock {
  observe = vi.fn();
  disconnect = vi.fn();
}

function makeSession(id: string, project: string, endedAt: string): Session {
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
    id,
    project,
    machine: "local",
    agent: "claude",
    display_name: `Session ${id}`,
    first_message: null,
    started_at: endedAt,
    ended_at: endedAt,
    message_count: 1,
    user_message_count: 1,
    total_output_tokens: 0,
    peak_context_tokens: 0,
    is_automated: false,
    created_at: endedAt,
  };
}

function folder(
  id: number,
  name: string,
  sessionIds: string[],
  project = "alpha",
  parentId?: number,
): SessionFolder {
  return {
    id,
    project,
    name,
    ...(parentId === undefined ? {} : { parent_id: parentId }),
    session_ids: sessionIds,
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
  };
}

async function settle() {
  for (let i = 0; i < 5; i++) {
    await Promise.resolve();
    await tick();
  }
}

function visibleSessionIds(): string[] {
  return Array.from(document.querySelectorAll<HTMLElement>(".session-item")).map(
    (row) => row.dataset.sessionId ?? "",
  );
}

function folderRows(): string[] {
  return Array.from(document.querySelectorAll<HTMLElement>(".folder-row")).map(
    (row) =>
      `${row.querySelector(".folder-name")?.textContent}(${row.querySelector(".folder-count")?.textContent})`,
  );
}

function folderRow(name: string): HTMLElement {
  return Array.from(document.querySelectorAll<HTMLElement>(".folder-row")).find(
    (row) => row.querySelector(".folder-name")?.textContent === name,
  )!;
}

async function openMenuItem(row: HTMLElement, label: string) {
  row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 12, clientY: 12 }));
  await tick();
  Array.from(document.querySelectorAll<HTMLButtonElement>(".context-menu-item"))
    .find((button) => button.textContent?.includes(label))!
    .click();
  await settle();
}

function sessionRow(id: string): HTMLElement {
  return document.querySelector<HTMLElement>(`.session-item[data-session-id="${id}"]`)!;
}

function dragEvent(type: string): Event {
  return new Event(type, { bubbles: true, cancelable: true });
}

/** Press Escape the way a browser delivers it to the document. */
function pressEscape(): KeyboardEvent {
  const event = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
  document.dispatchEvent(event);
  return event;
}

describe("SessionList folders", () => {
  let component: ReturnType<typeof mount> | undefined;
  let originalResizeObserver: typeof ResizeObserver | undefined;

  beforeEach(() => {
    originalResizeObserver = globalThis.ResizeObserver;
    Object.defineProperty(globalThis, "ResizeObserver", {
      configurable: true,
      writable: true,
      value: ResizeObserverMock,
    });
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(ITEM_HEIGHT * 10);
    vi.spyOn(globalThis, "requestAnimationFrame").mockImplementation((cb: FrameRequestCallback) => {
      queueMicrotask(() => cb(0));
      return 1;
    });
    vi.spyOn(sessions, "hydrateVisibleSessions").mockResolvedValue(undefined);
    vi.spyOn(sessions, "load").mockResolvedValue(undefined);
    localStorage.clear();
    setLocale("en");
    ui.sidebarOpen = true;
    ui.isMobileViewport = false;
    starred.filterOnly = false;
    sessions.sessions = [
      makeSession("a1", "alpha", "2026-10-03T00:00:00Z"),
      makeSession("a2", "alpha", "2026-10-02T00:00:00Z"),
      makeSession("a3", "alpha", "2026-10-01T00:00:00Z"),
    ];
    sessions.activeSessionId = null;
    sessions.nextCursor = null;
    sessions.loading = false;
    sessions.selectMode = false;
    sessions.selectedIds = new Set();
    sessions.filters = { ...sessions.filters, project: "alpha" };
    sessions.sidebarIndexVersion++;
    sessions.hydratedSessionsByVersion = new Map([
      [sessions.sidebarIndexVersion, new Map<string, Session>()],
    ]);

    const initial = { folders: [folder(1, "Docs", ["a2"])], editable: true };
    folderService.getApiV1SessionFolders.mockResolvedValue(initial);
    sessionFolders.folders = initial.folders;
    sessionFolders.editable = true;
  });

  afterEach(() => {
    if (component) {
      void unmount(component);
      component = undefined;
    }
    document.body.innerHTML = "";
    sessions.filters = { ...sessions.filters, project: "" };
    Object.defineProperty(globalThis, "ResizeObserver", {
      configurable: true,
      writable: true,
      value: originalResizeObserver,
    });
    vi.restoreAllMocks();
    vi.clearAllMocks();
  });

  it("lists a filtered project's folders above its unfiled sessions", async () => {
    component = mount(SessionList, { target: document.body });
    await settle();

    expect(folderRows()).toEqual(["Docs(1)"]);
    expect(visibleSessionIds()).toEqual(["a1", "a3"]);
  });

  it("keeps folders out of a list that spans projects", async () => {
    sessions.filters = { ...sessions.filters, project: "" };
    component = mount(SessionList, { target: document.body });
    await settle();

    expect(folderRows()).toEqual([]);
    expect(visibleSessionIds()).toEqual(["a1", "a2", "a3"]);
    expect(document.querySelector(`[aria-label="${m.sidebar_folder_create()}"]`)).toBeNull();
  });

  it("expands a folder to show its sessions indented, and remembers it", async () => {
    component = mount(SessionList, { target: document.body });
    await settle();

    document.querySelector<HTMLButtonElement>(".folder-row")!.click();
    await settle();

    expect(visibleSessionIds()).toEqual(["a2", "a1", "a3"]);
    expect(sessionRow("a2").style.paddingLeft).toBe("22px");
    expect(sessionRow("a1").style.paddingLeft).toBe("8px");

    void unmount(component);
    component = mount(SessionList, { target: document.body });
    await settle();
    expect(visibleSessionIds()).toEqual(["a2", "a1", "a3"]);
  });

  it("spaces an open folder's sessions from the unfiled ones only while it is open", async () => {
    component = mount(SessionList, { target: document.body });
    await settle();
    expect(document.querySelector(".folder-gap")).toBeNull();

    const folderRow = document.querySelector<HTMLButtonElement>(".folder-row")!;
    folderRow.click();
    await settle();
    expect(document.querySelectorAll(".folder-gap")).toHaveLength(1);

    folderRow.click();
    await settle();
    expect(document.querySelector(".folder-gap")).toBeNull();
  });

  it("takes a session out of its folder when it is dropped on the gap", async () => {
    folderService.postApiV1SessionFoldersRemoveSessions.mockResolvedValue({
      folders: [folder(1, "Docs", [])],
      editable: true,
    });
    component = mount(SessionList, { target: document.body });
    await settle();
    document.querySelector<HTMLButtonElement>(".folder-row")!.click();
    await settle();

    sessionRow("a2").dispatchEvent(dragEvent("dragstart"));
    const gap = document.querySelector<HTMLElement>(".folder-gap")!;
    const over = dragEvent("dragover");
    gap.dispatchEvent(over);
    expect(over.defaultPrevented).toBe(true);

    gap.dispatchEvent(dragEvent("drop"));
    await settle();

    expect(folderService.postApiV1SessionFoldersRemoveSessions).toHaveBeenCalledWith({
      session_ids: ["a2"],
    });
    expect(folderRows()).toEqual(["Docs(0)"]);
    expect(document.querySelector(".folder-gap")).toBeNull();
  });

  it("files a dragged session into the folder it is dropped on", async () => {
    folderService.putApiV1SessionFoldersByIdSessions.mockResolvedValue({
      folders: [folder(1, "Docs", ["a1", "a2"])],
      editable: true,
    });
    component = mount(SessionList, { target: document.body });
    await settle();

    sessionRow("a1").dispatchEvent(dragEvent("dragstart"));
    const folderRow = document.querySelector<HTMLElement>(".folder-row")!;
    const over = dragEvent("dragover");
    folderRow.dispatchEvent(over);
    await tick();
    expect(over.defaultPrevented).toBe(true);
    expect(folderRow.classList.contains("drop-active")).toBe(true);

    folderRow.dispatchEvent(dragEvent("drop"));
    await settle();

    expect(folderService.putApiV1SessionFoldersByIdSessions).toHaveBeenCalledWith(
      { id: 1 },
      { session_ids: ["a1"] },
    );
    expect(folderRows()).toEqual(["Docs(2)"]);
    expect(visibleSessionIds()).toEqual(["a3"]);
  });

  it("refuses a drop on another project's folder", async () => {
    localStorage.setItem(STORAGE_KEY_GROUP, "project");
    sessions.filters = { ...sessions.filters, project: "" };
    sessions.sessions = [
      makeSession("a1", "alpha", "2026-10-03T00:00:00Z"),
      makeSession("b1", "beta", "2026-10-02T00:00:00Z"),
    ];
    sessionFolders.folders = [folder(1, "Docs", [])];
    folderService.getApiV1SessionFolders.mockResolvedValue({
      folders: sessionFolders.folders,
      editable: true,
    });
    component = mount(SessionList, { target: document.body });
    await settle();
    for (const header of Array.from(
      document.querySelectorAll<HTMLButtonElement>(".group-header"),
    )) {
      header.click();
      await settle();
    }
    expect(folderRows()).toEqual(["Docs(0)"]);

    const folderRow = document.querySelector<HTMLElement>(".folder-row")!;
    sessionRow("b1").dispatchEvent(dragEvent("dragstart"));
    const foreign = dragEvent("dragover");
    folderRow.dispatchEvent(foreign);
    sessionRow("b1").dispatchEvent(dragEvent("dragend"));

    sessionRow("a1").dispatchEvent(dragEvent("dragstart"));
    const own = dragEvent("dragover");
    folderRow.dispatchEvent(own);

    expect(foreign.defaultPrevented).toBe(false);
    expect(own.defaultPrevented).toBe(true);
  });

  it("moves a session from its context menu folder picker", async () => {
    folderService.putApiV1SessionFoldersByIdSessions.mockResolvedValue({
      folders: [folder(1, "Docs", ["a2", "a3"])],
      editable: true,
    });
    component = mount(SessionList, { target: document.body });
    await settle();

    sessionRow("a3").dispatchEvent(
      new MouseEvent("contextmenu", { bubbles: true, clientX: 12, clientY: 12 }),
    );
    await tick();
    Array.from(document.querySelectorAll<HTMLButtonElement>(".context-menu-item"))
      .find((button) => button.textContent?.includes(m.sidebar_row_move_to_folder()))!
      .click();
    await settle();
    Array.from(document.querySelectorAll<HTMLButtonElement>(".folder-picker-option"))
      .find((button) => button.textContent?.includes("Docs"))!
      .click();
    await settle();

    expect(folderService.putApiV1SessionFoldersByIdSessions).toHaveBeenCalledWith(
      { id: 1 },
      { session_ids: ["a3"] },
    );
    expect(document.querySelector(".folder-picker")).toBeNull();
    expect(visibleSessionIds()).toEqual(["a1"]);
  });

  it.each([
    {
      place: "the project's only folder",
      folders: () => [folder(1, "Docs", ["a2"])],
      offered: false,
    },
    {
      place: "a folder that holds every other folder",
      folders: () => [folder(1, "Docs", ["a2"]), folder(2, "Specs", [], "alpha", 1)],
      offered: false,
    },
    {
      place: "a folder beside another",
      folders: () => [folder(1, "Docs", ["a2"]), folder(2, "Specs", [])],
      offered: true,
    },
  ])("offers to move $place only when it has somewhere to go", async ({ folders, offered }) => {
    const listed = { folders: folders(), editable: true };
    folderService.getApiV1SessionFolders.mockResolvedValue(listed);
    sessionFolders.folders = listed.folders;
    component = mount(SessionList, { target: document.body });
    await settle();

    folderRow("Docs").dispatchEvent(
      new MouseEvent("contextmenu", { bubbles: true, clientX: 12, clientY: 12 }),
    );
    await tick();
    const items = Array.from(document.querySelectorAll(".context-menu-item")).map((item) =>
      item.textContent?.trim(),
    );
    expect(items).toContain(m.sidebar_folder_rename());
    expect(items.includes(m.sidebar_row_move_to_folder())).toBe(offered);
  });

  // A claimed Escape keeps the global shortcut from also leaving the session.
  it("closes a folder's menu on Escape and claims the key", async () => {
    component = mount(SessionList, { target: document.body });
    await settle();

    document
      .querySelector<HTMLElement>(".folder-row")!
      .dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 12, clientY: 12 }));
    await tick();
    expect(document.querySelector(".context-menu")).not.toBeNull();

    const escape = pressEscape();
    await tick();

    expect(document.querySelector(".context-menu")).toBeNull();
    expect(escape.defaultPrevented).toBe(true);
  });

  it("closes a project's menu on Escape and claims the key", async () => {
    localStorage.setItem(STORAGE_KEY_GROUP, "project");
    sessions.filters = { ...sessions.filters, project: "" };
    component = mount(SessionList, { target: document.body });
    await settle();

    document
      .querySelector<HTMLElement>(".group-header")!
      .dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 12, clientY: 12 }));
    await tick();
    expect(document.querySelector(".context-menu")).not.toBeNull();

    const escape = pressEscape();
    await tick();

    expect(document.querySelector(".context-menu")).toBeNull();
    expect(escape.defaultPrevented).toBe(true);
  });

  it("creates a folder from the header and saves the name typed into it", async () => {
    folderService.postApiV1SessionFolders.mockResolvedValue(folder(5, "New folder", []));
    folderService.patchApiV1SessionFoldersById.mockResolvedValue(folder(5, "Specs", []));
    component = mount(SessionList, { target: document.body });
    await settle();

    document
      .querySelector<HTMLButtonElement>(`[aria-label="${m.sidebar_folder_create()}"]`)!
      .click();
    await settle();

    expect(folderService.postApiV1SessionFolders).toHaveBeenCalledWith({
      project: "alpha",
      name: "New folder",
    });
    const input = document.querySelector<HTMLInputElement>(".folder-row.editing input")!;
    expect(input.value).toBe("New folder");
    input.value = "Specs";
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settle();

    expect(folderService.patchApiV1SessionFoldersById).toHaveBeenCalledWith(
      { id: 5 },
      { name: "Specs" },
    );
    expect(folderRows()).toEqual(["Docs(1)", "Specs(0)"]);
  });

  describe.each([{ isComposing: true }, { keyCode: 229 }])(
    "names typed with an input method (%o)",
    (composing) => {
      function press(input: HTMLInputElement, key: string, init: KeyboardEventInit = {}) {
        input.dispatchEvent(
          new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init }),
        );
      }

      function type(input: HTMLInputElement, value: string) {
        input.value = value;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }

      it("renames a folder only once the name is confirmed", async () => {
        folderService.patchApiV1SessionFoldersById.mockResolvedValue(folder(1, "测试", ["a2"]));
        component = mount(SessionList, { target: document.body });
        await settle();
        await openMenuItem(folderRow("Docs"), m.sidebar_folder_rename());
        const editor = () => document.querySelector<HTMLInputElement>(".folder-row.editing input");
        type(editor()!, "ceshi");

        press(editor()!, "Enter", composing);
        await settle();
        expect(folderService.patchApiV1SessionFoldersById).not.toHaveBeenCalled();
        press(editor()!, "Escape", composing);
        await settle();
        expect(editor()?.value).toBe("ceshi");

        type(editor()!, "测试");
        press(editor()!, "Enter");
        await settle();
        expect(folderService.patchApiV1SessionFoldersById).toHaveBeenCalledExactlyOnceWith(
          { id: 1 },
          { name: "测试" },
        );
      });

      it("creates a folder in the picker only once the name is confirmed", async () => {
        folderService.postApiV1SessionFolders.mockResolvedValue(folder(5, "测试", []));
        folderService.putApiV1SessionFoldersByIdSessions.mockResolvedValue({
          folders: [folder(5, "测试", ["a3"])],
          editable: true,
        });
        component = mount(SessionList, { target: document.body });
        await settle();
        await openMenuItem(sessionRow("a3"), m.sidebar_row_move_to_folder());
        const name = () => document.querySelector<HTMLInputElement>(".folder-picker input");
        type(name()!, "ceshi");

        press(name()!, "Enter", composing);
        await settle();
        expect(folderService.postApiV1SessionFolders).not.toHaveBeenCalled();
        press(name()!, "Escape", composing);
        await settle();
        expect(name()?.value).toBe("ceshi");

        type(name()!, "测试");
        press(name()!, "Enter");
        await settle();
        expect(folderService.postApiV1SessionFolders).toHaveBeenCalledExactlyOnceWith({
          project: "alpha",
          name: "测试",
        });
      });
    },
  );

  describe("folders that load after the sidebar index", () => {
    let respond: (sessionIds: string[]) => Promise<void>;

    // Lists a1 to a60, newest first, and answers the folder request with one
    // closed folder, Docs, once the open session is in view.
    async function openBeforeFolders(activeId: string) {
      sessions.filters = { ...sessions.filters, project: "" };
      localStorage.setItem(STORAGE_KEY_GROUP, "project");
      sessions.sessions = Array.from({ length: 60 }, (_, i) =>
        makeSession(`a${i + 1}`, "alpha", new Date(Date.UTC(2026, 9, 60 - i)).toISOString()),
      );
      sessions.activeSessionId = activeId;
      sessionFolders.folders = [];
      sessionFolders.loaded = false;
      const response = Promise.withResolvers<{ folders: SessionFolder[]; editable: boolean }>();
      folderService.getApiV1SessionFolders.mockReturnValue(response.promise);
      respond = async (sessionIds) => {
        response.resolve({ folders: [folder(1, "Docs", sessionIds)], editable: true });
        await settle();
      };

      component = mount(SessionList, { target: document.body });
      await settle();
      expect(activeRow()).toBe(activeId);
    }

    const list = () => document.querySelector<HTMLElement>(".session-list-scroll")!;
    const activeRow = () =>
      document.querySelector<HTMLElement>(".session-item.active")?.dataset.sessionId;
    const docsOpen = () => folderRow("Docs").getAttribute("aria-expanded");

    async function scrollTo(top: number) {
      list().scrollTop = top;
      list().dispatchEvent(new Event("scroll"));
      await settle();
    }

    it.each(["a50", "a3"])("opens the folder around the open session %s", async (id) => {
      await openBeforeFolders(id);
      await respond([id]);
      expect(activeRow()).toBe(id);
    });

    it("leaves a list the reader has scrolled where it is", async () => {
      await openBeforeFolders("a50");
      expect(list().scrollTop).toBeGreaterThan(0);
      await scrollTo(0);
      await respond(["a50"]);
      expect(list().scrollTop).toBe(0);
      expect(docsOpen()).toBe("false");
    });

    it("keeps a project closed that the reader closed first", async () => {
      await openBeforeFolders("a3");
      document.querySelector<HTMLElement>(".group-header")!.click();
      await settle();
      expect(visibleSessionIds()).toEqual([]);
      await respond(["a3"]);
      expect(visibleSessionIds()).toEqual([]);
    });

    it("leaves the folder closed when the open session is filed in it later", async () => {
      await openBeforeFolders("a3");
      await respond([]);
      expect(activeRow()).toBe("a3");
      sessionFolders.folders = [folder(1, "Docs", ["a3"])];
      await settle();
      expect(docsOpen()).toBe("false");
      expect(activeRow()).toBeUndefined();
    });

    it("leaves the folder closed when the reader closes it after the reveal", async () => {
      await openBeforeFolders("a3");
      await respond(["a3"]);
      expect(docsOpen()).toBe("true");
      folderRow("Docs").click();
      await settle();
      expect(docsOpen()).toBe("false");
    });
  });

  describe("nested folders", () => {
    // Docs > Inner, with a2 filed in Inner and Specs at the top level.
    beforeEach(() => {
      const initial = {
        folders: [
          folder(1, "Docs", []),
          folder(3, "Inner", ["a2"], "alpha", 1),
          folder(2, "Specs", []),
        ],
        editable: true,
      };
      folderService.getApiV1SessionFolders.mockResolvedValue(initial);
      sessionFolders.folders = initial.folders;
    });

    it("shows a subfolder inside its open parent and counts its sessions in the parent", async () => {
      component = mount(SessionList, { target: document.body });
      await settle();
      expect(folderRows()).toEqual(["Docs(1)", "Specs(0)"]);

      folderRow("Docs").click();
      await settle();
      folderRow("Inner").click();
      await settle();

      expect(folderRows()).toEqual(["Docs(1)", "Inner(1)", "Specs(0)"]);
      expect(folderRow("Inner").style.paddingLeft).toBe("22px");
      expect(sessionRow("a2").style.paddingLeft).toBe("36px");
    });

    it("creates a subfolder from a folder's menu and opens its parent", async () => {
      folderService.postApiV1SessionFolders.mockResolvedValue(
        folder(5, "New folder", [], "alpha", 2),
      );
      component = mount(SessionList, { target: document.body });
      await settle();

      await openMenuItem(folderRow("Specs"), m.sidebar_folder_create_subfolder());

      expect(folderService.postApiV1SessionFolders).toHaveBeenCalledWith({
        project: "alpha",
        name: "New folder",
        parent_id: 2,
      });
      const editor = document.querySelector<HTMLElement>(".folder-row.editing")!;
      expect(editor.style.paddingLeft).toBe("22px");
      expect(editor.querySelector("input")!.value).toBe("New folder");
    });

    it("moves a folder into the folder it is dropped on", async () => {
      folderService.putApiV1SessionFoldersByIdParent.mockResolvedValue(
        folder(2, "Specs", [], "alpha", 1),
      );
      component = mount(SessionList, { target: document.body });
      await settle();

      folderRow("Specs").dispatchEvent(dragEvent("dragstart"));
      const over = dragEvent("dragover");
      folderRow("Docs").dispatchEvent(over);
      expect(over.defaultPrevented).toBe(true);
      folderRow("Docs").dispatchEvent(dragEvent("drop"));
      await settle();

      expect(folderService.putApiV1SessionFoldersByIdParent).toHaveBeenCalledWith(
        { id: 2 },
        { parent_id: 1 },
      );
      expect(folderRows()).toEqual(["Docs(1)"]);
    });

    it("refuses to drop a folder into itself or a folder inside it", async () => {
      component = mount(SessionList, { target: document.body });
      await settle();
      folderRow("Docs").click();
      await settle();

      folderRow("Docs").dispatchEvent(dragEvent("dragstart"));
      const onItself = dragEvent("dragover");
      folderRow("Docs").dispatchEvent(onItself);
      const onChild = dragEvent("dragover");
      folderRow("Inner").dispatchEvent(onChild);
      const onSibling = dragEvent("dragover");
      folderRow("Specs").dispatchEvent(onSibling);

      expect(onItself.defaultPrevented).toBe(false);
      expect(onChild.defaultPrevented).toBe(false);
      expect(onSibling.defaultPrevented).toBe(true);
    });

    it("moves a folder to the top level from its picker, which leaves out the folder itself", async () => {
      folderService.putApiV1SessionFoldersByIdParent.mockResolvedValue(folder(3, "Inner", ["a2"]));
      component = mount(SessionList, { target: document.body });
      await settle();
      folderRow("Docs").click();
      await settle();

      await openMenuItem(folderRow("Inner"), m.sidebar_row_move_to_folder());

      const picker = document.querySelector<HTMLElement>(".folder-picker")!;
      expect(picker.getAttribute("aria-label")).toBe(m.sidebar_folder_move_heading());
      const options = Array.from(
        picker.querySelectorAll<HTMLButtonElement>(".folder-picker-option"),
      );
      expect(options.map((o) => o.textContent?.trim())).toEqual([
        m.sidebar_folder_top_level(),
        "Docs",
        "Specs",
      ]);
      expect(options[1]!.getAttribute("aria-current")).toBe("true");
      expect(picker.querySelector("input")).toBeNull();

      options[0]!.click();
      await settle();

      expect(folderService.putApiV1SessionFoldersByIdParent).toHaveBeenCalledWith({ id: 3 }, {});
      expect(folderRows()).toEqual(["Docs(0)", "Inner(1)", "Specs(0)"]);
    });

    it("opens every folder around the active session", async () => {
      sessions.activeSessionId = "a2";
      component = mount(SessionList, { target: document.body });
      await settle();

      expect(folderRows()).toEqual(["Docs(1)", "Inner(1)", "Specs(0)"]);
      expect(visibleSessionIds()).toContain("a2");
    });
  });
});
