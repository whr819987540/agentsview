import { expect, test } from "@playwright/test";
import { SessionsPage } from "./pages/sessions-page";

const skills = {
  total_skill_calls: 12,
  distinct_skills: 2,
  by_skill: [
    {
      skill_name: "commit",
      call_count: 9,
      session_count: 4,
      agent_breakdown: [
        { agent: "codex", count: 6 },
        { agent: "claude", count: 3 },
      ],
      project_breakdown: [{ project: "project-alpha", count: 9 }],
      last_used_at: "2024-01-15T12:00:00Z",
      pct: 75,
    },
    {
      skill_name: "review",
      call_count: 3,
      session_count: 2,
      agent_breakdown: [{ agent: "claude", count: 3 }],
      project_breakdown: [{ project: "project-beta", count: 3 }],
      last_used_at: "2024-01-14T12:00:00Z",
      pct: 25,
    },
  ],
  trend: [],
};

// The fork keeps its Top Skills list (merge-preferences V11): each skill row
// shows its agent and project breakdown inline, so there is no table row to
// open from the keyboard as in upstream's redesign.
test("Top Skills rows show each skill's agent and project breakdown", async ({ page }) => {
  await page.route("**/api/v1/analytics/skills*", (route) => route.fulfill({ json: skills }));
  const sp = new SessionsPage(page);
  await sp.goto();
  await sp.openDashboard();

  // Dashboard panels mount as they scroll near the viewport.
  const panel = page.locator(".skills-container");
  const content = page.locator(".analytics-content");
  await expect(async () => {
    await content.evaluate((el) => el.scrollBy(0, el.clientHeight));
    await expect(panel).toBeAttached({ timeout: 500 });
  }).toPass();
  await panel.scrollIntoViewIfNeeded();
  await expect(panel.getByRole("heading", { name: "Top Skills" })).toBeVisible();
  await expect(panel.locator(".skill-name")).toHaveText(["commit", "review"]);

  const breakdowns = panel.locator(".breakdowns");
  await expect(breakdowns.nth(0).locator(".agent-breakdown")).toHaveText(
    /codex\s*6\s*67%\s*claude\s*3\s*33%/,
  );
  await expect(breakdowns.nth(0).locator(".project-breakdown")).toContainText("project-alpha: 9");
  await expect(breakdowns.nth(1).locator(".project-breakdown")).toContainText("project-beta: 3");
});
