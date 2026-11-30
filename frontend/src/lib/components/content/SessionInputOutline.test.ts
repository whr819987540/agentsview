// @vitest-environment jsdom
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";
import { mount, tick, unmount } from "svelte";

const mocks = vi.hoisted(() => ({
  fetchSessionInputOutline: vi.fn(),
}));

vi.mock("../../api/inputOutline.js", () => ({
  fetchSessionInputOutline: mocks.fetchSessionInputOutline,
}));

import { messages } from "../../stores/messages.svelte.js";
import { ui } from "../../stores/ui.svelte.js";
import { m } from "../../i18n/index.js";
// @ts-ignore
import SessionInputOutline from "./SessionInputOutline.svelte";

async function flush() {
  await tick();
  await Promise.resolve();
  await tick();
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function makeItems(count: number) {
  return Array.from({ length: count }, (_, i) => ({
    ordinal: i * 2,
    preview: `prompt ${i}`,
    is_shell: false,
  }));
}

// jsdom has no layout, so tests supply the sizes the component reads.
function mockRenderedHeight(element: HTMLElement, height: number) {
  Object.defineProperty(element, "offsetHeight", {
    configurable: true,
    value: height,
  });
}

function mockPanelHeight(panel: HTMLElement, height: number) {
  Object.defineProperty(panel, "clientHeight", {
    configurable: true,
    value: height,
  });
}

function getSection() {
  const section = document.querySelector<HTMLElement>(".outline-section");
  expect(section).not.toBeNull();
  return section!;
}

function getResizeHandle() {
  return document.querySelector<HTMLElement>(
    `[aria-label="${m.session_input_outline_resize()}"]`,
  );
}

function pointerEvent(type: string, clientY: number) {
  return new PointerEvent(type, {
    bubbles: true,
    clientY,
    pointerId: 1,
  });
}

async function dragHandle(startY: number, endY: number) {
  const handle = getResizeHandle();
  expect(handle).not.toBeNull();

  handle!.dispatchEvent(pointerEvent("pointerdown", startY));
  handle!.dispatchEvent(pointerEvent("pointermove", endY));
  await tick();
  handle!.dispatchEvent(pointerEvent("pointerup", endY));
  await tick();
}

async function pressKey(key: string) {
  getResizeHandle()!.dispatchEvent(
    new KeyboardEvent("keydown", { bubbles: true, key }),
  );
  await tick();
}

describe("SessionInputOutline", () => {
  let component: ReturnType<typeof mount> | undefined;

  beforeEach(() => {
    mocks.fetchSessionInputOutline.mockReset();
    ui.selectedOrdinal = null;
    ui.pendingScrollOrdinal = null;
    ui.followLatest = true;
  });

  afterEach(() => {
    if (component) {
      unmount(component);
      component = undefined;
    }
    ui.setSessionInputOutlineHeight(240);
    messages.clear();
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  it("loads and renders input outline rows", async () => {
    mocks.fetchSessionInputOutline.mockResolvedValue({
      items: [
        {
          ordinal: 0,
          timestamp: "2026-07-01T10:00:00Z",
          preview: "first prompt",
          is_shell: false,
        },
        {
          ordinal: 2,
          timestamp: "2026-07-01T10:02:00Z",
          preview: "npm test",
          is_shell: true,
        },
      ],
      count: 2,
    });

    component = mount(SessionInputOutline, {
      target: document.body,
      props: { sessionId: "sess-1" },
    });
    await flush();

    expect(mocks.fetchSessionInputOutline).toHaveBeenCalledWith(
      "sess-1",
      expect.objectContaining({ includeForkContext: true }),
    );
    expect(document.body.textContent).toContain(
      m.session_input_outline_title(),
    );
    expect(document.body.textContent).toContain("first prompt");
    expect(document.body.textContent).toContain("npm test");
  });

  it("shows empty and error states", async () => {
    mocks.fetchSessionInputOutline.mockResolvedValue({
      items: [],
      count: 0,
    });
    component = mount(SessionInputOutline, {
      target: document.body,
      props: { sessionId: "empty" },
    });
    await flush();
    expect(document.body.textContent).toContain(
      m.session_input_outline_empty(),
    );
    expect(getResizeHandle()).toBeNull();

    unmount(component);
    component = undefined;
    document.body.innerHTML = "";
    mocks.fetchSessionInputOutline.mockRejectedValue(new Error("boom"));
    component = mount(SessionInputOutline, {
      target: document.body,
      props: { sessionId: "error" },
    });
    await flush();
    expect(document.body.textContent).toContain(
      m.session_input_outline_error(),
    );
  });

  it("jumps to the selected input ordinal", async () => {
    mocks.fetchSessionInputOutline.mockResolvedValue({
      items: [
        {
          ordinal: 7,
          preview: "jump target",
          is_shell: false,
        },
      ],
      count: 1,
    });
    component = mount(SessionInputOutline, {
      target: document.body,
      props: { sessionId: "sess-1" },
    });
    await flush();

    document.querySelector<HTMLButtonElement>(".outline-item")!.click();
    await tick();

    expect(ui.selectedOrdinal).toBe(7);
    expect(ui.pendingScrollOrdinal).toBe(7);
    expect(ui.followLatest).toBe(false);
  });

  describe("following the transcript", () => {
    beforeEach(() => {
      messages.sessionId = "sess-1";
      messages.loadedRevision = "1";
    });

    function mountOutline() {
      component = mount(SessionInputOutline, {
        target: document.body,
        props: { sessionId: "sess-1" },
      });
    }

    it("shows the inputs a sync adds when the transcript moves to a new revision", async () => {
      mocks.fetchSessionInputOutline.mockResolvedValueOnce({
        items: makeItems(1),
        count: 1,
      });
      mountOutline();
      await flush();
      expect(document.body.textContent).toContain("prompt 0");
      expect(document.body.textContent).not.toContain("prompt 1");

      const reread = deferred<{ items: ReturnType<typeof makeItems>; count: number }>();
      mocks.fetchSessionInputOutline.mockReturnValueOnce(reread.promise);
      messages.loadedRevision = "2";
      await flush();

      // The current inputs stay on screen while the re-read is in flight.
      expect(mocks.fetchSessionInputOutline).toHaveBeenCalledTimes(2);
      expect(document.body.textContent).toContain("prompt 0");
      expect(document.body.textContent).not.toContain(
        m.session_input_outline_loading(),
      );

      reread.resolve({ items: makeItems(2), count: 2 });
      await flush();
      expect(document.body.textContent).toContain("prompt 1");
    });

    it("waits for the message list to land its rows before reading", async () => {
      messages.loadedRevision = null;
      messages.loading = true;
      mocks.fetchSessionInputOutline.mockResolvedValue({
        items: makeItems(1),
        count: 1,
      });
      mountOutline();
      await flush();

      expect(mocks.fetchSessionInputOutline).not.toHaveBeenCalled();
      expect(document.body.textContent).toContain(
        m.session_input_outline_loading(),
      );

      messages.loadedRevision = "1";
      messages.loading = false;
      await flush();

      expect(mocks.fetchSessionInputOutline).toHaveBeenCalledTimes(1);
      expect(document.body.textContent).toContain("prompt 0");
    });

    it("does not read again when another session's transcript moves", async () => {
      messages.sessionId = "other";
      mocks.fetchSessionInputOutline.mockResolvedValue({
        items: makeItems(1),
        count: 1,
      });
      mountOutline();
      await flush();

      messages.loadedRevision = "2";
      await flush();

      expect(mocks.fetchSessionInputOutline).toHaveBeenCalledTimes(1);
    });

    it("keeps the inputs on screen when a re-read fails", async () => {
      mocks.fetchSessionInputOutline.mockResolvedValueOnce({
        items: makeItems(1),
        count: 1,
      });
      mountOutline();
      await flush();

      mocks.fetchSessionInputOutline.mockRejectedValueOnce(new Error("boom"));
      messages.loadedRevision = "2";
      await flush();

      expect(mocks.fetchSessionInputOutline).toHaveBeenCalledTimes(2);
      expect(document.body.textContent).toContain("prompt 0");
      expect(document.body.textContent).not.toContain(
        m.session_input_outline_error(),
      );
    });
  });

  describe("height", () => {
    // Stands in for the vitals panel the outline renders into.
    let panel: HTMLElement;

    beforeEach(() => {
      mocks.fetchSessionInputOutline.mockResolvedValue({
        items: makeItems(3),
        count: 3,
      });
      panel = document.createElement("div");
      document.body.appendChild(panel);
    });

    async function mountInPanel() {
      component = mount(SessionInputOutline, {
        target: panel,
        props: { sessionId: "sess-1" },
      });
      await flush();
    }

    it("limits the outline to the stored height", async () => {
      ui.setSessionInputOutlineHeight(360);

      await mountInPanel();

      expect(getSection().style.maxHeight).toBe("360px");
      expect(getResizeHandle()?.getAttribute("aria-valuenow")).toBe(
        "360",
      );
    });

    it("grows a short outline from its rendered height when dragged down", async () => {
      await mountInPanel();
      mockRenderedHeight(getSection(), 150);

      await dragHandle(400, 460);

      expect(ui.sessionInputOutlineHeight).toBe(210);
      expect(getSection().style.maxHeight).toBe("210px");
    });

    it("shrinks from arrow keys and stops at the minimum", async () => {
      await mountInPanel();
      mockRenderedHeight(getSection(), 240);

      await pressKey("ArrowUp");
      expect(ui.sessionInputOutlineHeight).toBe(216);

      await dragHandle(400, 0);
      expect(ui.sessionInputOutlineHeight).toBe(96);
      expect(getSection().style.maxHeight).toBe("96px");
    });

    it("keeps room for the rest of the vitals panel", async () => {
      mockPanelHeight(panel, 500);
      await mountInPanel();
      mockRenderedHeight(getSection(), 240);

      await dragHandle(400, 700);

      // A 500px panel keeps 160px for its title bar, the handle, and the
      // next section.
      expect(ui.sessionInputOutlineHeight).toBe(340);
      expect(getSection().style.maxHeight).toBe("340px");
      expect(getResizeHandle()?.getAttribute("aria-valuemax")).toBe(
        "340",
      );
    });

    it("fits a taller stored height to a short panel without forgetting it", async () => {
      ui.setSessionInputOutlineHeight(600);
      mockPanelHeight(panel, 500);

      await mountInPanel();
      expect(getSection().style.maxHeight).toBe("340px");

      mockRenderedHeight(getSection(), 340);
      await dragHandle(400, 480);

      expect(getSection().style.maxHeight).toBe("340px");
      expect(ui.sessionInputOutlineHeight).toBe(600);
    });
  });

  describe("active item scrolling", () => {
    const ITEM_HEIGHT = 30;
    const LIST_HEIGHT = 120;

    // Lays items out top to bottom at ITEM_HEIGHT each inside a list that
    // shows LIST_HEIGHT pixels.
    beforeEach(() => {
      vi.spyOn(HTMLElement.prototype, "offsetTop", "get").mockImplementation(
        function (this: HTMLElement) {
          if (!this.classList.contains("outline-item")) return 0;
          const items = Array.from(this.parentElement?.children ?? []);
          return items.indexOf(this) * ITEM_HEIGHT;
        },
      );
      vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(
        function (this: HTMLElement) {
          return this.classList.contains("outline-item") ? ITEM_HEIGHT : 0;
        },
      );
      vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(
        function (this: HTMLElement) {
          return this.classList.contains("outline-list") ? LIST_HEIGHT : 0;
        },
      );
      mocks.fetchSessionInputOutline.mockResolvedValue({
        items: makeItems(12),
        count: 12,
      });
    });

    function getList() {
      const list = document.querySelector<HTMLElement>(".outline-list");
      expect(list).not.toBeNull();
      return list!;
    }

    async function mountOutline() {
      component = mount(SessionInputOutline, {
        target: document.body,
        props: { sessionId: "sess-1" },
      });
      await flush();
      await tick();
    }

    it("centers a selected input that loads below the visible items", async () => {
      // Item 9 has ordinal 18.
      ui.selectedOrdinal = 18;

      await mountOutline();

      // Item 9 spans 270-300px; centering it in a 120px list puts the top
      // of the view at 270 - (120 - 30) / 2.
      expect(getList().scrollTop).toBe(225);
    });

    it("scrolls to an input selected after the outline loads", async () => {
      await mountOutline();
      expect(getList().scrollTop).toBe(0);

      // Item 6 has ordinal 12 and spans 180-210px.
      ui.selectedOrdinal = 12;
      await flush();

      expect(getList().scrollTop).toBe(135);
    });

    it("leaves the list where the reader scrolled it when a re-read adds inputs", async () => {
      messages.sessionId = "sess-1";
      messages.loadedRevision = "1";
      ui.selectedOrdinal = 18;
      await mountOutline();
      const list = getList();
      expect(list.scrollTop).toBe(225);
      list.scrollTop = 0;

      mocks.fetchSessionInputOutline.mockResolvedValue({
        items: makeItems(13),
        count: 13,
      });
      messages.loadedRevision = "2";
      await flush();
      await tick();

      expect(document.body.textContent).toContain("prompt 12");
      expect(list.scrollTop).toBe(0);
    });

    it("leaves the list in place when the selected input is visible", async () => {
      // Item 2 has ordinal 4 and spans 60-90px.
      ui.selectedOrdinal = 4;

      await mountOutline();

      expect(getList().scrollTop).toBe(0);
    });
  });
});

describe("SessionInputOutline in a fork", () => {
  let component: ReturnType<typeof mount> | undefined;

  // A fork's outline as the server builds it with fork context: the
  // parent's inputs before the fork carry ordinals below -1, the fork's
  // own inputs keep theirs.
  const inherited = [
    { ordinal: -345, preview: "/model", is_shell: false },
    { ordinal: -344, preview: "parent first prompt", is_shell: false },
    { ordinal: -62, preview: "/compact", is_shell: false },
  ];
  const own = [
    { ordinal: 1, preview: "fork first prompt", is_shell: false },
    { ordinal: 3, preview: "fork second prompt", is_shell: false },
    { ordinal: 47, preview: "git status", is_shell: true },
    { ordinal: 51, preview: "fork last prompt", is_shell: false },
  ];

  beforeEach(() => {
    mocks.fetchSessionInputOutline.mockReset();
    mocks.fetchSessionInputOutline.mockResolvedValue({
      items: [...inherited, ...own],
      count: inherited.length + own.length,
    });
    ui.selectedOrdinal = null;
    ui.pendingScrollOrdinal = null;
    ui.followLatest = true;
  });

  afterEach(() => {
    if (component) {
      unmount(component);
      component = undefined;
    }
    messages.clear();
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  async function mountFork(parentSessionId: string | null = "d1d1d1d1-0000-4000-8000-000000000021") {
    component = mount(SessionInputOutline, {
      target: document.body,
      props: { sessionId: "fork-1", parentSessionId },
    });
    await flush();
    await tick();
  }

  function group() {
    return document.querySelector<HTMLButtonElement>(".outline-group");
  }

  function itemPreviews() {
    return Array.from(
      document.querySelectorAll<HTMLElement>(".outline-item .outline-preview"),
    ).map((el) => el.textContent?.trim());
  }

  function headerCount() {
    return document
      .querySelector(".outline-header .outline-count")
      ?.textContent?.trim();
  }

  it("keeps the inherited inputs in a collapsed group and counts only its own", async () => {
    await mountFork();

    expect(group()).not.toBeNull();
    expect(group()!.getAttribute("aria-expanded")).toBe("false");
    expect(group()!.textContent).toContain(
      m.session_input_outline_inherited_from({ parent: "d1d1d1d1" }),
    );
    expect(group()!.querySelector(".outline-count")?.textContent?.trim()).toBe("3");
    expect(itemPreviews()).toEqual(own.map((item) => item.preview));
    expect(headerCount()).toBe("4");
  });

  it("names no parent when the fork's parent is unknown", async () => {
    await mountFork(null);

    expect(group()!.textContent?.trim()).toContain(
      m.session_input_outline_inherited(),
    );
    expect(group()!.textContent).not.toContain("(");
  });

  it("shows the inherited inputs above its own when opened, and jumps to them", async () => {
    await mountFork();

    group()!.click();
    await tick();

    expect(group()!.getAttribute("aria-expanded")).toBe("true");
    expect(itemPreviews()).toEqual([
      ...inherited.map((item) => item.preview),
      ...own.map((item) => item.preview),
    ]);
    const parentPrompt = Array.from(
      document.querySelectorAll<HTMLButtonElement>(".outline-item"),
    ).find((el) => el.textContent?.includes("parent first prompt"));
    expect(parentPrompt?.classList.contains("inherited")).toBe(true);

    parentPrompt!.click();
    await tick();

    expect(ui.selectedOrdinal).toBe(-344);
    expect(ui.pendingScrollOrdinal).toBe(-344);
    expect(headerCount()).toBe("4");
  });

  it("indents the opened inherited inputs and ties each to the group with a tree line", async () => {
    await mountFork();

    group()!.click();
    await tick();

    const items = Array.from(document.querySelectorAll<HTMLElement>(".outline-item"));
    const inheritedRows = items
      .filter((el) => el.classList.contains("inherited"))
      .map((el) => el.parentElement!);
    expect(inheritedRows).toHaveLength(inherited.length);
    // Each inherited input sits one level in, in a row that draws an elbow
    // from the group's line; the line ends at the last one.
    for (const [i, row] of inheritedRows.entries()) {
      expect(row.classList.contains("outline-branch")).toBe(true);
      expect(row.querySelectorAll(".tree-guide.elbow")).toHaveLength(1);
      const rail = row.querySelector(".tree-guide.rail");
      expect(rail?.classList.contains("end")).toBe(i === inheritedRows.length - 1);
    }
    // The fork's own inputs stay at the top level with no lines.
    const list = document.querySelector(".outline-list");
    for (const el of items.filter((el) => !el.classList.contains("inherited"))) {
      expect(el.parentElement).toBe(list);
    }
    expect(document.querySelectorAll(".tree-guide")).toHaveLength(inherited.length * 2);
  });

  it("draws no tree lines while the group is collapsed", async () => {
    await mountFork();

    expect(document.querySelectorAll(".tree-guide")).toHaveLength(0);
  });

  it("scrolls a selected inherited input into view by its row's place in the list", async () => {
    // Lay out the group at 0-24px and each inherited row 30px tall below
    // it. A row positions its tree lines, so the input inside it measures
    // its offset from the row, not from the list.
    vi.spyOn(HTMLElement.prototype, "offsetTop", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this.classList.contains("outline-branch")) {
        const rows = Array.from(
          this.parentElement?.querySelectorAll(":scope > .outline-branch") ?? [],
        );
        return 24 + rows.indexOf(this) * 30;
      }
      return this.classList.contains("outline-item") ? 2 : 0;
    });
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this.classList.contains("outline-branch")) return 30;
      return this.classList.contains("outline-item") ? 26 : 0;
    });
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.classList.contains("outline-list") ? 60 : 0;
    });
    ui.selectedOrdinal = -62;

    await mountFork();

    // The third inherited row spans 84-114px; centering it in a 60px list
    // puts the top of the view at 84 - (60 - 30) / 2.
    const list = document.querySelector<HTMLElement>(".outline-list")!;
    expect(list.scrollTop).toBe(69);
  });

  it("opens the group when an inherited input is selected", async () => {
    ui.selectedOrdinal = -62;
    await mountFork();

    expect(group()!.getAttribute("aria-expanded")).toBe("true");
    const active = document.querySelector(".outline-item.active");
    expect(active?.textContent).toContain("/compact");
  });

  it("stays collapsed after the reader closes it until another inherited input is selected", async () => {
    ui.selectedOrdinal = -62;
    await mountFork();

    group()!.click();
    await flush();
    expect(group()!.getAttribute("aria-expanded")).toBe("false");

    ui.selectedOrdinal = 3;
    await flush();
    expect(group()!.getAttribute("aria-expanded")).toBe("false");

    ui.selectedOrdinal = -345;
    await flush();
    expect(group()!.getAttribute("aria-expanded")).toBe("true");
  });

  it("lists a session without inherited inputs as before", async () => {
    mocks.fetchSessionInputOutline.mockResolvedValue({
      items: own,
      count: own.length,
    });
    await mountFork(null);

    expect(group()).toBeNull();
    expect(itemPreviews()).toEqual(own.map((item) => item.preview));
    expect(headerCount()).toBe("4");
  });
});
