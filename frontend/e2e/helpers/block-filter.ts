import { expect, type Page } from "@playwright/test";

// The fork's header keeps its "Filter block types" dropdown and transcript
// mode pills instead of upstream's session-header View menu.

/** Opens the block filter dropdown and returns it. */
export async function openBlockFilter(page: Page) {
  await page.getByRole("button", { name: "Filter block types" }).click();
  const dropdown = page.locator(".block-filter-dropdown");
  await expect(dropdown).toHaveCount(1);
  return dropdown;
}

/** Closes the block filter dropdown if it is still open. */
export async function closeBlockFilter(page: Page) {
  const dropdown = page.locator(".block-filter-dropdown");
  if (await dropdown.count()) {
    await page.getByRole("button", { name: "Filter block types" }).click();
  }
  await expect(dropdown).toHaveCount(0);
}

/** Toggles one block type's visibility, then closes the dropdown. */
export async function toggleBlockFilter(page: Page, label: string) {
  const dropdown = await openBlockFilter(page);
  await dropdown
    .locator(".block-filter-item")
    .filter({ has: page.locator(".block-filter-label", { hasText: label }) })
    .click();
  await closeBlockFilter(page);
}

/** Picks a transcript mode from the header's mode pills. */
export async function setTranscriptMode(page: Page, mode: "normal" | "focused") {
  await page
    .getByRole("button", {
      name: mode === "normal" ? "Normal transcript mode" : "Focused transcript mode",
    })
    .click();
}
