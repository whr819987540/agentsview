// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { buildReadProgressToken, readProgress, ReadProgressStore } from "./read-progress.svelte.js";

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});

describe("read progress", () => {
  it("builds the session change token only from the transcript revision", () => {
    expect(
      buildReadProgressToken({
        transcript_revision: "abc",
        local_modified_at: "2026-07-11T12:00:00Z",
      }),
    ).toBe("abc");
    expect(
      buildReadProgressToken({
        transcript_revision: null,
        local_modified_at: "2026-07-11T12:00:01Z",
      }),
    ).toBeNull();
  });

  it("drops version-one tokens so existing sessions rebaseline after upgrade", () => {
    localStorage.setItem(
      "agentsview-read-progress",
      JSON.stringify({
        version: 1,
        sessions: {
          one: {
            token: "h:old-hash|m:2026-07-11T12:00:00Z",
            ordinal: 3,
            touched_at: 1,
          },
        },
      }),
    );

    expect(new ReadProgressStore().get("one")).toBeNull();
  });

  it("keeps the initial baseline read and only flips unread off after markRead", () => {
    const store = new ReadProgressStore();
    store.baseline("one", "old", 3);

    expect(store.get("one")).toEqual({
      token: "old",
      ordinal: 3,
      touched_at: expect.any(Number),
    });
    expect(store.hasUnread("one", "old")).toBe(false);
    expect(store.hasUnread("one", "new")).toBe(true);

    store.advanceOrdinal("one", 5);
    expect(store.get("one")).toEqual({
      token: "old",
      ordinal: 5,
      touched_at: expect.any(Number),
    });
    expect(store.hasUnread("one", "new")).toBe(true);

    store.markRead("one", "new", 7);
    expect(store.get("one")).toEqual({
      token: "new",
      ordinal: 7,
      touched_at: expect.any(Number),
    });
    expect(store.hasUnread("one", "new")).toBe(false);
  });

  it("ignores malformed JSON and keeps in-memory state when writes fail", () => {
    localStorage.setItem("agentsview-read-progress", "malformed JSON");
    const store = new ReadProgressStore();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota exceeded");
    });

    store.baseline("one", "current", 2);
    store.markRead("one", "current", 4);

    expect(store.get("one")).toEqual({
      token: "current",
      ordinal: 4,
      touched_at: expect.any(Number),
    });
  });

  it("prunes old entries to keep storage bounded", () => {
    const now = vi.spyOn(Date, "now");
    now.mockReturnValueOnce(1).mockReturnValueOnce(2).mockReturnValueOnce(3);

    const store = new ReadProgressStore(2);
    store.baseline("first", "a", 1);
    store.baseline("second", "b", 2);
    store.baseline("third", "c", 3);

    expect(store.get("first")).toBeNull();
    expect(store.get("second")?.token).toBe("b");
    expect(store.get("third")?.token).toBe("c");
  });
});

describe("read progress across tabs", () => {
  const KEY = "agentsview-read-progress";

  function stored(): Record<string, { token: string; ordinal: number | null }> {
    return JSON.parse(localStorage.getItem(KEY)!).sessions;
  }

  /** Advance the clock one millisecond per read, so later writes are newer. */
  function tickingClock(start = 1000) {
    let now = start;
    vi.spyOn(Date, "now").mockImplementation(() => now++);
  }

  it("keeps the sessions another tab read since this tab loaded", () => {
    tickingClock();
    new ReadProgressStore().baseline("shared", "old", 1);
    const tabA = new ReadProgressStore();
    const tabB = new ReadProgressStore();

    tabA.markRead("shared", "new", 5);
    tabB.markRead("other", "rev", 3);

    const reloaded = new ReadProgressStore();
    expect(reloaded.hasUnread("shared", "new")).toBe(false);
    expect(reloaded.get("shared")?.ordinal).toBe(5);
    expect(reloaded.get("other")?.ordinal).toBe(3);
    // The tab that wrote last also knows what the other one read.
    expect(tabB.hasUnread("shared", "new")).toBe(false);
  });

  it("does not move a session back behind what another tab read", () => {
    tickingClock();
    new ReadProgressStore().baseline("shared", "rev", 1);
    const tabA = new ReadProgressStore();
    const tabB = new ReadProgressStore();

    tabA.advanceOrdinal("shared", 50);
    tabB.markRead("shared", "rev", 10);
    expect(stored().shared?.ordinal).toBe(50);
    tabA.advanceOrdinal("shared", 60);
    tabB.advanceOrdinal("shared", 20);
    expect(stored().shared?.ordinal).toBe(60);
  });

  it("clears the unread dot when another tab reads the session", () => {
    tickingClock();
    readProgress.markRead("dot", "old", 1);
    expect(readProgress.hasUnread("dot", "new")).toBe(true);
    const otherTab = new ReadProgressStore();
    otherTab.markRead("dot", "new", 9);

    window.dispatchEvent(
      new StorageEvent("storage", { key: KEY, newValue: localStorage.getItem(KEY) }),
    );

    expect(readProgress.hasUnread("dot", "new")).toBe(false);
    expect(readProgress.get("dot")?.ordinal).toBe(9);
  });

  it("ignores older, malformed, and unrelated storage events", () => {
    tickingClock();
    readProgress.markRead("kept", "new", 9);
    const before = readProgress.get("kept");
    const older = JSON.stringify({
      version: 2,
      sessions: { kept: { token: "old", ordinal: 1, touched_at: 1 } },
    });
    for (const event of [
      { key: KEY, newValue: older },
      { key: KEY, newValue: "malformed JSON" },
      { key: KEY, newValue: null },
      { key: null, newValue: null },
      { key: "other", newValue: older },
    ]) {
      window.dispatchEvent(new StorageEvent("storage", event));
    }
    expect(readProgress.get("kept")).toEqual(before);
  });

  it("keeps the most recently read sessions of all tabs within the limit", () => {
    tickingClock();
    const tabA = new ReadProgressStore(2);
    const tabB = new ReadProgressStore(2);
    tabA.markRead("first", "rev", 1);
    tabB.markRead("second", "rev", 1);
    tabA.markRead("third", "rev", 1);

    expect(Object.keys(stored()).sort()).toEqual(["second", "third"]);
    expect(tabA.get("first")).toBeNull();
    expect(tabA.get("second")).not.toBeNull();
  });

  it("removes a cleared session that another tab wrote again", () => {
    tickingClock();
    const tabA = new ReadProgressStore();
    const tabB = new ReadProgressStore();
    tabA.markRead("one", "rev", 1);
    tabB.markRead("one", "rev", 2);
    tabB.markRead("two", "rev", 2);

    tabA.clear("one");
    expect(Object.keys(stored())).toEqual(["two"]);
    tabA.reset();
    expect(stored()).toEqual({});
  });
});
