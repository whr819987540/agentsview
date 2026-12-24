import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { loadAssetImages, renderMarkdown } from "./markdown.js";
import {
  handleMarkdownSelectionCopy,
  registerMarkdownSelectionCopy,
  selectionToMarkdown,
} from "./selection-markdown.js";

function selectRange(range: Range): Selection {
  const selection = window.getSelection();
  if (!selection) throw new Error("window.getSelection() unavailable");
  selection.removeAllRanges();
  selection.addRange(range);
  return selection;
}

function selectElementContents(el: Node): Selection {
  const range = document.createRange();
  range.selectNodeContents(el);
  return selectRange(range);
}

function findText(root: Node, text: string): Node {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    if (walker.currentNode.textContent === text) return walker.currentNode;
  }
  throw new Error(`no text node ${JSON.stringify(text)}`);
}

function createFakeClipboardEvent(target: EventTarget): {
  event: ClipboardEvent;
  data: Map<string, string>;
  preventDefault: ReturnType<typeof vi.fn>;
} {
  const data = new Map<string, string>();
  const preventDefault = vi.fn();
  const event = new Event("copy", { bubbles: true, cancelable: true }) as ClipboardEvent;
  Object.defineProperty(event, "clipboardData", {
    value: {
      setData: (type: string, value: string) => {
        data.set(type, value);
      },
      getData: (type: string) => data.get(type) ?? "",
    },
  });
  Object.defineProperty(event, "preventDefault", { value: preventDefault });
  Object.defineProperty(event, "target", { value: target });
  return { event, data, preventDefault };
}

describe("selection-markdown", () => {
  afterEach(() => {
    window.getSelection()?.removeAllRanges();
    document.body.innerHTML = "";
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("restores headings, tables with alignment, bold, inline code, and links from rendered markdown", () => {
    const source = [
      "### Summary",
      "",
      "| Arm | Mode | tok/s | Notes |",
      "|---|---|---:|---|",
      "| `arm_a` | **auto** (`spin=200`) | 82.97 | See [report.md](https://example.com/report.md) |",
      "| `arm_b` | `off` | 82.36 | a \\| b |",
      "",
      "Follow-up paragraph with *italic* and ~~old~~ text.",
    ].join("\n");

    const container = document.createElement("div");
    container.className = "text-content markdown";
    container.innerHTML = renderMarkdown(source);
    document.body.appendChild(container);

    const result = selectionToMarkdown(selectElementContents(container));
    expect(result).not.toBeNull();
    expect(result!.markdown).toBe(
      [
        "### Summary",
        "",
        "| Arm | Mode | tok/s | Notes |",
        "|---|---|---:|---|",
        "| `arm_a` | **auto** (`spin=200`) | 82.97 | See [report.md](https://example.com/report.md) |",
        "| `arm_b` | `off` | 82.36 | a \\| b |",
        "",
        "Follow-up paragraph with *italic* and ~~old~~ text.",
      ].join("\n"),
    );
  });

  it("copies a file link shown as code as the link it came from", () => {
    const source =
      "See [tip.py](/home/me/app/tip.py:12), [notes](docs/notes.md), and [web](https://example.com/).";
    const container = document.createElement("div");
    container.className = "text-content markdown";
    container.innerHTML = renderMarkdown(source, { fileLinksAsText: true });
    document.body.appendChild(container);
    expect(container.querySelectorAll("a")).toHaveLength(1);

    expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(source);
  });

  it("formats partial tbody row selections as Markdown pipe rows without fabricating headers", () => {
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(
      [
        "| Arm | p50 |",
        "|---|---:|",
        "| `arm_1` | 16.8 |",
        "| `arm_2` | 17.0 |",
        "| `arm_3` | 27.0 |",
      ].join("\n"),
    );
    document.body.appendChild(container);

    const rows = container.querySelectorAll("tbody tr");
    expect(rows).toHaveLength(3);
    const range = document.createRange();
    range.setStartBefore(rows[0]!);
    range.setEndAfter(rows[1]!);

    const result = selectionToMarkdown(selectRange(range));
    expect(result?.markdown).toBe("| `arm_1` | 16.8 |\n| `arm_2` | 17.0 |");
  });

  it("formats multi-cell selections inside a single table row as a pipe row, but keeps single-cell inline text unwrapped", () => {
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(
      "| Arm | Mode | p50 |\n|---|---|---:|\n| `arm_1` | **auto** | 16.8 |",
    );
    document.body.appendChild(container);

    const cells = container.querySelectorAll("tbody tr td");
    const multiRange = document.createRange();
    multiRange.setStartBefore(cells[0]!);
    multiRange.setEndAfter(cells[1]!);
    expect(selectionToMarkdown(selectRange(multiRange))?.markdown).toBe("| `arm_1` | **auto** |");

    const singleRange = document.createRange();
    singleRange.selectNodeContents(cells[1]!);
    expect(selectionToMarkdown(selectRange(singleRange))?.markdown).toBe("**auto**");
  });

  it("restores nested lists, ordered list start offsets, task lists, blockquotes, and horizontal rules", () => {
    const source = [
      "> Quoted note",
      "",
      "---",
      "",
      "1. First item",
      "2. Second item",
      "   - Nested bullet",
      "   - [x] Done task",
      "3. Third item",
    ].join("\n");

    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(source);
    document.body.appendChild(container);

    expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(
      [
        "> Quoted note",
        "",
        "---",
        "",
        "1. First item",
        "2. Second item",
        "   - Nested bullet",
        "   - [x] Done task",
        "3. Third item",
      ].join("\n"),
    );

    // Selecting only items 2 and 3 inside <ol> keeps numbering at 2. and 3.
    const items = container.querySelectorAll("ol > li");
    const range = document.createRange();
    range.setStartBefore(items[1]!);
    range.setEndAfter(items[2]!);
    expect(selectionToMarkdown(selectRange(range))?.markdown).toBe(
      ["2. Second item", "   - Nested bullet", "   - [x] Done task", "3. Third item"].join("\n"),
    );
  });

  it.each([
    {
      name: "a list nested under a two-digit marker",
      source: ["9. Ninth", "10. Tenth", "    - Nested", "      1. Deeper", "11. Last"],
    },
    {
      name: "a task item with a second paragraph",
      source: ["- [ ] Do the thing", "", "  Details here", "- [x] Other"],
    },
    {
      name: "a task item with a nested list",
      source: ["- [ ] Parent", "  - [x] Child", "- [ ] Next"],
    },
    {
      name: "a numbered item with a fenced code block",
      source: [
        "1. Run this",
        "",
        "   ```sh",
        "   make test",
        "",
        "   make lint",
        "   ```",
        "2. Done",
      ],
    },
  ])("copies $name so that pasting it renders the same", ({ source }) => {
    const markdown = source.join("\n");
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(markdown);
    document.body.appendChild(container);

    const copied = selectionToMarkdown(selectElementContents(container))?.markdown ?? "";

    expect(copied).toBe(markdown);
    expect(renderMarkdown(copied)).toBe(renderMarkdown(markdown));
  });

  describe("selections that start partway through a block", () => {
    const table = [
      "| Arm | p50 | p99 |",
      "|---|---:|---:|",
      "| `arm_1` | 16.8 | 20 |",
      "| `arm_2` | 17.0 | 21 |",
    ];

    it.each([
      {
        name: "ordered list numbers when the selection leaves the list",
        source: ["1. alpha", "2. beta", "3. gamma", "4. delta", "", "After the list"],
        from: "gamma",
        to: "After the list",
        expected: ["3. gamma", "4. delta", "", "After the list"],
      },
      {
        name: "numbers that follow a list's own start",
        source: ["9. ninth", "10. tenth", "11. eleventh", "", "After the list"],
        from: "tenth",
        to: "After the list",
        expected: ["10. tenth", "11. eleventh", "", "After the list"],
      },
      {
        name: "numbers of an ordered list nested in a bullet list",
        source: ["- top", "  1. one", "  2. two", "  3. three", "- next"],
        from: "two",
        to: "next",
        expected: ["- 2. two", "  3. three", "- next"],
      },
      {
        name: "numbers at every level of nested ordered lists",
        source: ["1. a", "2. b", "   1. x", "   2. y", "3. c", "", "After the list"],
        from: "y",
        to: "After the list",
        expected: ["2. 2. y", "3. c", "", "After the list"],
      },
      {
        name: "table columns when the selection starts mid-row",
        source: table,
        from: "16.8",
        to: "21",
        expected: ["|  | 16.8 | 20 |", "| `arm_2` | 17.0 | 21 |"],
      },
      {
        name: "table columns when the selection starts mid-row and leaves the table",
        source: [...table, "", "After the table"],
        from: "21",
        to: "After the table",
        expected: ["|  |  | 21 |", "", "After the table"],
      },
      {
        name: "table columns and alignment when the selection starts mid-header",
        source: table,
        from: "p99",
        to: "17.0",
        expected: [
          "|  |  | p99 |",
          "|---|---:|---:|",
          "| `arm_1` | 16.8 | 20 |",
          "| `arm_2` | 17.0 |  |",
        ],
      },
    ])("keeps $name", ({ source, from, to, expected }) => {
      const container = document.createElement("div");
      container.className = "markdown";
      container.innerHTML = renderMarkdown(source.join("\n"));
      document.body.appendChild(container);

      const range = document.createRange();
      range.setStart(findText(container, from), 0);
      range.setEnd(findText(container, to), to.length);

      expect(selectionToMarkdown(selectRange(range))?.markdown).toBe(expected.join("\n"));
    });
  });

  it("keeps lists and tables inside a details block", () => {
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(
      [
        "<details>",
        "<summary>Logs</summary>",
        "",
        "- one",
        "- two",
        "",
        "| a | b |",
        "|---|---|",
        "| 1 | 2 |",
        "",
        "</details>",
        "",
        "after",
      ].join("\n"),
    );
    document.body.appendChild(container);

    expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(
      ["Logs", "", "- one", "- two", "", "| a | b |", "|---|---|", "| 1 | 2 |", "", "after"].join(
        "\n",
      ),
    );
  });

  it("copies tags a message shows as text the way they were written", () => {
    const source =
      "Why does <textarea> hide **this**?\n\nUse <script>a*b*c</script> and `<title>` here.";
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(source);
    document.body.appendChild(container);

    expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(source);
  });

  it("copies an asset image as the reference it was written with", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("image", { status: 200 })));
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:http://127.0.0.1/1234");
    vi.spyOn(URL, "revokeObjectURL").mockReturnValue();
    const source = "Before ![shot](asset://abc%20d.png) and ![web](https://example.com/a.png)";
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown(source);
    document.body.appendChild(container);
    const copied = () => selectionToMarkdown(selectElementContents(container))?.markdown;

    expect(copied()).toBe(source);

    const loader = loadAssetImages(container);
    try {
      const image = container.querySelector("img")!;
      await vi.waitFor(() => expect(image.src).toBe("blob:http://127.0.0.1/1234"));
      expect(copied()).toBe(source);
    } finally {
      loader.destroy();
    }
  });

  it("copies the notice, not a reference, for an asset image that is gone", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("", { status: 404 })));
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML = renderMarkdown("Before ![shot](asset://gone.png) after");
    document.body.appendChild(container);
    const loader = loadAssetImages(container);
    try {
      await vi.waitFor(() =>
        expect(container.querySelector("img")!.alt).toBe("[image unavailable]"),
      );
      expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(
        "Before [image unavailable] after",
      );
    } finally {
      loader.destroy();
    }
  });

  it("restores fenced code blocks across message-body prose and CodeBlock components while stripping UI chrome and search marks", () => {
    const body = document.createElement("div");
    body.className = "message-body";
    body.innerHTML = `
      <div class="text-content markdown">
        <p>Run <mark class="search-hit">this</mark> script:</p>
      </div>
      <div data-code-block data-language="python">
        <button class="code-copy kit-copy-btn">Copy</button>
        <div class="code-header">
          <button class="code-toggle"><span class="code-lang">python</span></button>
        </div>
        <pre class="code-content"><code><span class="line">x = 1</span>\n<span class="line">print(x)</span></code></pre>
      </div>
      <div class="text-content markdown">
        <p>Done.</p>
      </div>
    `;
    document.body.appendChild(body);

    expect(selectionToMarkdown(selectElementContents(body))?.markdown).toBe(
      ["Run this script:", "", "```python", "x = 1", "print(x)", "```", "", "Done."].join("\n"),
    );
  });

  it("uses longer backtick fences when inline or fenced code contains backticks", () => {
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML =
      '<p>Use <code>`foo`</code> inline.</p><pre><code class="language-md">```js\nhi()\n```</code></pre>';
    document.body.appendChild(container);

    expect(selectionToMarkdown(selectElementContents(container))?.markdown).toBe(
      ["Use `` `foo` `` inline.", "", "````md", "```js", "hi()", "```", "````"].join("\n"),
    );
  });

  it("leaves selections strictly inside inline code or pre blocks to native plain-text copy", () => {
    const container = document.createElement("div");
    container.className = "markdown";
    container.innerHTML =
      '<p>Run <code>make test</code></p><pre><code class="language-sh">echo hello\necho world</code></pre>';
    document.body.appendChild(container);

    const inlineCode = container.querySelector("p > code")!;
    expect(selectionToMarkdown(selectElementContents(inlineCode))).toBeNull();

    const preCode = container.querySelector("pre > code")!;
    expect(selectionToMarkdown(selectElementContents(preCode))).toBeNull();
  });

  it("ignores non-markdown UI tables and editable inputs", () => {
    const uiTable = document.createElement("table");
    uiTable.innerHTML =
      "<thead><tr><th>Session</th></tr></thead><tbody><tr><td>abc</td></tr></tbody>";
    document.body.appendChild(uiTable);
    expect(selectionToMarkdown(selectElementContents(uiTable))).toBeNull();

    const editable = document.createElement("div");
    editable.className = "markdown";
    editable.setAttribute("contenteditable", "true");
    editable.innerHTML = "<p><strong>editable</strong></p>";
    document.body.appendChild(editable);
    expect(selectionToMarkdown(selectElementContents(editable))).toBeNull();
  });

  it("writes Markdown to text/plain and preserves text/html on copy events", () => {
    const container = document.createElement("div");
    container.className = "markdown-body";
    container.innerHTML = renderMarkdown("## Title\n\n- **one**\n- `two`");
    document.body.appendChild(container);

    selectElementContents(container);
    const cleanup = registerMarkdownSelectionCopy(document);
    try {
      const { event, data, preventDefault } = createFakeClipboardEvent(container);
      handleMarkdownSelectionCopy(event);

      expect(preventDefault).toHaveBeenCalledOnce();
      expect(data.get("text/plain")).toBe("## Title\n\n- **one**\n- `two`");
      expect(data.get("text/html")).toContain("<h2>Title</h2>");
    } finally {
      cleanup();
    }
  });
});
