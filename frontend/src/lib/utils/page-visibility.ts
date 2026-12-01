/**
 * Page visibility for background work.
 *
 * A hidden tab shows nothing, so live refreshes, polls and tickers wait until
 * the tab is visible again and then catch up once. Browsers report a tab as
 * hidden while it is in the background or its window is minimized.
 */

type Listener = () => void;

/**
 * How long after the tab becomes visible the catch-up starts. The catch-up
 * runs in a task of its own, after every visibilitychange handler, including
 * the ones that reopen the live stream and probe the daemon (health.ts).
 *
 * It used to wait 250 ms so the health check's /version probe went ahead of
 * the catch-up burst: a probe slower than 3 s reloaded the page. A timed-out
 * probe now leaves the page alone, and all tabs share one live stream
 * (api/liveHub.ts) instead of each session tab holding a watch stream of its
 * own, so nothing needs that head start.
 */
export const VISIBLE_CATCH_UP_DELAY_MS = 0;

const visibleListeners = new Set<Listener>();
const hiddenListeners = new Set<Listener>();
let installed = false;
let catchUpTimer: ReturnType<typeof setTimeout> | null = null;

/** True while the browser reports this tab as hidden. */
export function isPageHidden(): boolean {
  if (typeof document === "undefined") return false;
  // Browsers keep the two in step. The rest of the app reads document.hidden,
  // and test environments may stub either one.
  return document.hidden || document.visibilityState === "hidden";
}

function install() {
  if (installed || typeof document === "undefined") return;
  if (typeof document.addEventListener !== "function") return;
  installed = true;
  document.addEventListener("visibilitychange", () => {
    if (isPageHidden()) {
      if (catchUpTimer !== null) {
        clearTimeout(catchUpTimer);
        catchUpTimer = null;
      }
      for (const fn of [...hiddenListeners]) fn();
      return;
    }
    if (catchUpTimer !== null) return;
    catchUpTimer = setTimeout(() => {
      catchUpTimer = null;
      if (isPageHidden()) return;
      for (const fn of [...visibleListeners]) fn();
    }, VISIBLE_CATCH_UP_DELAY_MS);
  });
}

/**
 * Calls fn every time the tab becomes visible, in a task after the
 * visibilitychange handlers, unless the tab was hidden again meanwhile.
 * Returns an unsubscribe.
 */
export function onPageVisible(fn: Listener): () => void {
  install();
  visibleListeners.add(fn);
  return () => visibleListeners.delete(fn);
}

/** Calls fn every time the tab becomes hidden. Returns an unsubscribe. */
export function onPageHidden(fn: Listener): () => void {
  install();
  hiddenListeners.add(fn);
  return () => hiddenListeners.delete(fn);
}
