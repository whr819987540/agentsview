import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import {
  isPageHidden,
  onPageHidden,
  onPageVisible,
  VISIBLE_CATCH_UP_DELAY_MS,
} from "./page-visibility.js";

function setVisibility(state: DocumentVisibilityState) {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => state });
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  setVisibility("visible");
  vi.runOnlyPendingTimers();
  vi.useRealTimers();
});

describe("page visibility", () => {
  it("reports the tab's visibility", () => {
    expect(isPageHidden()).toBe(false);
    setVisibility("hidden");
    expect(isPageHidden()).toBe(true);
  });

  it("tells hidden listeners at once and visible listeners in a later task", () => {
    const shown = vi.fn();
    const hidden = vi.fn();
    const offShown = onPageVisible(shown);
    const offHidden = onPageHidden(hidden);

    setVisibility("hidden");
    expect(hidden).toHaveBeenCalledTimes(1);
    setVisibility("visible");
    expect(shown).not.toHaveBeenCalled();
    vi.advanceTimersByTime(VISIBLE_CATCH_UP_DELAY_MS);
    expect(shown).toHaveBeenCalledTimes(1);

    offShown();
    offHidden();
    setVisibility("hidden");
    setVisibility("visible");
    vi.advanceTimersByTime(VISIBLE_CATCH_UP_DELAY_MS);
    expect(hidden).toHaveBeenCalledTimes(1);
    expect(shown).toHaveBeenCalledTimes(1);
  });

  it("skips the catch-up when the tab is hidden again before it starts", () => {
    const shown = vi.fn();
    const off = onPageVisible(shown);
    setVisibility("hidden");
    setVisibility("visible");
    setVisibility("hidden");
    vi.advanceTimersByTime(VISIBLE_CATCH_UP_DELAY_MS);
    expect(shown).not.toHaveBeenCalled();
    off();
  });
});
