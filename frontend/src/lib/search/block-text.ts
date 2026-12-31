/** Collect the searchable text blocks rendered by one transcript message. */
import type { DbMessage as Message, DbToolCall as ToolCall } from "../api/generated/index.js";
import { detachedString, LRUCache } from "../utils/cache.js";
import { enrichSegments, parseMessageContent } from "../utils/content-parser.js";
import { renderMarkdown, type MarkdownRenderOptions } from "../utils/markdown.js";
import { delegationSubtype, isSystemMessage } from "../utils/messages.js";
import { displayToolResult } from "../utils/toolDisplay.js";
import { domText } from "./dom-text.js";
import { resolveToolInputText, toolMetaTags } from "./tool-input.js";

export { resolveToolInputText } from "./tool-input.js";

export type SearchBlockKind =
  | "text"
  | "system"
  | "thinking"
  | "code"
  | "skill"
  | "tool-meta"
  | "tool-input"
  | "tool-output"
  | "tool-history";

export interface SearchBlock {
  key: string;
  ordinal: number;
  kind: SearchBlockKind;
  text: string;
  label?: string;
}

function renderModeIndex(options: MarkdownRenderOptions): number {
  return (
    (options.renderUnknownXmlBlocksAsPreformatted ? 1 : 0) +
    (options.singleTildeStrikethrough ? 2 : 0)
  );
}

let messageBlocks = [
  new WeakMap<Message, SearchBlock[]>(),
  new WeakMap<Message, SearchBlock[]>(),
  new WeakMap<Message, SearchBlock[]>(),
  new WeakMap<Message, SearchBlock[]>(),
];
// Rendered plain text by source text, bounded by entry count and by about
// a million UTF-16 code units of source and text per render mode.
const TEXT_CACHE_MAX_UNITS = 1_000_000;
const textBudget = {
  maxSize: TEXT_CACHE_MAX_UNITS,
  sizeOf: (content: string, text: string) => content.length + text.length,
};
const markdownText = [
  new LRUCache<string, string>(500, textBudget),
  new LRUCache<string, string>(500, textBudget),
  new LRUCache<string, string>(500, textBudget),
  new LRUCache<string, string>(500, textBudget),
];

/**
 * Forget the search blocks built for the loaded messages. Find builds them
 * for every message it searches, with rendered and folded copies of their
 * text, so closing find releases them; anything that needs blocks again
 * rebuilds them on demand.
 */
export function releaseSearchBlocks(): void {
  messageBlocks = [new WeakMap(), new WeakMap(), new WeakMap(), new WeakMap()];
}

/** Keys are independent of filters, mount state, and search query. */
export function blockKey(ordinal: number, kind: SearchBlockKind, index: number | string): string {
  return `${ordinal}:${kind}:${index}`;
}

function renderedText(content: string, options: MarkdownRenderOptions): string {
  const cache = markdownText[renderModeIndex(options)]!;
  const cached = cache.get(content);
  if (cached !== undefined) return cached;
  // Text and skill blocks render file links as text, so index the same output.
  const html = renderMarkdown(content, { ...options, fileLinksAsText: true });
  const root = new DOMParser().parseFromString(html, "text/html");
  const text = domText(root.body);
  cache.set(detachedString(content), text);
  return text;
}

/**
 * Mirror MessageContent's segment-first, tool-call-second rendering order.
 * Message object identity is the version: SSE replacements invalidate this cache.
 * Inline subagent transcripts belong to another session and are not traversed.
 */
export function collectSearchBlocks(
  message: Message,
  options: MarkdownRenderOptions = {},
): SearchBlock[] {
  const cache = messageBlocks[renderModeIndex(options)]!;
  const cached = cache.get(message);
  if (cached) return cached;
  const blocks: SearchBlock[] = [];
  cache.set(message, blocks);
  if (message.is_compact_boundary) return blocks;
  if (message.is_system) {
    if (delegationSubtype(message) === "peer_message") {
      blocks.push({
        key: blockKey(message.ordinal, "system", 0),
        ordinal: message.ordinal,
        kind: "system",
        text: message.content,
      });
    }
    return blocks;
  }
  if (isSystemMessage(message)) return blocks;
  const segments = enrichSegments(parseMessageContent(message), message.tool_calls);
  const add = (kind: SearchBlockKind, index: number | string, text: string, label?: string) => {
    if (!text) return;
    blocks.push({
      key: blockKey(message.ordinal, kind, index),
      ordinal: message.ordinal,
      kind,
      text,
      label,
    });
  };
  segments.forEach((segment, index) => {
    if (segment.type === "tool" || segment.type === "xml-fold") return;
    const text =
      segment.type === "text" || segment.type === "skill"
        ? renderedText(segment.content, options)
        : segment.content;
    add(segment.type, index, text, segment.label);
  });

  const addTool = (
    call: ToolCall | undefined,
    content: string,
    index: number | string,
    label?: string,
  ) => {
    const name = call?.tool_name ?? label;
    toolMetaTags(call)?.forEach((tag, tagIndex) => {
      add("tool-meta", `${index}.${tagIndex}`, tag.value, name);
    });
    add("tool-input", index, resolveToolInputText(call, content), name);
    add("tool-output", index, displayToolResult(call?.result_content ?? ""), name);
    call?.result_events?.forEach((event, eventIndex) => {
      add("tool-history", `${index}.${eventIndex}`, displayToolResult(event.content), name);
    });
  };
  if (message.tool_calls?.length) {
    message.tool_calls.forEach((call, index) => addTool(call, "", index));
  } else {
    segments
      .filter((segment) => segment.type === "tool")
      .forEach((segment, index) => {
        addTool(segment.toolCall, segment.content, `seg${index}`, segment.label);
      });
  }
  return blocks;
}
