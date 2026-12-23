import { test, expect } from "@playwright/test";

test("keeps the concurrency overlay selector inside its chart card", async ({ page }) => {
  await page.setViewportSize({ width: 2048, height: 768 });
  await page.goto("/activity");

  const chartCard = page.locator(".chart-panel").first();
  const overlaySelector = chartCard.locator(".overlay-toggle .kit-typeahead__trigger");
  await expect(overlaySelector).toBeVisible();

  const [cardBox, selectorBox] = await Promise.all([
    chartCard.boundingBox(),
    overlaySelector.boundingBox(),
  ]);
  expect(cardBox).not.toBeNull();
  expect(selectorBox).not.toBeNull();
  expect(selectorBox!.x + selectorBox!.width).toBeLessThanOrEqual(cardBox!.x + cardBox!.width);
});

test("switches message metrics by keyboard and fits narrow chart cards", async ({ page }) => {
  // This seeded day includes 750 user messages from the two large sessions.
  const response = await page.request.get("/api/v1/sessions/test-session-xlarge-5500");
  expect(response.ok()).toBe(true);
  const session = await response.json();
  const date = new Date(session.started_at).toISOString().slice(0, 10);
  await page.goto(`/activity?preset=day&date=${date}&timezone=UTC`);
  const chart = page.locator(".timeline");
  const user = chart.getByRole("radio", { name: "User messages", exact: true });
  await user.click();
  await expect(user).toBeChecked();
  await expect(chart.locator(".chart-peak")).toHaveText("750 total");
  await expect(chart.locator(".concurrency-seg.user_messages").first()).toBeVisible();
  await user.press("ArrowRight");
  await expect(chart.getByRole("radio", { name: "Assistant messages", exact: true })).toBeChecked();
  await expect(chart.locator(".concurrency-seg.assistant_messages").first()).toBeVisible();

  for (const locale of ["en", "fr", "ja"]) {
    await page.evaluate((value) => localStorage.setItem("agentsview-locale", value), locale);
    await page.reload();
    await page.setViewportSize({ width: 320, height: 844 });
    const control = chart.getByRole("radiogroup");
    await expect(control).toBeVisible();
    const cardBox = await chart.boundingBox();
    const controlBox = await control.boundingBox();
    expect(controlBox!.x + controlBox!.width).toBeLessThanOrEqual(cardBox!.x + cardBox!.width);
  }
});

test("sorts the sessions table repeatedly without moving its columns", async ({ page }) => {
  // Fork: the table keeps the fork's content-sized columns instead of
  // upstream's fixed widths, so a sort that loads longer text widens its
  // column, as on the fork, and widths can shift while a sort reloads the
  // rows. A sort of the same rows ends with every width it started with.
  // The fixture dates its sessions within the 30 days before it was built.
  const day = (offset: number) =>
    new Date(Date.now() + offset * 86_400_000).toISOString().slice(0, 10);
  await page.goto(`/activity?preset=custom&from=${day(-45)}&to=${day(1)}`);
  const table = page.locator(".sessions-table table");
  await expect(table.locator("tbody tr").first()).toBeVisible();
  const headers = table.locator("thead th");
  const widths = () =>
    headers.evaluateAll((cells) => cells.map((cell) => cell.getBoundingClientRect().width));
  const initialWidths = await widths();

  const clicks: [string, "ascending" | "descending"][] = [
    ["Session", "ascending"],
    ["Session", "descending"],
    ["Model", "ascending"],
    ["Cost", "descending"],
    ["Cost", "ascending"],
    ["Window", "descending"],
    ["Agent-min", "descending"],
  ];
  for (const [label, direction] of clicks) {
    const header = headers.filter({ hasText: label });
    await header.getByRole("button").click();
    await expect(header).toHaveAttribute("aria-sort", direction);
    await expect(table.locator("thead th[aria-sort]")).toHaveCount(1);
    await expect.poll(widths).toEqual(initialWidths);
  }
});

test("shows the whole Sessions breakdown in narrow summary cards", async ({ page }) => {
  const response = await page.request.get("/api/v1/sessions/test-session-xlarge-5500");
  expect(response.ok()).toBe(true);
  const session = await response.json();
  const date = new Date(session.started_at).toISOString().slice(0, 10);
  // A large mixed breakdown, as on a busy day; the fixture day has none.
  await page.route("**/api/v1/activity/report?*", async (route) => {
    // Ask for the plain JSON form; the page reads either form.
    const upstream = await route.fetch({ headers: { accept: "application/json" } });
    const report = await upstream.json();
    Object.assign(report.totals, {
      sessions: 857,
      interactive_sessions: 95,
      subagent_sessions: 79,
      automated_sessions: 683,
    });
    await route.fulfill({ response: upstream, json: report });
  });
  // Seven cards share this width, so the breakdown cannot fit on one line.
  await page.setViewportSize({ width: 900, height: 800 });
  await page.goto(`/activity?preset=day&date=${date}&timezone=UTC`);

  const sessions = page.locator(".summary-cards .card").filter({ hasText: "Sessions" });
  const sub = sessions.locator(".card-sub");
  await expect(sub).toHaveText("95 interactive / 79 subagents / 683 automated");
  const box = await sub.evaluate((el) => ({
    clientHeight: el.clientHeight,
    scrollHeight: el.scrollHeight,
    clientWidth: el.clientWidth,
    scrollWidth: el.scrollWidth,
  }));
  expect(box.scrollWidth).toBeLessThanOrEqual(box.clientWidth);
  expect(box.scrollHeight).toBeLessThanOrEqual(box.clientHeight);

  // Cards on one line of the wrapped row share a height whatever their
  // sublabels hold.
  const boxes = await page.locator(".summary-cards .card").evaluateAll((cards) =>
    cards.map((card) => {
      const { top, height } = card.getBoundingClientRect();
      return { top: Math.round(top), height: Math.round(height) };
    }),
  );
  const sessionsTop = Math.round((await sessions.boundingBox())!.y);
  const line = boxes.filter((box) => box.top === sessionsTop);
  expect(line.length).toBeGreaterThan(1);
  expect(new Set(line.map((box) => box.height)).size).toBe(1);
});

// The fork keeps its labelled selectors here instead of upstream's filter
// chips, so upstream's chip-width tests (#3771, #3799) do not apply. Picking a
// value must still name it on the selector, and the first item must clear it.
for (const [route, toolbar] of [
  ["/activity", ".activity-toolbar"],
  ["/quality", ".filter-group"],
] as const) {
  test(`names the picked value on each ${route} selector`, async ({ page }) => {
    await page.goto(route);
    const triggers = page.locator(`${toolbar} .kit-typeahead__trigger`);
    await expect(triggers.first()).toBeVisible();
    const count = await triggers.count();
    expect(count).toBeGreaterThan(1);
    const panel = page.locator(".kit-typeahead__panel");
    const options = panel.locator(".kit-typeahead__option:not(.kit-typeahead__option--group)");

    for (let i = 0; i < count; i++) {
      const trigger = triggers.nth(i);
      const label = trigger.locator(".kit-typeahead__value-label");
      const name = (await label.textContent())!.trim();
      await trigger.click();
      await expect(panel).toBeVisible();
      const picks = (await options.locator(".kit-typeahead__option-label").allTextContents()).map(
        (row) => row.trim().replace(/ \([\d.,]+[kKM]?\)$/, ""),
      );
      expect(picks.length).toBeGreaterThan(1);
      await options.nth(1).click();
      await expect(panel).toBeHidden();
      await expect(label).toHaveText(picks[1]!);

      await trigger.click();
      await options.first().click();
      await expect(panel).toBeHidden();
      await expect(label).toHaveText(name);
    }
  });
}
