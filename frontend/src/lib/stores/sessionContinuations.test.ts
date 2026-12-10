import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { SessionContinuationsService } from "../api/generated/index";
import { ApiError } from "../api/runtime.js";
import {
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
    const { byId, parentById, childrenById } = buildCombinedLinkGraph(sessions, logical);

    expect([...ancestorIds("exec", parentById)]).toEqual(["fork", "root"]);
    expect([...subtreeIds("fork", childrenById)].sort()).toEqual(["exec", "fork"]);
    expect(isSubagentHierarchy("sub", byId, parentById)).toBe(true);
    expect(isSubagentHierarchy("sub-fork", byId, parentById)).toBe(true);
    expect(isSubagentHierarchy("exec", byId, parentById)).toBe(false);
  });
});
