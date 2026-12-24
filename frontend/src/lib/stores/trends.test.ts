import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { trends } from "./trends.svelte.js";
import { selectionFromRange } from "../components/shared/rangeSelection.js";
import { TrendsService } from "../api/generated/index";
import type { DbTrendsTermsResponse as TrendsTermsResponse } from "../api/generated/index.js";

// Capture the store's shipped default range at import time, before the
// beforeEach reset overwrites it.
const DEFAULT_RANGE = { from: trends.from, to: trends.to };

vi.mock("../api/runtime.js", () => ({
  isAbortError: vi.fn(() => false),
}));

vi.mock("../api/generated/index", () => ({
  TrendsService: {
    getApiV1TrendsTerms: vi.fn(),
  },
}));

const trendsService = TrendsService as unknown as {
  getApiV1TrendsTerms: ReturnType<typeof vi.fn>;
};

function makeResponse(): TrendsTermsResponse {
  return {
    granularity: "week",
    from: "2024-01-01",
    to: "2024-01-31",
    message_count: 0,
    buckets: [],
    series: [],
  };
}

function resetStore() {
  trends.from = "2024-01-01";
  trends.to = "2024-01-31";
  trends.granularity = "week";
  trends.normalized = false;
  trends.termText = "load bearing | load-bearing\nseam";
  trends.response = null;
  trends.loading.terms = false;
  trends.errors.terms = null;
}

beforeEach(() => {
  resetStore();
  vi.clearAllMocks();

  trendsService.getApiV1TrendsTerms.mockResolvedValue(makeResponse());
});

describe("TrendsStore.fetchTerms", () => {
  it("aborts the obsolete terms read when grouping changes", async () => {
    trendsService.getApiV1TrendsTerms
      .mockImplementationOnce(() => new Promise(() => {}))
      .mockResolvedValueOnce(makeResponse());

    void trends.fetchTerms();
    await Promise.resolve();
    await trends.setGranularity("month");

    expect(vi.mocked(TrendsService.getApiV1TrendsTerms).mock.calls[0]?.[1]?.signal?.aborted).toBe(
      true,
    );
  });

  it("aborts the visible terms read on teardown", async () => {
    trendsService.getApiV1TrendsTerms.mockImplementationOnce(() => new Promise(() => {}));

    void trends.fetchTerms();
    await Promise.resolve();
    trends.cancelInFlightReads();

    expect(vi.mocked(TrendsService.getApiV1TrendsTerms).mock.calls[0]?.[1]?.signal?.aborted).toBe(
      true,
    );
  });

  it("fetches default terms with timezone and date range", async () => {
    await trends.fetchTerms();

    expect(trendsService.getApiV1TrendsTerms.mock.lastCall?.[0]).toEqual(
      expect.objectContaining({
        from: "2024-01-01",
        to: "2024-01-31",
        granularity: "week",
        term: ["load bearing | load-bearing", "seam"],
        timezone: expect.any(String) as string,
      }),
    );
    expect(trends.response?.granularity).toBe("week");
  });

  it("removes blank term lines", async () => {
    trends.termText = "seam\n\n  \nblast radius";

    await trends.fetchTerms();

    expect(trendsService.getApiV1TrendsTerms.mock.lastCall?.[0]).toEqual(
      expect.objectContaining({
        term: ["seam", "blast radius"],
      }),
    );
  });

  it("sets first-load error state", async () => {
    trendsService.getApiV1TrendsTerms.mockRejectedValue(new Error("boom"));

    await trends.fetchTerms();

    expect(trends.response).toBeNull();
    expect(trends.loading.terms).toBe(false);
    expect(trends.errors.terms).toBe("boom");
  });

  it("keeps existing response and surfaces refetch errors", async () => {
    const existing = makeResponse();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    trends.response = existing;
    trendsService.getApiV1TrendsTerms.mockRejectedValue(new Error("boom"));

    await trends.fetchTerms();

    expect(trends.response).toEqual(existing);
    expect(trends.loading.terms).toBe(false);
    expect(trends.errors.terms).toBe("boom");
    expect(warn).toHaveBeenCalledWith("trends.terms refetch failed:", expect.any(Error));
    warn.mockRestore();
  });

  it("setGranularity refetches with the new granularity", async () => {
    await trends.setGranularity("month");

    expect(trendsService.getApiV1TrendsTerms.mock.lastCall?.[0]).toEqual(
      expect.objectContaining({ granularity: "month" }),
    );
  });
});

describe("TrendsStore default range", () => {
  it("ships a 1y rolling default recognized as the relative preset", () => {
    // Under the shared N-days-inclusive semantics, the default must resolve
    // to the 365-day relative preset, not a 366-day custom range — otherwise
    // TrendsPage's selectionFromRange() would show the default as custom.
    const selection = selectionFromRange(DEFAULT_RANGE.from, DEFAULT_RANGE.to);
    expect(selection).toEqual({ mode: "relative", days: 365 });
  });

  it("spans 365 calendar days inclusive of the end date", () => {
    const from = new Date(`${DEFAULT_RANGE.from}T00:00:00`);
    const to = new Date(`${DEFAULT_RANGE.to}T00:00:00`);
    const dayMs = 24 * 60 * 60 * 1000;
    const spanDays = Math.round((to.getTime() - from.getTime()) / dayMs) + 1;
    expect(spanDays).toBe(365);
  });
});

describe("TrendsStore.terms", () => {
  it.each([
    { name: "a line written twice", text: "seam\nseam", terms: ["seam"] },
    {
      name: "lines that share their first variant",
      text: "seam\nblast radius\n Seam | joint | SEAM\nseam|joint|weld",
      terms: ["seam | joint | weld", "blast radius"],
    },
    {
      name: "lines that share only a later variant",
      text: "seam | joint\nweld|joint",
      terms: ["seam | joint", "weld|joint"],
    },
    { name: "blank lines", text: "\n  \n | \nseam", terms: ["seam"] },
  ])("sends one entry per term for $name", async ({ text, terms }) => {
    trends.termText = text;
    await trends.fetchTerms();
    expect(vi.mocked(TrendsService.getApiV1TrendsTerms).mock.lastCall?.[0]?.term).toEqual(terms);
  });
});
