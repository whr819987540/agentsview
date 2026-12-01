import { test, expect, devices, type Locator, type Page } from "@playwright/test";
import { clickNavTab } from "./helpers/nav";

// Fork: a click, tap, Enter, or Space on a treemap tile or list row hides
// that project from the chart (it adds the exclude filter), as on the fork.
// Upstream's selection with Open, Clear selection, and drill-down, its
// geometry checks for a selected project, and its half-width list bars do
// not exist in the fork's panel, so their tests are dropped.

/** Wait for the usage summary request that excludes a project. */
function excludesProject(page: Page) {
  return page.waitForRequest((request) => {
    const url = new URL(request.url());
    return url.pathname === "/api/v1/usage/summary" && url.searchParams.has("exclude_project_key");
  });
}

/** The name a tile's <title> or a row's tooltip gives the project. */
async function hideLabel(item: Locator, view: "treemap" | "list") {
  return view === "treemap"
    ? ((await item.locator("title").textContent()) ?? "")
    : ((await item.getAttribute("title")) ?? "");
}

test.describe("Usage attribution touch", () => {
  const { defaultBrowserType: _browser, ...iPhone } = devices["iPhone 13"];
  test.use(iPhone);

  for (const view of ["treemap", "list"] as const) {
    test(`a tap hides a project in ${view}`, async ({ page }) => {
      await page.goto("/usage");
      const panel = page.locator(".attribution-panel");
      await expect(panel.locator(".tile").first()).toBeVisible();
      if (view === "list") await panel.getByRole("button", { name: "List", exact: true }).tap();
      const rows = panel.locator(view === "treemap" ? ".tile" : ".list-row");
      await rows.first().scrollIntoViewIfNeeded();
      const label = await hideLabel(rows.first(), view);
      expect(label).toMatch(/^Click to hide /);
      const excluded = excludesProject(page);
      await rows.first().tap();
      await excluded;
      await expect(rows.first()).toBeVisible();
      await expect(
        view === "treemap"
          ? panel.locator(".tile title").filter({ hasText: label })
          : panel.locator(`.list-row[title="${label}"]`),
      ).toHaveCount(0);
    });
  }
});

test.describe("Usage attribution on desktop", () => {
  test("Enter and Space hide the focused list row", async ({ page }) => {
    await page.goto("/usage");
    const panel = page.locator(".attribution-panel");
    await expect(panel.locator(".tile").first()).toBeVisible();
    await panel.getByRole("button", { name: "List", exact: true }).click();
    const rows = panel.locator(".list-row");
    for (const key of ["Enter", "Space"]) {
      await expect(rows.nth(1)).toBeVisible();
      const label = await hideLabel(rows.first(), "list");
      const excluded = excludesProject(page);
      await rows.first().focus();
      await page.keyboard.press(key);
      await excluded;
      await expect(panel.locator(`.list-row[title="${label}"]`)).toHaveCount(0);
    }
  });

  test("Back and Forward follow page history and retain populated project rows", async ({
    page,
  }) => {
    await page.goto("/sessions");
    await clickNavTab(page, "Usage");
    const panel = page.locator(".attribution-panel");
    await expect(panel.locator(".tile").first()).toBeVisible();
    await panel.getByRole("button", { name: "List", exact: true }).click();
    await expect(panel.locator(".list-row").first()).toBeVisible();
    const usageURL = page.url();
    await page.goBack();
    await expect(page.locator(".usage-page")).toBeHidden();
    await expect(page).toHaveURL(/\/sessions/);
    await page.goForward();
    await expect(panel.locator(".list-row").first()).toBeVisible();
    expect(page.url()).toBe(usageURL);
    await clickNavTab(page, "Sessions");
    await page.goBack();
    await expect(panel.locator(".list-row").first()).toBeVisible();
    await page.goForward();
    await expect(page.locator(".usage-page")).toBeHidden();
  });
});

test.describe("Usage attribution list on phones", () => {
  for (const width of [320, 375, 390]) {
    test(`keeps names readable and totals inside the card at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await page.goto("/usage");
      const panel = page.locator(".attribution-panel");
      await expect(panel.locator(".tile").first()).toBeVisible();
      await panel.getByRole("button", { name: "List", exact: true }).click();
      const rows = panel.locator(".list-row");
      await expect(rows.first()).toBeVisible();
      const layout = await rows.evaluateAll((els) =>
        els.map((row) => {
          const box = (selector: string) => row.querySelector(selector)!.getBoundingClientRect();
          const label = row.querySelector<HTMLElement>(".list-label")!;
          const view = row.closest(".list-view")!.getBoundingClientRect();
          return {
            labelWidth: label.getBoundingClientRect().width,
            labelFits: label.scrollWidth <= label.clientWidth + 1 || label.clientWidth >= 120,
            barWidth: box(".list-bar-track").width,
            costRight: box(".list-cost").right,
            viewRight: view.right,
          };
        }),
      );
      for (const row of layout) {
        // Short fixture names show whole; long ones keep at least 120px.
        expect(row.labelFits, JSON.stringify(row)).toBe(true);
        expect(row.labelWidth).toBeGreaterThanOrEqual(60);
        expect(row.barWidth).toBeGreaterThan(0);
        expect(row.costRight).toBeLessThanOrEqual(row.viewRight + 0.5);
      }
    });
  }
});
