import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { SessionContinuationsService } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import {
  activeLogicalParents,
  ancestorIds,
  buildCombinedLinkGraph,
  createSessionContinuationsStore,
  isSubagentHierarchy,
  subtreeIds,
  type SessionContinuation,
} from "./sessionContinuations.svelte.js";

vi.mock("../api/generated/index", () => ({
  SessionContinuationsService: {
    getApiV1SessionContinuations: vi.fn(),
    putApiV1SessionsByIdContinuation: vi.fn(),
    deleteApiV1SessionsByIdContinuation: vi.fn(),
  },
}));

const service = SessionContinuationsService as unknown as Record<
  | "getApiV1SessionContinuations"
  | "putApiV1SessionsByIdContinuation"
  | "deleteApiV1SessionsByIdContinuation",
  ReturnType<typeof vi.fn>
>;

function edge(sessionId: string, previousId: string): SessionContinuation {
  return {
    session_id: sessionId,
    previous_session_id: previousId,
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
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

describe("SessionContinuationsStore", () => {
  let store: ReturnType<typeof createSessionContinuationsStore>;

  beforeEach(async () => {
    vi.clearAllMocks();
    service.getApiV1SessionContinuations.mockResolvedValue({
      continuations: [edge("exec-1", "plan")],
      editable: true,
    });
    store = createSessionContinuationsStore();
    await store.load();
  });

  it("populates maps and tolerates missing fields on older servers", async () => {
    expect(store.editable).toBe(true);
    expect(store.previousBySession.get("exec-1")).toBe("plan");
    expect(store.nextBySession.get("plan")).toEqual(["exec-1"]);
    expect(store.hasRelation("plan")).toBe(true);
    expect(store.hasRelation("exec-1")).toBe(true);
    expect(store.hasRelation("other")).toBe(false);

    service.getApiV1SessionContinuations.mockResolvedValue({} as never);
    await store.refresh();
    expect(store.continuations).toEqual([]);
    expect(store.editable).toBe(false);
  });

  it("optimistically applies setPrevious and reconciles server response", async () => {
    const req = deferred<SessionContinuation>();
    service.putApiV1SessionsByIdContinuation.mockReturnValue(req.promise);

    const pending = store.setPrevious("exec-2", "exec-1");
    expect(store.previousBySession.get("exec-2")).toBe("exec-1");
    expect(service.putApiV1SessionsByIdContinuation).toHaveBeenCalledWith(
      { id: "exec-2" },
      { previous_session_id: "exec-1" },
    );

    const serverEdge = {
      session_id: "exec-2",
      previous_session_id: "exec-1",
      created_at: "2026-10-02T00:00:00Z",
      updated_at: "2026-10-02T00:00:00Z",
    };
    req.resolve(serverEdge);
    await pending;

    expect(store.continuations.find((c) => c.session_id === "exec-2")).toEqual(serverEdge);
  });

  it("rolls back and reloads when setPrevious or clearPrevious fails", async () => {
    service.putApiV1SessionsByIdContinuation.mockRejectedValue(new ApiError(400, "cycle"));
    await expect(store.setPrevious("plan", "exec-1")).rejects.toThrow("cycle");
    expect(store.previousBySession.has("plan")).toBe(false);
    expect(store.previousBySession.get("exec-1")).toBe("plan");

    service.deleteApiV1SessionsByIdContinuation.mockRejectedValue(new ApiError(500, "boom"));
    await expect(store.clearPrevious("exec-1")).rejects.toThrow("boom");
    expect(store.previousBySession.get("exec-1")).toBe("plan");
  });

  it("clears a link optimistically and calls DELETE", async () => {
    service.deleteApiV1SessionsByIdContinuation.mockResolvedValue(undefined);
    await store.clearPrevious("exec-1");
    expect(service.deleteApiV1SessionsByIdContinuation).toHaveBeenCalledWith({ id: "exec-1" });
    expect(store.continuations).toEqual([]);
    expect(store.hasRelation("plan")).toBe(false);
  });

  it("queues a follow-up fetch when refresh is called during an in-flight read", async () => {
    const first = deferred<{ continuations: SessionContinuation[]; editable: boolean }>();
    const second = deferred<{ continuations: SessionContinuation[]; editable: boolean }>();
    service.getApiV1SessionContinuations
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise);

    const p1 = store.refresh();
    const p2 = store.refresh();

    first.resolve({ continuations: [edge("exec-1", "plan")], editable: true });
    await Promise.resolve();
    second.resolve({
      continuations: [edge("exec-1", "plan"), edge("exec-2", "exec-1")],
      editable: true,
    });

    await Promise.all([p1, p2]);
    expect(service.getApiV1SessionContinuations).toHaveBeenCalledTimes(3);
    expect(store.previousBySession.get("exec-2")).toBe("exec-1");
  });

  it("reuses an in-flight read when load is called before initial load finishes", async () => {
    const fresh = createSessionContinuationsStore();
    const req = deferred<{ continuations: SessionContinuation[]; editable: boolean }>();
    service.getApiV1SessionContinuations.mockClear();
    service.getApiV1SessionContinuations.mockReturnValueOnce(req.promise);

    const p1 = fresh.refresh();
    const p2 = fresh.load();
    req.resolve({ continuations: [edge("exec-1", "plan")], editable: true });

    await Promise.all([p1, p2]);
    expect(service.getApiV1SessionContinuations).toHaveBeenCalledTimes(1);
    expect(fresh.previousBySession.get("exec-1")).toBe("plan");
  });

  it("keeps revision and array stable when refresh returns unchanged links", async () => {
    const revBefore = store.revision;
    const listBefore = store.continuations;

    service.getApiV1SessionContinuations.mockResolvedValueOnce({
      continuations: [edge("exec-1", "plan")],
      editable: true,
    });
    await store.refresh();

    expect(store.revision).toBe(revBefore);
    expect(store.continuations).toBe(listBefore);

    service.getApiV1SessionContinuations.mockResolvedValueOnce({
      continuations: [edge("exec-1", "plan"), edge("exec-2", "exec-1")],
      editable: true,
    });
    await store.refresh();

    expect(store.revision).toBe(revBefore + 1);
    expect(store.previousBySession.get("exec-2")).toBe("exec-1");
  });

  it("defers refresh while setPrevious is in flight and reconciles afterward", async () => {
    const write = deferred<SessionContinuation>();
    service.putApiV1SessionsByIdContinuation.mockReturnValueOnce(write.promise);
    // If refresh ran immediately while PUT was in flight, the server could still
    // return the pre-write list and overwrite the optimistic link. Deferring
    // until the write settles preserves optimistic state and fetches the post-write state.
    service.getApiV1SessionContinuations.mockImplementationOnce(async () => {
      if (writeSettled) {
        return {
          continuations: [
            edge("exec-1", "plan"),
            edge("exec-2", "exec-1"),
            edge("ext-child", "exec-2"),
          ],
          editable: true,
        };
      }
      return {
        continuations: [edge("exec-1", "plan")],
        editable: true,
      };
    });

    let writeSettled = false;
    const writePromise = store.setPrevious("exec-2", "exec-1");
    // External SSE arrives while the local PUT is still in flight.
    const refreshPromise = store.refresh();
    await Promise.resolve();
    await Promise.resolve();

    // Optimistic state must stay intact while the write is in flight.
    expect(store.previousBySession.get("exec-2")).toBe("exec-1");

    writeSettled = true;
    write.resolve(edge("exec-2", "exec-1"));
    await Promise.all([writePromise, refreshPromise]);

    expect(store.previousBySession.get("exec-2")).toBe("exec-1");
    expect(store.previousBySession.get("ext-child")).toBe("exec-2");
  });
});

describe("combined link graph helpers", () => {
  it("tracks ancestors, subtrees, and subagent hierarchy across native and logical links", () => {
    const sessions = [
      { id: "root" },
      { id: "fork", parent_session_id: "root", relationship_type: "fork" },
      { id: "exec" },
      { id: "sub", parent_session_id: "root", relationship_type: "subagent" },
      { id: "sub-fork", parent_session_id: "sub", relationship_type: "fork" },
    ];
    const logical = new Map([["exec", "fork"]]);
    const { byId, parentById, parentsById, childrenById } = buildCombinedLinkGraph(
      sessions,
      logical,
    );

    expect([...ancestorIds("exec", parentsById)]).toEqual(["fork", "root"]);
    expect([...subtreeIds("fork", childrenById)].sort()).toEqual(["exec", "fork"]);
    expect(isSubagentHierarchy("sub", byId, parentById)).toBe(true);
    expect(isSubagentHierarchy("sub-fork", byId, parentById)).toBe(true);
    expect(isSubagentHierarchy("exec", byId, parentById)).toBe(false);
  });

  it("keeps a stored link whose child gained a native parent in the cycle checks", () => {
    // b's link to a is inactive because a sync gave b the native parent n.
    const sessions = [
      { id: "a" },
      { id: "b", parent_session_id: "n", relationship_type: "continuation" },
      { id: "c" },
      { id: "n" },
    ];
    const logical = new Map([
      ["b", "a"],
      ["c", "b"],
    ]);
    const { parentById, parentsById, childrenById } = buildCombinedLinkGraph(sessions, logical);

    expect(parentById.get("b")).toBe("n");
    expect([...ancestorIds("c", parentsById)].sort()).toEqual(["a", "b", "n"]);
    expect([...subtreeIds("a", childrenById)].sort()).toEqual(["a", "b", "c"]);
  });
});

describe("activeLogicalParents", () => {
  it("leaves out links whose child has a native parent or is a subagent", () => {
    const sessions = [
      { id: "plan" },
      { id: "exec" },
      { id: "native", parent_session_id: "root", relationship_type: "continuation" },
      { id: "sub", relationship_type: "subagent" },
    ];
    const logical = new Map([
      ["exec", "plan"],
      ["native", "plan"],
      ["sub", "plan"],
      ["unloaded", "plan"],
    ]);

    expect(activeLogicalParents(sessions, logical)).toEqual(new Map([["exec", "plan"]]));
  });

  it("breaks a stored cycle at its smallest session ID and keeps the sessions below it", () => {
    const sessions = [{ id: "d" }, { id: "c" }, { id: "b" }, { id: "a" }];
    const logical = new Map([
      ["b", "a"],
      ["c", "b"],
      ["a", "c"],
      ["d", "c"],
    ]);

    expect(activeLogicalParents(sessions, logical)).toEqual(
      new Map([
        ["b", "a"],
        ["c", "b"],
        ["d", "c"],
      ]),
    );
  });
});
