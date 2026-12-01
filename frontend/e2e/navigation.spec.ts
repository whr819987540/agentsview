import { test, expect } from "@playwright/test";
import { SessionsPage } from "./pages/sessions-page";

test.describe("Navigation", () => {
  let sp: SessionsPage;

  test.beforeEach(async ({ page }) => {
    sp = new SessionsPage(page);
    await sp.goto();
  });

  test.afterEach(async ({ page }) => {
    await page.unrouteAll({ behavior: "wait" });
  });

  test("keyboard ] navigates to next session", async () => {
    await sp.sessionItems.first().locator(".session-info-link").click();
    await expect(sp.sessionItems.first()).toHaveClass(/active/);

    await sp.pressNextSessionShortcut();
    await expect(sp.sessionItems.nth(1)).toHaveClass(/active/);
  });

  test("keyboard [ navigates to previous session", async () => {
    await sp.sessionItems.nth(1).locator(".session-info-link").click();
    await expect(sp.sessionItems.nth(1)).toHaveClass(/active/);

    await sp.pressPreviousSessionShortcut();
    await expect(sp.sessionItems.first()).toHaveClass(/active/);
  });

  test("keyboard ] follows the sidebar rows around a nested fork", async ({ page }) => {
    // The fork ran after its root, so the store's recency order puts it
    // right before the root. The sidebar nests it under the root's row.
    const rootId = "test-session-medium-8";
    const root = page.locator(`.session-item[data-session-id="${rootId}"]`);
    const fork = page.locator('.session-item[data-session-id="test-session-fork-1"]');
    const rowAfterRoot = async () => {
      const ids = await sp.sessionItems.evaluateAll((rows) =>
        rows.map((row) => row.getAttribute("data-session-id")),
      );
      return ids[ids.indexOf(rootId) + 1];
    };

    await root.locator(".session-info-link").click();
    await expect(root).toHaveClass(/active/);
    await expect(fork).toHaveCount(0);
    const belowRoot = await rowAfterRoot();
    expect(belowRoot).toMatch(/^test-session-/);

    await sp.pressNextSessionShortcut();
    await expect(page).toHaveURL(new RegExp(`/sessions/${belowRoot}$`));
    await expect(fork).toHaveCount(0);

    await root.getByRole("button", { name: "Expand", exact: true }).click();
    await expect.poll(rowAfterRoot).toBe("test-session-fork-1");
    await root.locator(".session-info-link").click();
    await sp.pressNextSessionShortcut();
    await expect(fork).toHaveClass(/active/);
    await sp.pressNextSessionShortcut();
    await expect(page).toHaveURL(new RegExp(`/sessions/${belowRoot}$`));
  });

  test("analytics page opens from the launcher when no session is selected", async () => {
    await expect(sp.openDashboardButton).toBeVisible();
    await expect(sp.analyticsPage).toHaveCount(0);
    await sp.openDashboard();
    await expect(sp.analyticsToolbar).toBeVisible();
    await expect(sp.exportBtn).toContainText("Export CSV");
  });

  test("dashboard panels further down mount as they scroll into view", async ({ page }) => {
    await sp.openDashboard();
    const content = page.locator(".analytics-content");
    const placeholders = content.locator(".lazy-mount-placeholder");
    await expect(placeholders.first()).toBeAttached();

    await content.evaluate(async (el) => {
      for (let y = 0; y <= el.scrollHeight; y += el.clientHeight) {
        el.scrollTo(0, y);
        await new Promise((resolve) => setTimeout(resolve, 50));
      }
    });
    await expect(placeholders).toHaveCount(0);
  });

  test("search result for an unlisted session keeps the breadcrumb project (#1190)", async ({
    page,
  }) => {
    // The target stays off the sidebar index page, as with a paginated
    // or filtered index in production. Search still finds it; opening
    // the result hydrates it by ID, and the index reload that entering
    // the sessions route triggers must not drop the hydrated row after
    // the detail fetch lands.
    const sessionId = "test-session-duration-subagent-1";
    await page.goto("/usage");
    await page.route("**/api/v1/sessions/sidebar-index**", async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      body.sessions = body.sessions.filter((s: { id: string }) => s.id !== sessionId);
      await new Promise((resolve) => setTimeout(resolve, 500));
      await route.fulfill({ response, json: body });
    });

    await page.keyboard.press("ControlOrMeta+k");
    const input = page.locator(".palette-input");
    await expect(input).toBeVisible();
    await input.fill("synchronous DB read");
    // The match lives in a subagent session, which the palette leaves out by default.
    await page.getByRole("switch", { name: "Include subagents" }).check();

    const result = page
      .locator(".palette-item", {
        hasText: "synchronous DB read",
      })
      .first();
    await expect(result).toBeVisible();
    const indexReloaded = page.waitForResponse("**/api/v1/sessions/sidebar-index**");
    await result.click();

    await expect(page).toHaveURL(new RegExp(`/sessions/${sessionId}`));
    await indexReloaded;
    await expect(page.locator(".breadcrumb-current")).toHaveText(/project-duration/);
  });

  test("subagent cost rollup", async ({ page }, testInfo) => {
    await page.route("**/api/v1/sessions/*/usage**", async (route) => {
      const rollup = new URL(route.request().url()).searchParams.get("rollup");
      const complete = route.request().url().includes("test-session-mixed-content-7");
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          session_id: "test-session-mixed-content-7",
          agent: "claude",
          project: "project",
          total_output_tokens: 0,
          peak_context_tokens: 0,
          has_token_data: false,
          cost: { microdollars: 1_000_000 },
          has_cost: true,
          models: [],
          unpriced_models: [],
          breakdown_count: 0,
          breakdown: [],
          server_running: true,
          ...(rollup === "true"
            ? {
                has_rollup_cost: complete,
                ...(complete ? { rollup_cost: { microdollars: 3_000_000 } } : {}),
                rollup_subagent_count: 1,
              }
            : {}),
        }),
      });
    });

    const selected = page.locator('.session-item[data-session-id="test-session-mixed-content-7"]');
    await selected.locator(".session-info-link").click();
    for (const width of [1280, 768, 400]) {
      await page.setViewportSize({ width, height: 800 });
      await expect(page.locator(".cost-badge")).toContainText("Total");
      await expect(page.locator(".cost-badge")).toContainText("$3.00");
      await expect(page.locator(".cost-badge")).toHaveAttribute(
        "title",
        "Total cost including 1 subagent",
      );
      await page.screenshot({
        path: testInfo.outputPath(`subagent-cost-rollup-${width}.png`),
      });
    }

    await page.setViewportSize({ width: 1280, height: 800 });
    const fallback = page
      .locator('.session-item:visible:not([data-session-id="test-session-mixed-content-7"])')
      .first();
    await fallback.locator(".session-info-link").click();
    await expect(page.locator(".cost-badge")).toContainText("$1.00");
    await expect(page.locator(".cost-badge")).not.toContainText("Total");
  });

  test("Shift+J and Shift+K navigate visible user prompts", async ({ page }, testInfo) => {
    const sessionId = "test-session-mixed-content-7";
    const session = page.locator(`.session-item[data-session-id="${sessionId}"]`);
    await expect(session).toHaveCount(1);
    await session.locator(".session-info-link").click();
    await expect(session).toHaveClass(/active/);
    await expect(sp.scroller).toHaveAttribute("data-messages-session-id", sessionId);
    await expect(sp.messageRows).toHaveCount(6);

    const users = sp.messageRows.filter({
      has: page.locator(".message.is-user"),
    });
    await users.first().click();
    await expect(users.first()).toHaveClass(/selected/);

    const assistants = sp.messageRows.filter({
      has: page.locator(".message:not(.is-user)"),
    });
    await page.keyboard.press("j");
    await expect(assistants.first()).toHaveClass(/selected/);
    await users.first().click();

    await page.keyboard.press("Shift+J");
    await expect(users.nth(1)).toHaveClass(/selected/);
    await page.keyboard.press("Shift+K");
    await expect(users.first()).toHaveClass(/selected/);

    await users.nth(1).click();
    await sp.toggleSortOrder();
    await expect(users.nth(1)).toHaveClass(/selected/);
    await page.keyboard.press("Shift+J");
    await expect(users.nth(2)).toHaveClass(/selected/);
    await users.nth(1).click();
    await page.keyboard.press("Shift+K");
    await expect(users.nth(0)).toHaveClass(/selected/);

    await page.keyboard.press("?");
    await expect(page.getByText("Next user prompt")).toBeVisible();
    await expect(page.getByText("Previous user prompt")).toBeVisible();

    const shortcutsModal = page.getByRole("dialog", {
      name: "Keyboard shortcuts",
    });
    for (const width of [1280, 768, 400]) {
      await page.setViewportSize({ width, height: 800 });
      const box = await shortcutsModal.boundingBox();
      expect(box).not.toBeNull();
      expect(box!.x).toBeGreaterThanOrEqual(0);
      expect(box!.x + box!.width).toBeLessThanOrEqual(width);
      await page.screenshot({
        path: testInfo.outputPath(`shortcuts-${width}.png`),
      });
    }
  });
});

test.describe("Top bar current tab", () => {
  // Wide enough that the ten tabs never collapse into the dropdown.
  test.use({ viewport: { width: 1600, height: 900 } });

  async function tabLooks(page: import("@playwright/test").Page) {
    const tabs = page.locator(".kit-top-bar__tabs .kit-top-bar__tab");
    await expect(tabs.first()).toBeVisible();
    // Park the pointer away from the bar so no tab is hovered.
    await page.mouse.move(800, 600);
    return tabs.evaluateAll((els) =>
      els.map((el) => {
        const s = getComputedStyle(el);
        return {
          label: el.textContent?.trim() ?? "",
          look: `${s.backgroundColor}|${s.boxShadow}|${s.color}`,
        };
      }),
    );
  }

  test("marks the route's tab on a tab page", async ({ page }) => {
    await page.goto("/sessions");
    const tabs = await tabLooks(page);
    const sessions = tabs.find((t) => t.label === "Sessions");
    const others = tabs.filter((t) => t.label !== "Sessions");
    expect(others.every((t) => t.look !== sessions?.look)).toBe(true);
  });

  test("shows no tab as current on Settings", async ({ page }) => {
    await page.goto("/settings");
    const tabs = await tabLooks(page);
    expect(new Set(tabs.map((t) => t.look)).size).toBe(1);
    await expect(page.locator('[aria-current="page"]')).toHaveCount(0);

    // Leaving Settings for the tab the bar would fall back to marks it again.
    await page
      .getByRole("navigation", { name: "Primary navigation" })
      .getByRole("button", { name: "Sessions", exact: true })
      .click();
    await expect(page.locator('[aria-current="page"]')).toHaveText("Sessions");
  });

  test("shows a neutral collapsed menu on Settings", async ({ page }) => {
    // Ten destinations do not fit at this width, so the tabs collapse.
    await page.setViewportSize({ width: 1000, height: 700 });
    await page.goto("/settings");
    const trigger = page.locator(".kit-top-bar__nav-select .kit-select-dropdown__trigger");
    await expect(trigger).toHaveText("—");
    await expect(trigger).toHaveAccessibleName("Primary navigation: —");
    await expect(page.locator('[aria-current="page"]')).toHaveCount(0);

    // The open menu presents no destination as selected: kit-ui holds the
    // selection on a disabled "—" placeholder, so every enabled option has
    // no check, no selected colour or weight, and no aria-selected.
    await page.mouse.move(0, 0);
    await trigger.click();
    const options = page.locator(".kit-top-bar__nav-select [role=option]:enabled");
    await expect(options.first()).toBeVisible();
    await expect(
      page.locator(".kit-top-bar__nav-select [role=option][aria-selected=true]:enabled"),
    ).toHaveCount(0);
    await expect(
      page.locator(
        ".kit-top-bar__nav-select [role=option]:enabled .kit-select-dropdown__check svg:visible",
      ),
    ).toHaveCount(0);
    // Move the highlight off Sessions so it is measured at rest.
    await options.last().hover();
    await expect(options.first()).not.toHaveClass(/highlighted/);
    const looks = await options.evaluateAll((els) =>
      els
        .filter((el) => !el.matches(".highlighted, :disabled"))
        .map((el) => `${getComputedStyle(el).color} ${getComputedStyle(el).fontWeight}`),
    );
    expect(looks.length).toBeGreaterThan(1);
    expect(new Set(looks).size).toBe(1);
  });
});

test.describe("Project picker", () => {
  const projects = Array.from({ length: 60 }, (_, i) => ({
    name: `project-${String(i).padStart(2, "0")}`,
    session_count: 10,
  }));

  async function openPicker(page: import("@playwright/test").Page) {
    await page.route("**/api/v1/projects*", (route) => route.fulfill({ json: { projects } }));
    await page.goto("/sessions");
    await page.locator(".project-picker .kit-typeahead__trigger").click();
    // "All Projects" is there before the projects load; wait for the rest
    // so the list is measured at its full length.
    await expect(page.locator(".kit-typeahead__option")).toHaveCount(projects.length + 1);
  }

  test("the open filter field sits above the collapsed navigation and search", async ({ page }) => {
    // Ten destinations do not fit at this width, so the tabs collapse.
    await page.setViewportSize({ width: 1400, height: 700 });
    await openPicker(page);
    await expect(page.locator(".kit-top-bar__nav-select")).toBeVisible();
    const hits = await page.locator(".kit-typeahead__input").evaluate((input) => {
      const r = input.getBoundingClientRect();
      return [0.1, 0.5, 0.9].map((f) => {
        const hit = document.elementFromPoint(r.left + r.width * f, r.top + r.height / 2);
        return !!hit && input.closest(".kit-typeahead")!.contains(hit);
      });
    });
    expect(hits).toEqual([true, true, true]);
  });

  // fork keeps its own layout (docs/fork/merge-preferences.md): the fork's
  // picker keeps its row height and a plain 50vh list, so the last visible
  // row may be cut. The list must still scroll every project fully into view.
  for (const zoom of ["100", "150"]) {
    test(`the list scrolls every row fully into view at ${zoom}% zoom`, async ({ page }) => {
      await page.addInitScript(
        (value) => localStorage.setItem("agentsview-zoom-level", value),
        zoom,
      );
      await page.setViewportSize({ width: 1400, height: 700 });
      await openPicker(page);
      const body = page.locator(".kit-typeahead__body");
      const layout = await body.evaluate((element) => {
        const box = element.getBoundingClientRect();
        const rows = [...element.querySelectorAll(".kit-typeahead__option")]
          .map((row) => row.getBoundingClientRect())
          .filter((row) => row.bottom > box.top + 0.5 && row.top < box.bottom - 0.5);
        const panel = element.closest(".kit-typeahead__panel")!.getBoundingClientRect();
        return {
          rows: rows.length,
          bodyInsidePanel: box.bottom <= panel.bottom + 0.5,
          panelInsideViewport: panel.bottom <= innerHeight + 0.5,
        };
      });
      expect(layout.rows).toBeGreaterThan(3);
      expect(layout.bodyInsidePanel).toBe(true);
      expect(layout.panelInsideViewport).toBe(true);
      await body.evaluate((element) => {
        element.scrollTop = element.scrollHeight;
      });
      const last = page.locator(".kit-typeahead__option").last();
      await expect(last).toContainText(projects.at(-1)!.name);
      await expect
        .poll(() =>
          last.evaluate((row) => {
            const rect = row.getBoundingClientRect();
            const box = row.closest(".kit-typeahead__body")!.getBoundingClientRect();
            return rect.top >= box.top - 0.5 && rect.bottom <= box.bottom + 0.5;
          }),
        )
        .toBe(true);
    });
  }
});

for (const width of [320, 375]) {
  test(`search results keep titles readable and stay inside the palette at ${width}px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 800 });
    await page.goto("/usage");
    await page.keyboard.press("ControlOrMeta+k");
    const input = page.locator(".palette-input");
    await expect(input).toBeVisible();
    await input.fill("synchronous DB read");
    // The match lives in a subagent session, which the palette leaves out by default.
    await page.getByRole("switch", { name: "Include subagents" }).check();
    const items = page.locator(".palette-item", { hasText: "synchronous DB read" });
    await expect(items.first()).toBeVisible();
    const rows = await items.evaluateAll((els) =>
      els.map((row) => {
        const box = row.getBoundingClientRect();
        const body = row.querySelector(".item-body")!.getBoundingClientRect();
        const parts = [...row.children].map((c) => c.getBoundingClientRect());
        return {
          bodyShare: body.width / box.width,
          inside: parts.every((p) => p.left >= box.left - 0.5 && p.right <= box.right + 0.5),
        };
      }),
    );
    for (const row of rows) {
      // The title and snippet keep most of the row.
      expect(row.bodyShare, JSON.stringify(row)).toBeGreaterThanOrEqual(0.6);
      expect(row.inside, JSON.stringify(row)).toBe(true);
    }
  });
}
