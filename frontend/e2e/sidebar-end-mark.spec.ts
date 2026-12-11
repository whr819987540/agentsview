import { expect, test, type Locator, type Page } from "@playwright/test";
import { SessionsPage } from "./pages/sessions-page";

// Later than any fixture session's activity, so a mark always holds.
const MARK_AT = "2100-01-01T00:00:00Z";

interface RoutedMark {
  kind: string;
  state: string;
}

/** Serve end marks from memory, so marking leaves the fixture archive
 *  alone. Returns each session's mark; a session holds one, so a new state
 *  replaces the old one, as the server does. */
async function routeEndMarks(page: Page): Promise<Map<string, RoutedMark>> {
  const marks = new Map<string, RoutedMark>();
  await page.route("**/api/v1/session-end-marks", (route) =>
    route.fulfill({
      json: {
        editable: true,
        marks: [...marks].map(([session_id, { kind, state }]) => ({
          session_id,
          activity_at: MARK_AT,
          kind,
          state,
        })),
      },
    }),
  );
  await page.route(/\/api\/v1\/sessions\/[^/]+\/ended(\?|$)/, async (route) => {
    const url = new URL(route.request().url());
    const id = decodeURIComponent(url.pathname.split("/").at(-2)!);
    const kind = url.searchParams.get("kind") ?? "row";
    const state = url.searchParams.get("state") ?? "done";
    if (route.request().method() === "PUT") {
      marks.set(id, { kind, state });
      await route.fulfill({ json: { session_id: id, activity_at: MARK_AT, kind, state } });
      return;
    }
    const held = marks.get(id);
    if (held?.kind === kind && held.state === state) marks.delete(id);
    await route.fulfill({ status: 204 });
  });
  return marks;
}

/** Serve stars from memory, so starring leaves the fixture archive alone. */
async function routeStars(page: Page) {
  const ids = new Set<string>();
  await page.route("**/api/v1/starred", (route) =>
    route.fulfill({ json: { session_ids: [...ids] } }),
  );
  await page.route("**/api/v1/sessions/*/star", async (route) => {
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-2)!);
    if (route.request().method() === "PUT") ids.add(id);
    else ids.delete(id);
    await route.fulfill({ status: 204 });
  });
}

function measure(row: Locator) {
  return row.evaluate((el) => {
    const box = (selector: string) => {
      const rect = el.querySelector(selector)!.getBoundingClientRect();
      return { left: rect.left, top: rect.top, width: rect.width, bottom: rect.bottom };
    };
    const actions = el.querySelector<HTMLElement>(".row-actions")!;
    const metaEnd = el.querySelector<HTMLElement>(".meta-end");
    return {
      name: box(".session-name"),
      actions: box(".row-actions"),
      metaEnd: metaEnd ? box(".meta-end") : null,
      later: box(".later-slot button"),
      end: box(".end-slot button"),
      star: box(".star-btn"),
      actionsOpacity: getComputedStyle(actions).opacity,
    };
  });
}

/** Move the pointer and focus off the sidebar, which also releases sort
 *  holds. */
async function leaveSidebar(page: Page) {
  await page.mouse.move(1200, 600);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
}

test("floating row actions overlay line 1 without stealing width or covering line 2", async ({
  page,
}) => {
  await routeEndMarks(page);
  const sp = new SessionsPage(page);
  await sp.goto();
  await expect(page.locator(".end-slot button").first()).toBeAttached();

  const id = await sp.sessionItems.first().getAttribute("data-session-id");
  const row = page.locator(`.session-item[data-session-id="${id}"]`);
  await leaveSidebar(page);
  const rest = await measure(row);
  expect(rest.actionsOpacity).toBe("0");

  await row.hover();
  await expect.poll(async () => (await measure(row)).actionsOpacity).toBe("1");
  const hovered = await measure(row);
  // Floating actions leave the title width untouched and clear Line 2 metadata.
  expect(hovered.name.width).toBe(rest.name.width);
  expect(hovered.end.left).toBe(rest.end.left);
  expect(hovered.star.left).toBe(rest.star.left);
  if (hovered.metaEnd) {
    expect(hovered.actions.bottom).toBeLessThanOrEqual(hovered.metaEnd.top + 1.5);
  }

  await row.getByRole("button", { name: "Mark as ended" }).click();
  await expect(row.getByRole("button", { name: "Unmark as ended" })).toBeVisible();
  await leaveSidebar(page);

  // Off hover, the floating bar hides and a compact resting indicator stays visible.
  await expect.poll(async () => (await measure(row)).actionsOpacity).toBe("0");
  await expect(row.locator(".row-mark--ended")).toBeVisible();
  await expect(row.locator(".status-slot svg")).toHaveCount(0);
  const fill = await row
    .locator(".row-mark--ended circle")
    .evaluate((c) => getComputedStyle(c).fill);
  expect(fill).not.toBe("none");

  await row.hover();
  await row.getByRole("button", { name: "Unmark as ended" }).click();
  await expect(row.getByRole("button", { name: "Mark as ended" })).toBeVisible();
  await leaveSidebar(page);
  await expect.poll(async () => (await measure(row)).actionsOpacity).toBe("0");
  await expect(row.locator(".row-mark--ended")).toHaveCount(0);
});

test("a fork row's star and end mark line up with its group row's", async ({ page }) => {
  await routeEndMarks(page);
  const sp = new SessionsPage(page);
  await sp.goto();

  const root = page.locator('.session-item[data-session-id="test-session-medium-8"]');
  const fork = page.locator('.session-item[data-session-id="test-session-fork-1"]');
  await root.getByRole("button", { name: "Expand", exact: true }).click();
  await expect(fork).toBeVisible();
  // The group row shows its agent tag; the compact fork row shows none.
  await expect(root.locator(".agent-tag")).toBeVisible();
  await expect(fork.locator(".agent-tag")).toHaveCount(0);

  const rootBoxes = await measure(root);
  const forkBoxes = await measure(fork);
  expect({ left: forkBoxes.later.left, width: forkBoxes.later.width }).toEqual({
    left: rootBoxes.later.left,
    width: rootBoxes.later.width,
  });
  expect({ left: forkBoxes.end.left, width: forkBoxes.end.width }).toEqual({
    left: rootBoxes.end.left,
    width: rootBoxes.end.width,
  });
  expect({ left: forkBoxes.star.left, width: forkBoxes.star.width }).toEqual({
    left: rootBoxes.star.left,
    width: rootBoxes.star.width,
  });
  // The later button comes first, then the end button and the star.
  expect(rootBoxes.later.left).toBeLessThan(rootBoxes.end.left);
  expect(rootBoxes.end.left).toBeLessThan(rootBoxes.star.left);
});

test("later and done light one at a time and keep their state on reload", async ({ page }) => {
  const marks = await routeEndMarks(page);
  const sp = new SessionsPage(page);
  await sp.goto();

  const root = page.locator('.session-item[data-session-id="test-session-medium-8"]');
  const fork = page.locator('.session-item[data-session-id="test-session-fork-1"]');
  await root.getByRole("button", { name: "Expand", exact: true }).click();
  await expect(fork).toBeVisible();

  await root.hover();
  await root.getByRole("button", { name: "Mark to do later" }).click();
  await expect(root.locator(".later-slot.later")).toBeVisible();
  expect(marks.get("test-session-medium-8")).toEqual({ kind: "row", state: "later" });

  await root.getByRole("button", { name: "Mark as ended" }).click();
  await expect(root.locator(".end-slot.ended")).toBeVisible();
  await expect(root.locator(".later-slot.later")).toHaveCount(0);
  expect(marks.get("test-session-medium-8")).toEqual({ kind: "row", state: "done" });

  await root.getByRole("button", { name: "Mark to do later" }).click();
  await expect(root.locator(".later-slot.later")).toBeVisible();
  await expect(root.locator(".end-slot.ended")).toHaveCount(0);

  // A fork's later mark is its own.
  await fork.hover();
  await fork.getByRole("button", { name: "Mark to do later" }).click();
  await expect(fork.locator(".later-slot.later")).toBeVisible();
  expect(marks.get("test-session-fork-1")).toEqual({ kind: "branch", state: "later" });
  await leaveSidebar(page);

  await page.reload();
  await expect(root.locator(".row-mark--later")).toBeVisible();
  await expect(root.locator(".row-mark--ended")).toHaveCount(0);
  await root.getByRole("button", { name: "Expand", exact: true }).click();
  await expect(fork.locator(".row-mark--later")).toBeVisible();
  const fill = await root
    .locator(".row-mark--later circle")
    .evaluate((c) => getComputedStyle(c).fill);
  expect(fill).not.toBe("none");

  await root.hover();
  await root.getByRole("button", { name: "Unmark to do later" }).click();
  await expect(root.getByRole("button", { name: "Mark to do later" })).toBeVisible();
  expect(marks.has("test-session-medium-8")).toBe(false);
});

test("a fork row holds its own star and end mark; subagent rows hold neither", async ({ page }) => {
  const marks = await routeEndMarks(page);
  await routeStars(page);
  const sp = new SessionsPage(page);
  await sp.goto();

  const root = page.locator('.session-item[data-session-id="test-session-medium-8"]');
  const fork = page.locator('.session-item[data-session-id="test-session-fork-1"]');
  await root.getByRole("button", { name: "Expand", exact: true }).click();
  await expect(fork).toBeVisible();

  await leaveSidebar(page);
  const rest = await measure(fork);
  expect(rest.actionsOpacity).toBe("0");
  await fork.hover();
  await expect.poll(async () => (await measure(fork)).actionsOpacity).toBe("1");
  const hovered = await measure(fork);
  expect(hovered.name.width).toBe(rest.name.width);
  expect(hovered.star.left).toBe(rest.star.left);

  await fork.getByRole("button", { name: "Star session" }).click();
  await expect(fork.locator(".star-btn.starred")).toBeVisible();
  await expect(root.locator(".star-btn.starred")).toHaveCount(0);

  await fork.getByRole("button", { name: "Mark as ended" }).click();
  await expect(fork.getByRole("button", { name: "Unmark as ended" })).toBeVisible();
  expect(marks.get("test-session-fork-1")?.kind).toBe("branch");
  await leaveSidebar(page);
  await expect(fork.locator(".row-mark--ended")).toBeVisible();
  await expect(fork.locator(".row-mark--starred")).toBeVisible();
  await expect(root.locator(".row-mark--ended")).toHaveCount(0);

  // The root row's mark is its own, and leaves the fork's in place.
  await root.hover();
  await root.getByRole("button", { name: "Mark as ended" }).click();
  await expect(root.getByRole("button", { name: "Unmark as ended" })).toBeVisible();
  expect(marks.get("test-session-medium-8")?.kind).toBe("row");
  await root.getByRole("button", { name: "Unmark as ended" }).click();
  await expect(root.getByRole("button", { name: "Mark as ended" })).toBeVisible();
  await expect(fork.locator(".row-mark--ended")).toBeVisible();

  const parent = page.locator('.session-item[data-session-id="test-session-small-5"]');
  // Expanding a row also opens its Subagents group.
  await parent.getByRole("button", { name: "Expand", exact: true }).click();
  const subagent = page.locator('.session-item[data-session-id="test-session-subagent-1"]');
  await expect(subagent).toBeVisible();
  await subagent.hover();
  await expect(subagent.locator(".star-btn")).toHaveCount(0);
  await expect(subagent.locator(".end-slot")).toHaveCount(0);
  await expect(subagent.locator(".later-slot")).toHaveCount(0);
});
