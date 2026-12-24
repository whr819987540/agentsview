import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { SessionEndMarksService } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import {
  branchSessions,
  createSessionEndMarksStore,
  lastActivity,
  rowSessions,
  sessionEndMarks,
  type EndMarkKind,
  type EndMarkSession,
  type EndMarkState,
} from "./sessionEndMarks.svelte.js";
import { buildSessionGroups, rowEndMarkTarget } from "./sessionGroups.js";

vi.mock("../api/generated/index", () => ({
  SessionEndMarksService: {
    getApiV1SessionEndMarks: vi.fn(),
    putApiV1SessionsByIdEnded: vi.fn(),
    deleteApiV1SessionsByIdEnded: vi.fn(),
  },
}));

const service = SessionEndMarksService as unknown as Record<
  "getApiV1SessionEndMarks" | "putApiV1SessionsByIdEnded" | "deleteApiV1SessionsByIdEnded",
  ReturnType<typeof vi.fn>
>;

function session(
  id: string,
  endedAt: string | null,
  startedAt: string | null = null,
  parent: string | null = null,
): EndMarkSession {
  return {
    id,
    parent_session_id: parent,
    ended_at: endedAt,
    started_at: startedAt,
    created_at: "2026-10-01T00:00:00Z",
  };
}

/**
 * A fake server. It applies a request only when the test lets it succeed,
 * and in the order the test lets requests through, so tests can fail
 * requests, reorder them, or take the server down.
 */
class FakeServer {
  marks = new Map<string, string>();
  /** The kind of each mark; a mark without one is listed without a kind,
   *  as a server from before kinds does. */
  kinds = new Map<string, EndMarkKind>();
  /** The state of each mark; a mark without one is listed without a state,
   *  as a server from before later marks does. */
  states = new Map<string, EndMarkState>();
  /** The time the server stamps on new marks. */
  stampAt = "2026-10-01T10:00:00Z";
  down = false;
  /** When set, writes wait in `waiting` until the test releases them. */
  holdWrites = false;
  waiting: Array<{ key: string; ok: () => void; fail: (error: unknown) => void }> = [];
  log: string[] = [];

  list() {
    if (this.down) return Promise.reject(new TypeError("Failed to fetch"));
    return Promise.resolve({
      marks: [...this.marks].map(([session_id, activity_at]) => ({
        session_id,
        activity_at,
        kind: this.kinds.get(session_id),
        state: this.states.get(session_id),
      })),
      editable: true,
    });
  }

  write<T>(key: string, apply: () => T): Promise<T> {
    this.log.push(`sent ${key}`);
    if (this.down) return Promise.reject(new TypeError("Failed to fetch"));
    if (!this.holdWrites) {
      this.log.push(`applied ${key}`);
      return Promise.resolve(apply());
    }
    return new Promise<T>((resolve, reject) => {
      this.waiting.push({
        key,
        ok: () => {
          this.log.push(`applied ${key}`);
          resolve(apply());
        },
        fail: reject,
      });
    });
  }

  release(key: string, outcome: "ok" | Error = "ok") {
    const index = this.waiting.findIndex((w) => w.key === key);
    if (index < 0) throw new Error(`no request ${key} is waiting`);
    const [w] = this.waiting.splice(index, 1);
    if (outcome === "ok") w!.ok();
    else w!.fail(outcome);
  }
}

let server: FakeServer;

/** Lets every pending promise callback run. */
async function settle() {
  for (let i = 0; i < 10; i++) await Promise.resolve();
}

beforeEach(() => {
  vi.clearAllMocks();
  server = new FakeServer();
  service.getApiV1SessionEndMarks.mockImplementation(() => server.list());
  service.putApiV1SessionsByIdEnded.mockImplementation(
    ({ id }: { id: string }, params?: { kind?: EndMarkKind; state?: EndMarkState }) =>
      server.write(`put ${id}`, () => {
        const kind = params?.kind ?? "row";
        const state = params?.state ?? "done";
        server.marks.set(id, server.stampAt);
        server.kinds.set(id, kind);
        server.states.set(id, state);
        return { session_id: id, activity_at: server.stampAt, kind, state };
      }),
  );
  service.deleteApiV1SessionsByIdEnded.mockImplementation(
    ({ id }: { id: string }, params?: { kind?: EndMarkKind; state?: EndMarkState }) =>
      server.write(`delete ${id}`, () => {
        if ((server.kinds.get(id) ?? "row") !== (params?.kind ?? "row")) return;
        if ((server.states.get(id) ?? "done") !== (params?.state ?? "done")) return;
        server.marks.delete(id);
        server.kinds.delete(id);
        server.states.delete(id);
      }),
  );
});

afterEach(() => {
  vi.useRealTimers();
});

describe("lastActivity", () => {
  it("takes the latest end, falling back to start and creation", () => {
    expect(
      lastActivity([
        session("a", "2026-10-01T10:00:00Z"),
        session("b", null, "2026-10-01T11:00:00Z"),
        session("c", null),
      ]),
    ).toBe("2026-10-01T11:00:00Z");
  });

  it("compares times, not strings", () => {
    // "00Z" sorts after "00.5Z" as text, but ".5Z" is the later instant.
    expect(
      lastActivity([session("a", "2026-10-01T10:00:00Z"), session("b", "2026-10-01T10:00:00.5Z")]),
    ).toBe("2026-10-01T10:00:00.5Z");
  });

  it("treats an empty end time as missing", () => {
    expect(lastActivity([session("a", "", "2026-10-01T09:00:00Z")])).toBe("2026-10-01T09:00:00Z");
  });
});

describe("rowSessions", () => {
  it("puts the shown session first and keeps the rest of the group", () => {
    const root = session("root", "2026-10-01T10:00:00Z");
    const cont = session("cont", "2026-10-01T11:00:00Z");
    expect(rowSessions(root, [cont, root]).map((s) => s.id)).toEqual(["root", "cont"]);
    expect(rowSessions(root).map((s) => s.id)).toEqual(["root"]);
  });
});

describe("branchSessions", () => {
  it("lists the shown session, then its descendants, not its parent or siblings", () => {
    const root = session("root", null);
    const fork = session("fork", null, null, "root");
    const forkSub = session("forksub", null, null, "fork");
    const nested = session("nested", null, null, "forksub");
    const sibling = session("sibling", null, null, "root");
    expect(branchSessions(fork, [root, nested, sibling, fork, forkSub]).map((s) => s.id)).toEqual([
      "fork",
      "forksub",
      "nested",
    ]);
    expect(branchSessions(fork).map((s) => s.id)).toEqual(["fork"]);
  });

  it("stops at a parent cycle", () => {
    const a = session("a", null, null, "b");
    const b = session("b", null, null, "a");
    expect(branchSessions(a, [a, b]).map((s) => s.id)).toEqual(["a", "b"]);
  });
});

describe("SessionEndMarksStore", () => {
  let store: ReturnType<typeof createSessionEndMarksStore>;

  beforeEach(async () => {
    server.marks.set("done", "2026-10-01T10:00:00Z");
    store = createSessionEndMarksStore();
    await store.load();
  });

  it("shows a marked session as ended until it has newer activity", () => {
    expect(store.editable).toBe(true);
    expect(store.isEnded([session("done", "2026-10-01T10:00:00Z")])).toBe(true);
    expect(store.isEnded([session("done", "2026-10-01T10:00:00.001Z")])).toBe(false);
    expect(store.isEnded([session("other", "2026-10-01T09:00:00Z")])).toBe(false);
  });

  it("clears a row's mark when another session in the row is newer", () => {
    const root = session("done", "2026-10-01T10:00:00Z");
    expect(store.isEnded([root, session("subagent", "2026-10-01T09:59:00Z")])).toBe(true);
    expect(store.isEnded([root, session("continuation", "2026-10-01T10:05:00Z")])).toBe(false);
  });

  it("counts a mark on any session of the row", () => {
    const row = [session("root", "2026-10-01T09:00:00Z"), session("done", "2026-10-01T10:00:00Z")];
    expect(store.isEnded(row)).toBe(true);
  });

  it("marks the shown session and keeps the time the server stamped", async () => {
    // The server saw a continuation this client has not loaded.
    server.stampAt = "2026-10-03T08:00:00Z";
    const row = [session("root", "2026-10-01T09:00:00Z"), session("cont", "2026-10-02T08:00:00Z")];

    await store.mark(row);

    expect(service.putApiV1SessionsByIdEnded).toHaveBeenCalledWith(
      { id: "root" },
      { kind: "row", state: "done" },
    );
    expect(store.marks.get("root")).toEqual({
      at: "2026-10-03T08:00:00Z",
      kind: "row",
      state: "done",
    });
    expect(store.isEnded([...row, session("unloaded", "2026-10-03T08:00:00Z")])).toBe(true);
  });

  it("removes every mark on the row's sessions", async () => {
    server.marks.set("root", "2026-10-01T10:00:00Z");
    server.marks.set("cont", "2026-10-01T10:00:00Z");
    await store.refresh();
    const row = [
      session("root", "2026-10-01T09:00:00Z"),
      session("cont", "2026-10-01T10:00:00Z"),
      session("sub", null),
    ];

    await store.toggle(row);

    expect(service.deleteApiV1SessionsByIdEnded.mock.calls.map(([arg]: unknown[]) => arg)).toEqual([
      { id: "root" },
      { id: "cont" },
    ]);
    expect(store.isEnded(row)).toBe(false);
  });

  it("shows a change at once, before the server answers", async () => {
    server.holdWrites = true;
    const row = [session("open", "2026-10-01T10:00:00Z")];

    const marking = store.mark(row);

    expect(store.isEnded(row)).toBe(true);
    await settle();
    server.release("put open");
    await marking;
    expect(store.isEnded(row)).toBe(true);
  });

  it("drops a failed mark even when another mark is still in flight", async () => {
    server.holdWrites = true;
    const a = [session("a", "2026-10-01T10:00:00Z")];
    const b = [session("b", "2026-10-01T10:00:00Z")];
    const markingA = store.mark(a).catch((error: unknown) => error);
    const markingB = store.mark(b);
    await settle();

    server.release("put a", new ApiError(404, "session not found"));
    expect(await markingA).toBeInstanceOf(ApiError);
    expect(store.isEnded(a)).toBe(false);
    expect(store.isEnded(b)).toBe(true);

    server.release("put b");
    await markingB;
    await settle();
    expect([...store.marks.keys()].sort()).toEqual([...server.marks.keys()].sort());
  });

  it("drops a failed mark while the server is unreachable", async () => {
    server.down = true;
    const row = [session("open", "2026-10-01T10:00:00Z")];

    await expect(store.mark(row)).rejects.toThrow("Failed to fetch");
    await settle();

    expect(store.isEnded(row)).toBe(false);
    expect(store.isEnded([session("done", "2026-10-01T10:00:00Z")])).toBe(true);
  });

  it("reads the marks again after the last change, catching drift", async () => {
    server.holdWrites = true;
    const row = [session("open", "2026-10-01T10:00:00Z")];
    const marking = store.mark(row);
    // Another tab removes a mark meanwhile.
    server.marks.delete("done");
    await settle();
    server.release("put open");
    await marking;
    await settle();

    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(2);
    expect([...store.marks.keys()]).toEqual(["open"]);
  });

  it("sends a session's requests in the order the user made them", async () => {
    server.holdWrites = true;
    const row = [session("open", "2026-10-01T10:00:00Z")];

    const marking = store.toggle(row);
    const unmarking = store.toggle(row);
    expect(store.isEnded(row)).toBe(false);
    await settle();
    expect(server.log).toEqual(["sent put open"]);

    server.release("put open");
    await marking;
    await settle();
    expect(server.log).toEqual(["sent put open", "applied put open", "sent delete open"]);
    expect(store.isEnded(row)).toBe(false);

    server.release("delete open");
    await unmarking;
    await settle();
    expect(server.marks.has("open")).toBe(false);
    expect(store.isEnded(row)).toBe(false);
  });

  it("does not let a read that overlapped a change undo it", async () => {
    let answerStaleRead!: () => void;
    service.getApiV1SessionEndMarks.mockImplementationOnce(() => {
      const before = server.list();
      return new Promise((resolve) => {
        answerStaleRead = () => resolve(before);
      });
    });
    const refreshing = store.refresh();
    const row = [session("open", "2026-10-01T10:00:00Z")];

    await store.mark(row);
    answerStaleRead();
    await refreshing;

    expect(store.isEnded(row)).toBe(true);
    expect(server.marks.has("open")).toBe(true);
  });
});

describe("SessionEndMarksStore kinds", () => {
  const root = session("root", "2026-10-01T09:00:00Z");
  const fork = session("fork", "2026-10-01T10:00:00Z", null, "root");
  const forkSub = session("forksub", "2026-10-01T10:30:00Z", null, "fork");
  const sibling = session("sibling", "2026-10-01T11:00:00Z", null, "root");
  const row = [root, fork, forkSub, sibling];
  const branch = branchSessions(fork, row);
  let store: ReturnType<typeof createSessionEndMarksStore>;

  beforeEach(async () => {
    store = createSessionEndMarksStore();
    await store.load();
  });

  it("marks a branch without marking its row", async () => {
    server.stampAt = "2026-10-01T10:30:00Z";

    await store.mark(branch, "branch");

    expect(service.putApiV1SessionsByIdEnded).toHaveBeenCalledWith(
      { id: "fork" },
      { kind: "branch", state: "done" },
    );
    expect(store.isEnded(branch, "branch")).toBe(true);
    expect(store.isEnded(row)).toBe(false);
    expect(store.sortsAsEnded(row)).toBe(false);
  });

  it("leaves branches unmarked when their row is marked", async () => {
    server.stampAt = "2026-10-01T11:00:00Z";

    await store.mark(row);

    expect(store.isEnded(row)).toBe(true);
    expect(store.isEnded(branch, "branch")).toBe(false);
  });

  it("ends a branch mark with new activity inside the branch only", async () => {
    server.stampAt = "2026-10-01T10:30:00Z";
    await store.mark(branch, "branch");

    const resumedSibling = session("sibling", "2026-10-01T12:00:00Z", null, "root");
    expect(
      store.isEnded(branchSessions(fork, [root, fork, forkSub, resumedSibling]), "branch"),
    ).toBe(true);
    const resumedSub = session("forksub", "2026-10-01T12:00:00Z", null, "fork");
    expect(store.isEnded(branchSessions(fork, [root, fork, resumedSub, sibling]), "branch")).toBe(
      false,
    );
  });

  it("reads a branch mark only on the branch's own session", async () => {
    server.marks.set("forksub", "2026-10-01T10:30:00Z");
    server.kinds.set("forksub", "branch");
    await store.refresh();

    expect(store.isEnded(branchSessions(forkSub, row), "branch")).toBe(true);
    expect(store.isEnded(branch, "branch")).toBe(false);
  });

  it("removes only the marks of the kind it toggles", async () => {
    server.marks.set("root", "2026-10-01T11:00:00Z");
    server.marks.set("fork", "2026-10-01T10:30:00Z");
    server.kinds.set("fork", "branch");
    await store.refresh();
    expect(store.isEnded(row)).toBe(true);

    await store.toggle(row);

    expect(service.deleteApiV1SessionsByIdEnded.mock.calls).toEqual([
      [{ id: "root" }, { kind: "row", state: "done" }],
    ]);
    expect(store.isEnded(row)).toBe(false);
    expect(store.isEnded(branch, "branch")).toBe(true);

    await store.toggle(branch, "branch");

    expect(service.deleteApiV1SessionsByIdEnded).toHaveBeenLastCalledWith(
      { id: "fork" },
      { kind: "branch", state: "done" },
    );
    expect(store.isEnded(branch, "branch")).toBe(false);
    expect(server.marks.size).toBe(0);
  });

  it("replaces a row mark on the same session with a branch mark", async () => {
    server.marks.set("fork", "2026-10-01T11:00:00Z");
    await store.refresh();
    expect(store.marks.get("fork")).toEqual({
      at: "2026-10-01T11:00:00Z",
      kind: "row",
      state: "done",
    });
    server.stampAt = "2026-10-01T10:30:00Z";

    await store.mark(branch, "branch");

    expect(store.marks.get("fork")).toEqual({
      at: "2026-10-01T10:30:00Z",
      kind: "branch",
      state: "done",
    });
    expect(store.isEnded(row)).toBe(false);
  });

  it("reads the marks again when a branch outlives its mark", async () => {
    server.marks.set("fork", "2026-10-01T10:30:00Z");
    server.kinds.set("fork", "branch");
    await store.refresh();
    service.getApiV1SessionEndMarks.mockClear();

    store.syncWithRows([row]);
    await settle();
    expect(service.getApiV1SessionEndMarks).not.toHaveBeenCalled();

    store.syncWithRows([
      [root, fork, session("forksub", "2026-10-01T12:00:00Z", null, "fork"), sibling],
    ]);
    await settle();
    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(1);
  });
});

describe("SessionEndMarksStore logical continuations", () => {
  /** A session the user linked as the logical continuation of `previous`. */
  function linked(id: string, endedAt: string, previous: string): EndMarkSession {
    return { ...session(id, endedAt), logical_parent_id: previous };
  }
  let store: ReturnType<typeof createSessionEndMarksStore>;

  beforeEach(() => {
    store = createSessionEndMarksStore();
  });

  it("does not read again for a mark whose session is linked under a newer one", async () => {
    server.marks.set("early", "2026-10-01T10:00:00Z");
    await store.load();
    service.getApiV1SessionEndMarks.mockClear();
    const early = linked("early", "2026-10-01T10:00:00Z", "late");

    store.syncWithRows([[session("late", "2026-10-01T12:00:00Z"), early]]);
    store.syncWithRows([[session("late", "2026-10-01T13:00:00Z"), early]]);
    await settle();

    // The server keeps the mark through activity above the link, so the
    // row's newer activity is no reason to read again.
    expect(service.getApiV1SessionEndMarks).not.toHaveBeenCalled();
    expect(store.isEnded([session("late", "2026-10-01T13:00:00Z"), early])).toBe(false);
    expect(store.isEnded([session("early", "2026-10-01T10:00:00Z")])).toBe(true);
  });

  it("reads once, not on every load, for a mark the server keeps", async () => {
    server.marks.set("early", "2026-10-01T10:00:00Z");
    await store.load();
    service.getApiV1SessionEndMarks.mockClear();
    const early = session("early", "2026-10-01T10:00:00Z");

    // A newer session linked below: the server keeps the mark, as its
    // activity predates the link.
    store.syncWithRows([[early, linked("late", "2026-10-01T12:00:00Z", "early")]]);
    await settle();
    store.syncWithRows([[early, linked("late", "2026-10-01T12:00:00Z", "early")]]);
    await settle();
    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(1);
    expect(store.marks.has("early")).toBe(true);

    // New activity below the link can end the mark: read again.
    store.syncWithRows([[early, linked("late", "2026-10-01T13:00:00Z", "early")]]);
    await settle();
    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(2);
  });
});

describe("SessionEndMarksStore adopted teammates", () => {
  /** A listed session; the archive links neither of these to the other. */
  function listed(id: string, endedAt: string, teammate = false) {
    return {
      ...session(id, endedAt, "2026-10-01T09:00:00Z"),
      started_at: "2026-10-01T09:00:00Z",
      ended_at: endedAt,
      created_at: "2026-10-01T09:00:00Z",
      project: "alpha",
      machine: "local",
      agent: "claude",
      message_count: 3,
      is_teammate: teammate,
    };
  }

  /** The row the sidebar shows for a lead and the teammate it adopted, with
   *  the lead first. */
  function adoptedRow(leadEnd: string, mateEnd: string) {
    const lead = listed("lead", leadEnd);
    const groups = buildSessionGroups([lead, listed("mate", mateEnd, true)]);
    expect(groups.map((g) => g.sessions.map((s) => s.id).sort())).toEqual([["lead", "mate"]]);
    return rowSessions(
      groups[0]!.sessions.find((s) => s.id === "lead")!,
      groups[0]!.sessions,
    );
  }

  let store: ReturnType<typeof createSessionEndMarksStore>;

  beforeEach(async () => {
    store = createSessionEndMarksStore();
    await store.load();
    // The server stamps the activity of the lead's own tree.
    server.stampAt = "2026-10-01T10:00:00Z";
  });

  it("keeps a row ended when a teammate it adopted is newer", async () => {
    const row = adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T10:30:00Z");

    const marked = store.toggle(row);
    expect(store.isEnded(row)).toBe(true);
    await marked;
    await settle();

    // The button used to light up and go out again here.
    expect(store.isEnded(row)).toBe(true);
    expect(store.sortsAsEnded(row)).toBe(true);
    // The next click removes the mark instead of setting it again.
    await store.toggle(row);
    expect(store.isEnded(row)).toBe(false);
    expect(server.marks.size).toBe(0);
  });

  it("ends the mark with new activity of the row's own sessions", async () => {
    const marked = store.mark(adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T10:30:00Z"));
    // The mark shows the time the server will stamp before it answers.
    expect(store.marks.get("lead")?.at).toBe("2026-10-01T10:00:00Z");
    await marked;
    expect(store.isEnded(adoptedRow("2026-10-01T10:45:00Z", "2026-10-01T10:30:00Z"))).toBe(false);
  });

  it("does not read the marks again for activity the server leaves out", async () => {
    await store.mark(adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T10:30:00Z"));
    await settle();
    service.getApiV1SessionEndMarks.mockClear();

    store.syncWithRows([adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T11:00:00Z")]);
    await settle();
    expect(service.getApiV1SessionEndMarks).not.toHaveBeenCalled();

    store.syncWithRows([adoptedRow("2026-10-01T11:30:00Z", "2026-10-01T11:00:00Z")]);
    await settle();
    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(1);
  });

  it("judges a mark the teammate held before its adoption by the teammate's activity", async () => {
    server.marks.set("mate", "2026-10-01T10:30:00Z");
    await store.refresh();
    service.getApiV1SessionEndMarks.mockClear();

    store.syncWithRows([adoptedRow("2026-10-01T11:30:00Z", "2026-10-01T10:30:00Z")]);
    await settle();
    expect(service.getApiV1SessionEndMarks).not.toHaveBeenCalled();

    const resumed = adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T11:00:00Z");
    expect(store.isEnded(resumed)).toBe(false);
    store.syncWithRows([resumed]);
    await settle();
    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(1);
  });

  it("keeps showing a later mark the teammate held before its adoption", async () => {
    server.marks.set("mate", "2026-10-01T10:30:00Z");
    server.states.set("mate", "later");
    await store.refresh();

    expect(store.isLater(adoptedRow("2026-10-01T10:00:00Z", "2026-10-01T11:00:00Z"))).toBe(true);
  });
});

describe("rowEndMarkTarget", () => {
  function row(id: string, parent: string | null, relationship: string | null) {
    return {
      ...session(id, "2026-10-01T10:00:00Z", "2026-10-01T09:00:00Z", parent),
      started_at: "2026-10-01T09:00:00Z",
      ended_at: "2026-10-01T10:00:00Z",
      created_at: "2026-10-01T09:00:00Z",
      relationship_type: relationship,
      project: "alpha",
      machine: "local",
      agent: "claude",
      message_count: 3,
    };
  }
  function covered(target: ReturnType<typeof rowEndMarkTarget>) {
    return [target.kind, target.sessions.map((s) => s.id)];
  }
  const root = row("root", null, null);
  const fork = row("fork", "root", "fork");
  const forkSub = row("forksub", "fork", "subagent");

  afterEach(() => {
    sessionEndMarks.marks = new Map();
  });

  it("covers the row of a listed root", () => {
    expect(covered(rowEndMarkTarget(root, [fork, root, forkSub]))).toEqual([
      "row",
      ["root", "fork", "forksub"],
    ]);
    expect(covered(rowEndMarkTarget(root))).toEqual(["row", ["root"]]);
  });

  it("covers only the branch of a fork or continuation without its parent", () => {
    expect(covered(rowEndMarkTarget(fork, [forkSub, fork]))).toEqual([
      "branch",
      ["fork", "forksub"],
    ]);
    expect(covered(rowEndMarkTarget(row("cont", "root", "continuation")))).toEqual([
      "branch",
      ["cont"],
    ]);
    expect(
      covered(rowEndMarkTarget({ ...row("linked", null, null), logical_parent_id: "root" })),
    ).toEqual(["branch", ["linked"]]);
  });

  it("covers the row of a subagent or teammate without its parent", () => {
    expect(covered(rowEndMarkTarget(row("sub", "root", "subagent")))).toEqual(["row", ["sub"]]);
    expect(covered(rowEndMarkTarget({ ...row("mate", "root", null), is_teammate: true }))).toEqual([
      "row",
      ["mate"],
    ]);
  });

  it.each(["done", "later"] as const)("keeps to a %s row mark the row already holds", (state) => {
    const at = "2026-10-01T10:00:00Z";
    sessionEndMarks.marks = new Map([["fork", { at, kind: "row", state }]]);
    const target = rowEndMarkTarget(fork, [fork, forkSub]);
    expect(target.kind).toBe("row");
    expect(sessionEndMarks.isEnded(target.sessions, target.kind)).toBe(state === "done");
    expect(sessionEndMarks.isLater(target.sessions, target.kind)).toBe(state === "later");

    sessionEndMarks.marks = new Map([["fork", { at, kind: "branch", state }]]);
    expect(rowEndMarkTarget(fork, [fork, forkSub]).kind).toBe("branch");
  });

  it("sorts a marked fork without its parent with the inactive rows", () => {
    const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString();
    const recentFork = { ...fork, ended_at: minutesAgo(4) };
    const other = { ...row("other", null, null), ended_at: minutesAgo(8) };
    const order = () => buildSessionGroups([recentFork, other]).map((group) => group.key);
    expect(order()).toEqual(["fork", "other"]);

    sessionEndMarks.marks = new Map([
      ["fork", { at: recentFork.ended_at, kind: "branch", state: "done" }],
    ]);
    expect(order()).toEqual(["other", "fork"]);
  });
});

describe("SessionEndMarksStore later marks", () => {
  const root = session("root", "2026-10-01T09:00:00Z");
  const fork = session("fork", "2026-10-01T10:00:00Z", null, "root");
  const forkSub = session("forksub", "2026-10-01T10:30:00Z", null, "fork");
  const sibling = session("sibling", "2026-10-01T11:00:00Z", null, "root");
  const row = [root, fork, forkSub, sibling];
  const branch = branchSessions(fork, row);
  let store: ReturnType<typeof createSessionEndMarksStore>;

  beforeEach(async () => {
    store = createSessionEndMarksStore();
    await store.load();
  });

  it("marks a row later without ending it", async () => {
    server.stampAt = "2026-10-01T11:00:00Z";

    await store.toggleLater(row);

    expect(service.putApiV1SessionsByIdEnded).toHaveBeenCalledWith(
      { id: "root" },
      { kind: "row", state: "later" },
    );
    expect(store.isLater(row)).toBe(true);
    expect(store.isEnded(row)).toBe(false);
    expect(store.sortsAsEnded(row)).toBe(false);
    expect(server.states.get("root")).toBe("later");
  });

  it("lights only the state set last", async () => {
    server.stampAt = "2026-10-01T11:00:00Z";

    await store.toggle(row);
    expect([store.isEnded(row), store.isLater(row)]).toEqual([true, false]);

    await store.toggleLater(row);
    expect([store.isEnded(row), store.isLater(row)]).toEqual([false, true]);
    expect(server.states.get("root")).toBe("later");

    await store.toggle(row);
    expect([store.isEnded(row), store.isLater(row)]).toEqual([true, false]);
    expect(server.states.get("root")).toBe("done");
    expect(service.deleteApiV1SessionsByIdEnded).not.toHaveBeenCalled();
  });

  it("keeps a later mark through newer activity", async () => {
    server.marks.set("fork", "2026-10-01T10:30:00Z");
    server.kinds.set("fork", "branch");
    server.states.set("fork", "later");
    await store.refresh();
    service.getApiV1SessionEndMarks.mockClear();
    const resumed = [root, fork, session("forksub", "2026-10-01T12:00:00Z", null, "fork"), sibling];

    expect(store.isLater(branchSessions(fork, resumed), "branch")).toBe(true);
    store.syncWithRows([resumed]);
    await settle();
    expect(service.getApiV1SessionEndMarks).not.toHaveBeenCalled();
  });

  it("removes only the later mark when toggled off", async () => {
    server.stampAt = "2026-10-01T10:30:00Z";
    await store.toggleLater(branch, "branch");

    await store.toggleLater(branch, "branch");

    expect(service.deleteApiV1SessionsByIdEnded).toHaveBeenCalledWith(
      { id: "fork" },
      { kind: "branch", state: "later" },
    );
    expect(store.isLater(branch, "branch")).toBe(false);
    expect(server.marks.size).toBe(0);
  });

  it("clears a done mark on another session of the row when marking it later", async () => {
    // An older client put the row's done mark on the continuation.
    server.marks.set("sibling", "2026-10-01T11:00:00Z");
    await store.refresh();
    expect(store.isEnded(row)).toBe(true);
    server.stampAt = "2026-10-01T11:00:00Z";

    await store.toggleLater(row);

    expect(service.deleteApiV1SessionsByIdEnded).toHaveBeenCalledWith(
      { id: "sibling" },
      { kind: "row", state: "done" },
    );
    expect([store.isEnded(row), store.isLater(row)]).toEqual([false, true]);
    expect([...server.marks.keys()]).toEqual(["root"]);
  });

  it("reads marks from a server without states as done", async () => {
    server.marks.set("root", "2026-10-01T11:00:00Z");
    await store.refresh();

    expect(store.marks.get("root")?.state).toBe("done");
    expect(store.isLater(row)).toBe(false);
  });
});

describe("SessionEndMarksStore sort holds", () => {
  it("sorts a toggled row as it did before until the holds are released", async () => {
    const store = createSessionEndMarksStore();
    await store.load();
    const row = [session("open", "2026-10-01T10:00:00Z")];

    store.holdSortPlace(row);
    await store.mark(row);
    expect(store.isEnded(row)).toBe(true);
    expect(store.sortsAsEnded(row)).toBe(false);

    // Toggling again keeps the place the row had before the first toggle.
    store.holdSortPlace(row);
    await store.unmark(row);
    await store.mark(row);
    expect(store.sortsAsEnded(row)).toBe(false);

    store.releaseSortHolds();
    expect(store.sortsAsEnded(row)).toBe(true);
  });
});

describe("SessionEndMarksStore loading", () => {
  it("retries a failed first read", async () => {
    vi.useFakeTimers();
    server.down = true;
    server.marks.set("done", "2026-10-01T10:00:00Z");
    const store = createSessionEndMarksStore();

    await store.load();
    expect(store.editable).toBe(false);

    server.down = false;
    await vi.advanceTimersByTimeAsync(2_000);

    expect(store.editable).toBe(true);
    expect(store.isEnded([session("done", "2026-10-01T10:00:00Z")])).toBe(true);
  });

  it("treats an answer without marks as a failed read", async () => {
    vi.useFakeTimers();
    service.getApiV1SessionEndMarks.mockResolvedValueOnce({ entries: [] });
    server.marks.set("done", "2026-10-01T10:00:00Z");
    const store = createSessionEndMarksStore();

    await expect(store.refresh()).resolves.toBeUndefined();
    expect(store.editable).toBe(false);

    await vi.advanceTimersByTimeAsync(2_000);
    expect(store.isEnded([session("done", "2026-10-01T10:00:00Z")])).toBe(true);
  });

  it("retries a failed first read on the next sidebar load", async () => {
    server.down = true;
    const store = createSessionEndMarksStore();
    await store.load();
    server.down = false;
    service.getApiV1SessionEndMarks.mockClear();

    store.syncWithRows([[session("a", "2026-10-01T10:00:00Z")]]);
    await settle();

    expect(service.getApiV1SessionEndMarks).toHaveBeenCalledTimes(1);
    expect(store.editable).toBe(true);
  });

  it("reads again when asked, so marks the server dropped disappear", async () => {
    server.marks.set("done", "2026-10-01T10:00:00Z");
    const store = createSessionEndMarksStore();
    await store.load();

    server.marks.clear();
    await store.refresh();

    expect(store.marks.size).toBe(0);
  });
});
