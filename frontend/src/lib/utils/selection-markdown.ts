import { assetImageURL } from "./markdown.js";

const MARKDOWN_ROOT_SELECTOR = ".markdown, .markdown-body, .formatted-output";
const CODE_BLOCK_SELECTOR = "[data-code-block]";
const EDITABLE_SELECTOR = "input, textarea, [contenteditable=''], [contenteditable='true']";
const IGNORED_SELECTOR =
  "button, .kit-copy-btn, .code-copy, .code-header, .skill-header, .thinking-header, .tool-header, svg, script, style";

function nearestElement(node: Node | null): Element | null {
  if (!node) return null;
  return node.nodeType === Node.ELEMENT_NODE ? (node as Element) : node.parentElement;
}

function isEditableNode(node: Node | null): boolean {
  const el = nearestElement(node);
  if (!el) return false;
  if (el.closest(EDITABLE_SELECTOR)) return true;
  return el instanceof HTMLElement && el.isContentEditable;
}

function normalizeInlineSpaces(text: string): string {
  return text.replace(/\r\n?/g, "\n").replace(/[ \t\n\f\r]+/g, " ");
}

function wrapInline(delimiter: string, content: string): string {
  if (!content.trim()) return content;
  const leading = /^\s*/.exec(content)?.[0] ?? "";
  const trailing = /\s*$/.exec(content)?.[0] ?? "";
  const core = content.slice(leading.length, content.length - trailing.length);
  return `${leading}${delimiter}${core}${delimiter}${trailing}`;
}

function formatInlineCode(text: string): string {
  if (text.length === 0) return "";
  let maxRun = 0;
  for (const match of text.matchAll(/`+/g)) {
    if (match[0].length > maxRun) maxRun = match[0].length;
  }
  const fence = "`".repeat(maxRun + 1);
  const needsPadding =
    text.startsWith("`") ||
    text.endsWith("`") ||
    (text.startsWith(" ") && text.endsWith(" ") && text.trim().length > 0);
  return needsPadding ? `${fence} ${text} ${fence}` : `${fence}${text}${fence}`;
}

function formatFencedCode(code: string, language: string): string {
  const normalized = code.replace(/\r\n?/g, "\n").replace(/\n$/, "");
  let maxRun = 2;
  for (const match of normalized.matchAll(/`{3,}/g)) {
    if (match[0].length > maxRun) maxRun = match[0].length;
  }
  const fence = "`".repeat(maxRun + 1);
  const lang = language.trim();
  return `${fence}${lang}\n${normalized}\n${fence}`;
}

function extractCodeLanguage(el: Element): string {
  if (el.hasAttribute("data-code-block")) {
    const dataLang = el.getAttribute("data-language")?.trim();
    if (dataLang !== undefined) return dataLang;
  }
  const codeEl = el.tagName === "CODE" ? el : el.querySelector("code");
  if (codeEl) {
    const match = /\blanguage-([^\s]+)/.exec(codeEl.className);
    if (match?.[1]) return match[1];
  }
  return "";
}

function alignmentSeparator(cell: Element): string {
  const styleAlign = cell instanceof HTMLElement ? cell.style.textAlign : "";
  const attrAlign = cell.getAttribute("align") ?? "";
  const align = (styleAlign || attrAlign).trim().toLowerCase();
  if (align === "right") return "---:";
  if (align === "center") return ":---:";
  if (align === "left") return ":---";
  return "---";
}

function serializeTableCell(cell: Element): string {
  const parts: string[] = [];
  for (const child of Array.from(cell.childNodes)) {
    parts.push(serializeInlineNode(child));
  }
  return parts
    .join("")
    .replace(/\r\n?/g, "\n")
    .replace(/\s*\n\s*/g, " ")
    .replace(/[ \t]+/g, " ")
    .trim()
    .replace(/\|/g, "\\|");
}

function serializeTableRow(cells: Element[], colCount: number): string {
  const rendered = cells.map((cell) => serializeTableCell(cell));
  while (rendered.length < colCount) rendered.push("");
  return `| ${rendered.join(" | ")} |`;
}

function serializeTable(table: Element): string {
  const rowElements = Array.from(table.querySelectorAll("tr")).filter(
    (tr) => tr.closest("table") === table,
  );
  if (rowElements.length === 0) return "";

  const rows = rowElements
    .map((tr) => ({
      inThead: tr.parentElement?.tagName === "THEAD",
      cells: Array.from(tr.children).filter(
        (child) => child.tagName === "TH" || child.tagName === "TD",
      ),
    }))
    .filter((row) => row.cells.length > 0);
  if (rows.length === 0) return "";

  const colCount = Math.max(...rows.map((r) => r.cells.length));
  const lines: string[] = [];
  const firstRow = rows[0]!;
  const hasHeader = firstRow.inThead || firstRow.cells.every((cell) => cell.tagName === "TH");

  lines.push(serializeTableRow(firstRow.cells, colCount));
  if (hasHeader) {
    const seps = Array.from({ length: colCount }, (_, idx) => {
      const cell = firstRow.cells[idx];
      return cell ? alignmentSeparator(cell) : "---";
    });
    lines.push(`|${seps.join("|")}|`);
  }
  for (let i = 1; i < rows.length; i++) {
    lines.push(serializeTableRow(rows[i]!.cells, colCount));
  }
  return lines.join("\n");
}

function formatLink(label: string, href: string): string {
  const trimmed = label.trim();
  return !trimmed || trimmed === href ? href : `[${trimmed}](${href})`;
}

function serializeInlineNode(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) {
    return normalizeInlineSpaces(node.textContent ?? "");
  }
  if (node.nodeType !== Node.ELEMENT_NODE) return "";

  const el = node as Element;
  if (el.matches(IGNORED_SELECTOR)) return "";

  const tag = el.tagName;
  if (tag === "BR") return "\n";
  if (tag === "CODE") {
    return formatInlineCode(el.textContent ?? "");
  }
  if (tag === "IMG") {
    const src = el.getAttribute("src")?.trim() ?? "";
    const alt = el.getAttribute("alt") ?? "";
    return src ? `![${alt}](${assetImageURL(el) ?? src})` : alt;
  }

  // A link that names a file renders as code plus its path; copy the link.
  const fileLink = el.getAttribute("data-file-link");
  if (fileLink !== null) {
    const label = Array.from(el.childNodes)
      .filter((child) => !(child instanceof Element && child.matches(".file-link-target")))
      .map((child) => child.textContent ?? "")
      .join("");
    return formatLink(label, fileLink);
  }

  const inner = Array.from(el.childNodes)
    .map((child) => serializeInlineNode(child))
    .join("");

  switch (tag) {
    case "STRONG":
    case "B":
      return wrapInline("**", inner);
    case "EM":
    case "I":
      return wrapInline("*", inner);
    case "DEL":
    case "S":
    case "STRIKE":
      return wrapInline("~~", inner);
    case "A": {
      const href = el.getAttribute("href")?.trim() ?? "";
      return href ? formatLink(inner, href) : inner;
    }
    default:
      return inner;
  }
}

function isBlockElement(el: Element): boolean {
  if (el.hasAttribute("data-code-block")) return true;
  switch (el.tagName) {
    case "P":
    case "H1":
    case "H2":
    case "H3":
    case "H4":
    case "H5":
    case "H6":
    case "UL":
    case "OL":
    case "LI":
    case "BLOCKQUOTE":
    case "PRE":
    case "TABLE":
    case "THEAD":
    case "TBODY":
    case "TFOOT":
    case "TR":
    case "HR":
    case "DIV":
    case "ARTICLE":
    case "SECTION":
    case "DETAILS":
    case "SUMMARY":
      return true;
    default:
      return false;
  }
}

function extractTaskCheckbox(li: Element): { checked: boolean; input: HTMLInputElement } | null {
  const firstChild = li.firstElementChild;
  if (!firstChild) return null;
  if (firstChild.tagName === "INPUT" && firstChild.getAttribute("type") === "checkbox") {
    const input = firstChild as HTMLInputElement;
    return { checked: input.checked || input.hasAttribute("checked"), input };
  }
  if (firstChild.tagName === "P") {
    const nested = firstChild.firstElementChild;
    if (nested && nested.tagName === "INPUT" && nested.getAttribute("type") === "checkbox") {
      const input = nested as HTMLInputElement;
      return { checked: input.checked || input.hasAttribute("checked"), input };
    }
  }
  return null;
}

/**
 * Serialize one list item with its first line at column zero. Every later line
 * is indented to the column where the item's content starts, which CommonMark
 * requires for a nested list or a further block to stay inside the item. A task
 * checkbox is part of the content, so it does not widen that indent.
 */
function serializeListItem(li: Element, marker: string): string {
  const task = extractTaskCheckbox(li);
  const checkbox = task ? (task.checked ? "[x] " : "[ ] ") : "";
  const contIndent = " ".repeat(marker.length + 1);

  const inlineBuf: string[] = [];
  const blocks: { text: string; list: boolean }[] = [];

  const flushInline = () => {
    const text = inlineBuf.join("").trim();
    inlineBuf.length = 0;
    if (text) blocks.push({ text, list: false });
  };

  for (const child of Array.from(li.childNodes)) {
    if (child === task?.input) continue;
    if (child.nodeType === Node.ELEMENT_NODE) {
      const childEl = child as Element;
      if (childEl.matches(IGNORED_SELECTOR)) continue;
      if (childEl.tagName === "UL" || childEl.tagName === "OL") {
        flushInline();
        const nested = serializeList(childEl);
        if (nested) blocks.push({ text: nested, list: true });
        continue;
      }
      if (childEl.tagName === "P") {
        flushInline();
        const pParts: string[] = [];
        for (const pChild of Array.from(childEl.childNodes)) {
          if (pChild === task?.input) continue;
          pParts.push(serializeInlineNode(pChild));
        }
        const text = pParts.join("").trim();
        if (text) blocks.push({ text, list: false });
        continue;
      }
      if (isBlockElement(childEl)) {
        flushInline();
        const text = serializeBlockElement(childEl);
        if (text) blocks.push({ text, list: false });
        continue;
      }
    }
    inlineBuf.push(serializeInlineNode(child));
  }
  flushInline();

  if (blocks.length === 0) return "";

  // A nested list follows its parent's text directly; other blocks need a
  // blank line, or they would continue the paragraph above.
  const body = blocks
    .map((block, i) => (i === 0 ? "" : block.list ? "\n" : "\n\n") + block.text)
    .join("");
  return `${marker} ${checkbox}${body}`
    .split("\n")
    .map((line, i) => (i === 0 || !line ? line : contIndent + line))
    .join("\n");
}

function serializeList(list: Element): string {
  const ordered = list.tagName === "OL";
  let index = listStart(list);

  const items: string[] = [];
  for (const child of Array.from(list.children)) {
    if (child.tagName !== "LI") continue;
    const marker = ordered ? `${index}.` : "-";
    const item = serializeListItem(child, marker);
    if (item) items.push(item);
    index++;
  }
  return items.join("\n");
}

function serializeChildren(nodes: Node[]): string {
  const blocks: string[] = [];
  const inlineBuf: string[] = [];

  const flushInline = () => {
    const joined = inlineBuf.join("");
    inlineBuf.length = 0;
    const trimmed = joined
      .split("\n")
      .map((line) => line.trim())
      .join("\n")
      .trim();
    if (trimmed) blocks.push(trimmed);
  };

  for (const node of nodes) {
    if (node.nodeType === Node.ELEMENT_NODE) {
      const el = node as Element;
      if (el.matches(IGNORED_SELECTOR)) continue;
      if (isBlockElement(el)) {
        flushInline();
        const block = serializeBlockElement(el);
        if (block) blocks.push(block);
        continue;
      }
    }
    inlineBuf.push(serializeInlineNode(node));
  }
  flushInline();

  return blocks.join("\n\n");
}

function serializeBlockElement(el: Element): string {
  if (el.matches(IGNORED_SELECTOR)) return "";

  if (el.hasAttribute("data-code-block")) {
    const pre = el.querySelector("pre");
    if (!pre) return "";
    const code = pre.querySelector("code") ?? pre;
    return formatFencedCode(code.textContent ?? "", extractCodeLanguage(el));
  }

  const tag = el.tagName;
  if (/^H[1-6]$/.test(tag)) {
    const level = Number(tag[1]);
    const text = Array.from(el.childNodes)
      .map((child) => serializeInlineNode(child))
      .join("")
      .trim();
    return text ? `${"#".repeat(level)} ${text}` : "";
  }
  if (tag === "P") {
    return Array.from(el.childNodes)
      .map((child) => serializeInlineNode(child))
      .join("")
      .split("\n")
      .map((line) => line.trim())
      .join("\n")
      .trim();
  }
  if (tag === "HR") return "---";
  if (tag === "PRE") {
    const code = el.querySelector("code") ?? el;
    return formatFencedCode(code.textContent ?? "", extractCodeLanguage(el));
  }
  if (tag === "UL" || tag === "OL") {
    return serializeList(el);
  }
  if (tag === "BLOCKQUOTE") {
    const inner = serializeChildren(Array.from(el.childNodes));
    if (!inner) return "";
    return inner
      .split("\n")
      .map((line) => (line ? `> ${line}` : ">"))
      .join("\n");
  }
  if (tag === "TABLE") {
    return serializeTable(el);
  }
  return serializeChildren(Array.from(el.childNodes));
}

function listStart(list: Element): number {
  const start = Number.parseInt(list.getAttribute("start") ?? "1", 10);
  return Number.isFinite(start) ? start : 1;
}

/** The leading children of an element that end before the range starts. */
function childrenBefore(parent: Element, range: Range): Element[] {
  const children = Array.from(parent.children);
  const first = children.findIndex((child) => range.intersectsNode(child));
  return first < 0 ? children : children.slice(0, first);
}

function orderedListStartOffset(ol: Element, range: Range): number {
  const skipped = childrenBefore(ol, range).filter((child) => child.tagName === "LI");
  return listStart(ol) + skipped.length;
}

/**
 * Cloning a range cuts the elements it starts inside: a list loses its first
 * items and a table row its first cells. Number the cut lists from the first
 * selected item and put empty cells back in the cut row, so what is left keeps
 * its number and column. The range's common ancestor is not part of the clone;
 * normalizeFragmentForContext rebuilds it.
 */
function restoreCutStart(fragment: DocumentFragment, range: Range): void {
  const ancestor = nearestElement(range.commonAncestorContainer);
  const cut: Element[] = [];
  for (
    let el = nearestElement(range.startContainer);
    el && el !== ancestor;
    el = el.parentElement
  ) {
    cut.unshift(el);
  }

  // Each cut element's clone is the first child of the clone around it. Pair
  // them all up before adding any cells, which would become first children.
  let around: ParentNode = fragment;
  const pairs = cut.map((el) => {
    const clone: Element = around.firstElementChild!;
    around = clone;
    return { el, clone };
  });

  for (const { el, clone } of pairs) {
    if (el.tagName === "OL") {
      clone.setAttribute("start", String(orderedListStartOffset(el, range)));
    } else if (el.tagName === "TR") {
      // Shallow clones keep the alignment a header row's separator needs.
      clone.prepend(...childrenBefore(el, range).map((cell) => cell.cloneNode(false)));
    }
  }
}

function normalizeFragmentForContext(
  fragment: DocumentFragment,
  ancestor: Element,
  range: Range,
): { node: Node; singleRowCells?: Element[] } {
  const elementChildren = Array.from(fragment.children);

  if (ancestor.tagName === "TR") {
    const cells = elementChildren.filter(
      (child) => child.tagName === "TD" || child.tagName === "TH",
    );
    if (cells.length >= 2) {
      return { node: fragment, singleRowCells: cells };
    }
    return { node: fragment };
  }

  if (
    (ancestor.tagName === "TABLE" ||
      ancestor.tagName === "THEAD" ||
      ancestor.tagName === "TBODY" ||
      ancestor.tagName === "TFOOT") &&
    elementChildren.some(
      (child) =>
        child.tagName === "TR" ||
        child.tagName === "THEAD" ||
        child.tagName === "TBODY" ||
        child.tagName === "TFOOT",
    )
  ) {
    const table = ancestor.ownerDocument.createElement("table");
    if (ancestor.tagName === "THEAD") {
      const thead = ancestor.ownerDocument.createElement("thead");
      thead.appendChild(fragment);
      table.appendChild(thead);
    } else {
      table.appendChild(fragment);
    }
    return { node: table };
  }

  if (
    (ancestor.tagName === "UL" || ancestor.tagName === "OL") &&
    elementChildren.some((child) => child.tagName === "LI")
  ) {
    const list = ancestor.ownerDocument.createElement(ancestor.tagName.toLowerCase());
    if (ancestor.tagName === "OL") {
      list.setAttribute("start", String(orderedListStartOffset(ancestor, range)));
    }
    list.appendChild(fragment);
    return { node: list };
  }

  if (ancestor.tagName === "BLOCKQUOTE") {
    const quote = ancestor.ownerDocument.createElement("blockquote");
    quote.appendChild(fragment);
    return { node: quote };
  }

  return { node: fragment };
}

function isEligibleSelection(range: Range, fragment: DocumentFragment): Element | null {
  const ancestor = nearestElement(range.commonAncestorContainer);
  if (!ancestor) return null;
  if (isEditableNode(ancestor)) return null;
  // Purely inside a single inline <code> or <pre> block: keep native plain code copy.
  if (ancestor.closest("pre, code")) return null;
  if (ancestor.closest(MARKDOWN_ROOT_SELECTOR)) return ancestor;
  if (ancestor.closest(".message-body")) {
    const hasMarkdownContent =
      fragment.querySelector(`${MARKDOWN_ROOT_SELECTOR}, ${CODE_BLOCK_SELECTOR}`) !== null;
    if (hasMarkdownContent) return ancestor;
  }
  return null;
}

export interface MarkdownSelectionCopyResult {
  markdown: string;
  html: string;
}

/**
 * Convert the current browser Selection inside rendered Markdown into a
 * Markdown string plus its cloned HTML fragment, or null if the selection
 * should use native browser copy behavior.
 */
export function selectionToMarkdown(
  selection: Selection | null,
): MarkdownSelectionCopyResult | null {
  if (!selection || selection.rangeCount === 0 || selection.isCollapsed) return null;
  const range = selection.getRangeAt(0);
  if (range.collapsed) return null;

  const cloned = range.cloneContents();
  const ancestor = isEligibleSelection(range, cloned);
  if (!ancestor) return null;

  const htmlContainer = ancestor.ownerDocument.createElement("div");
  htmlContainer.appendChild(cloned.cloneNode(true));
  const html = htmlContainer.innerHTML;

  restoreCutStart(cloned, range);
  const { node, singleRowCells } = normalizeFragmentForContext(cloned, ancestor, range);
  let markdown: string;
  if (singleRowCells) {
    markdown = serializeTableRow(singleRowCells, singleRowCells.length);
  } else if (node.nodeType === Node.ELEMENT_NODE) {
    markdown = serializeBlockElement(node as Element);
  } else {
    markdown = serializeChildren(Array.from(node.childNodes));
  }

  markdown = markdown.trim();
  if (!markdown) return null;
  return { markdown, html };
}

/**
 * Copy-event listener that writes Markdown to text/plain (and preserves
 * text/html) when the user copies a selection inside rendered Markdown.
 */
export function handleMarkdownSelectionCopy(event: ClipboardEvent): void {
  if (!event.clipboardData) return;
  if (event.target instanceof Node && isEditableNode(event.target)) return;
  const doc = event.target instanceof Node ? (event.target.ownerDocument ?? document) : document;
  const selection = doc.getSelection();
  const result = selectionToMarkdown(selection);
  if (!result) return;

  event.clipboardData.setData("text/plain", result.markdown);
  if (result.html) {
    event.clipboardData.setData("text/html", result.html);
  }
  event.preventDefault();
}

export function registerMarkdownSelectionCopy(doc: Document): () => void {
  doc.addEventListener("copy", handleMarkdownSelectionCopy);
  return () => {
    doc.removeEventListener("copy", handleMarkdownSelectionCopy);
  };
}
