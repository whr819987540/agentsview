import { expect, type Page } from "@playwright/test";
import { settle } from "./settle";

export async function waitForVisitPageReady(page: Page): Promise<void> {
  // WebKit cancels unfinished dashboard reads during navigation. Their error
  // reports can fail too and stop visit tracking before the browser's pagehide
  // event. Finish those reads so the test measures delivery with reporting enabled.
  // The fork's Sessions page shows a launcher until the dashboard is opened,
  // and the launcher starts no dashboard reads.
  const dashboard = page.locator(".analytics-content");
  const launcher = page.getByRole("button", { name: "Open dashboard" });
  await expect(dashboard.or(launcher)).toBeVisible();
  if ((await dashboard.count()) === 0) return;
  // Also proves .analytics-content is mounted, which settle alone cannot.
  await expect(dashboard).toHaveAttribute("aria-busy", "false");
  await settle(page);
}
