import AxeBuilder from "@axe-core/playwright";
import { test, expect, type Page } from "@playwright/test";
import { SessionsPage } from "./pages/sessions-page";

// PRODUCT.md sets WCAG 2.2 AA as the target; these tags select its A and AA
// success criteria. The spec fails on serious and critical violations.
const WCAG_TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];

type Theme = "light" | "dark";

interface Finding {
  rule: string;
  impact: string | null | undefined;
  help: string;
  targets: string[];
}

// Every loading marker a main route shows before its data arrives.
const LOADING = [
  '[aria-busy="true"]',
  '[class*="skeleton"]',
  ".settings-loading",
  ".re-loading",
  ".loading-state",
  ".workspace-loading",
  ".archive-state",
  ".outcome-loading",
  ".kit-refresh-control__btn.querying",
].join(", ");

/** Waits until nothing reports loading and the DOM has stopped changing for
 * half a second, so axe sees the loaded page rather than a placeholder. A
 * loading marker can appear during the quiet wait, so check again after it. */
async function waitForSettledPage(page: Page): Promise<void> {
  const loading = page.locator(LOADING);
  await expect(async () => {
    await expect(loading).toHaveCount(0);
    await waitForQuietDom(page);
    await expect(loading).toHaveCount(0, { timeout: 0 });
  }).toPass();
}

async function waitForQuietDom(page: Page): Promise<void> {
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        let timer = setTimeout(done, 500);
        const observer = new MutationObserver(() => {
          clearTimeout(timer);
          timer = setTimeout(done, 500);
        });
        function done() {
          observer.disconnect();
          resolve();
        }
        observer.observe(document.body, {
          subtree: true,
          childList: true,
          attributes: true,
          characterData: true,
        });
      }),
  );
}

// Documented exceptions, each with its reason in PRODUCT.md, DESIGN.md, or
// docs/fork/merge-preferences.md.
function isDocumentedException(rule: string, target: string, html: string, theme: Theme): boolean {
  // kit-ui's StatusDot puts aria-label on a role-less <span>. DESIGN.md tracks
  // it as a kit-ui gap; drop this once kit-ui gives the dot role="img".
  if (rule === "aria-prohibited-attr" && target.includes(".kit-status-dot")) return true;
  // The fork keeps its compact sidebar row (merge-preferences V02 and V03):
  // the 20px star button and the 16px-wide tree toggle stay under 24px. The
  // fork's row context menu has no Star or Expand item, so this is a known
  // gap kept for the fork's row design, not WCAG 2.5.8's equivalent-control
  // exception. The tree toggle is keyboard reachable, and the `s` shortcut
  // stars the open session.
  if (rule === "target-size" && /\.(star-btn|tree-toggle)\b/.test(target)) return true;
  // fork keeps its own layout (docs/fork/merge-preferences.md)
  // The session header's 22px actions button sits beside the 22px find button (V04).
  if (rule === "target-size" && target.includes(".actions-btn")) return true;
  // fork keeps its own layout (docs/fork/merge-preferences.md)
  // Usage attribution rail rows keep the fork's dense 3px row padding. axe
  // names them by their "Click to hide" title, so match the element itself.
  if (rule === "target-size" && /^<div class="rail-row\b/.test(html)) return true;
  // fork keeps its own colors (docs/fork/merge-preferences.md)
  // Light muted text sits at about 2.8-3.3:1; text-contrast.spec.ts checks the other themes.
  if (rule === "color-contrast" && theme === "light") return true;
  // fork keeps its own colors (docs/fork/merge-preferences.md)
  // Sidebar rows paint agent and machine tags in their identity hues (V02).
  return rule === "color-contrast" && target.includes(".side-meta");
}

async function seriousViolations(page: Page, theme: Theme): Promise<Finding[]> {
  await waitForSettledPage(page);
  const results = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
  return results.violations
    .filter((v) => v.impact === "serious" || v.impact === "critical")
    .map((v) => ({
      rule: v.id,
      impact: v.impact,
      help: v.help,
      targets: v.nodes
        .filter((node) => !isDocumentedException(v.id, node.target.join(" "), node.html, theme))
        .map((node) => node.target.join(" ")),
    }))
    .filter((finding) => finding.targets.length > 0);
}

async function useTheme(page: Page, theme: Theme): Promise<void> {
  await page.addInitScript((value) => localStorage.setItem("theme", value), theme);
}

const ROUTES = [
  "usage",
  "token-usage",
  "activity",
  "recall",
  "quality",
  // The fork serves Trends and drops the Friction Log page (merge-preferences).
  "trends",
  "pinned",
  "trash",
  "recent-edits",
  "data",
  "settings",
];

for (const theme of ["light", "dark"] as const) {
  test.describe(`axe on main routes (${theme})`, () => {
    // axe evaluates the DOM and computed styles, which match across engines
    // for these checks; one engine keeps the suite fast.
    test.skip(({ browserName }) => browserName !== "chromium", "axe runs on Chromium only");

    test.beforeEach(async ({ page }) => {
      await useTheme(page, theme);
    });

    test("sessions list and analytics", async ({ page }) => {
      const sp = new SessionsPage(page);
      await sp.goto();
      // The fork's Sessions page shows a launcher until the dashboard opens.
      await sp.openDashboard();
      expect(await seriousViolations(page, theme)).toEqual([]);
    });

    test("session transcript", async ({ page }) => {
      const sp = new SessionsPage(page);
      await sp.goto();
      await sp.selectFirstSession();
      expect(await seriousViolations(page, theme)).toEqual([]);
    });

    test("command palette", async ({ page }) => {
      const sp = new SessionsPage(page);
      await sp.goto();
      await page.keyboard.press("ControlOrMeta+k");
      await expect(page.locator(".palette-input")).toBeVisible();
      await page.locator(".palette-input").fill("test");
      await expect(page.locator(".palette-item").first()).toBeVisible();
      expect(await seriousViolations(page, theme)).toEqual([]);
    });

    for (const route of ROUTES) {
      test(route, async ({ page }) => {
        await page.goto(`/${route}`);
        await expect(page.locator(".kit-top-bar")).toBeVisible();
        const expectedPath = route === "token-usage" ? "/usage" : `/${route}`;
        expect(new URL(page.url()).pathname).toBe(expectedPath);
        expect(await seriousViolations(page, theme)).toEqual([]);
      });
    }
  });
}
