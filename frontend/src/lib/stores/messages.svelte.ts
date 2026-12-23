import { SessionsService } from "../api/generated/index";
import type { DbMessage as Message } from "../api/generated/index.js";
import { ApiError, isAbortError, isTransient } from "../api/runtime.js";
import { clearContentCaches } from "../utils/content-parser.js";
import { failureMessage } from "../utils/failure.js";
import { computeMainModelInfo, type ModelEffort } from "../utils/model.js";
import { shareSoleToolResults } from "../utils/messages.js";
import { modelAliases } from "./modelAliases.svelte.js";
import { buildReadProgressToken, readProgress } from "./read-progress.svelte.js";
import { sessions } from "./sessions.svelte.js";

const MESSAGE_PAGE_SIZE = 1000;
const FULL_SESSION_MESSAGE_THRESHOLD = 3_000;

interface FetchPageOptions {
  from: number;
  limit: number;
  direction: "asc" | "desc";
  signal: AbortSignal;
}

const MAX_LOAD_ATTEMPTS = 3;

interface PageQuery {
  from?: number;
  limit: number;
  direction: "asc" | "desc";
}

/** How a read bound to the loaded revision ended: finished, outpaced by a reload, or refused by a moved transcript. */
type RevisionedRead = "done" | "moved" | "reload";

/** How a refresh of the loaded window ended. */
type WindowRefresh = "landed" | "empty" | "superseded";

/** Rows from one transcript revision, as the messages API reported it. */
interface MessagePage {
  messages: Message[];
  revision: string;
}

// A bound read answers 409 once the transcript has moved past the revision it named.
function isRevisionChange(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409;
}

export class MessagesStore {
  // Raw, not deep, state: every change replaces the array, and rows are
  // replaced rather than edited. A deep proxy would wrap each message,
  // tool call and result event the UI reads, with a signal per field,
  // which cost more memory than the transcript text itself.
  messages: Message[] = $state.raw([]);
  loading: boolean = $state(false);
  sessionId: string | null = $state(null);
  messageCount: number = $state(0);
  activeSessionToken: string | null = $state(null);
  activeSessionUnreadOrdinal: number | null = $state(null);
  hasOlder: boolean = $state(false);
  loadingOlder: boolean = $state(false);
  beforePrepend: (() => void) | null = null;
  historyComplete: boolean = $state(false);
  /** Why the last transcript or history read failed; null once a read lands. */
  loadError: string | null = $state(null);
  /** Which read failed, so retryLoad repeats it: the transcript, an older
   * page, or the rest of the history (a forward tail or an ordinal jump). */
  private loadErrorKind: "load" | "older" | "history" = "load";
  /**
   * The transcript revision every row in messages came from, taken from the
   * message responses that delivered them. Null until the first page lands.
   */
  loadedRevision: string | null = $state(null);
  private reloading: boolean = $state(false);
  // The last fully loaded transcript. While a load replaces messages, the
  // header models come from here so they do not flicker. Keeping messages,
  // not a computed winner, lets the grouped model follow an alias map that
  // arrives after the transcript.
  private _stableMessages: Message[] = $state.raw([]);
  private modelSource: Message[] = $derived(this.loading ? this._stableMessages : this.messages);
  mainModelInfo: ModelEffort = $derived(computeMainModelInfo(this.modelSource));
  mainModel: string = $derived(this.mainModelInfo.model);
  /**
   * The main model grouped through [model_aliases], for display. Resume uses
   * mainModel instead, because a group name may not be a model the agent's
   * CLI accepts.
   */
  displayMainModelInfo: ModelEffort = $derived(
    computeMainModelInfo(this.modelSource, modelAliases.map),
  );
  displayMainModel: string = $derived(this.displayMainModelInfo.model);
  private abortController: AbortController | null = null;
  private cancelledSessionId: string | null = null;
  // The session id alone cannot tell a stale load's late 404 apart
  // from the current load for the same session, so failures check
  // this before reporting a missing session.
  private loadGeneration: number = 0;
  private watchGate: number | null = null;
  private loadSessionPromise: Promise<boolean> | null = null;
  private reloadPromise: Promise<boolean> | null = null;
  private reloadSessionId: string | null = null;
  private pendingReload: boolean = false;
  // Settles once every reload asked for during the session's first load has run; they share one pass.
  private reloadAfterLoad: Promise<boolean> | null = null;
  // Failed passes since the last outside reload request, bounded for busy or unavailable sessions.
  private reloadFailures: number = 0;
  // Each window load takes a ticket when it starts; a replacement lands only if no later-started load already replaced the window.
  private loadTicket: number = 0;
  private windowTicket: number = 0;
  // The latest-started full load owns `loading`, so an overtaken one can't clear it under its replacement.
  private loadingOwner: number = 0;
  private loadOlderPromise: Promise<void> | null = null;
  private pendingSessionToken: string | null = null;
  private hasPendingSessionToken: boolean = false;
  private pendingSessionUnreadOrdinal: number | null = null;

  /**
   * The transcript revision the list shows for `sessionId`: null when it shows
   * another session or the backend reports no revision, and undefined while the
   * list is replacing its rows for that session.
   */
  revisionShownFor(sessionId: string): string | null | undefined {
    if (this.sessionId !== sessionId) return null;
    if (this.loadedRevision === null && this.loading) return undefined;
    return this.loadedRevision;
  }

  resumeModelFor(sessionId: string): string {
    return this.sessionId === sessionId &&
      this.historyComplete &&
      !this.loading &&
      !this.loadingOlder &&
      !this.reloading
      ? this.mainModel
      : "";
  }

  async loadSession(id: string, ready?: Promise<unknown>) {
    const resumesCancelledLoad = this.sessionId === id && this.cancelledSessionId === id;
    if (
      this.sessionId === id &&
      !resumesCancelledLoad &&
      (this.messages.length > 0 || this.loading)
    ) {
      return false;
    }
    const promise = this.doLoadSession(id, resumesCancelledLoad, ready).finally(() => {
      if (this.loadSessionPromise === promise) this.loadSessionPromise = null;
    });
    this.loadSessionPromise = promise;
    return promise;
  }

  private async doLoadSession(id: string, resumesCancelledLoad: boolean, ready?: Promise<unknown>) {
    const readMarker = readProgress.get(id);
    if (!resumesCancelledLoad) {
      this.clear();
      this.activeSessionToken = null;
      this.activeSessionUnreadOrdinal = null;
    }
    this.sessionId = id;
    this.cancelledSessionId = null;
    this.loading = true;
    this.loadError = null;
    const owner = ++this.loadingOwner;

    const generation = ++this.loadGeneration;
    const ac = new AbortController();
    this.abortController = ac;
    if (ready) this.watchGate = generation;

    // Taken before the metadata read, so a reload that starts while it is in flight outranks this load.
    const ticket = ++this.loadTicket;
    try {
      let countHint: number | null = null;
      let pendingToken: string | null = null;
      try {
        const sess = await SessionsService.getApiV1SessionsById(
          { id },
          { include_trashed: true },
          { signal: ac.signal },
        );
        countHint = sess.message_count ?? 0;
        pendingToken = buildReadProgressToken(sess);
        this.includeForkContext = sess.relationship_type === "fork";
        // This probe is the only detail fetch a plain click on an
        // already-hydrated sidebar row makes. It reads trashed sessions
        // too, so it shows one trashed behind a cached row as trashed.
        if (this.loadGeneration === generation) {
          sessions.syncActiveTrashState(id, sess);
        }
      } catch (err) {
        if (isAbortError(err)) return false;
        // The same probe detects a session deleted for good behind a
        // cached row.
        if (this.loadGeneration === generation) {
          sessions.markActiveSessionMissing(id, err);
        }
        console.warn("Failed to fetch session metadata:", err);
      }

      if (ready) {
        await ready;
      }
      if (this.watchGate === generation) this.watchGate = null;

      const landed = this.includeForkContext
        ? await this.loadAllMessages(id, ac.signal, undefined, ticket)
        : countHint !== null && countHint > FULL_SESSION_MESSAGE_THRESHOLD
          ? await this.loadProgressively(id, ac.signal, ticket)
          : await this.loadAllMessages(id, ac.signal, countHint ?? undefined, ticket);
      // A load a reload overtook leaves the newer read-progress token in place.
      if (landed && this.sessionId === id) {
        const token = this.acceptedToken(pendingToken);
        this.publishOrDeferSessionToken(
          token,
          null,
          readMarker !== null && readMarker.token !== token,
        );
      }
      return (
        landed &&
        countHint !== null &&
        this.sessionId === id &&
        this.loadGeneration === generation &&
        !ac.signal.aborted
      );
    } catch (err) {
      if (isAbortError(err)) return false;
      if (this.sessionId === id) this.historyComplete = false;
      if (this.loadGeneration === generation) {
        sessions.markActiveSessionMissing(id, err);
      }
      // A reload queued behind this load retries a transient failure with the reload's bounded backoff.
      if (this.loadGeneration === generation && isTransient(err)) void this.reload();
      if (this.sessionId === id && this.loadGeneration === generation) {
        this.failLoad(err, "load");
      }
      return false;
    } finally {
      if (this.sessionId === id && this.loadingOwner === owner) {
        this.loading = false;
        this.updateStableMessages();
      }
    }
  }

  reload(): Promise<boolean> {
    if (this.watchGate === this.loadGeneration)
      return this.loadSessionPromise ?? Promise.resolve(false);
    if (!this.sessionId) return Promise.resolve(false);
    this.reloadFailures = 0;
    if (this.loadSessionPromise) {
      // A reload waiting for the first load has read nothing yet, so it covers
      // every request made before the load lands: they share one pass.
      if (this.reloadAfterLoad) return this.reloadAfterLoad;
      const id = this.sessionId;
      const generation = this.loadGeneration;
      const afterLoad: Promise<boolean> = this.loadSessionPromise.then(() => {
        if (this.reloadAfterLoad === afterLoad) this.reloadAfterLoad = null;
        if (this.sessionId === id && this.loadGeneration === generation) {
          return this.queueReload();
        }
        return false;
      });
      this.reloadAfterLoad = afterLoad;
      return afterLoad;
    }
    return this.queueReload();
  }

  /** Reload, or queue one more pass behind a reload already running for this session. */
  private queueReload(): Promise<boolean> {
    if (!this.sessionId) return Promise.resolve(false);

    if (this.reloadPromise && this.reloadSessionId === this.sessionId) {
      this.pendingReload = true;
      return this.reloadPromise;
    }

    const id = this.sessionId;
    this.reloadSessionId = id;
    this.reloading = true;

    const generation = this.loadGeneration;
    const promise = this.reloadNow(id).then(async (success) => {
      if (this.reloadPromise === promise) {
        this.reloadPromise = null;
        this.reloadSessionId = null;
      }
      const shouldReload = this.pendingReload && this.sessionId === id;
      if (shouldReload) {
        this.pendingReload = false;
        return this.queueReload();
      } else if (this.sessionId === id) {
        this.reloading = false;
      }
      return success && this.loadGeneration === generation && this.sessionId === id;
    });
    this.reloadPromise = promise;
    return promise;
  }

  private failLoad(err: unknown, kind: "load" | "older" | "history") {
    // An unresolved transcript failure keeps its kind, so Retry still runs
    // the load or reload that publishes the read-progress token.
    if (this.loadError === null || this.loadErrorKind !== "load") this.loadErrorKind = kind;
    this.loadError = failureMessage(err);
  }

  /** A history read landed, which settles an earlier history failure. A
   * failed transcript load stays until a load or reload lands, because that
   * read is the one that publishes the session's read-progress token. */
  private historyRecovered() {
    if (this.loadErrorKind !== "load") this.loadError = null;
  }

  /** Repeat the read behind loadError. */
  retryLoad(): Promise<void | boolean> {
    const id = this.sessionId;
    if (!id || this.loadError === null) return Promise.resolve();
    const kind = this.loadErrorKind;
    this.loadError = null;
    if (kind === "older") return this.loadOlder();
    if (kind === "history") return this.ensureHistoryLoaded();
    if (this.messages.length === 0) {
      this.cancelInFlight();
      this.cancelledSessionId = null;
      return this.loadSession(id);
    }
    return this.reload();
  }

  clear() {
    this.cancelInFlight();
    this.messages = [];
    clearContentCaches();
    this.sessionId = null;
    this.cancelledSessionId = null;
    this.loading = false;
    this._stableMessages = [];
    this.messageCount = 0;
    this.includeForkContext = false;
    this.activeSessionToken = null;
    this.activeSessionUnreadOrdinal = null;
    this.hasOlder = false;
    this.loadingOlder = false;
    this.historyComplete = false;
    this.loadedRevision = null;
    this.reloading = false;
    this.reloadPromise = null;
    this.reloadSessionId = null;
    this.pendingReload = false;
    this.reloadFailures = 0;
    this.loadOlderPromise = null;
    this.loadError = null;
    this.pendingSessionToken = null;
    this.hasPendingSessionToken = false;
    this.pendingSessionUnreadOrdinal = null;
  }

  cancelInFlight(): void {
    // A request that rejected just before the abort is not an
    // AbortError, so retire the load's generation as well.
    this.loadGeneration++;
    const hasInFlightRead =
      this.loading ||
      this.loadingOlder ||
      this.reloadPromise !== null ||
      this.loadOlderPromise !== null;
    if (hasInFlightRead && this.abortController && !this.abortController.signal.aborted) {
      this.cancelledSessionId = this.sessionId;
      this.abortController.abort();
      this.abortController = null;
    }
    this.loading = false;
    this.loadingOlder = false;
    this.loadSessionPromise = null;
    this.reloadPromise = null;
    this.reloadSessionId = null;
    this.pendingReload = false;
    this.reloadAfterLoad = null;
    this.loadOlderPromise = null;
  }

  // A fork session's transcript is served with its inherited parent
  // prefix and a synthetic fork-boundary row, whose ordinals come from
  // the parent session and are negative. Paging must then start from the
  // server's first row rather than ordinal 0, and the session's own
  // message_count is not the length of what is shown.
  private includeForkContext = false;

  /** Fetch one page, bound to revision when one is given so a moved transcript answers 409. */
  private async fetchMessagePage(
    id: string,
    query: PageQuery,
    signal: AbortSignal,
    revision: string | null,
  ): Promise<MessagePage> {
    const params = this.includeForkContext ? { ...query, include_fork_context: true } : query;
    const res = await SessionsService.getApiV1SessionsByIdMessages(
      { id },
      revision ? { ...params, expected_revision: revision } : params,
      { signal },
    );
    return {
      messages: shareSoleToolResults(res.messages),
      revision: res.transcript_revision ?? "",
    };
  }

  /** Take a refreshed window that starts at the loaded window's oldest row; false when a later-started load already replaced it. */
  private acceptWindow(page: MessagePage, append: boolean, ticket: number): boolean {
    if (page.revision !== this.loadedRevision && ticket < this.windowTicket) return false;
    clearContentCaches();
    if (page.revision !== this.loadedRevision) {
      // Rows from two transcript revisions never share the list, so a new revision replaces the window.
      this.windowTicket = ticket;
      this.messages = page.messages;
      this.hasOlder = page.messages[0]!.ordinal > 0;
      this.messageCount = Math.max(this.messageCount, page.messages.at(-1)!.ordinal + 1);
    } else {
      const oldest = this.messages[0]?.ordinal ?? 0;
      const newest = this.messages.at(-1)?.ordinal ?? -1;
      const kept = append
        ? page.messages
        : page.messages.filter((m) => m.ordinal >= oldest && m.ordinal <= newest);
      const updates = new Map(kept.map((m) => [m.ordinal, m]));
      const existingOrdinals = new Set(this.messages.map((m) => m.ordinal));
      const appended = append ? page.messages.filter((m) => !existingOrdinals.has(m.ordinal)) : [];
      this.messages = [...this.messages.map((m) => updates.get(m.ordinal) ?? m), ...appended];
    }
    this.loadedRevision = page.revision;
    this.updateStableMessages();
    return true;
  }

  /**
   * Whether a page fetched while the window held revision `held` can join it:
   * the window must not have moved on, and the page must share its revision.
   */
  private pageJoinsWindow(held: string | null, page: MessagePage): boolean {
    return this.loadedRevision === held && (held === null || page.revision === held);
  }

  /** Fetch consecutive pages that all belong to the first page's revision. */
  private async fetchPages(id: string, opts: FetchPageOptions): Promise<MessagePage> {
    const loaded: Message[] = [];
    let from = opts.from;
    let revision: string | null = null;

    for (;;) {
      const res = await this.fetchMessagePage(
        id,
        { from, limit: opts.limit, direction: opts.direction },
        opts.signal,
        revision,
      );
      revision ??= res.revision;
      if (res.messages.length === 0) break;

      loaded.push(...res.messages);

      if (res.messages.length < opts.limit) break;
      const last = res.messages[res.messages.length - 1];
      if (!last) break;

      const nextFrom = opts.direction === "asc" ? last.ordinal + 1 : last.ordinal - 1;
      if (opts.direction === "asc" ? nextFrom <= from : nextFrom >= from) {
        break;
      }
      from = nextFrom;
    }

    return { messages: loaded, revision: revision ?? "" };
  }

  /** Load from the first message; false when the session changed or a later load overtook this one. */
  private async loadAllMessages(
    id: string,
    signal: AbortSignal,
    messageCountHint?: number,
    firstTicket?: number,
  ): Promise<boolean> {
    for (let attempt = 1; ; attempt++) {
      const ticket = attempt === 1 && firstTicket !== undefined ? firstTicket : ++this.loadTicket;
      try {
        return await this.loadAllMessagesOnce(id, signal, ticket, messageCountHint);
      } catch (err) {
        if (!isRevisionChange(err)) throw err;
        // A later load already replaced the window, so this one retires instead of restarting.
        if (ticket < this.windowTicket) return false;
        // A sync landed between pages; start over so every row shares one revision.
        if (attempt >= MAX_LOAD_ATTEMPTS) throw err;
      }
    }
  }

  private async loadAllMessagesOnce(
    id: string,
    signal: AbortSignal,
    ticket: number,
    messageCountHint?: number,
  ): Promise<boolean> {
    // An empty list shows each page as it lands. Rows already on screen stay
    // until the whole replacement has arrived, so a reader below the first
    // page keeps their place.
    const showEachPage = this.messages.length === 0;
    let from: number | undefined = this.includeForkContext ? undefined : 0;
    let loaded: Message[] = [];
    let complete = false;
    let revision: string | null = null;

    for (;;) {
      const currentFrom = from;
      const res = await this.fetchMessagePage(
        id,
        { from, limit: MESSAGE_PAGE_SIZE, direction: "asc" },
        signal,
        revision,
      );
      if (this.sessionId !== id) return false;
      // A load that started later already replaced the window, possibly while this page was in flight.
      if (ticket < this.windowTicket) return false;
      revision ??= res.revision;
      const firstPage = loaded.length === 0;
      loaded = [...loaded, ...res.messages];
      if (showEachPage && (firstPage || res.messages.length > 0)) {
        if (firstPage) this.takeWindow(ticket);
        // Every row on screen now comes from this one revision, so it can be published page by page.
        this.showFromFirstRow(loaded, revision);
      }

      if (res.messages.length < MESSAGE_PAGE_SIZE) {
        complete = true;
        break;
      }
      const nextFrom = res.messages.at(-1)!.ordinal + 1;
      if (currentFrom !== undefined && nextFrom <= currentFrom) break;
      from = nextFrom;
    }

    if (this.sessionId !== id) return false;
    if (!showEachPage) {
      // Swap the whole transcript in at once; an empty one leaves nothing from an earlier revision on screen.
      this.takeWindow(ticket);
      this.showFromFirstRow(loaded, revision);
    }
    // Rows can sync between the metadata read and the row read, so a complete
    // read takes its count from the rows rather than the metadata.
    const newest = this.messages.at(-1);
    const loadedCount = newest ? newest.ordinal + 1 : this.messages.length;
    this.messageCount = complete ? loadedCount : (messageCountHint ?? loadedCount);
    this.historyComplete = complete;
    return true;
  }

  /** Make the load holding `ticket` the owner of the window it is about to replace. */
  private takeWindow(ticket: number) {
    this.windowTicket = ticket;
    this.historyComplete = false;
    // Rows already parsed may come back rewritten under the same IDs and lengths.
    clearContentCaches();
  }

  /** Show rows read from the transcript's first row as the whole window. */
  private showFromFirstRow(rows: Message[], revision: string | null) {
    this.messages = rows;
    this.loadedRevision = revision;
    const newest = rows.at(-1);
    this.messageCount = newest ? newest.ordinal + 1 : 0;
    this.hasOlder = false;
  }

  /** Load the newest page; false when the session changed or a later load overtook this one. */
  private async loadProgressively(
    id: string,
    signal: AbortSignal,
    ticket = ++this.loadTicket,
  ): Promise<boolean> {
    const firstRes = await this.fetchMessagePage(
      id,
      { limit: MESSAGE_PAGE_SIZE, direction: "desc" },
      signal,
      null,
    );
    // A load that started later already replaced the window.
    if (this.sessionId !== id || ticket < this.windowTicket) return false;
    this.windowTicket = ticket;

    // Rows parsed while this page was in flight may come back rewritten under the same IDs and lengths.
    clearContentCaches();
    this.messages = [...firstRes.messages].reverse();
    this.loadedRevision = firstRes.revision;
    this.historyComplete = false;
    const newest = this.messages[this.messages.length - 1];
    this.messageCount = newest ? newest.ordinal + 1 : 0;
    const oldest = this.messages[0]?.ordinal;
    this.hasOlder = oldest !== undefined ? oldest > 0 : false;
    this.historyComplete = !this.hasOlder;
    return true;
  }

  /** Refresh from `from` onward and say whether rows landed, none came back, or a later load overtook this one. */
  private async loadFrom(id: string, from: number, signal: AbortSignal): Promise<WindowRefresh> {
    const ticket = ++this.loadTicket;
    const page = await this.fetchPages(id, {
      from,
      limit: MESSAGE_PAGE_SIZE,
      direction: "asc",
      signal,
    });
    if (this.sessionId !== id) return "superseded";
    if (page.messages.length === 0) return "empty";
    return this.acceptWindow(page, true, ticket) ? "landed" : "superseded";
  }

  async loadOlder() {
    if (!this.sessionId || this.loadOlderPromise || !this.hasOlder || this.messages.length === 0) {
      return this.loadOlderPromise ?? undefined;
    }

    const p = this.doLoadOlder().finally(() => {
      if (this.loadOlderPromise === p) {
        this.loadOlderPromise = null;
      }
    });
    this.loadOlderPromise = p;
    return p;
  }

  private async doLoadOlder() {
    const id = this.sessionId;
    if (!id || this.messages.length === 0) return;

    const oldest = this.messages[0]!.ordinal;
    if (oldest <= 0) {
      this.hasOlder = false;
      this.historyComplete = true;
      this.publishPendingSessionToken(id);
      return;
    }

    const signal = this.abortController?.signal;
    if (!signal || signal.aborted) return;

    this.loadingOlder = true;
    const revision = this.loadedRevision;
    try {
      const res = await this.fetchMessagePage(
        id,
        { from: oldest - 1, limit: MESSAGE_PAGE_SIZE, direction: "desc" },
        signal,
        revision,
      );
      if (this.sessionId !== id) return;
      // A reload replaced the window while this page was in flight.
      if (!this.pageJoinsWindow(revision, res)) return;
      this.loadedRevision = res.revision;
      if (res.messages.length === 0) {
        this.hasOlder = false;
        this.historyComplete = true;
        this.publishPendingSessionToken(id);
        return;
      }
      const chunk = [...res.messages].reverse();
      this.beforePrepend?.();
      this.messages = [...chunk, ...this.messages];
      this.hasOlder = chunk[0]!.ordinal > 0;
      this.historyComplete = !this.hasOlder;
      this.historyRecovered();
      this.publishPendingSessionToken(id);
    } catch (err) {
      if (isAbortError(err)) return;
      if (this.sessionId === id && isRevisionChange(err)) {
        void this.queueReload();
        return;
      }
      if (this.sessionId === id) {
        this.historyComplete = false;
        this.failLoad(err, "older");
      }
    } finally {
      if (this.sessionId === id) {
        this.loadingOlder = false;
      }
    }
  }

  async ensureOrdinalLoaded(targetOrdinal: number) {
    if (!this.sessionId || this.messages.length === 0) return;

    const id = this.sessionId;
    const oldestLoaded = this.messages[0]!.ordinal;
    if (oldestLoaded <= targetOrdinal) return;
    if (!this.hasOlder) return;

    // Several jumps can wait on one load; each rechecks after its turn so they never page the same range twice.
    while (this.loadOlderPromise) {
      await this.loadOlderPromise;
      if (!this.sessionId || this.sessionId !== id) return;
      if (this.messages.length === 0) return;
      if (this.messages[0]!.ordinal <= targetOrdinal || !this.hasOlder) return;
    }

    const p = this.doEnsureOrdinal(id, targetOrdinal).finally(() => {
      if (this.loadOlderPromise === p) {
        this.loadOlderPromise = null;
      }
    });
    this.loadOlderPromise = p;
    return p;
  }

  /** Complete either a missing prefix or a failed forward load for session find. */
  async ensureHistoryLoaded(): Promise<void> {
    const id = this.sessionId;
    const signal = this.abortController?.signal;
    const current = () =>
      this.sessionId === id && this.abortController?.signal === signal && !signal?.aborted;
    if (!id || !signal || !current() || this.loading) return;
    if (this.hasOlder) {
      await this.ensureOrdinalLoaded(0);
      if (!current() || this.hasOlder) return;
    }
    if (this.historyComplete) return;
    if (this.loadOlderPromise) {
      await this.loadOlderPromise;
      if (!current() || this.historyComplete) return;
    }
    const pending = this.loadRemainingMessages(id, signal).finally(() => {
      if (this.loadOlderPromise === pending) this.loadOlderPromise = null;
    });
    this.loadOlderPromise = pending;
    await pending;
  }

  /** Run a read bound to the loaded revision, catching the window up and trying again when the transcript moves under it. */
  private async retryBoundRead(
    id: string,
    read: () => Promise<RevisionedRead>,
    stillNeeded: () => boolean,
  ): Promise<void> {
    for (let attempt = 1; ; attempt++) {
      const outcome = await read();
      if (outcome === "done" || attempt >= MAX_LOAD_ATTEMPTS) return;
      if (outcome === "reload") await this.queueReload();
      if (this.sessionId !== id || !stillNeeded()) return;
    }
  }

  /** Resume the missing tail without removing already loaded rows or their cursor. */
  private loadRemainingMessages(id: string, signal: AbortSignal): Promise<void> {
    const needed = () => !signal.aborted && !this.historyComplete;
    return this.retryBoundRead(
      id,
      async () => {
        // A reload may have dropped back to the newest page, so the prefix needs loading again first.
        if (this.hasOlder) {
          await this.doEnsureOrdinal(id, 0);
          if (this.sessionId !== id || !needed()) return "done";
        }
        return this.loadRemainingMessagesOnce(id, signal);
      },
      needed,
    );
  }

  private async loadRemainingMessagesOnce(
    id: string,
    signal: AbortSignal,
  ): Promise<RevisionedRead> {
    const current = () =>
      this.sessionId === id && this.abortController?.signal === signal && !signal.aborted;
    this.loadingOlder = true;
    try {
      let from = (this.messages.at(-1)?.ordinal ?? -1) + 1;
      let revision = this.loadedRevision;
      for (;;) {
        const res = await this.fetchMessagePage(
          id,
          { from, limit: MESSAGE_PAGE_SIZE, direction: "asc" },
          signal,
          revision,
        );
        if (!current()) return "done";
        // A reload replaced the window while this page was in flight.
        if (!this.pageJoinsWindow(revision, res)) return "moved";
        revision = res.revision;
        this.loadedRevision = revision;
        if (res.messages.length === 0) {
          this.historyComplete = !this.hasOlder;
          break;
        }
        const nextFrom = res.messages.at(-1)!.ordinal + 1;
        if (nextFrom <= from) throw new Error("Session history pagination made no progress");
        // Concurrent SSE refreshes may already have appended some of this page.
        // Preserve their objects and never introduce duplicate ordinals.
        const existing = new Set(this.messages.map((message) => message.ordinal));
        const added = res.messages.filter((message) => {
          if (existing.has(message.ordinal)) return false;
          existing.add(message.ordinal);
          return true;
        });
        clearContentCaches();
        this.messages = [...this.messages, ...added].sort((a, b) => a.ordinal - b.ordinal);
        this.messageCount = Math.max(this.messageCount, this.messages.at(-1)!.ordinal + 1);
        if (res.messages.length < MESSAGE_PAGE_SIZE) {
          this.historyComplete = !this.hasOlder;
          break;
        }
        from = nextFrom;
      }
      this.historyRecovered();
      this.publishPendingSessionToken(id);
      return "done";
    } catch (error) {
      if (isAbortError(error) || !current()) return "done";
      if (isRevisionChange(error)) return "reload";
      this.historyComplete = false;
      this.failLoad(error, "history");
      return "done";
    } finally {
      if (current()) this.loadingOlder = false;
    }
  }

  private doEnsureOrdinal(id: string, targetOrdinal: number): Promise<void> {
    return this.retryBoundRead(
      id,
      () => this.ensureOrdinalOnce(id, targetOrdinal),
      () => {
        const oldest = this.messages[0]?.ordinal;
        return oldest !== undefined && oldest > targetOrdinal && this.hasOlder;
      },
    );
  }

  private async ensureOrdinalOnce(id: string, targetOrdinal: number): Promise<RevisionedRead> {
    const signal = this.abortController?.signal;
    if (!signal || signal.aborted) return "done";

    this.loadingOlder = true;
    try {
      let from = this.messages[0]!.ordinal - 1;
      let lastOldest = this.messages[0]!.ordinal;
      const chunks: Message[][] = [];
      const held = this.loadedRevision;
      let revision = held;

      while (from >= 0) {
        const res = await this.fetchMessagePage(
          id,
          { from, limit: MESSAGE_PAGE_SIZE, direction: "desc" },
          signal,
          revision,
        );
        if (this.sessionId !== id) return "done";
        // A reload replaced the window while this page was in flight.
        if (this.loadedRevision !== held || (revision !== null && res.revision !== revision)) {
          return "moved";
        }
        revision = res.revision;
        if (res.messages.length === 0) {
          this.hasOlder = false;
          this.historyComplete = true;
          break;
        }

        const chunk = [...res.messages].reverse();
        chunks.push(chunk);
        const chunkOldest = chunk[0]!.ordinal;

        if (chunkOldest <= targetOrdinal) break;
        if (chunkOldest >= lastOldest) break;

        lastOldest = chunkOldest;
        from = chunkOldest - 1;
      }

      if (this.sessionId !== id) return "done";

      if (chunks.length > 0) {
        const oldest = this.messages[0]?.ordinal ?? Infinity;
        const merged = chunks
          .reverse()
          .flat()
          .filter((message) => message.ordinal < oldest);
        this.messages = [...merged, ...this.messages];
        this.loadedRevision = revision;
      }

      const oldestNow = this.messages[0]?.ordinal;
      this.hasOlder = oldestNow !== undefined && oldestNow > 0;
      this.historyComplete = !this.hasOlder;
      this.historyRecovered();
      this.publishPendingSessionToken(id);
      return "done";
    } catch (err) {
      if (isAbortError(err)) return "done";
      if (this.sessionId === id && isRevisionChange(err)) return "reload";
      if (this.sessionId === id) {
        this.historyComplete = false;
        this.failLoad(err, "history");
      }
      return "done";
    } finally {
      if (this.sessionId === id) {
        this.loadingOlder = false;
      }
    }
  }

  private async reloadNow(id: string) {
    const signal = this.abortController?.signal;
    if (!signal || signal.aborted) return false;

    const previousToken = this.activeSessionToken;

    try {
      const sess = await SessionsService.getApiV1SessionsById(
        { id },
        { include_trashed: true },
        { signal },
      );
      if (this.sessionId !== id) return false;
      // Taken after the session read: older history that joined the window
      // meanwhile shares its revision, so the reader has already seen it.
      const previousMessages = this.messages;

      this.includeForkContext = sess.relationship_type === "fork";
      const pendingToken = buildReadProgressToken(sess);
      const newCount = sess.message_count ?? 0;
      const oldCount = this.messageCount;
      let landed = true;
      if (sess.transcript_revision && sess.transcript_revision === this.loadedRevision) {
        // The session still names the revision on screen, so its rows have not changed since
        // they were read and need no second read. Read progress below still settles for them.
      } else if (this.includeForkContext) {
        // Inherited context rows have negative ordinals, which the
        // ordinal-addressed window refresh cannot request.
        landed = await this.fullReload(id, signal);
      } else if (newCount === oldCount) {
        const refreshed = await this.refreshLoadedWindow(id, signal);
        if (this.sessionId !== id) return false;
        if (refreshed === "superseded") {
          landed = false;
        } else if (refreshed === "empty") {
          // No window to refresh, or it came back empty because the transcript shrank underneath it.
          // An empty session with no rows has nothing to reload, so it skips the full load and its loading state.
          if (newCount > 0 || this.messages.length > 0) {
            landed = await this.fullReload(id, signal, newCount);
          }
        } else {
          const newest = this.messages[this.messages.length - 1];
          this.historyComplete =
            this.messages[0]?.ordinal === 0 && newest?.ordinal === oldCount - 1;
        }
      } else if (newCount > oldCount && this.messages.length > 0) {
        const oldestOrdinal = this.messages[0]!.ordinal;
        const refreshed = await this.loadFrom(id, oldestOrdinal, signal);
        if (this.sessionId !== id) return false;

        const newest = this.messages[this.messages.length - 1];
        if (refreshed === "superseded") {
          landed = false;
        } else if (refreshed === "empty" || !newest || newest.ordinal < newCount - 1) {
          // An empty refresh, or one that stops short of the count, means the transcript shrank underneath the window.
          landed = await this.fullReload(id, signal, newCount);
        } else {
          // The refresh read to the transcript's end. Another sync can land between the metadata
          // and row reads, so the rows may run past the count the metadata reported.
          this.messageCount = Math.max(newCount, newest.ordinal + 1);
          this.historyComplete = this.messages[0]?.ordinal === 0;
        }
      } else {
        landed = await this.fullReload(id, signal, newCount);
      }

      // A reload a newer load overtook leaves that load's read-progress token in place.
      if (landed && this.sessionId === id) {
        this.loadError = null;
        const token = this.acceptedToken(pendingToken);
        const unreadOrdinal =
          token !== previousToken ? earliestChangedOrdinal(previousMessages, this.messages) : null;
        this.publishOrDeferSessionToken(token, unreadOrdinal);
      }
      return landed && this.sessionId === id && !signal.aborted;
    } catch (err) {
      if (isAbortError(err)) return false;
      const transient = isTransient(err);
      if (this.sessionId === id && (isRevisionChange(err) || transient)) {
        if (++this.reloadFailures < MAX_LOAD_ATTEMPTS) {
          if (transient) await new Promise((resolve) => setTimeout(resolve, 300));
          if (this.sessionId === id && !signal.aborted) this.pendingReload = true;
          return false;
        }
        if (isRevisionChange(err)) return false;
      }
      if (this.sessionId === id) {
        this.historyComplete = false;
        this.failLoad(err, "load");
      }
      return false;
    }
  }

  /** The read-progress token for the rows on screen: their revision, or the metadata's when the backend reports none. */
  private acceptedToken(metadataToken: string | null): string | null {
    return this.loadedRevision?.trim() || metadataToken;
  }

  private publishOrDeferSessionToken(
    token: string | null,
    unreadOrdinal: number | null,
    deferForOlder: boolean = true,
  ) {
    if (this.hasOlder && deferForOlder) {
      this.pendingSessionToken = token;
      this.hasPendingSessionToken = true;
      this.pendingSessionUnreadOrdinal = 0;
      return;
    }
    this.pendingSessionToken = null;
    this.hasPendingSessionToken = false;
    this.pendingSessionUnreadOrdinal = null;
    this.activeSessionToken = token;
    this.activeSessionUnreadOrdinal = unreadOrdinal;
  }

  private publishPendingSessionToken(id: string) {
    if (this.sessionId !== id || this.hasOlder || !this.hasPendingSessionToken) {
      return;
    }
    // Rows may have been replaced since the token was deferred, so publish the revision now on screen.
    this.activeSessionToken = this.acceptedToken(this.pendingSessionToken);
    this.activeSessionUnreadOrdinal = this.pendingSessionUnreadOrdinal;
    this.pendingSessionToken = null;
    this.hasPendingSessionToken = false;
    this.pendingSessionUnreadOrdinal = null;
  }

  private async refreshLoadedWindow(id: string, signal: AbortSignal): Promise<WindowRefresh> {
    const oldest = this.messages[0];
    const newest = this.messages[this.messages.length - 1];
    if (!oldest || !newest) return "empty";

    const ticket = ++this.loadTicket;
    const refreshed = await this.fetchPages(id, {
      from: oldest.ordinal,
      limit: MESSAGE_PAGE_SIZE,
      direction: "asc",
      signal,
    });
    if (this.sessionId !== id) return "superseded";
    if (refreshed.messages.length === 0) return "empty";
    return this.acceptWindow(refreshed, false, ticket) ? "landed" : "superseded";
  }

  /** Reload from scratch; false when the session changed or a later load overtook this one. */
  private async fullReload(
    id: string,
    signal: AbortSignal,
    messageCountHint?: number,
  ): Promise<boolean> {
    clearContentCaches();
    // Keep a visible failure alert (and its Retry button) mounted while a
    // background transient reload runs instead of swapping it for a spinner.
    const showLoading = this.loadError === null;
    const owner = showLoading ? ++this.loadingOwner : 0;
    if (showLoading) this.loading = true;
    try {
      return messageCountHint !== undefined && messageCountHint > FULL_SESSION_MESSAGE_THRESHOLD
        ? await this.loadProgressively(id, signal)
        : await this.loadAllMessages(id, signal, messageCountHint);
    } finally {
      if (this.sessionId === id) {
        if (showLoading && this.loadingOwner === owner) {
          this.loading = false;
        }
        this.updateStableMessages();
      }
    }
  }

  private updateStableMessages() {
    this._stableMessages = this.messages;
  }
}

function earliestChangedOrdinal(previous: Message[], current: Message[]): number | null {
  const previousByOrdinal = new Map(previous.map((message) => [message.ordinal, message]));
  const currentByOrdinal = new Map(current.map((message) => [message.ordinal, message]));
  const ordinals = new Set([...previousByOrdinal.keys(), ...currentByOrdinal.keys()]);
  let earliest: number | null = null;
  for (const ordinal of ordinals) {
    const before = previousByOrdinal.get(ordinal);
    const after = currentByOrdinal.get(ordinal);
    if (before !== undefined && after !== undefined && transcriptMessageEqual(before, after)) {
      continue;
    }
    earliest = earliest === null ? ordinal : Math.min(earliest, ordinal);
  }
  return earliest;
}

function transcriptMessageEqual(before: Message, after: Message): boolean {
  const visibleContent = (message: Message) => ({
    role: message.role,
    content: message.content,
    thinkingText: message.thinking_text,
    timestamp: message.timestamp,
    hasThinking: message.has_thinking,
    hasToolUse: message.has_tool_use,
    isSystem: message.is_system,
    model: message.model,
    reasoningEffort: message.reasoning_effort ?? "",
    contextTokens: message.context_tokens,
    outputTokens: message.output_tokens,
    hasContextTokens: message.has_context_tokens ?? false,
    hasOutputTokens: message.has_output_tokens ?? false,
    sourceSubtype: message.source_subtype ?? "",
    isCompactBoundary: message.is_compact_boundary ?? false,
    toolCalls: (message.tool_calls ?? []).map((call) => ({
      toolName: call.tool_name,
      category: call.category ?? "",
      toolUseId: call.tool_use_id ?? "",
      inputJson: call.input_json ?? "",
      skillName: call.skill_name ?? "",
      resultContent: call.result_content ?? "",
      subagentSessionId: call.subagent_session_id ?? "",
      resultEvents: (call.result_events ?? []).map((event) => ({
        toolUseId: event.tool_use_id ?? "",
        agentId: event.agent_id ?? "",
        subagentSessionId: event.subagent_session_id ?? "",
        source: event.source,
        status: event.status,
        content: event.content,
        timestamp: event.timestamp ?? "",
        eventIndex: event.event_index,
      })),
    })),
  });
  return JSON.stringify(visibleContent(before)) === JSON.stringify(visibleContent(after));
}

export const messages = new MessagesStore();
