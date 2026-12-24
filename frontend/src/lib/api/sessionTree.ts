import { SessionsService } from "./generated/index.js";
import type { SessionTreeResponse } from "./generated/index.js";

export async function fetchSessionTree(
  sessionId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<SessionTreeResponse> {
  return SessionsService.getApiV1SessionsByIdTree({ id: sessionId }, { signal: opts.signal });
}
