// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { DbMessage as Message } from "../api/generated/index.js";
const api = vi.hoisted(() => ({
  getSession: vi.fn<(id: string) => Promise<unknown>>(),
  getMessages:
    vi.fn<
      (id: string, params?: PageParams, options?: { signal?: AbortSignal }) => Promise<unknown>
    >(),
}));
vi.mock("../api/generated/index", () => ({
  SessionsService: {
    getApiV1SessionsById: vi.fn(({ id }: { id: string }) => api.getSession(id)),
    getApiV1SessionsByIdMessages: vi.fn(
      (path: { id: string }, params: PageParams, options?: { signal?: AbortSignal }) =>
        api.getMessages(path.id, params, options),
    ),
  },
}));
vi.mock("../api/runtime.js", () => ({
  ApiError: class ApiError extends Error {
    constructor(
      public readonly status: number,
      message: string,
    ) {
      super(message);
    }
  },
  isAbortError: (error: unknown) => error instanceof DOMException && error.name === "AbortError",
}));
vi.mock("./sessions.svelte.js", () => ({ sessions: { markActiveSessionMissing: vi.fn() } }));
vi.mock("./read-progress.svelte.js", () => ({
  buildReadProgressToken: () => null,
  readProgress: { get: () => null },
}));
import { ApiError } from "../api/runtime.js";
import { MessagesStore } from "./messages.svelte.js";

interface PageParams {
  from?: number;
  limit?: number;
  direction?: string;
  expected_revision?: string;
}

/** What the list showed when the store made a request. */
interface Shown {
  request: "session" | "page";
  rows: number;
  first: number | undefined;
  last: number | undefined;
}

function row(sessionId: string, ordinal: number): Message {
  return {
    has_context_tokens: false,
    has_output_tokens: false,
    id: 50_000 + ordinal,
    ordinal,
    session_id: sessionId,
    role: ordinal % 2 === 0 ? "user" : "assistant",
    content: `row ${ordinal}`,
    content_length: `row ${ordinal}`.length,
    has_thinking: false,
    thinking_text: "",
    has_tool_use: false,
    is_system: false,
    model: "",
    context_tokens: 0,
    output_tokens: 0,
    timestamp: "2026-01-01T00:00:00Z",
  };
}

function ordinals(from: number, to: number): number[] {
  return Array.from({ length: to - from + 1 }, (_, i) => from + i);
}

/**
 * A session served the way the backend pages it: ascending reads start at
 * `from` or the first row, every page names the transcript revision, and a
 * read bound to an older revision is refused with 409. Every request also
 * records what the store's list shows at that moment, so a test can check
 * the list between the steps of a reload whichever requests the store makes.
 * With `revisions: false` it answers like a backend that reports none.
 */
function serve(
  store: MessagesStore,
  rows: Message[],
  meta: { message_count: number; relationship_type?: string },
  { revisions = true } = {},
) {
  const state = { rows, revision: 1, meta };
  const shown: Shown[] = [];
  const servedOrdinals: number[] = [];
  const pageReads = { inFlight: 0, mostAtOnce: 0 };
  let hold: {
    matches: (params: PageParams) => boolean;
    arrived: () => void;
    gate: Promise<void>;
  } | null = null;
  let sessionHold: { arrived: () => void; gate: Promise<void> } | null = null;
  const revision = () => (revisions ? String(state.revision) : "");
  const record = (request: Shown["request"]) =>
    shown.push({
      request,
      rows: store.messages.length,
      first: store.messages[0]?.ordinal,
      last: store.messages.at(-1)?.ordinal,
    });
  api.getSession.mockImplementation(async (id: string) => {
    record("session");
    if (sessionHold) {
      const current = sessionHold;
      sessionHold = null;
      current.arrived();
      await current.gate;
    }
    return { id, ...state.meta, transcript_revision: revision() };
  });
  api.getMessages.mockImplementation(async (_id: string, params: PageParams = {}) => {
    record("page");
    pageReads.mostAtOnce = Math.max(pageReads.mostAtOnce, ++pageReads.inFlight);
    try {
      if (hold?.matches(params)) {
        const current = hold;
        hold = null;
        current.arrived();
        await current.gate;
      }
      if (params.expected_revision && params.expected_revision !== revision()) {
        throw new ApiError(409, "transcript revision does not match");
      }
      const limit = params.limit ?? 1000;
      // Descending reads end at `from` (or the last row) and come back newest first.
      const page =
        params.direction === "desc"
          ? state.rows
              .filter((message) => params.from === undefined || message.ordinal <= params.from)
              .slice(-limit)
              .reverse()
          : state.rows
              .filter((message) => params.from === undefined || message.ordinal >= params.from)
              .slice(0, limit);
      servedOrdinals.push(...page.map((message) => message.ordinal));
      return { messages: page, count: page.length, transcript_revision: revision() };
    } finally {
      pageReads.inFlight--;
    }
  });
  return {
    state,
    shown,
    servedOrdinals,
    pageReads,
    /** Forget what earlier requests recorded. */
    reset() {
      shown.length = 0;
      servedOrdinals.length = 0;
    },
    /** Hold the next session read until release is called. */
    holdNextSession() {
      let arrived!: () => void;
      const arrival = new Promise<void>((resolve) => (arrived = resolve));
      let release!: () => void;
      const gate = new Promise<void>((resolve) => (release = resolve));
      sessionHold = { arrived, gate };
      return { arrived: arrival, release };
    },
    /** Hold the next page request that matches until release is called. */
    holdNext(matches: (params: PageParams) => boolean) {
      let arrived!: () => void;
      const arrival = new Promise<void>((resolve) => (arrived = resolve));
      let release!: () => void;
      const gate = new Promise<void>((resolve) => (release = resolve));
      hold = { matches, arrived, gate };
      return { arrived: arrival, release };
    },
  };
}

/** Let every request the store has queued reach the fake backend. */
function settle() {
  return new Promise<void>((resolve) => setTimeout(resolve, 0));
}

const stores: MessagesStore[] = [];
function newStore() {
  const store = new MessagesStore();
  stores.push(store);
  return store;
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(console, "warn").mockImplementation(() => {});
});
afterEach(() => {
  stores.splice(0).forEach((store) => store.clear());
  vi.restoreAllMocks();
});

describe("a reload of a transcript already on screen", () => {
  // A reload that starts over reads the transcript from its first page. Showing
  // each page as it lands would drop the list to 1,000 rows between pages, and
  // a reader below them would lose their place (see
  // e2e/transcript-reading-position.spec.ts).
  it("keeps a forked transcript whole while the fork's rows reload", async () => {
    const inherited = ordinals(-601, -2).map((ordinal) => row("parent", ordinal));
    const boundary = {
      ...row("fork", -1),
      role: "system",
      is_system: true,
      source_subtype: "fork_boundary",
    };
    const own = ordinals(0, 899).map((ordinal) => row("fork", ordinal));
    const store = newStore();
    const backend = serve(store, [...inherited, boundary, ...own], {
      message_count: 900,
      relationship_type: "fork",
    });
    await store.loadSession("fork");
    expect(store.messages).toHaveLength(1501);

    // One new message syncs, and the fork reloads.
    backend.state.rows = [...backend.state.rows, row("fork", 900)];
    backend.state.meta = { ...backend.state.meta, message_count: 901 };
    backend.state.revision++;
    backend.reset();
    await store.reload();

    expect(backend.shown.length, "requests the reload made").toBeGreaterThan(1);
    expect(
      backend.shown.filter((s) => s.rows < 1501 || s.first !== -601 || s.last! < 899),
      "requests that found the list cut short",
    ).toEqual([]);
    expect(store.messages.map((message) => message.ordinal)).toEqual(ordinals(-601, 900));
  });

  it("keeps the transcript whole when the session count trails its rows", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 1499).map((ordinal) => row("live", ordinal)),
      { message_count: 1500 },
    );
    await store.loadSession("live");
    expect(store.messages).toHaveLength(1500);

    // The metadata read sees one new message and the row read sees two,
    // because another sync landed between them.
    backend.state.rows = [...backend.state.rows, row("live", 1500), row("live", 1501)];
    backend.state.meta = { message_count: 1501 };
    backend.state.revision++;
    backend.reset();
    await store.reload();

    expect(backend.shown.length, "requests the reload made").toBeGreaterThan(1);
    expect(
      backend.shown.filter((s) => s.rows < 1500 || s.first !== 0 || s.last! < 1499),
      "requests that found the list cut short",
    ).toEqual([]);
    expect(store.messages.map((message) => message.ordinal)).toEqual(ordinals(0, 1501));
  });

  it("takes rows that run past the session count without reading them again", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 1499).map((ordinal) => row("live", ordinal)),
      { message_count: 1500 },
    );
    await store.loadSession("live");

    backend.state.rows = [...backend.state.rows, row("live", 1500), row("live", 1501)];
    backend.state.meta = { message_count: 1501 };
    backend.state.revision++;
    backend.reset();
    await store.reload();

    expect(store.messages.map((message) => message.ordinal)).toEqual(ordinals(0, 1501));
    expect(store.messageCount, "count taken from the rows").toBe(1502);
    // Starting over would read every row a second time.
    expect(backend.servedOrdinals.length, "rows the reload read").toBe(
      new Set(backend.servedOrdinals).size,
    );
  });
});

describe("older history that lands during a reload", () => {
  // The reload compares the rows it read with the rows on screen to find where
  // unread messages start. A page of older history that joins the window
  // while the reload waits for the session is not new to the reader.
  it("marks only the appended rows as unread", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 3499).map((ordinal) => row("live", ordinal)),
      { message_count: 3500 },
    );
    await store.loadSession("live");
    await store.loadOlder();
    await store.loadOlder();
    expect(store.messages[0]?.ordinal).toBe(500);

    // The last page of history is in flight when the reload starts.
    const lastPage = backend.holdNext((params) => params.direction === "desc");
    const older = store.loadOlder();
    await lastPage.arrived;
    const sessionRead = backend.holdNextSession();
    const reload = store.reload();
    await sessionRead.arrived;

    lastPage.release();
    await older;
    expect(store.messages[0]?.ordinal).toBe(0);

    backend.state.rows = [...backend.state.rows, row("live", 3500)];
    backend.state.revision++;
    backend.state.meta = { message_count: 3501 };
    sessionRead.release();
    await reload;

    expect(store.messages.at(-1)?.ordinal).toBe(3500);
    expect(store.activeSessionUnreadOrdinal).toBe(3500);
  });
});

describe("a reload asked for while the session first loads", () => {
  // The session watch asks for a reload as soon as it connects, which is
  // usually while the transcript is still loading.
  it("waits for the first load to land, then reloads once", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 1499).map((ordinal) => row("live", ordinal)),
      { message_count: 1500 },
    );
    const secondPage = backend.holdNext((params) => params.from === 1000);
    const load = store.loadSession("live");
    await secondPage.arrived;
    backend.reset();

    const reloads = [store.reload(), store.reload()];
    await settle();
    expect(backend.pageReads.mostAtOnce, "page reads in flight at once").toBe(1);

    secondPage.release();
    await Promise.all([load, ...reloads]);
    expect(backend.pageReads.mostAtOnce, "page reads in flight at once").toBe(1);
    // One session read for both requests, made once the first load's rows were all on screen.
    expect(backend.shown.filter((s) => s.request === "session")).toEqual([
      { request: "session", rows: 1500, first: 0, last: 1499 },
    ]);
    expect(store.messages.map((message) => message.ordinal)).toEqual(ordinals(0, 1499));
    expect(store.loading).toBe(false);
  });
});

describe("a reload when the transcript has not changed", () => {
  it("does not read rows again while the session names the revision on screen", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 2).map((ordinal) => row("live", ordinal)),
      { message_count: 3 },
    );
    await store.loadSession("live");
    const shownBefore = store.messages;
    backend.reset();

    await store.reload();

    expect(backend.shown.map((s) => s.request)).toEqual(["session"]);
    expect(store.messages).toBe(shownBefore);
  });

  it("reads the rows again when the backend reports no revision", async () => {
    const store = newStore();
    const backend = serve(
      store,
      ordinals(0, 2).map((ordinal) => row("live", ordinal)),
      { message_count: 3 },
      { revisions: false },
    );
    await store.loadSession("live");
    backend.state.rows = [
      { ...row("live", 0), content: "rewritten" },
      ...backend.state.rows.slice(1),
    ];
    backend.reset();

    await store.reload();

    expect(backend.shown.map((s) => s.request)).toContain("page");
    expect(store.messages.map((message) => message.content)).toEqual([
      "rewritten",
      "row 1",
      "row 2",
    ]);
  });
});
