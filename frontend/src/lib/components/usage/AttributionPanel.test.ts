import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
import type { UsageSummaryResponse } from "../../api/generated/index";
import { testMoney } from "../../test/money.js";
import { formatMoney } from "../../money.js";

const usageServiceMocks = vi.hoisted(() => ({
  getApiV1UsageSummary: vi.fn().mockResolvedValue({}),
  getApiV1UsageComparison: vi.fn().mockResolvedValue({}),
  getApiV1UsagePairwiseComparison: vi.fn().mockResolvedValue({}),
  getApiV1UsageTopSessions: vi.fn().mockResolvedValue([]),
}));

vi.mock("../../api/runtime.js", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/runtime.js")>()),
  isAbortError: vi.fn(() => false),
}));

vi.mock("../../api/generated/index", () => ({
  UsageService: usageServiceMocks,
}));

import AttributionPanel from "./AttributionPanel.svelte";
import { settings } from "../../stores/settings.svelte.js";
import { usage } from "../../stores/usage.svelte.js";
import type { SeriesStyle } from "@kenn-io/kit-ui/utils/palette";
import { usageChartStyleMaps } from "../../utils/usageChartStyles.js";

function summaryWithAgents(agents: string[]): UsageSummaryResponse {
  return {
    from: "2024-01-01",
    to: "2024-01-31",
    projects: {},
    totals: {
      inputTokens: 100,
      outputTokens: 50,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      totalCost: testMoney(12),
      cacheSavings: testMoney(0),
    },
    daily: [],
    projectTotals: [],
    modelTotals: [],
    branchTotals: [],
    agentTotals: agents.map((agent, i) => ({
      agent,
      inputTokens: 60 - i * 20,
      outputTokens: 30 - i * 10,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(8 - i * 4),
    })),
    sessionCounts: { total: 2, byProject: {}, byAgent: {} },
    cacheStats: {
      cacheReadTokens: 0,
      cacheCreationTokens: 0,
      uncachedInputTokens: 100,
      outputTokens: 50,
      hitRate: 0,
      savingsVsUncached: testMoney(0),
    },
  };
}

function summaryWithDuplicateProjectLabels(): UsageSummaryResponse {
  const summary = summaryWithAgents([]);
  summary.projectTotals = [
    {
      project_key: "pl1:sha256:first",
      project: "",
      inputTokens: 60,
      outputTokens: 30,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(8),
    },
    {
      project_key: "pl1:sha256:second",
      project: "",
      inputTokens: 40,
      outputTokens: 20,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(4),
    },
  ];
  return summary;
}

function summaryWithModels(): UsageSummaryResponse {
  const summary = summaryWithAgents([]);
  summary.modelTotals = [
    {
      model: "gpt-5.6-sol",
      inputTokens: 60,
      outputTokens: 30,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(8),
    },
    {
      model: "claude-opus-5",
      inputTokens: 40,
      outputTokens: 20,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(4),
    },
  ];
  return summary;
}

function solid(color: string): SeriesStyle {
  return { color, fill: "solid", dash: "solid", marker: "circle" };
}

function mountPanel(styleMap?: ReadonlyMap<string, SeriesStyle>, branchRowLimit?: number) {
  const groupBy = usage.toggles.attribution.groupBy;
  return mount(AttributionPanel, {
    target: document.body,
    props: {
      styleMap: styleMap ?? usageChartStyleMaps(usage.summary, settings.chartPalette)[groupBy],
      ...(branchRowLimit === undefined ? {} : { branchRowLimit }),
    },
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  // A brushed range left by an earlier test would roll back a failed hide.
  usage.selectedTimeRange = null;
  usage.excludedProjectKeys = "";
  usage.excludedAgents = "";
  usage.excludedModels = "";
});

// The fork keeps click-to-hide on this panel: a click hides the item through
// the page's exclusion filters. Upstream's selection, Open, project
// drill-down, and tile scale controls (#2151, #3349) are not on this screen,
// so their tests are replaced by these.
describe("AttributionPanel agent exclusion", () => {
  beforeEach(() => {
    usage.summary = summaryWithAgents(["claude", "codex"]);
    usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(
      summaryWithAgents(["claude", "codex"]),
    );
    usage.toggles.attribution.groupBy = "agent";
    usage.toggles.attribution.view = "list";
    settings.chartPalette = "agentsview";
  });

  afterEach(() => {
    usage.cancelInFlightReads();
    usage.summary = null;
    usage.excludedAgents = "";
    usage.applyDateRange(usage.from, usage.to);
    usage.toggles.attribution.groupBy = "project";
    document.body.innerHTML = "";
  });

  // Drives the real click path: panel click -> store toggle -> outgoing
  // request.
  it("sends agent exclusions in usage queries after an attribution click", async () => {
    const component = mountPanel();
    await tick();

    const rows = document.querySelectorAll<HTMLElement>(".list-row");
    expect(rows.length).toBe(2);
    expect(rows[1]!.hasAttribute("aria-pressed")).toBe(false);
    rows[1]!.click(); // exclude "codex"

    await vi.waitFor(() =>
      expect(usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0]).toEqual(
        expect.objectContaining({ exclude_agent: "codex" }),
      ),
    );
    expect(usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0].agent).toBeUndefined();
    unmount(component);
  });

  it("hides a row with the keyboard", async () => {
    const component = mountPanel();
    await tick();

    document
      .querySelectorAll<HTMLElement>(".list-row")[1]!
      .dispatchEvent(
        new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
      );

    await vi.waitFor(() => expect(usage.excludedAgents).toBe("codex"));
    unmount(component);
  });

  it("keeps the active chart brush when excluding an attribution row", async () => {
    usageServiceMocks.getApiV1UsageSummary.mockImplementationOnce(() => new Promise(() => {}));
    usage.selectedTimeRange = { from: "2024-01-08", to: "2024-01-14" };
    const component = mountPanel();
    await tick();

    document.querySelectorAll<HTMLElement>(".list-row")[1]!.click();

    expect(usage.selectedTimeRange).toEqual({
      from: "2024-01-08",
      to: "2024-01-14",
    });
    unmount(component);
  });

  it("rolls back an agent exclusion when its active-range refresh fails", async () => {
    usage.selectedTimeRange = { from: "2024-01-08", to: "2024-01-14" };
    usage.isTimeRangeSummaryProvisional = false;
    usageServiceMocks.getApiV1UsageSummary
      .mockRejectedValueOnce(new Error("filter request failed"))
      .mockResolvedValueOnce(summaryWithAgents(["claude", "codex"]));
    const component = mountPanel();
    await tick();

    document.querySelectorAll<HTMLElement>(".list-row")[1]!.click();

    await vi.waitFor(() => expect(usage.excludedAgents).toBe(""));
    expect(usage.selectedTimeRange).toEqual({
      from: "2024-01-08",
      to: "2024-01-14",
    });
    const restoredSelectionParams = usageServiceMocks.getApiV1UsageSummary.mock.calls
      .map(([params]) => params)
      .find(
        (params) =>
          params.from === "2024-01-08" &&
          params.to === "2024-01-14" &&
          params.exclude_agent === undefined,
      );
    expect(restoredSelectionParams).toEqual(
      expect.objectContaining({
        from: "2024-01-08",
        to: "2024-01-14",
      }),
    );
    unmount(component);
  });
});

describe("AttributionPanel project identity", () => {
  beforeEach(() => {
    usage.summary = summaryWithDuplicateProjectLabels();
    usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(summaryWithDuplicateProjectLabels());
    usage.mode = "cost";
    usage.toggles.attribution.groupBy = "project";
    usage.toggles.attribution.view = "list";
    settings.chartPalette = "agentsview";
  });

  afterEach(() => {
    usage.cancelInFlightReads();
    usage.summary = null;
    usage.excludedProjectKeys = "";
    document.body.innerHTML = "";
  });

  it("keeps duplicate display labels distinct and filters by project key", async () => {
    const component = mountPanel();
    await tick();

    const rows = document.querySelectorAll<HTMLElement>(".list-row");
    expect(rows.length).toBe(2);
    rows[1]!.click();

    await vi.waitFor(() =>
      expect(usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0]).toEqual(
        expect.objectContaining({
          exclude_project_key: "pl1:sha256:second",
        }),
      ),
    );
    expect(usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0].project_key).toBeUndefined();
    unmount(component);
  });

  it.each(["list", "treemap"] as const)(
    "labels a project with no name in the %s view",
    async (view) => {
      usage.summary!.projectTotals[0]!.project = "hermes-cron";
      usage.toggles.attribution.view = view;
      const component = mountPanel();
      await tick();
      const labels = Array.from(
        document.querySelectorAll(".list-label, .rail-label"),
        (label) => label.textContent,
      );
      expect(labels).toEqual(["hermes-cron", "Unassigned project"]);
      expect(document.querySelector(".hint")?.textContent).toBe("Click to hide from chart");
      await unmount(component);
    },
  );
});

describe("AttributionPanel model exclusion", () => {
  beforeEach(() => {
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
  });

  afterEach(() => {
    usage.cancelInFlightReads();
    usage.summary = null;
    usage.excludedModels = "";
    usage.applyDateRange(usage.from, usage.to);
    usage.toggles.attribution.groupBy = "project";
    usage.toggles.attribution.view = "list";
    document.body.innerHTML = "";
  });

  it.each([
    ["treemap", ".tile"],
    ["treemap", ".rail-row"],
    ["list", ".list-row"],
  ] as const)("hides a model through %s %s instead of selecting it", async (view, selector) => {
    usage.toggles.attribution.view = view;
    const remaining = summaryWithModels();
    remaining.modelTotals = [remaining.modelTotals[1]!];
    usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(remaining);
    const component = mountPanel();
    await tick();

    try {
      // No selection buttons or tile scale toggle sit in the header.
      expect(document.querySelector(".selection-actions")).toBeNull();
      expect(document.querySelectorAll(".segment-toggle")).toHaveLength(2);
      document.querySelector(selector)!.dispatchEvent(new MouseEvent("click", { bubbles: true }));

      await vi.waitFor(() => {
        const params = usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0];
        expect(params).toEqual(expect.objectContaining({ exclude_model: "gpt-5.6-sol" }));
        expect(params.model).toBeUndefined();
      });
      await vi.waitFor(() =>
        expect(Array.from(document.querySelectorAll(selector), (row) => row.textContent)).toEqual([
          expect.stringContaining("claude-opus-5"),
        ]),
      );
      expect(usage.hasActiveFilters).toBe(true);

      const empty = summaryWithModels();
      empty.modelTotals = [];
      usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(empty);
      document.querySelector(selector)!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      await vi.waitFor(() =>
        expect(usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0]).toEqual(
          expect.objectContaining({ exclude_model: "gpt-5.6-sol,claude-opus-5" }),
        ),
      );
      await vi.waitFor(() => expect(document.querySelectorAll(selector)).toHaveLength(0));

      usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(summaryWithModels());
      usage.clearFilters();
      await vi.waitFor(() => expect(document.querySelectorAll(selector)).toHaveLength(2));
      expect(
        usageServiceMocks.getApiV1UsageSummary.mock.lastCall?.[0].exclude_model,
      ).toBeUndefined();
    } finally {
      await unmount(component);
    }
  });

  it("keeps other hidden models and the chart brush when hiding a model", async () => {
    usage.excludedModels = "model-other";
    usage.selectedTimeRange = { from: "2024-01-08", to: "2024-01-14" };
    usage.toggles.attribution.view = "treemap";
    usageServiceMocks.getApiV1UsageSummary.mockResolvedValue(summaryWithModels());
    const component = mountPanel();
    await tick();

    try {
      const tile = document.querySelector(".tile")!;
      expect(tile.querySelector("title")?.textContent).toBe("Click to hide gpt-5.6-sol");
      expect(tile.querySelector("desc")?.textContent).toBe("Hide gpt-5.6-sol from chart");
      expect(tile.hasAttribute("aria-pressed")).toBe(false);
      // The treemap keeps its linear scale: the larger model takes the larger area.
      const areas = [...document.querySelectorAll("clipPath rect")].map(
        (rect) => Number(rect.getAttribute("width")) * Number(rect.getAttribute("height")),
      );
      expect(areas[0]! / (areas[0]! + areas[1]!)).toBeCloseTo(8 / 12, 1);
      tile.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      await vi.waitFor(() =>
        expect(
          usageServiceMocks.getApiV1UsageSummary.mock.calls.map(([params]) => params),
        ).toContainEqual(
          expect.objectContaining({
            from: "2024-01-08",
            to: "2024-01-14",
            exclude_model: "model-other,gpt-5.6-sol",
          }),
        ),
      );
      expect(usage.selectedTimeRange).toEqual({ from: "2024-01-08", to: "2024-01-14" });
    } finally {
      await unmount(component);
    }
  });
});

describe("AttributionPanel colors", () => {
  afterEach(() => {
    usage.summary = null;
    usage.mode = "cost";
    usage.setSelectedTokenTypes(["input", "cache_write", "cache_read", "output"]);
    usage.toggles.attribution.groupBy = "project";
    usage.toggles.attribution.view = "list";
    settings.chartPalette = "agentsview";
    document.body.innerHTML = "";
  });

  it.each([
    ["cost", "list", ".list-cost"],
    ["token", "treemap", ".rail-cost"],
  ] as const)(
    "shows Plan usage, not zero, for a plan-only model in %s %s",
    async (mode, view, cell) => {
      const summary = summaryWithModels();
      summary.modelTotals[1]!.planOnlySessions = 2;
      summary.modelTotals.push({
        model: "plan-only-model",
        inputTokens: 0,
        outputTokens: 0,
        cacheCreationTokens: 0,
        cacheReadTokens: 0,
        cost: testMoney(0),
        planOnlySessions: 3,
      });
      usage.summary = summary;
      usage.mode = mode;
      usage.toggles.attribution.groupBy = "model";
      usage.toggles.attribution.view = view;

      const component = mountPanel();
      await tick();

      const cells = Array.from(document.querySelectorAll(cell), (el) => el.textContent?.trim());
      expect(cells).toEqual(
        mode === "cost" ? ["$8.00", "$4.00", "Plan usage"] : ["90", "60", "Plan usage"],
      );
      void unmount(component);
    },
  );

  // A tokenless row with a reported cost keeps its cost in cost mode; in
  // token mode it has no tokens to show, so its plan-only chats name it.
  it.each([
    ["cost", ["$8.00", "$4.00", "$2.00"], ["57.1%", "28.6%", "14.3%"]],
    ["token", ["90", "60", "Plan usage"], ["60.0%", "40.0%", ""]],
  ] as const)(
    "shows a tokenless model with a reported cost and plan-only sessions in %s mode",
    async (mode, values, shares) => {
      const summary = summaryWithModels();
      summary.modelTotals.push({
        model: "shared-model",
        inputTokens: 0,
        outputTokens: 0,
        cacheCreationTokens: 0,
        cacheReadTokens: 0,
        cost: testMoney(2),
        planOnlySessions: 1,
      });
      usage.summary = summary;
      usage.mode = mode;
      usage.toggles.attribution.groupBy = "model";
      usage.toggles.attribution.view = "list";

      const component = mountPanel();
      await tick();

      const text = (selector: string) =>
        Array.from(document.querySelectorAll(selector), (el) => el.textContent?.trim());
      expect(text(".list-cost")).toEqual(values);
      expect(text(".list-pct")).toEqual(shares);
      void unmount(component);
    },
  );

  it("keeps colliding model rows distinct", async () => {
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
    usage.toggles.attribution.view = "list";

    const component = mountPanel();
    await tick();

    const colors = Array.from(document.querySelectorAll<HTMLElement>(".list-dot")).map((dot) =>
      dot.getAttribute("style"),
    );
    expect(new Set(colors).size).toBe(2);
    unmount(component);
  });

  it("routes distinct model colors through the treemap and rail", async () => {
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
    usage.toggles.attribution.view = "treemap";

    const component = mountPanel();
    await tick();

    const tileColors = Array.from(document.querySelectorAll<SVGRectElement>(".tile rect")).map(
      (tile) => tile.getAttribute("fill"),
    );
    const railColors = Array.from(document.querySelectorAll<HTMLElement>(".rail-dot")).map(
      (dot) => dot.style.background,
    );
    expect(new Set(tileColors).size).toBe(2);
    expect(railColors).toEqual(tileColors);
    unmount(component);
  });

  it("formats treemap values as tokens in token mode", async () => {
    const summary = summaryWithAgents(["codex"]);
    summary.agentTotals[0]!.inputTokens = 750_000;
    summary.agentTotals[0]!.outputTokens = 250_000;
    usage.summary = summary;
    usage.mode = "token";
    usage.toggles.attribution.groupBy = "agent";
    usage.toggles.attribution.view = "treemap";

    const component = mountPanel();
    await tick();

    const value = document.querySelector(".tile-value")?.textContent?.trim();
    expect(value).toBe("1M");
    expect(value).not.toContain("$");
    unmount(component);
  });

  it("attributes only output tokens when Output is selected", async () => {
    const summary = summaryWithAgents(["codex"]);
    summary.agentTotals[0]!.inputTokens = 750_000;
    summary.agentTotals[0]!.cacheCreationTokens = 125_000;
    summary.agentTotals[0]!.cacheReadTokens = 2_000_000;
    summary.agentTotals[0]!.outputTokens = 250_000;
    usage.summary = summary;
    usage.mode = "token";
    usage.setSelectedTokenTypes(["output"]);
    usage.toggles.attribution.groupBy = "agent";
    usage.toggles.attribution.view = "treemap";

    const component = mountPanel();
    await tick();

    expect(document.querySelector(".tile-value")?.textContent?.trim()).toBe("250k");
    unmount(component);
  });

  it("uses the supplied map for list, treemap, and rail colors", async () => {
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
    usage.toggles.attribution.view = "list";
    const supplied = new Map([
      ["gpt-5.6-sol", solid("#123456")],
      ["claude-opus-5", solid("#abcdef")],
    ]);

    const component = mountPanel(supplied);
    await tick();

    const listColors = Array.from(document.querySelectorAll<HTMLElement>(".list-dot")).map(
      (dot) => dot.style.background,
    );
    expect(listColors).toEqual(["rgb(18, 52, 86)", "rgb(171, 205, 239)"]);

    usage.toggles.attribution.view = "treemap";
    await tick();
    const tileColors = Array.from(document.querySelectorAll<SVGRectElement>(".tile rect")).map(
      (tile) => tile.getAttribute("fill"),
    );
    const railColors = Array.from(document.querySelectorAll<HTMLElement>(".rail-dot")).map(
      (dot) => dot.style.background,
    );
    expect(tileColors).toEqual(["#123456", "#abcdef"]);
    expect(railColors).toEqual(["rgb(18, 52, 86)", "rgb(171, 205, 239)"]);
    unmount(component);
  });

  it("fills a patterned series with its pattern and shows it in the swatches", async () => {
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
    usage.toggles.attribution.view = "treemap";
    const supplied = new Map<string, SeriesStyle>([
      ["gpt-5.6-sol", solid("#123456")],
      ["claude-opus-5", { ...solid("#abcdef"), fill: "hatch" }],
    ]);

    const component = mountPanel(supplied);
    await tick();

    const tiles = Array.from(document.querySelectorAll<SVGRectElement>(".tile rect"));
    expect(tiles[0]!.getAttribute("fill")).toBe("#123456");
    const patternRef = tiles[1]!.getAttribute("fill")!.match(/^url\(#(.+)\)$/)?.[1];
    const pattern = patternRef ? document.getElementById(patternRef) : null;
    expect(pattern?.tagName.toLowerCase()).toBe("pattern");
    expect(pattern?.querySelector("rect")?.getAttribute("fill")).toBe("#abcdef");

    const railStyles = Array.from(document.querySelectorAll<HTMLElement>(".rail-dot")).map(
      (dot) => dot.getAttribute("style") ?? "",
    );
    expect(railStyles[0]).not.toContain("gradient");
    expect(railStyles[1]).toContain("repeating-linear-gradient");
    expect(railStyles[1]).toContain("#abcdef");
    unmount(component);
  });

  it("uses aggregate-cost-ranked Matplotlib colors for model representations", async () => {
    settings.chartPalette = "matplotlib";
    usage.summary = summaryWithModels();
    usage.toggles.attribution.groupBy = "model";
    usage.toggles.attribution.view = "treemap";

    const component = mountPanel();
    await tick();

    const tileColors = Array.from(document.querySelectorAll<SVGRectElement>(".tile rect")).map(
      (tile) => tile.getAttribute("fill"),
    );
    const railColors = Array.from(document.querySelectorAll<HTMLElement>(".rail-dot")).map(
      (dot) => dot.style.background,
    );
    expect(tileColors).toEqual(["#3977a7", "#ef8a46"]);
    expect(railColors).toEqual(["rgb(57, 119, 167)", "rgb(239, 138, 70)"]);
    unmount(component);
  });
});

describe("AttributionPanel catch-up", () => {
  afterEach(() => {
    usage.summary = null;
    document.body.innerHTML = "";
    vi.restoreAllMocks();
  });

  it("defers empty conclusions while totals catch up", async () => {
    const catchingUp = vi.spyOn(usage, "catchingUp", "get").mockReturnValue(true);
    usage.summary = summaryWithAgents([]);
    const summaryPanel = mountPanel();
    await tick();
    expect(document.body.textContent).not.toContain("No data for this period");
    catchingUp.mockReturnValue(false);
    usage.summary = summaryWithAgents([]);
    await tick();
    expect(document.querySelector(".empty")?.textContent).toBe("No data for this period");
    unmount(summaryPanel);
  });
});

function summaryWithBranches(): UsageSummaryResponse {
  const summary = summaryWithAgents([]);
  summary.branchTotals = [
    {
      project_key: "pl1:sha256:alpha",
      project: "alpha",
      branch: "main",
      inputTokens: 60,
      outputTokens: 30,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(8),
    },
    {
      project_key: "pl1:sha256:alpha",
      project: "alpha",
      branch: "dev",
      inputTokens: 40,
      outputTokens: 20,
      cacheCreationTokens: 0,
      cacheReadTokens: 0,
      cost: testMoney(4),
    },
  ];
  return summary;
}

function manyBranches(count: number, cost: (index: number) => number) {
  return Array.from({ length: count }, (_, index) => ({
    project_key: `pl1:sha256:${index}`,
    project: `project-${index}`,
    branch: `branch-${index}`,
    inputTokens: index,
    outputTokens: 0,
    cacheCreationTokens: 0,
    cacheReadTokens: 0,
    cost: testMoney(cost(index)),
  }));
}

// The fork's rows and tiles hide an item when clicked. Branches have no
// exclusion filter, so unlike upstream (#1017) a click on one does nothing.
describe("AttributionPanel branch mode", () => {
  beforeEach(() => {
    usage.summary = summaryWithBranches();
    usage.toggles.attribution.groupBy = "branch";
    usage.toggles.attribution.view = "list";
  });

  afterEach(() => {
    usage.summary = null;
    usage.toggles.attribution.groupBy = "project";
    document.body.innerHTML = "";
    vi.restoreAllMocks();
  });

  it("shows fully unattributed usage instead of an empty branch panel", async () => {
    usage.summary!.branchTotals = [];
    const component = mountPanel();
    await tick();

    expect(document.querySelector(".empty")).toBeNull();
    const row = document.querySelector<HTMLElement>(".list-row");
    expect(row?.textContent).toContain("Unattributed");
    expect(row?.textContent).toContain("$12.00");
    expect(row?.textContent).toContain("100.0%");
    unmount(component);
  });

  it("includes the unattributed remainder in branch percentages", async () => {
    usage.summary!.branchTotals = [usage.summary!.branchTotals[0]!];
    const component = mountPanel();
    await tick();

    const rows = Array.from(document.querySelectorAll<HTMLElement>(".list-row")).map((row) =>
      row.textContent?.replace(/\s+/g, " ").trim(),
    );
    expect(rows).toEqual(["1 alpha/main 66.7% $8.00", "2 Unattributed 33.3% $4.00"]);
    unmount(component);
  });

  it.each(["list", "treemap"] as const)(
    "lists branches without a click-to-hide action in %s view",
    async (view) => {
      usage.toggles.attribution.view = view;
      const fetchAll = vi.spyOn(usage, "fetchAll").mockResolvedValue();
      const component = mountPanel();
      await tick();

      const selector = view === "list" ? ".list-row" : ".rail-row, g.tile";
      const items = Array.from(document.querySelectorAll<Element>(selector));
      expect(items.length).toBeGreaterThan(0);
      for (const item of items) {
        expect(item.getAttribute("role")).toBeNull();
        expect(item.getAttribute("tabindex")).toBeNull();
        item.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      }
      expect(document.body.textContent).not.toContain("Click to hide");
      expect(fetchAll).not.toHaveBeenCalled();
      expect(usage.focusedBranch).toBeNull();
      unmount(component);
    },
  );

  it("names the largest branches and sums the rest into one Other row", async () => {
    // Six branches costing 6, 5, ... 1 under a limit of four rows: the three
    // largest are named and the other three (3 + 2 + 1) fold into one row.
    usage.summary!.branchTotals = manyBranches(6, (index) => 6 - index);
    usage.summary!.totals.totalCost = testMoney(21);

    const component = mountPanel(undefined, 4);
    await tick();

    const rows = Array.from(document.querySelectorAll<HTMLElement>(".list-row"));
    expect(rows).toHaveLength(4);
    expect(rows[0]!.textContent).toContain("project-0/branch-0");
    expect(rows[2]!.textContent).toContain("project-2/branch-2");
    expect(rows[3]!.textContent).toContain("Other");
    expect(rows[3]!.textContent).toContain(formatMoney(testMoney(6)));
    unmount(component);
  });

  it("aggregates omitted rows into an Other tile", async () => {
    usage.summary!.totals.totalCost = testMoney(80);
    usage.summary!.branchTotals = manyBranches(41, (index) => (index < 39 ? 2 : 1));
    usage.toggles.attribution.view = "treemap";

    const component = mountPanel();
    await tick();

    const tiles = document.querySelectorAll<SVGGElement>("g.tile");
    expect(tiles).toHaveLength(40);
    const otherTile = Array.from(tiles).find((tile) =>
      tile.querySelector("title")?.textContent?.startsWith("Other"),
    );
    expect(otherTile).toBeDefined();

    const otherRect = otherTile?.querySelector("rect");
    const area =
      Number(otherRect?.getAttribute("width")) * Number(otherRect?.getAttribute("height"));
    expect(area / (600 * 260)).toBeCloseTo(2 / 80, 2);
    await unmount(component);
  });
});
