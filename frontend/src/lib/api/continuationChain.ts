import { SessionContinuationsService, type DbSessionContinuationChain } from "./generated/index.js";

/** Fetches the logical continuation tree and direct neighbors of a session. */
export async function fetchSessionContinuationChain(
  sessionId: string,
  signal?: AbortSignal,
): Promise<DbSessionContinuationChain> {
  return SessionContinuationsService.getApiV1SessionsByIdContinuationChain(
    { id: sessionId },
    { signal },
  );
}
