import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { SearchService, SessionsService } from "../api/generated/index.js";
import { ApiError, setServerUrl } from "../api/runtime.js";
import type {
  DbSession,
  ResolveSessionIDsResponse,
  SearchResponse,
} from "../api/generated/index.js";
import type { DbContentMatch, ServiceContentSearchResult } from "../api/generated/index.js";
import {
  SEARCH_MODE_STORAGE_KEY,
  createSearchStore as newSearchStore,
  type SearchMode,
  type SearchStore,
} from "./search.svelte.js";
import { reportErrorShown, reportTelemetry } from "../utils/telemetry.js";

vi.mock("../utils/telemetry.js", () => ({ reportTelemetry: vi.fn(), reportErrorShown: vi.fn() }));

vi.mock("../api/generated/index.js", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/generated/index.js")>();
  return {
    ...actual,
    SearchService: {
      getApiV1Search: vi.fn(),
      getApiV1SearchContent: vi.fn(),
    },
    SessionsService: {
      getApiV1SessionIdsResolve: vi.fn(),
      getApiV1Sessions: vi.fn(),
    },
  };
});

const searchService = vi.mocked(SearchService);
const sessionsService = vi.mocked(SessionsService);
const DEBOUNCE_MS = 300;

function contentResult(matches: DbContentMatch[]): ServiceContentSearchResult {
  return {
    matches,
    active_filter_applied: false,
    revision_bound: false,
    coverage: {
      status: "ready",
      lexical: { status: "ready" },
      semantic: { status: "ready" },
    },
  };
}

function memoryStorage(initial: Record<string, string> = {}) {
  const values = new Map(Object.entries(initial));
  return {
    getItem: vi.fn((key: string) => values.get(key) ?? null),
    setItem: vi.fn((key: string, value: string) => values.set(key, value)),
    removeItem: vi.fn((key: string) => values.delete(key)),
  };
}

function createSearchStore(storage: Pick<Storage, "getItem" | "setItem">) {
  vi.stubGlobal("localStorage", storage);
  return newSearchStore();
}

function fullTextResponse(query: string, count = 1, next = 0, offset = 0): SearchResponse {
  return {
    query,
    count,
    next,
    results: Array.from({ length: count }, (_, index) => ({
      session_id: `full-${offset + index}`,
      project: "alpha",
      machine: "node-a",
      agent: "codex",
      name: `Result ${index}`,
      ordinal: index + 2,
      session_ended_at: "2026-07-01T12:00:00Z",
      snippet: `before <mark>result ${index}</mark> after`,
      rank: index + 0.25,
    })),
  };
}

function contentMatch(sessionId: string, ordinal: number, score: number): DbContentMatch {
  return {
    session_id: sessionId,
    project: "semantic-project",
    machine: "node-a",
    display_name: null,
    agent: "claude",
    location: "message",
    role: "user",
    ordinal,
    ordinal_range: [ordinal, ordinal],
    timestamp: `2026-06-${String(ordinal).padStart(2, "0")}T10:00:00Z`,
    snippet: `semantic snippet ${ordinal}`,
    matched_words: 0,
    score,
  };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function generatedApiError(status: number, detail: string): ApiError {
  return new ApiError(status, detail);
}

async function runDebounce() {
  await vi.advanceTimersByTimeAsync(DEBOUNCE_MS);
  await Promise.resolve();
}

async function flushMicrotasks(ticks = 5) {
  for (let index = 0; index < ticks; index += 1) await Promise.resolve();
}

describe("SearchStore", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.resetAllMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it.each([
    [undefined, "fulltext"],
    ["not-a-mode", "fulltext"],
    ["semantic", "semantic"],
    ["hybrid", "hybrid"],
  ] as const)("loads persisted mode %s as %s", (stored, expected) => {
    const storage = memoryStorage(
      stored === undefined ? {} : { [SEARCH_MODE_STORAGE_KEY]: stored },
    );

    expect(createSearchStore(storage).mode).toBe(expected);
  });

  it("defensively handles unavailable storage", () => {
    const throwingStorage = {
      getItem: vi.fn(() => {
        throw new DOMException("denied", "SecurityError");
      }),
      setItem: vi.fn(() => {
        throw new DOMException("denied", "SecurityError");
      }),
    };
    const store = createSearchStore(throwingStorage);

    expect(store.mode).toBe("fulltext");
    expect(() => store.setMode("semantic")).not.toThrow();
    expect(store.mode).toBe("semantic");
  });

  it("works without storage", () => {
    vi.stubGlobal("localStorage", undefined);
    const store = newSearchStore();
    store.setMode("semantic");
    expect(store.mode).toBe("semantic");
  });

  it("shows search as pending before its debounce finishes", () => {
    const store = createSearchStore(memoryStorage());
    store.search("needle");
    expect(store.isSearching).toBe(true);
    store.clear();
  });

  it("persists mode and clear preserves mode and sort", () => {
    const storage = memoryStorage();
    const store = createSearchStore(storage);

    store.setMode("hybrid");
    store.setSort("recency");
    store.clear();

    expect(storage.setItem).toHaveBeenCalledWith(SEARCH_MODE_STORAGE_KEY, "hybrid");
    expect(store.mode).toBe("hybrid");
    expect(store.sort).toBe("recency");
  });

  it("retains the search for one later open without another request", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle", 3));
    store.setSort("recency");
    store.setRange({ mode: "relative", days: 7 });
    store.search("needle", "alpha");
    await runDebounce();
    await flushMicrotasks();
    const results = store.results;

    store.retain({ query: "needle", project: "alpha", selectedIndex: 2 });

    expect(store.restore()).toEqual({ query: "needle", project: "alpha", selectedIndex: 2 });
    expect(store.query).toBe("needle");
    expect(store.project).toBe("alpha");
    expect(store.sort).toBe("recency");
    expect(store.range).toEqual({ mode: "relative", days: 7 });
    expect(store.results).toEqual(results);
    expect(store.restore()).toBeNull();
    expect(searchService.getApiV1Search).toHaveBeenCalledOnce();
  });

  it("restores a search retained mid-debounce by running it from the top", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle", 2));
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needles", 1));
    store.search("needle", "alpha");
    await runDebounce();
    await flushMicrotasks();
    store.search("needles", "alpha");

    store.retain({ query: "needles", project: "alpha", selectedIndex: 1 });
    await runDebounce();
    expect(searchService.getApiV1Search).toHaveBeenCalledOnce();

    expect(store.restore()).toEqual({ query: "needles", project: "alpha", selectedIndex: 0 });
    await flushMicrotasks();
    expect(searchService.getApiV1Search).toHaveBeenLastCalledWith(
      expect.objectContaining({ q: "needles", project: "alpha" }),
      expect.anything(),
    );
    expect(store.results).toHaveLength(1);
  });

  it("clear discards a retained search", () => {
    const store = createSearchStore(memoryStorage());
    store.retain({ query: "ab", project: "", selectedIndex: 1 });

    store.clear();

    expect(store.restore()).toBeNull();
    expect(store.query).toBe("");
  });

  it("calls full-text search with the exact request and normalizes its result", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle"));

    store.search("needle", "alpha");
    await runDebounce();

    expect(searchService.getApiV1Search).toHaveBeenCalledWith(
      {
        q: "needle",
        project: "alpha",
        limit: 30,
        sort: "relevance",
        apply_hidden_dirs: true,
        exclude_subagents: true,
        include_trashed: true,
      },
      expect.objectContaining({ signal: expect.anything() }),
    );
    expect(searchService.getApiV1SearchContent).not.toHaveBeenCalled();
    expect(store.results).toEqual([
      {
        session_id: "full-0",
        project: "alpha",
        agent: "codex",
        name: "Result 0",
        ordinal: 2,
        timestamp: "2026-07-01T12:00:00Z",
        snippet: "before <mark>result 0</mark> after",
        rank: 0.25,
        snippetFormat: "highlighted-html",
      },
    ]);
  });

  it("appends match 31 with the original full-text filters even after midnight", async () => {
    vi.setSystemTime(new Date("2026-07-07T23:59:00"));
    const store = createSearchStore(memoryStorage());
    store.setSort("recency");
    store.setRange({ mode: "relative", days: 7 });
    searchService.getApiV1Search
      .mockResolvedValueOnce(fullTextResponse("needle", 30, 30))
      .mockResolvedValueOnce(fullTextResponse("needle", 1, 0, 30));

    store.search("needle", "alpha");
    await runDebounce();
    expect(store.results).toHaveLength(30);
    expect(store.next).toBe(30);

    vi.setSystemTime(new Date("2026-07-08T00:01:00"));
    await store.loadMore();
    expect(searchService.getApiV1Search).toHaveBeenLastCalledWith(
      {
        q: "needle",
        project: "alpha",
        limit: 30,
        sort: "recency",
        // The fork's palette filters stay fixed across pages too.
        apply_hidden_dirs: true,
        exclude_subagents: true,
        include_trashed: true,
        date_from: "2026-07-01",
        date_to: "2026-07-07",
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        cursor: 30,
      },
      expect.objectContaining({ signal: expect.anything() }),
    );
    expect(store.results).toHaveLength(31);
    expect(store.results[29]?.session_id).toBe("full-29");
    expect(store.results[30]).toMatchObject({
      session_id: "full-30",
      snippetFormat: "highlighted-html",
    });
    expect(store.next).toBe(0);
  });

  it("does not request another page for exactly 30 matches", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle", 30));
    store.search("needle");
    await runDebounce();

    expect(store.next).toBe(0);
    await store.loadMore();
    expect(searchService.getApiV1Search).toHaveBeenCalledOnce();
  });

  describe("with another page of full-text matches", () => {
    let store: SearchStore;

    beforeEach(async () => {
      store = createSearchStore(memoryStorage());
      searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle", 30, 30));
      store.search("needle", "alpha");
      await runDebounce();
      expect(store.next).toBe(30);
    });

    it.each([
      ["query", () => store.search("other")],
      ["project", () => store.search("needle", "beta")],
      ["empty input", () => store.search("")],
      ["sort", () => store.setSort("recency")],
      ["range", () => store.setRange({ mode: "relative", days: 7 })],
      ["mode", () => store.setMode("semantic")],
      ["clear", () => store.clear()],
    ] as const)("drops the cursor immediately on %s", (_, change) => {
      searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle"));
      searchService.getApiV1SearchContent.mockResolvedValueOnce(contentResult([]));
      change();
      expect(store.next).toBe(0);
    });

    it.each(["before", "after"])(
      "ignores a cancelled page %s the new query response",
      async (timing) => {
        const page = deferred<SearchResponse>();
        searchService.getApiV1Search
          .mockReturnValueOnce(page.promise)
          .mockResolvedValueOnce(fullTextResponse("other", 1, 0, 42));
        const pending = store.loadMore();
        expect(store.isLoadingMore).toBe(true);
        expect(store.isSearching).toBe(false);
        await store.loadMore();
        expect(searchService.getApiV1Search).toHaveBeenCalledTimes(2);

        localStorage.setItem("agentsview-server-url", "https://second.example");
        store.search("other");
        expect(store.isLoadingMore).toBe(false);
        expect(searchService.getApiV1Search.mock.calls[1]![1]?.signal?.aborted).toBe(true);
        if (timing === "after") await runDebounce();
        page.resolve(fullTextResponse("needle", 30, 60, 30));
        await pending;
        if (timing === "before") {
          expect(searchService.getApiV1Search).toHaveBeenCalledTimes(2);
          await runDebounce();
        }
        expect(searchService.getApiV1Search).toHaveBeenCalledTimes(3);
        expect(searchService.getApiV1Search.mock.calls[2]![0].q).toBe("other");
        expect(store.results.map((row) => row.session_id)).toEqual(["full-42"]);
        expect(store.next).toBe(0);
      },
    );

    it("keeps the loaded rows and cursor for retry after a page fails", async () => {
      searchService.getApiV1Search
        .mockRejectedValueOnce(new ApiError(400, "failed"))
        .mockResolvedValueOnce(fullTextResponse("needle", 1, 0, 30));
      await store.loadMore();
      expect(store.results).toHaveLength(30);
      expect(store.next).toBe(30);
      expect(store.error).toBeNull();
      expect(store.isLoadingMore).toBe(false);
      expect(store.moreFailed).toBe(true);

      await store.loadMore();
      expect(searchService.getApiV1Search.mock.calls[2]![0].cursor).toBe(30);
      expect(store.moreFailed).toBe(false);
      expect(store.results).toHaveLength(31);
      expect(store.next).toBe(0);
    });

    it("continues from the last loaded page after reopening a picked result", async () => {
      searchService.getApiV1Search
        .mockResolvedValueOnce(fullTextResponse("needle", 30, 60, 30))
        .mockResolvedValueOnce(fullTextResponse("needle", 1, 0, 60));
      await store.loadMore();
      store.retain({ query: "needle", project: "alpha", selectedIndex: 30 });
      expect(store.restore()?.selectedIndex).toBe(30);
      await store.loadMore();
      expect(searchService.getApiV1Search.mock.calls[2]![0].cursor).toBe(60);
      expect(store.results).toHaveLength(61);
      expect(store.results[60]?.session_id).toBe("full-60");
    });

    it.each(["before loading more", "before a page arrives"])(
      "refreshes the first page when the server changes %s",
      async (timing) => {
        const page = deferred<SearchResponse>();
        if (timing === "before a page arrives") {
          searchService.getApiV1Search.mockReturnValueOnce(page.promise);
        }
        searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("needle", 1, 0, 40));
        const pending = timing === "before a page arrives" ? store.loadMore() : null;
        localStorage.setItem("agentsview-server-url", "https://second.example");
        if (pending) {
          page.resolve(fullTextResponse("needle", 1, 0, 30));
          await pending;
        } else {
          await store.loadMore();
        }
        await flushMicrotasks();
        const refreshIndex = timing === "before a page arrives" ? 2 : 1;
        expect(searchService.getApiV1Search).toHaveBeenCalledTimes(refreshIndex + 1);
        expect(searchService.getApiV1Search.mock.calls[refreshIndex]![0]).toEqual({
          q: "needle",
          project: "alpha",
          limit: 30,
          sort: "relevance",
          apply_hidden_dirs: true,
          exclude_subagents: true,
          include_trashed: true,
        });
        expect(store.results.map((row) => row.session_id)).toEqual(["full-40"]);
        expect(store.next).toBe(0);
      },
    );
  });

  it.each([
    [503, true],
    [504, true],
    [503, false],
  ])("retries HTTP %i, recovery=%s", async (status, recovers) => {
    const store = createSearchStore(memoryStorage());
    const second = deferred<SearchResponse>();
    searchService.getApiV1Search
      .mockRejectedValueOnce(new ApiError(status, "request timed out"))
      .mockReturnValueOnce(second.promise);
    store.search("needle", "alpha");
    await runDebounce();
    await vi.advanceTimersByTimeAsync(300);
    expect(searchService.getApiV1Search).toHaveBeenCalledTimes(2);
    expect(store.isSearching).toBe(true);
    expect(store.error).toBeNull();
    expect(reportErrorShown).not.toHaveBeenCalled();
    expect(searchService.getApiV1Search.mock.calls[1]![1]?.signal).toBe(
      searchService.getApiV1Search.mock.calls[0]![1]?.signal,
    );
    if (recovers) second.resolve(fullTextResponse("needle"));
    else second.reject(new ApiError(500, "second"));
    await flushMicrotasks();
    await vi.advanceTimersByTimeAsync(300);
    expect(searchService.getApiV1Search).toHaveBeenCalledTimes(2);
    if (recovers) expect(store.results[0]?.session_id).toBe("full-0");
    else {
      expect(store.error).toEqual({ detail: "second", kind: "generic" });
      expect(reportErrorShown).toHaveBeenCalledTimes(1);
    }
    expect(store.isSearching).toBe(false);
  });

  it("recovers a search after its response body is interrupted", async () => {
    const actual = await vi.importActual<typeof import("../api/generated/index.js")>(
      "../api/generated/index.js",
    );
    searchService.getApiV1Search.mockImplementation(actual.SearchService.getApiV1Search);
    const broken = new Response(
      new ReadableStream({
        start(controller) {
          controller.error(
            new TypeError("Content-Length header of network response exceeds response Body."),
          );
        },
      }),
      { headers: { "Content-Type": "application/json" } },
    );
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(broken)
      .mockResolvedValueOnce(
        new Response(JSON.stringify(fullTextResponse("needle")), {
          headers: { "Content-Type": "application/json" },
        }),
      );
    vi.stubGlobal("fetch", fetchMock);
    try {
      const store = createSearchStore(memoryStorage());
      store.search("needle", "alpha");
      await runDebounce();
      await vi.advanceTimersByTimeAsync(300);
      expect(fetchMock).toHaveBeenCalledTimes(2);
      expect(store.results[0]?.session_id).toBe("full-0");
      expect(store.error).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it.each([400, 501])("does not retry HTTP %i", async (status) => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockRejectedValueOnce(generatedApiError(status, "unavailable"));
    store.search("needle");
    await runDebounce();
    await vi.advanceTimersByTimeAsync(300);
    expect(searchService.getApiV1Search).toHaveBeenCalledTimes(1);
    expect(store.error).toEqual({ detail: "unavailable", kind: "generic" });
  });

  it("does not send a retry to a server selected in another tab", async () => {
    searchService.getApiV1Search.mockRejectedValueOnce(new ApiError(503, "unavailable"));
    setServerUrl("https://first.example");
    try {
      const store = createSearchStore(memoryStorage());
      store.search("needle");
      await runDebounce();
      localStorage.setItem("agentsview-server-url", "https://second.example");
      await vi.advanceTimersByTimeAsync(300);
      expect(searchService.getApiV1Search).toHaveBeenCalledOnce();
      expect(store.results).toEqual([]);
      expect(store.error).toEqual({ detail: "unavailable", kind: "generic" });
    } finally {
      setServerUrl("");
    }
  });

  it("refreshes retained hybrid results when automated sessions are turned off", async () => {
    const store = createSearchStore(memoryStorage());
    store.restore(true);
    store.setMode("hybrid");
    searchService.getApiV1SearchContent
      .mockResolvedValueOnce(
        contentResult([contentMatch("human", 1, 1), contentMatch("review", 2, 0.9)]),
      )
      .mockResolvedValueOnce(contentResult([contentMatch("human", 1, 1)]));
    store.search("needle", "alpha");
    await runDebounce();
    expect(searchService.getApiV1SearchContent).toHaveBeenCalledWith(
      expect.objectContaining({ include_automated: true }),
      expect.anything(),
    );

    store.retain({ query: "needle", project: "alpha", selectedIndex: 1 });
    expect(store.restore(false)?.selectedIndex).toBe(0);
    await flushMicrotasks();
    expect(searchService.getApiV1SearchContent).toHaveBeenLastCalledWith(
      expect.objectContaining({ pattern: "needle", project: "alpha", include_automated: false }),
      expect.anything(),
    );
    expect(store.results.map((result) => result.session_id)).toEqual(["human"]);
  });

  it.each(["semantic", "hybrid"] as const)(
    "calls content search with exact %s request and trimmed pattern",
    async (mode: SearchMode) => {
      const store = createSearchStore(memoryStorage());
      store.setMode(mode);
      searchService.getApiV1SearchContent.mockResolvedValueOnce(
        contentResult([contentMatch("semantic-1", 4, 0.9)]),
      );

      store.search("  padded query  ", "semantic-project");
      await runDebounce();

      expect(searchService.getApiV1SearchContent).toHaveBeenCalledWith(
        {
          pattern: "padded query",
          mode,
          project: "semantic-project",
          limit: 120,
          include_one_shot: true,
          include_automated: mode === "semantic",
          apply_hidden_dirs: true,
          exclude_subagents: true,
          include_trashed: true,
        },
        expect.objectContaining({
          signal: expect.anything(),
          headers: { "X-AgentsView-Search-Intent": "semantic" },
        }),
      );
      expect(searchService.getApiV1Search).not.toHaveBeenCalled();
      expect(store.results[0]).toEqual({
        session_id: "semantic-1",
        project: "semantic-project",
        agent: "claude",
        ordinal: 4,
        timestamp: "2026-06-04T10:00:00Z",
        snippet: "semantic snippet 4",
        rank: 0.9,
        snippetFormat: "plain-text",
      });
    },
  );

  it.each(["fulltext", "semantic", "hybrid"] as const)(
    "reruns %s with the selected dates and removes bounds for All time",
    async (mode) => {
      const store = createSearchStore(memoryStorage());
      store.setMode(mode);
      searchService.getApiV1Search.mockResolvedValue(fullTextResponse("needle"));
      searchService.getApiV1SearchContent.mockResolvedValue(contentResult([]));
      const request =
        mode === "fulltext" ? searchService.getApiV1Search : searchService.getApiV1SearchContent;

      store.search("needle", "alpha");
      await runDebounce();
      store.setRange({ mode: "custom", from: "2026-07-01", to: "2026-07-14" });
      await flushMicrotasks();

      expect(request).toHaveBeenCalledTimes(2);
      expect(request).toHaveBeenLastCalledWith(
        expect.objectContaining({
          project: "alpha",
          date_from: "2026-07-01",
          date_to: "2026-07-14",
          timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        }),
        expect.anything(),
      );

      store.setRange({ mode: "relative", days: 0 });
      await flushMicrotasks();
      const params = request.mock.calls.at(-1)![0];
      expect(params).not.toHaveProperty("date_from");
      expect(params).not.toHaveProperty("date_to");
      expect(params).not.toHaveProperty("timezone");
      expect(request).toHaveBeenCalledTimes(3);
    },
  );

  it.each(["fulltext", "semantic", "hybrid"] as const)(
    "leaves subagents out of %s results by default and includes them when the toggle is on",
    async (mode) => {
      const store = createSearchStore(memoryStorage());
      store.setMode(mode);
      searchService.getApiV1Search.mockResolvedValue(fullTextResponse("needle"));
      searchService.getApiV1SearchContent.mockResolvedValue(contentResult([]));
      const request =
        mode === "fulltext" ? searchService.getApiV1Search : searchService.getApiV1SearchContent;
      expect(store.includeSubagents).toBe(false);

      store.search("needle", "alpha");
      await runDebounce();
      expect(request).toHaveBeenCalledOnce();
      expect(request.mock.calls[0]![0]).toHaveProperty("exclude_subagents", true);

      store.setIncludeSubagents(true);
      await flushMicrotasks();
      expect(request).toHaveBeenCalledTimes(2);
      expect(request.mock.calls[1]![0]).not.toHaveProperty("exclude_subagents");
      expect(request.mock.calls[1]![0]).toEqual(
        expect.objectContaining(mode === "fulltext" ? { q: "needle" } : { pattern: "needle" }),
      );

      store.setIncludeSubagents(false);
      await flushMicrotasks();
      expect(request).toHaveBeenCalledTimes(3);
      expect(request.mock.calls[2]![0]).toHaveProperty("exclude_subagents", true);
    },
  );

  it("changes the subagent choice without a request when there is no query", async () => {
    const store = createSearchStore(memoryStorage());

    store.setIncludeSubagents(true);
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS + 10);

    expect(store.includeSubagents).toBe(true);
    expect(searchService.getApiV1Search).not.toHaveBeenCalled();
    expect(searchService.getApiV1SearchContent).not.toHaveBeenCalled();
  });

  it("keeps the subagent choice for a retained search and resets it on request", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValue(fullTextResponse("needle"));
    store.setIncludeSubagents(true);
    store.search("needle");
    await runDebounce();

    store.retain({ query: "needle", project: "", selectedIndex: 0 });
    expect(store.restore()).not.toBeNull();
    expect(store.includeSubagents).toBe(true);

    store.resetIncludeSubagents();
    expect(store.includeSubagents).toBe(false);
  });

  it("cancels the previous range request and keeps the range across retries and mode changes", async () => {
    const store = createSearchStore(memoryStorage());
    store.setMode("semantic");
    const old = deferred<ServiceContentSearchResult>();
    searchService.getApiV1SearchContent.mockReturnValueOnce(old.promise);
    searchService.getApiV1SearchContent.mockRejectedValueOnce(new Error("timeout"));
    store.search("needle");
    await runDebounce();
    const oldSignal = searchService.getApiV1SearchContent.mock.calls[0]![1]!.signal!;

    store.setRange({ mode: "calendar", unit: "day", anchor: "2026-07-04" });
    await flushMicrotasks();
    expect(oldSignal.aborted).toBe(true);
    old.resolve(contentResult([contentMatch("out-of-range", 1, 0.9)]));
    await flushMicrotasks();
    expect(store.results).toEqual([]);
    expect(store.error?.kind).toBe("timeout");

    searchService.getApiV1SearchContent.mockResolvedValue(
      contentResult([contentMatch("in-range", 4, 0.8)]),
    );
    store.retry();
    await flushMicrotasks();
    store.setMode("hybrid");
    await flushMicrotasks();
    expect(searchService.getApiV1SearchContent).toHaveBeenLastCalledWith(
      expect.objectContaining({ mode: "hybrid", date_from: "2026-07-04", date_to: "2026-07-04" }),
      expect.anything(),
    );
    expect(store.results[0]?.session_id).toBe("in-range");
  });

  it("deduplicates ranked content results in response order and truncates to 30", async () => {
    const store = createSearchStore(memoryStorage({ [SEARCH_MODE_STORAGE_KEY]: "semantic" }));
    const matches = [
      contentMatch("first", 1, 0.1),
      contentMatch("duplicate", 2, 0.99),
      contentMatch("duplicate", 3, 1),
      ...Array.from({ length: 35 }, (_, index) =>
        contentMatch(`session-${index}`, index + 4, 100 - index),
      ),
    ];
    searchService.getApiV1SearchContent.mockResolvedValueOnce(contentResult(matches));

    store.search("ranked");
    await runDebounce();

    expect(store.results).toHaveLength(30);
    expect(store.results.map((result) => result.session_id).slice(0, 4)).toEqual([
      "first",
      "duplicate",
      "session-0",
      "session-1",
    ]);
    expect(store.results.find((result) => result.session_id === "duplicate")?.ordinal).toBe(2);
    expect(store.results.at(-1)?.session_id).toBe("session-27");
  });

  it.each([
    [
      501,
      "Semantic search is unavailable: run agentsview index embeddings build",
      "semantic-unavailable",
    ],
    [503, "Embedding provider is temporarily unavailable; retry shortly", "generic"],
  ] as const)("preserves actionable backend detail for HTTP %i", async (status, detail, kind) => {
    const store = createSearchStore(memoryStorage({ [SEARCH_MODE_STORAGE_KEY]: "semantic" }));
    searchService.getApiV1SearchContent.mockRejectedValueOnce(generatedApiError(status, detail));

    store.search("failure");
    await runDebounce();

    expect(store.error).toEqual({ detail, kind });
    expect(reportErrorShown).toHaveBeenCalledExactlyOnceWith("search");
    expect(store.results).toEqual([]);
    expect(store.isSearching).toBe(false);
    searchService.getApiV1SearchContent.mockRejectedValueOnce(generatedApiError(status, detail));
    store.retry();
    await flushMicrotasks();
    expect(vi.mocked(reportErrorShown).mock.calls).toEqual([["search"], ["search"]]);
  });

  it("clears an earlier error when a new request starts and on clear", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockRejectedValueOnce(new Error("network offline"));
    store.search("first");
    await runDebounce();
    expect(store.error).toEqual({
      detail: "network offline",
      kind: "generic",
    });

    const pending = deferred<SearchResponse>();
    searchService.getApiV1Search.mockReturnValueOnce(pending.promise as never);
    store.search("second");
    await runDebounce();
    expect(store.error).toBeNull();
    expect(store.isSearching).toBe(true);

    store.clear();
    expect(store.error).toBeNull();
    expect(store.isSearching).toBe(false);
  });

  it("mode changes cancel queued work and immediately rerun the active query", async () => {
    const storage = memoryStorage();
    const store = createSearchStore(storage);
    store.search("  rerun me  ", "alpha");
    searchService.getApiV1SearchContent.mockResolvedValueOnce(contentResult([]));

    store.setMode("semantic");
    await flushMicrotasks();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS + 10);

    expect(searchService.getApiV1Search).not.toHaveBeenCalled();
    expect(searchService.getApiV1SearchContent).toHaveBeenCalledOnce();
    expect(searchService.getApiV1SearchContent).toHaveBeenCalledWith(
      {
        pattern: "rerun me",
        mode: "semantic",
        project: "alpha",
        limit: 120,
        include_one_shot: true,
        include_automated: true,
        apply_hidden_dirs: true,
        exclude_subagents: true,
        include_trashed: true,
      },
      expect.objectContaining({
        signal: expect.anything(),
        headers: { "X-AgentsView-Search-Intent": "semantic" },
      }),
    );
  });

  it("retry immediately reruns the active semantic query exactly once", async () => {
    const store = createSearchStore(memoryStorage({ [SEARCH_MODE_STORAGE_KEY]: "semantic" }));
    searchService.getApiV1SearchContent.mockRejectedValueOnce(
      generatedApiError(503, "Embedding provider is temporarily unavailable"),
    );
    store.search("  try again  ", "alpha");
    await runDebounce();
    expect(store.error).not.toBeNull();

    vi.clearAllMocks();
    searchService.getApiV1SearchContent.mockResolvedValueOnce(contentResult([]));
    store.retry();
    await flushMicrotasks();
    await vi.advanceTimersByTimeAsync(DEBOUNCE_MS + 10);

    expect(searchService.getApiV1SearchContent).toHaveBeenCalledOnce();
    expect(searchService.getApiV1SearchContent).toHaveBeenCalledWith(
      {
        pattern: "try again",
        mode: "semantic",
        project: "alpha",
        limit: 120,
        include_one_shot: true,
        include_automated: true,
        apply_hidden_dirs: true,
        exclude_subagents: true,
        include_trashed: true,
      },
      expect.objectContaining({
        signal: expect.anything(),
        headers: { "X-AgentsView-Search-Intent": "semantic" },
      }),
    );
    expect(searchService.getApiV1Search).not.toHaveBeenCalled();
  });

  it.each(["semantic", "hybrid"] as const)(
    "classifies a %s request timeout for friendly presentation",
    async (mode) => {
      const store = createSearchStore(memoryStorage({ [SEARCH_MODE_STORAGE_KEY]: mode }));
      searchService.getApiV1SearchContent.mockRejectedValueOnce(
        generatedApiError(503, "request timed out"),
      );

      store.search("slow first query");
      await runDebounce();

      expect(store.error).toEqual({
        detail: "request timed out",
        kind: "timeout",
      });
    },
  );

  it("keeps unknown failures detail-less for localized presentation", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockRejectedValueOnce({ reason: "offline" });

    store.search("unknown failure");
    await runDebounce();

    expect(store.error).toEqual({ detail: null, kind: "generic" });
    expect(store.isSearching).toBe(false);
  });

  it.each(["empty", "paginated", "error"])("ignores stale %s responses", async (outcome) => {
    const store = createSearchStore(memoryStorage());
    const stale = deferred<SearchResponse>();
    searchService.getApiV1Search.mockReturnValueOnce(stale.promise as never);
    store.search("stale");
    await runDebounce();

    searchService.getApiV1SearchContent.mockResolvedValueOnce(
      contentResult([contentMatch("newer", 8, 0.8)]),
    );
    store.setMode("semantic");
    await flushMicrotasks();

    if (outcome === "empty") stale.resolve(fullTextResponse("stale", 0));
    else if (outcome === "paginated") stale.resolve(fullTextResponse("stale", 30, 30));
    else stale.reject(new Error("late stale failure"));
    await flushMicrotasks();

    store.endSession();
    expect(reportTelemetry).not.toHaveBeenCalledWith("search_empty");
    expect(reportErrorShown).not.toHaveBeenCalled();
    expect(store.results.map((result) => result.session_id)).toEqual(["newer"]);
    expect(store.next).toBe(0);
    expect(store.error).toBeNull();
    expect(store.isSearching).toBe(false);
  });

  it("clear cancels a generated request so it cannot write later", async () => {
    const store = createSearchStore(memoryStorage());
    let completeRequest!: (value: SearchResponse) => void;
    let wasCancelled = false;
    searchService.getApiV1Search.mockImplementationOnce(
      (_params, options) =>
        new Promise<SearchResponse>((resolve, reject) => {
          completeRequest = resolve;
          options?.signal?.addEventListener(
            "abort",
            () => {
              reject(new DOMException("Aborted", "AbortError"));
              wasCancelled = true;
            },
            { once: true },
          );
        }) as never,
    );

    store.search("cancel me");
    await runDebounce();
    completeRequest(fullTextResponse("cancel me", 2));
    store.clear();
    await flushMicrotasks();

    expect(wasCancelled).toBe(true);
    expect(store.results).toEqual([]);
    expect(store.query).toBe("");
    expect(store.isSearching).toBe(false);
  });
});

describe("SearchStore telemetry", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.mocked(reportTelemetry).mockClear();
    vi.mocked(reportErrorShown).mockClear();
    searchService.getApiV1Search.mockResolvedValue(fullTextResponse("needle"));
    searchService.getApiV1SearchContent.mockResolvedValue(
      contentResult([contentMatch("match", 1, 1)]),
    );
  });

  it("counts a palette open once when it ends on an accepted empty result", async () => {
    const store = createSearchStore(memoryStorage());
    const emptyCount = () =>
      vi.mocked(reportTelemetry).mock.calls.filter(([event]) => event === "search_empty").length;
    const run = async (query: string, results: number) => {
      searchService.getApiV1Search.mockResolvedValue(fullTextResponse(query, results));
      store.search(query);
      await runDebounce();
    };

    await run("missing", 0);
    await run("missing more", 0);
    expect(emptyCount()).toBe(0);
    store.endSession();
    expect(emptyCount()).toBe(1);

    await run("missing", 0);
    await run("found", 1);
    store.endSession();
    await run("missing", 0);
    store.search("still typing");
    store.endSession();
    await run("missing", 0);
    store.clear();
    store.endSession();
    searchService.getApiV1Search.mockRejectedValueOnce(new Error("failed"));
    store.search("failure");
    await runDebounce();
    store.endSession();
    expect(emptyCount()).toBe(1);
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("reports each search mode once per palette open", async () => {
    const store = createSearchStore(memoryStorage());
    store.search("foo");
    await runDebounce();
    store.search("foo bar");
    await runDebounce();
    store.setSort("recency");
    store.setMode("semantic");
    store.setMode("hybrid");
    store.setMode("fulltext");
    store.setMode("semantic");
    store.clear();
    store.search("another query");
    await runDebounce();
    expect(vi.mocked(reportTelemetry).mock.calls).toEqual([
      ["search_run", { query_type: "text" }],
      ["search_run", { query_type: "semantic" }],
      ["search_run", { query_type: "hybrid" }],
    ]);

    store.endSession();
    store.search("needle");
    await runDebounce();
    expect(reportTelemetry).toHaveBeenLastCalledWith("search_run", { query_type: "semantic" });
    expect(reportTelemetry).toHaveBeenCalledTimes(4);
  });

  it("does not report another search when semantic setup retries the same mode", async () => {
    const store = createSearchStore(memoryStorage());
    store.search("needle");
    await runDebounce();
    searchService.getApiV1SearchContent.mockRejectedValueOnce(
      generatedApiError(501, "Semantic search is unavailable"),
    );
    store.setMode("semantic");
    await flushMicrotasks();
    expect(store.error?.kind).toBe("semantic-unavailable");

    store.retry();
    await flushMicrotasks();
    expect(store.error).toBeNull();
    expect(vi.mocked(reportTelemetry).mock.calls).toEqual([
      ["search_run", { query_type: "text" }],
      ["search_run", { query_type: "semantic" }],
    ]);
  });
});

function idSession(id: string, project: string): DbSession {
  return {
    id,
    project,
    agent: "claude",
    display_name: `Session ${id}`,
    first_message: null,
    started_at: "2026-07-01T10:00:00Z",
    ended_at: "2026-07-01T11:00:00Z",
  } as DbSession;
}

describe("SearchStore session ID lookup", () => {
  const UUID = "7f1c2a90-3b4d-4e5f-8a6b-1c2d3e4f5a6b";

  beforeEach(() => {
    vi.useFakeTimers();
    vi.resetAllMocks();
    searchService.getApiV1Search.mockResolvedValue(fullTextResponse("id", 0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("finds sessions by ID fragment outside the project and range, newest first", async () => {
    const store = createSearchStore(memoryStorage());
    store.setRange({ mode: "custom", from: "2026-07-01", to: "2026-07-14" });
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({
      ids: [UUID, "codex:7f1c2a90-0000-4000-8000-000000000000"],
    });
    sessionsService.getApiV1Sessions.mockResolvedValueOnce({
      total: 2,
      // The list endpoint orders rows its own way; the store keeps the
      // resolve order, which is newest first.
      sessions: [
        idSession("codex:7f1c2a90-0000-4000-8000-000000000000", "other"),
        idSession(UUID, "proj-b"),
      ],
    });

    store.search("7f1c2a90", "alpha");
    await runDebounce();
    await flushMicrotasks();

    expect(sessionsService.getApiV1SessionIdsResolve).toHaveBeenCalledWith(
      { partial: "7f1c2a90", limit: 5, include_trashed: true },
      expect.objectContaining({ signal: expect.anything() }),
    );
    expect(sessionsService.getApiV1Sessions).toHaveBeenCalledWith(
      { ids: `${UUID},codex:7f1c2a90-0000-4000-8000-000000000000`, include_trashed: true },
      expect.objectContaining({ signal: expect.anything() }),
    );
    expect(store.idMatches.map((session) => [session.id, session.project])).toEqual([
      [UUID, "proj-b"],
      ["codex:7f1c2a90-0000-4000-8000-000000000000", "other"],
    ]);
    expect(searchService.getApiV1Search).toHaveBeenCalledWith(
      expect.objectContaining({ q: "7f1c2a90", project: "alpha", date_from: "2026-07-01" }),
      expect.anything(),
    );
  });

  it("normalizes an upper-case UUID before the lookup", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [] });

    store.search(UUID.toUpperCase());
    await runDebounce();

    expect(sessionsService.getApiV1SessionIdsResolve).toHaveBeenCalledWith(
      { partial: UUID, limit: 5, include_trashed: true },
      expect.anything(),
    );
  });

  it("looks up IDs in semantic mode too", async () => {
    const store = createSearchStore(memoryStorage());
    store.setMode("semantic");
    searchService.getApiV1SearchContent.mockResolvedValueOnce(contentResult([]));
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValueOnce({
      total: 1,
      sessions: [idSession(UUID, "proj-b")],
    });

    store.search(UUID);
    await runDebounce();
    await flushMicrotasks();

    expect(store.idMatches.map((session) => session.id)).toEqual([UUID]);
  });

  it.each(["refactor auth", "deadbeef", "ab12"])(
    "does not look up IDs for the text query %j",
    async (query) => {
      const store = createSearchStore(memoryStorage());

      store.search(query);
      await runDebounce();

      expect(sessionsService.getApiV1SessionIdsResolve).not.toHaveBeenCalled();
      expect(store.idMatches).toEqual([]);
    },
  );

  it("skips hydration when no ID contains the query", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [] });

    store.search("123456789");
    await runDebounce();
    await flushMicrotasks();

    expect(sessionsService.getApiV1Sessions).not.toHaveBeenCalled();
    expect(store.idMatches).toEqual([]);
  });

  it("keeps the text results and reports no error when the ID lookup fails", async () => {
    const store = createSearchStore(memoryStorage());
    searchService.getApiV1Search.mockResolvedValueOnce(fullTextResponse("7f1c2a90", 1));
    sessionsService.getApiV1SessionIdsResolve.mockRejectedValueOnce(
      generatedApiError(500, "resolve failed"),
    );

    store.search("7f1c2a90");
    await runDebounce();
    await flushMicrotasks();

    expect(store.results.map((result) => result.session_id)).toEqual(["full-0"]);
    expect(store.error).toBeNull();
    expect(store.idMatches).toEqual([]);
  });

  it("drops ID matches when the query stops looking like an ID", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValueOnce({
      total: 1,
      sessions: [idSession(UUID, "proj-b")],
    });
    store.search("7f1c2a90");
    await runDebounce();
    await flushMicrotasks();
    expect(store.idMatches).toHaveLength(1);

    store.search("7f1c2a90 notes");
    await runDebounce();

    expect(store.idMatches).toEqual([]);
  });

  it("a stale ID lookup cannot overwrite a newer query", async () => {
    const store = createSearchStore(memoryStorage());
    const stale = deferred<ResolveSessionIDsResponse>();
    sessionsService.getApiV1SessionIdsResolve.mockReturnValueOnce(stale.promise as never);
    store.search("7f1c2a90");
    await runDebounce();

    store.search("plain words");
    await runDebounce();
    stale.resolve({ ids: [UUID] });
    await flushMicrotasks();

    expect(sessionsService.getApiV1Sessions).not.toHaveBeenCalled();
    expect(store.idMatches).toEqual([]);
  });

  it("drops the previous query's ID matches as soon as the query changes", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValueOnce({
      total: 1,
      sessions: [idSession(UUID, "proj-b")],
    });
    store.search("7f1c2a90");
    await runDebounce();
    await flushMicrotasks();
    expect(store.idMatches).toHaveLength(1);

    // Before the debounce runs the new lookup, the old matches are gone.
    store.search("7f1c2a91");

    expect(store.idMatches).toEqual([]);
  });

  it("keeps ID matches when only the search mode changes", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValue({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValue({
      total: 1,
      sessions: [idSession(UUID, "proj-b")],
    });
    searchService.getApiV1SearchContent.mockResolvedValue(contentResult([]));
    store.search("7f1c2a90");
    await runDebounce();
    await flushMicrotasks();

    store.setMode("semantic");

    expect(store.idMatches.map((session) => session.id)).toEqual([UUID]);
  });

  it("clear empties ID matches", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValueOnce({
      total: 1,
      sessions: [idSession(UUID, "proj-b")],
    });
    store.search(UUID);
    await runDebounce();
    await flushMicrotasks();
    expect(store.idMatches).toHaveLength(1);

    store.clear();

    expect(store.idMatches).toEqual([]);
  });

  it.each(["fulltext", "semantic", "hybrid"] as const)(
    "includes trashed sessions in %s search by default and omits them when toggled off",
    async (mode) => {
      const store = createSearchStore(memoryStorage());
      store.setMode(mode);
      const deletedAt = "2026-07-02T12:00:00Z";
      searchService.getApiV1Search.mockResolvedValue({
        query: "needle",
        count: 1,
        next: 0,
        results: [
          {
            ...fullTextResponse("needle").results[0]!,
            deleted_at: deletedAt,
          },
        ],
      });
      searchService.getApiV1SearchContent.mockResolvedValue(
        contentResult([
          {
            ...contentMatch("trashed-1", 4, 0.9),
            deleted_at: deletedAt,
          },
        ]),
      );
      const request =
        mode === "fulltext" ? searchService.getApiV1Search : searchService.getApiV1SearchContent;
      expect(store.includeTrashed).toBe(true);

      store.search("needle");
      await runDebounce();
      expect(request).toHaveBeenCalledOnce();
      expect(request.mock.calls[0]![0]).toHaveProperty("include_trashed", true);
      expect(store.results[0]?.deleted_at).toBe(deletedAt);

      store.setIncludeTrashed(false);
      await flushMicrotasks();
      expect(request).toHaveBeenCalledTimes(2);
      expect(request.mock.calls[1]![0]).not.toHaveProperty("include_trashed");

      store.resetIncludeTrashed();
      expect(store.includeTrashed).toBe(true);
    },
  );

  it("re-runs session ID lookups when includeTrashed is toggled", async () => {
    const store = createSearchStore(memoryStorage());
    sessionsService.getApiV1SessionIdsResolve.mockResolvedValue({ ids: [UUID] });
    sessionsService.getApiV1Sessions.mockResolvedValue({
      total: 1,
      sessions: [{ ...idSession(UUID, "proj-b"), deleted_at: "2026-07-02T12:00:00Z" }],
    });
    searchService.getApiV1Search.mockResolvedValue(fullTextResponse("7f1c2a90", 0));

    store.search("7f1c2a90");
    await runDebounce();
    await flushMicrotasks();
    expect(sessionsService.getApiV1SessionIdsResolve).toHaveBeenLastCalledWith(
      { partial: "7f1c2a90", limit: 5, include_trashed: true },
      expect.anything(),
    );
    expect(sessionsService.getApiV1Sessions).toHaveBeenLastCalledWith(
      { ids: UUID, include_trashed: true },
      expect.anything(),
    );
    expect(store.idMatches[0]?.deleted_at).toBe("2026-07-02T12:00:00Z");

    sessionsService.getApiV1SessionIdsResolve.mockResolvedValueOnce({ ids: [] });
    store.setIncludeTrashed(false);
    await flushMicrotasks();
    expect(sessionsService.getApiV1SessionIdsResolve).toHaveBeenLastCalledWith(
      { partial: "7f1c2a90", limit: 5 },
      expect.anything(),
    );
    expect(store.idMatches).toEqual([]);
  });
});
