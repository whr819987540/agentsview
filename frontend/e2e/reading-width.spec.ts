import { expect, test, type Page } from "@playwright/test";
import { SessionsPage } from "./pages/sessions-page";

// Wide enough that Narrow and Wider both fit inside the transcript pane, so
// each choice produces a distinct column width.
const VIEWPORT = { width: 1900, height: 900 };

async function chooseReadingWidth(page: Page, label: string) {
  await page.goto("/settings");
  const group = page.getByRole("radiogroup", { name: "Reading width" });
  await expect(group).toBeVisible();
  const option = group.getByRole("radio", { name: label, exact: true });
  await option.click();
  await expect(option).toHaveAttribute("aria-checked", "true");
}

async function openSession(page: Page) {
  const sp = new SessionsPage(page);
  await sp.goto();
  await sp.selectFirstSession();
}

/** The first transcript card's width and the row it sits in. */
async function columnGeometry(page: Page) {
  return page
    .locator(".virtual-row")
    .first()
    .evaluate((row) => {
      const card = row.firstElementChild as HTMLElement;
      const style = getComputedStyle(row);
      const rowContent =
        row.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
      return { card: card.getBoundingClientRect().width, rowContent };
    });
}

// The fork's transcript has always filled the pane, so Full is the default
// and the narrow 880px column is labeled Narrow. The session header keeps
// the fork's full-width row and does not follow the reading column.
test.describe("Reading width", () => {
  test.beforeEach(async ({ page }) => {
    await page.setViewportSize(VIEWPORT);
  });

  test("defaults to Full and each choice sets the transcript column, and persists", async ({
    page,
  }) => {
    await openSession(page);
    const base = await columnGeometry(page);
    expect(base.card).toBeGreaterThan(1120);
    expect(base.card).toBeCloseTo(base.rowContent, 0);
    await page.goto("/settings");
    await expect(
      page
        .getByRole("radiogroup", { name: "Reading width" })
        .getByRole("radio", { name: "Full", exact: true }),
    ).toHaveAttribute("aria-checked", "true");

    await chooseReadingWidth(page, "Wider");
    await openSession(page);
    expect((await columnGeometry(page)).card).toBeCloseTo(1120, 0);

    await chooseReadingWidth(page, "Narrow");
    await openSession(page);
    const narrow = await columnGeometry(page);
    expect(narrow.card).toBeCloseTo(880, 0);

    // The choice survives a reload and stays selected in settings.
    await page.reload();
    await expect(page.locator(".virtual-row").first()).toBeVisible();
    expect((await columnGeometry(page)).card).toBeCloseTo(narrow.card, 0);
    await page.goto("/settings");
    await expect(
      page
        .getByRole("radiogroup", { name: "Reading width" })
        .getByRole("radio", { name: "Narrow", exact: true }),
    ).toHaveAttribute("aria-checked", "true");

    // Full restores the pane-filling column.
    await chooseReadingWidth(page, "Full");
    await openSession(page);
    const full = await columnGeometry(page);
    expect(full.card).toBeCloseTo(full.rowContent, 0);
  });
});
