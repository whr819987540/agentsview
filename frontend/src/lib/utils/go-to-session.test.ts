import { describe, expect, it } from "vite-plus/test";
import {
  isRawLookupInput,
  isSessionIdQuery,
  resolveRawLookup,
  resolveSessionId,
  sessionIdsParam,
  sessionLookupPartial,
} from "./go-to-session.js";

const UUID = "123e4567-e89b-12d3-a456-426614174000";

describe("resolveSessionId", () => {
  it("trims the input and preserves a local canonical ID", () => {
    expect(resolveSessionId(`  ${UUID}  `, [`codex:${UUID}`], false)).toEqual({
      kind: "resolved",
      id: `codex:${UUID}`,
    });
  });

  it("resolves a remote canonical ID with a host delimiter", () => {
    const id = `build-host~codex:${UUID}`;
    expect(resolveSessionId(UUID, [id], false)).toEqual({ kind: "resolved", id });
  });

  it("resolves an opaque session ID", () => {
    const id = "test-session-project-reclassification-nested";
    expect(resolveSessionId(id, [id], false)).toEqual({ kind: "resolved", id });
  });

  it("treats a matching opaque ID as exact among partial results", () => {
    const id = "session-name-123";
    expect(resolveSessionId(id, ["session-name-1234", id], false)).toEqual({
      kind: "resolved",
      id,
    });
  });

  it("reports an empty value", () => {
    expect(resolveSessionId("", [`codex:${UUID}`], false)).toEqual({ kind: "empty" });
  });

  it("preserves opaque ID casing while normalizing bare UUID lookup", () => {
    expect(sessionLookupPartial(" test-session-ABC ")).toBe("test-session-ABC");
    expect(sessionLookupPartial(` ${UUID.toUpperCase()} `)).toBe(UUID);
  });

  it("reports an unknown UUID when no canonical candidate matches", () => {
    expect(resolveSessionId(UUID, ["codex:aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"], false)).toEqual({
      kind: "unknown",
    });
  });

  it("does not match a UUID that only appears inside a host name", () => {
    expect(resolveSessionId(UUID, [`${UUID}.example.test~codex:other`], false)).toEqual({
      kind: "unknown",
    });
  });

  it("deduplicates repeated canonical IDs", () => {
    const id = `claude:${UUID}`;
    expect(resolveSessionId(UUID, [id, id, id], false)).toEqual({ kind: "resolved", id });
  });

  it("keeps duplicate provider suffixes ambiguous", () => {
    expect(resolveSessionId(UUID, [`claude:${UUID}`, `host~codex:${UUID}`], false)).toEqual({
      kind: "ambiguous",
    });
  });

  it("does not resolve a capped response at the 1000-result boundary", () => {
    const candidates = Array.from({ length: 999 }, (_, index) => `other-${index}`);
    candidates.push(`codex:${UUID}`);
    expect(resolveSessionId(UUID, candidates, true)).toEqual({ kind: "capped" });
  });
});

describe("isSessionIdQuery", () => {
  it.each([
    [UUID, true],
    [`  ${UUID}  `, true],
    ["123e4567", true],
    ["7f1c2a", true],
    [`codex:${UUID}`, true],
    [`build-host~codex:${UUID}`, true],
    ["agent-a1b2c3.d4_e5", true],
    ["7f1c2", false],
    ["refactor", false],
    ["deadbeef", false],
    ["fix bug 42", false],
    ["error/401", false],
    ["会话123456", false],
    ["", false],
  ])("classifies %j as %s", (input, expected) => {
    expect(isSessionIdQuery(input)).toBe(expected);
  });
});

describe("sessionIdsParam", () => {
  it.each([
    [["a1", "codex:b2"], "a1,codex:b2"],
    [["plain", 'has"quote'], 'plain,has"quote'],
    [["plain", "with,comma"], '"plain","with,comma"'],
    [["with,comma", 'and"quote'], '"with,comma","and""quote"'],
    [["line\nbreak", "plain"], '"line\nbreak","plain"'],
    [["ok", "bad\r\nid"], "ok"],
  ])("encodes %j as %j", (ids, expected) => {
    expect(sessionIdsParam(ids)).toBe(expected);
  });
});

describe("resolveRawLookup", () => {
  it("resolves the one session the server returned, even when its ID doesn't end in the input", () => {
    expect(resolveRawLookup(["antigravity-cli:5e7a1c90"])).toEqual({
      kind: "resolved",
      id: "antigravity-cli:5e7a1c90",
    });
  });

  it("reports several sessions as ambiguous and none as unknown", () => {
    expect(resolveRawLookup(["a", "b"])).toEqual({ kind: "ambiguous" });
    expect(resolveRawLookup([])).toEqual({ kind: "unknown" });
  });
});

describe("isRawLookupInput", () => {
  it("accepts UUIDs, links, and thread: IDs and rejects plain text", () => {
    expect(isRawLookupInput(UUID)).toBe(true);
    expect(isRawLookupInput(`https://app.t3.codes/threads/inst/${UUID}`)).toBe(true);
    expect(isRawLookupInput("thread:delegated-task:abc")).toBe(true);
    expect(isRawLookupInput("foo")).toBe(false);
  });
});
