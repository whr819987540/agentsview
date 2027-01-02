import { expect, test, type Page, type Response } from "@playwright/test";

test.afterEach(async ({ page }) => {
  await page.unrouteAll({ behavior: "wait" });
});

async function openSettledSettings(page: Page) {
  const responses: Response[] = [];
  const settingsLoaded = new Promise<void>((resolve) => {
    const onResponse = (response: Response) => {
      if (new URL(response.url()).pathname !== "/api/v1/settings") return;
      responses.push(response);
      if (responses.length < 2) return;
      page.off("response", onResponse);
      void Promise.all(responses.map((item) => item.finished())).then(() => {
        resolve();
      });
    };
    page.on("response", onResponse);
  });

  await page.goto("/settings");
  await settingsLoaded;
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
      }),
  );
  await expect(page.locator(".settings-loading")).toHaveCount(0);
}

test.describe("Settings layout", () => {
  test("keeps navigation and actions fixed while panel content scrolls", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto("/settings");

    const nav = page.getByRole("navigation", { name: "Settings" });
    await expect(nav).toBeVisible();

    const host = page.locator(".settings-page-host");
    await expect
      .poll(() => host.evaluate((element) => getComputedStyle(element).overflow))
      .toBe("hidden");
    await expect
      .poll(() => host.evaluate((element) => element.scrollHeight))
      .toBe(await host.evaluate((element) => element.clientHeight));

    await nav.locator("button", { hasText: "Session Providers" }).click();
    await expect(page.getByRole("heading", { name: "Session Providers" })).toBeVisible();

    const scroller = page.locator(".kit-settings__scroll");
    await expect
      .poll(() => scroller.evaluate((element) => element.scrollHeight > element.clientHeight))
      .toBe(true);
    await scroller.evaluate((element) => {
      element.scrollTop = element.scrollHeight;
    });
    await expect.poll(() => scroller.evaluate((element) => element.scrollTop)).toBeGreaterThan(0);
    await expect(page.getByRole("button", { name: "Full Resync" })).toBeVisible();

    await nav.locator("button", { hasText: "General" }).click();
    await expect(page.getByRole("radiogroup", { name: "Launch mode" })).toBeVisible();
    await expect.poll(() => scroller.evaluate((element) => element.scrollTop)).toBe(0);
  });

  test("keeps settings operable at the narrow breakpoint", async ({ page }) => {
    await page.setViewportSize({ width: 700, height: 800 });
    await page.goto("/settings");

    const search = page.getByRole("searchbox", { name: "Search settings" });
    await expect(search).toBeVisible();

    const nav = page.getByRole("navigation", { name: "Settings" });
    await nav.locator("button", { hasText: "General" }).click();
    await expect(page.getByRole("radiogroup", { name: "Launch mode" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Full Resync" })).toBeVisible();
    await expect
      .poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      .toBe(true);
  });

  test("stacks each label above its control on a phone", async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 800 });
    await openSettledSettings(page);

    const nav = page.getByRole("navigation", { name: "Settings" });
    await nav.locator("button", { hasText: "Appearance" }).click();
    await expect(page.getByRole("heading", { name: "Appearance" })).toBeVisible();

    const rows = await page
      .locator(".kit-settings__panel .setting-row.option-row")
      .evaluateAll((elements) =>
        elements.map((row) => {
          const label = row.querySelector(".setting-label")!.getBoundingClientRect();
          const control = row.querySelector(".kit-segmented")!.getBoundingClientRect();
          const rowRect = row.getBoundingClientRect();
          const buttons = [...row.querySelectorAll<HTMLElement>(".kit-segmented__btn")];
          return {
            labelAbove: label.bottom <= control.top + 1,
            controlFillsRow: control.width >= rowRect.width - 1,
            controlInsideRow: control.right <= rowRect.right + 1,
            buttonTextFits: buttons.every((button) => button.scrollWidth <= button.clientWidth + 1),
          };
        }),
      );
    expect(rows.length).toBeGreaterThan(0);
    for (const row of rows) {
      expect(row).toEqual({
        labelAbove: true,
        controlFillsRow: true,
        controlInsideRow: true,
        buttonTextFits: true,
      });
    }
  });

  // The accessible-name check from the skipped column test below, which the
  // fork's provider rows meet.
  test("names each session provider switch", async ({ page }) => {
    await openSettledSettings(page);
    const nav = page.getByRole("navigation", { name: "Settings" });
    await nav.locator("button", { hasText: "Session Providers" }).click();
    await expect(
      page.getByRole("heading", { name: "Session Providers", exact: true }),
    ).toBeVisible();
    const panel = page.locator(".settings-panel:not([hidden])");
    await expect(
      panel.getByRole("switch", { name: "Enable Claude Code session sync" }),
    ).toHaveCount(1);
  });

  // fork keeps its own layout (docs/fork/merge-preferences.md)
  test.skip("starts every panel's controls on one column at one height", async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await openSettledSettings(page);
    const nav = page.getByRole("navigation", { name: "Settings" });
    const panel = page.locator(".settings-panel:not([hidden])");

    async function openPanel(name: string, heading = name) {
      await nav.locator("button", { hasText: name }).click();
      await expect(page.getByRole("heading", { name: heading, exact: true })).toBeVisible();
    }
    // Columns are measured from the open panel's left edge so this test checks
    // where controls sit inside a panel independently of outer centering.
    const panelLeft = () => panel.evaluate((element) => element.getBoundingClientRect().left);
    const leftOf = (selector: string) =>
      panel
        .locator(selector)
        .evaluateAll((elements) =>
          elements.map((element) =>
            Math.round(
              element.getBoundingClientRect().left -
                element.closest(".settings-panel")!.getBoundingClientRect().left,
            ),
          ),
        );
    // Row controls only: the per-role color pickers are a dense sub-list.
    const rowControlHeights = () =>
      panel
        .locator(
          ".kit-button, .kit-text-input, .kit-segmented:not(.kit-segmented--borderless), .kit-typeahead__trigger",
        )
        .evaluateAll((elements) =>
          elements
            .filter((element) => !element.closest(".role-colors"))
            .map((element) => Math.round(element.getBoundingClientRect().height)),
        );

    await openPanel("Appearance");
    const [column] = await leftOf(".setting-row.option-row .kit-segmented");
    expect(column).toBeGreaterThan(0);
    const appearanceHeights = await rowControlHeights();
    expect(appearanceHeights.length).toBeGreaterThan(0);
    expect(new Set(appearanceHeights)).toEqual(new Set([28]));

    await openPanel("Session Providers");
    const switches = await leftOf(".provider-row > .kit-toggle");
    expect(switches.length).toBeGreaterThan(0);
    // The switches share one left edge down the list, but the name column
    // is only as wide as the longest provider name (not the settings label
    // column): the switches start one 12px gap past the widest name.
    expect(new Set(switches).size).toBe(1);
    const widestNameRight = Math.max(
      ...(await panel.locator(".provider-name").evaluateAll((names) =>
        names.map((name) => {
          const range = document.createRange();
          range.selectNodeContents(name);
          return range.getBoundingClientRect().right;
        }),
      )),
    );
    const nameEdge = widestNameRight - (await panelLeft());
    expect(switches[0]! - nameEdge).toBeGreaterThanOrEqual(11);
    expect(switches[0]! - nameEdge).toBeLessThanOrEqual(13);
    expect(switches[0]!).toBeLessThan(column!);
    const nameOnSwitchLine = await panel.locator(".provider-row").evaluateAll((rows) =>
      rows.map((row) => {
        const name = row.querySelector(".provider-name")!.getBoundingClientRect();
        const track = row.querySelector(".kit-toggle__track")!.getBoundingClientRect();
        return Math.abs(name.top + name.height / 2 - (track.top + track.height / 2)) <= 1;
      }),
    );
    expect(new Set(nameOnSwitchLine)).toEqual(new Set([true]));
    // Third column: every provider's configuration starts at one left
    // edge, to the right of its switch and level with it.
    const configuration = await panel.locator(".provider-row").evaluateAll((rows) =>
      rows.map((row) => {
        const track = row.querySelector(".kit-toggle__track")!.getBoundingClientRect();
        const details = row.querySelector(".provider-details")!.getBoundingClientRect();
        return {
          left: Math.round(details.left),
          clearOfSwitch: details.left >= track.right,
          levelWithSwitch: details.top <= track.bottom,
        };
      }),
    );
    expect(new Set(configuration.map((item) => item.left)).size).toBe(1);
    expect(configuration.every((item) => item.clearOfSwitch && item.levelWithSwitch)).toBe(true);
    // The switch shows no Enabled/Disabled text; its name is in aria-label.
    await expect(panel.locator(".provider-row .kit-toggle__label")).toHaveCount(0);
    await expect(
      panel.getByRole("switch", { name: "Enable Claude Code session sync" }),
    ).toHaveCount(1);
    expect(new Set(await rowControlHeights())).toEqual(new Set([28]));

    await openPanel("Remote access", "Remote Access");
    expect(await leftOf(".setting-row > .kit-toggle")).toEqual([column]);
    expect(await leftOf(".setting-row > .kit-text-input")).toEqual([column, column]);
    expect(await leftOf(".actions .kit-button:first-child")).toEqual([column]);
    expect(new Set(await rowControlHeights())).toEqual(new Set([28]));

    await openPanel("Privacy & storage");
    // The ingest policy and the cleanup filters share one control edge.
    expect(await leftOf(".archive-content-settings .setting-row > .control-stack")).toEqual([
      column,
    ]);
    expect(await leftOf(".setting-row > .kit-text-input")).toEqual([column, column]);
    expect(await leftOf(".action-row .kit-button")).toEqual([column]);
    expect(new Set(await rowControlHeights())).toEqual(new Set([28]));

    await openPanel("General");
    expect(await leftOf(".setting-row > .kit-typeahead")).toEqual([column]);
    expect(await leftOf(".setting-row > .kit-toggle")).toEqual([column]);
    expect(await leftOf(".setting-row > .kit-segmented")).toEqual([column]);

    // Panels with a single setting do not reserve the shared label column:
    // the control follows its label one 16px gap later, and anything under
    // the control (GitHub's token field) starts on that same edge.
    const compactPanels = [["GitHub", "GitHub Integration", ".status-value"]] as const;
    for (const [name, heading, control] of compactPanels) {
      await openPanel(name, heading);
      const row = panel.locator(".setting-row").first();
      const geometry = await row.evaluate((element, selector) => {
        const edge = element.closest(".settings-panel")!.getBoundingClientRect().left;
        const label = element.querySelector(".setting-label")!.getBoundingClientRect();
        const target = element.querySelector(selector)!.getBoundingClientRect();
        return { labelRight: label.right - edge, controlLeft: target.left - edge };
      }, control);
      expect(geometry.controlLeft - geometry.labelRight, name).toBeGreaterThanOrEqual(15);
      expect(geometry.controlLeft - geometry.labelRight, name).toBeLessThanOrEqual(17);
      expect(geometry.controlLeft, name).toBeLessThan(column!);
      if (name === "GitHub") {
        expect(await leftOf(".token-row .kit-text-input")).toEqual([
          Math.round(geometry.controlLeft),
        ]);
      }
    }
  });

  test("keeps a long translated label clear of its control", async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem("agentsview-locale", "es"));
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto("/settings");

    // Appearance has the fork's rows, Privacy & storage upstream's label
    // column. In both, every label stays whole and clear of its control.
    const nav = page.getByRole("navigation", { name: "Configuración" });
    for (const panel of ["Apariencia", "Privacidad y almacenamiento"]) {
      await nav.locator("button", { hasText: panel }).click();
      await expect(page.getByRole("heading", { name: panel, exact: true })).toBeVisible();

      const rows = await page
        .locator(".settings-panel:not([hidden]) .setting-row:not(.column)")
        .evaluateAll((elements) =>
          elements.flatMap((row) => {
            const label = row.querySelector<HTMLElement>(":scope > .setting-label");
            const control = label?.nextElementSibling;
            if (!label || !control) return [];
            return [
              {
                label: label.textContent?.trim(),
                clearOfControl:
                  label.getBoundingClientRect().right <= control.getBoundingClientRect().left,
                notClipped: label.scrollWidth <= label.clientWidth + 1,
              },
            ];
          }),
        );
      expect(rows.length).toBeGreaterThan(3);
      expect(rows.filter((row) => !row.clearOfControl || !row.notClipped)).toEqual([]);
    }
  });

  // fork keeps its own layout (docs/fork/merge-preferences.md)
  test.skip("keeps the horizontal nav strip free of desktop bottom padding", async ({ page }) => {
    await page.setViewportSize({ width: 700, height: 800 });
    await page.goto("/settings");
    const nav = page.locator(".kit-settings__nav");
    await expect(nav).toBeVisible();
    await expect
      .poll(() => nav.evaluate((el) => getComputedStyle(el).paddingBottom))
      .not.toBe("4px");

    await page.setViewportSize({ width: 1280, height: 800 });
    await expect.poll(() => nav.evaluate((el) => getComputedStyle(el).paddingBottom)).toBe("4px");
  });

  test("hides an unmatched panel without discarding its draft", async ({ page }) => {
    // App and SettingsPage both start an initial settings read. Wait for both
    // before editing so a late response cannot reset the unsaved draft.
    await openSettledSettings(page);

    const nav = page.getByRole("navigation", { name: "Settings" });
    await nav.locator("button", { hasText: "General" }).click();
    await page.getByRole("radio", { name: "Custom", exact: true }).click();

    const binary = page.getByLabel("Terminal binary");
    await binary.fill("/usr/bin/kitty");

    const search = page.getByRole("searchbox", { name: "Search settings" });
    await search.fill("no such setting");

    await expect(page.getByText("No matching settings", { exact: true })).toBeVisible();
    await expect(page.getByRole("radiogroup", { name: "Launch mode" })).toHaveCount(0);
    await expect(page.locator("#terminal-bin")).toBeHidden();

    await search.fill("");

    await expect(page.getByRole("radiogroup", { name: "Launch mode" })).toBeVisible();
    await expect(binary).toHaveValue("/usr/bin/kitty");
  });
});

const longScanDir =
  "/Users/someone/Library/Application Support/AnExtremelyLongApplicationDirectoryNameWithNoSeparatorsAtAll/sessions";

// One provider with a scan folder, a directory from its alternate home, and
// that home, each with a path segment far wider than the settings column, so
// nothing can fit by luck.
async function withLongProviderPaths(page: Page, scanDirsState: "env" | "saved") {
  await page.route("**/api/v1/settings", async (route) => {
    if (route.request().method() !== "GET") return route.continue();
    const response = await route.fetch();
    const body = await response.json();
    const [first, ...rest] = body.session_providers ?? [];
    await route.fulfill({
      response,
      json: {
        ...body,
        session_providers: [
          {
            ...first,
            dirs: [
              longScanDir,
              "/Volumes/ExternalDrive/AnotherExtremelyLongHomeDirectoryNameWithNoSeparatorsAnywhere/.agent/sessions",
            ],
            scan_dirs: [longScanDir],
            resolved_scan_dirs: [longScanDir],
            scan_dirs_state: scanDirsState,
            homes_supported: true,
            homes: [
              "/Volumes/ExternalDrive/AnotherExtremelyLongHomeDirectoryNameWithNoSeparatorsAnywhere/.agent",
            ],
          },
          ...rest,
        ],
      },
    });
  });
}

for (const [width, scanDirsState] of [
  [1280, "env"],
  [1280, "saved"],
  [375, "env"],
  [375, "saved"],
] as const) {
  test(`Session providers keep long ${scanDirsState} paths and their controls inside the panel at ${width}px`, async ({
    page,
  }) => {
    await withLongProviderPaths(page, scanDirsState);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/settings");
    const nav = page.locator(".kit-settings__nav");
    await nav.getByText("Session Providers").first().click();
    const row = page.locator(".provider-row").first();
    await expect(row.locator(".provider-home")).toHaveCount(1);
    await expect(row.locator(".provider-scan-row")).toHaveCount(scanDirsState === "saved" ? 1 : 0);

    const layout = await row.evaluate((element) => {
      const panel = element.closest(".kit-settings__panel")!.getBoundingClientRect();
      const details = element.querySelector(".provider-details")!.getBoundingClientRect();
      const toggle = element.querySelector(".kit-toggle")!.getBoundingClientRect();
      const paths = [...element.querySelectorAll<HTMLElement>(".provider-path")].map((path) => ({
        right: path.getBoundingClientRect().right,
        overflow: path.scrollWidth > path.clientWidth + 1,
      }));
      // Each path or folder field keeps clear of the buttons beside it.
      const rows = [...element.querySelectorAll<HTMLElement>(".provider-dir, .provider-home")].map(
        (item) => {
          const content = item.firstElementChild!.getBoundingClientRect();
          const controls = [...item.querySelectorAll("button")].map((button) =>
            button.getBoundingClientRect(),
          );
          return {
            controls: controls.length,
            right: Math.max(content.right, ...controls.map((control) => control.right)),
            clear: controls.every(
              (control) =>
                content.right <= control.left + 0.5 || content.bottom <= control.top + 0.5,
            ),
          };
        },
      );
      const scroller = element.closest(".kit-settings__scroll") as HTMLElement | null;
      return {
        panelRight: panel.right,
        detailsRight: details.right,
        toggleLeft: toggle.left,
        paths,
        rows,
        scrollerOverflow: scroller ? scroller.scrollWidth > scroller.clientWidth + 1 : false,
      };
    });
    expect(layout.detailsRight).toBeLessThanOrEqual(layout.panelRight + 0.5);
    // fork keeps its own layout (docs/fork/merge-preferences.md): the
    // configuration stays beside the switch, also on phones.
    expect(layout.detailsRight).toBeLessThanOrEqual(layout.toggleLeft + 0.5);
    expect(layout.paths).toHaveLength(scanDirsState === "saved" ? 2 : 3);
    for (const path of layout.paths) {
      expect(path.overflow, JSON.stringify(layout)).toBe(false);
      expect(path.right).toBeLessThanOrEqual(layout.detailsRight + 0.5);
    }
    // The scan folder, the home, and the home's session directory.
    expect(layout.rows).toHaveLength(3);
    for (const item of layout.rows) {
      expect(item.controls, JSON.stringify(layout)).toBeGreaterThan(0);
      expect(item.clear, JSON.stringify(layout)).toBe(true);
      expect(item.right, JSON.stringify(layout)).toBeLessThanOrEqual(layout.detailsRight + 0.5);
    }
    expect(layout.scrollerOverflow).toBe(false);
    const adds = await row.locator(".provider-home-add").evaluateAll((elements) =>
      elements.map((element) => {
        const input = element.querySelector(".kit-text-input")!.getBoundingClientRect();
        const button = element.querySelector("button")!.getBoundingClientRect();
        return {
          inputRight: input.right,
          inputBottom: input.bottom,
          buttonLeft: button.left,
          buttonTop: button.top,
          buttonRight: button.right,
        };
      }),
    );
    expect(adds).toHaveLength(scanDirsState === "saved" ? 2 : 1);
    for (const add of adds) {
      expect(add.buttonRight, JSON.stringify(add)).toBeLessThanOrEqual(layout.panelRight + 0.5);
      expect(add.inputRight <= add.buttonLeft + 0.5 || add.inputBottom <= add.buttonTop + 0.5).toBe(
        true,
      );
    }
  });
}

for (const [width, locale] of [
  [761, "fr"],
  [375, "en"],
] as const) {
  test(`the GitHub token field and its action fit the panel at ${width}px in ${locale}`, async ({
    page,
  }) => {
    await page.addInitScript((value) => localStorage.setItem("agentsview-locale", value), locale);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/settings");
    await page.locator(".kit-settings__nav").getByText("GitHub", { exact: true }).first().click();
    const row = page.locator(".token-row");
    await expect(row).toBeVisible();
    const layout = await row.evaluate((element) => {
      const panel = element.closest(".kit-settings__panel")!.getBoundingClientRect();
      const input = element.querySelector(".kit-text-input")!.getBoundingClientRect();
      const button = element.querySelector("button")!;
      const buttonRect = button.getBoundingClientRect();
      return {
        panelRight: panel.right,
        inputWidth: input.width,
        inputRight: input.right,
        buttonLeft: buttonRect.left,
        buttonRight: buttonRect.right,
        buttonTop: buttonRect.top,
        inputBottom: input.bottom,
        labelClipped: button.scrollWidth > button.clientWidth + 1,
      };
    });
    expect(layout.buttonRight, JSON.stringify(layout)).toBeLessThanOrEqual(layout.panelRight + 0.5);
    expect(layout.labelClipped).toBe(false);
    expect(layout.inputWidth, JSON.stringify(layout)).toBeGreaterThanOrEqual(160);
    // Side by side or stacked, never overlapping.
    expect(
      layout.inputRight <= layout.buttonLeft + 0.5 || layout.inputBottom <= layout.buttonTop + 0.5,
    ).toBe(true);
  });
}

test("Embeddings status values stay inside the panel on a phone", async ({ page }) => {
  await page.route("**/api/v1/embeddings/generations*", (route) =>
    route.fulfill({ json: { generations: [] } }),
  );
  await page.route("**/api/v1/embeddings/status*", (route) =>
    route.fulfill({
      json: {
        running: false,
        done: 0,
        total: 0,
        eta_milliseconds: 0,
        model: "embeddinggemma-300m-qat-q8_0",
        dimension: 768,
      },
    }),
  );
  await page.setViewportSize({ width: 320, height: 800 });
  await page.goto("/settings");
  await page
    .locator(".kit-settings__nav")
    .getByText("Search by meaning", { exact: true })
    .first()
    .click();
  const grid = page.locator(".status-grid").first();
  await expect(grid).toBeVisible();
  const layout = await grid.evaluate((element) => {
    const panel = element.closest(".kit-settings__panel")!.getBoundingClientRect();
    return [...element.querySelectorAll<HTMLElement>(".row-value")].map((value) => ({
      right: value.getBoundingClientRect().right,
      overflow: value.scrollWidth > value.clientWidth + 1,
      panelRight: panel.right,
    }));
  });
  expect(layout.length).toBeGreaterThan(1);
  for (const value of layout) {
    expect(value.overflow, JSON.stringify(value)).toBe(false);
    expect(value.right, JSON.stringify(value)).toBeLessThanOrEqual(value.panelRight + 0.5);
  }
});
