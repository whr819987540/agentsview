import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { renderMarkdown } from "./markdown.js";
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
