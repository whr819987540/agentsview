// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
// @ts-ignore
import AgentDirSettings from "./AgentDirSettings.svelte";
import { sessions } from "../../stores/sessions.svelte.js";
import { settings } from "../../stores/settings.svelte.js";
import { initI18n } from "../../i18n/index.js";

function providerSwitch(name: string): HTMLInputElement {
  const control = document.body.querySelector<HTMLInputElement>(
    `input[role="switch"][aria-label="${name}"]`,
  );
  if (!control) throw new Error(`missing provider switch: ${name}`);
  return control;
}

function field(label: string): HTMLInputElement {
  const input = document.body.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`);
  if (!input) throw new Error(`missing field: ${label}`);
  return input;
}

function type(input: HTMLInputElement, value: string) {
  input.value = value;
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

function press(input: HTMLInputElement, key: string, init: KeyboardEventInit = {}) {
  input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, ...init }));
}

/** Stands in for the server: a saved list replaces the agent's folders,
 *  a reset brings back the built-in ones. */
function serveScanDirs(builtIn: string[]) {
  return vi.spyOn(settings, "save").mockImplementation(async (patch) => {
    settings.sessionProviders = settings.sessionProviders.map((p) => {
      if (patch.reset_scan_dirs?.includes(p.id)) {
        return { ...p, scan_dirs: builtIn, scan_dirs_state: "default" };
      }
      const next = patch.scan_dirs?.[p.id];
      return next ? { ...p, scan_dirs: next, scan_dirs_state: "saved" } : p;
    });
    return true;
  });
}

const HIDE_CLAUDE_DIR = "Hide Claude Code sessions in /sessions/claude from lists and search";

function visibilityButton(name: string): HTMLButtonElement {
  const button = document.body.querySelector<HTMLButtonElement>(`button[aria-label="${name}"]`);
  if (!button) throw new Error(`missing visibility button: ${name}`);
  return button;
}

/** Stand in for the server: the response lists the hidden directories it saved. */
function saveHiddenDirs() {
  return vi.spyOn(settings, "save").mockImplementation(async (patch) => {
    const hidden = patch.agent_hidden_dirs?.claude ?? [];
    settings.sessionProviders = settings.sessionProviders.map((p) =>
      p.id === "claude" ? { ...p, hidden_dirs: hidden } : p,
    );
    return true;
  });
}

beforeEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
  initI18n();
  settings.sessionProviders = [
    {
      id: "claude",
      display_name: "Claude Code",
      dirs: ["/sessions/claude"],
      found_dirs: [],
      scan_dirs: ["/sessions/claude"],
      scan_dirs_state: "default",
      homes_supported: true,
      homes: ["~/.claude-work"],
    },
    {
      id: "gemini",
      display_name: "Gemini",
      dirs: ["/sessions/gemini"],
      found_dirs: [],
      scan_dirs: ["/sessions/gemini"],
      scan_dirs_state: "default",
      homes_supported: false,
      homes: [],
    },
  ];
  settings.disabledAgents = ["gemini"];
  settings.readOnly = false;
  settings.saving = false;
  settings.saveError = null;
});

afterEach(() => {
  document.body.innerHTML = "";
});

describe("AgentDirSettings", () => {
  it("shows session sources and their machine separately from editable folders", async () => {
    settings.sessionProviders[0]!.session_sources = [
      { agent: "claude", dir: "/sessions/other", machine: "host-a" },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    expect(document.body.textContent).toContain("session_sources");
    expect(document.body.textContent).toContain("/sessions/other");
    expect(document.body.textContent).toContain("host-a");
    expect(document.body.querySelector('input[value="/sessions/other"]')).toBeNull();
    await unmount(component);
  });

  // The fork keeps its provider rows from before upstream's #2767 redesign:
  // the full path in one code span and the switch with its visible state.
  it("shows full provider paths", async () => {
    settings.sessionProviders = [
      {
        id: "cowork",
        display_name: "Claude Cowork",
        dirs: ["/tmp/example/Library/Application Support/Claude/sessions"],
        found_dirs: [],
        scan_dirs: ["/tmp/example/Library/Application Support/Claude/sessions"],
        scan_dirs_state: "env",
        homes_supported: false,
        homes: [],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const paths = [...document.body.querySelectorAll("code.provider-path")];
    expect(paths.map((path) => path.textContent)).toEqual([
      "/tmp/example/Library/Application Support/Claude/sessions",
    ]);
    await unmount(component);
  });

  it("shows the S3 cadence for S3 scan folders", async () => {
    settings.sessionProviders[0]!.scan_dirs = ["s3://bucket/sessions"];
    settings.sessionProviders[0]!.scan_dirs_state = "saved";
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    const rows = document.body.querySelectorAll(".provider-row");
    expect(rows[0]?.textContent).toContain(
      "S3 folders sync every 15 minutes while collection is active.",
    );
    expect(rows[1]?.textContent).not.toContain("S3 folders sync");
    settings.sessionProviders[0]!.scan_dirs_state = "env";
    await tick();
    expect(rows[0]?.textContent).toContain(
      "S3 folders sync every 15 minutes while collection is active.",
    );
    await unmount(component);
  });

  it("shows environment-set scan folders read-only", async () => {
    settings.sessionProviders[0]!.scan_dirs_state = "env";
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    expect(document.body.textContent).toContain("Set by an environment variable.");
    expect(
      document.body
        .querySelector(".provider-row .provider-scan")
        ?.querySelector("input:not([role])"),
    ).toBeNull();
    await unmount(component);
  });

  it("names each switch for its provider and shows its state", async () => {
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const rows = [...document.body.querySelectorAll<HTMLElement>(".provider-row")];
    expect(
      rows.map((row) => ({
        name: row.querySelector(".provider-name")?.textContent,
        switchLabel: row.querySelector('input[role="switch"]')?.getAttribute("aria-label"),
        switchText: row.querySelector(".kit-toggle")?.textContent?.trim(),
      })),
    ).toEqual([
      {
        name: "Claude Code",
        switchLabel: "Enable Claude Code session sync",
        switchText: "Enabled",
      },
      { name: "Gemini", switchLabel: "Enable Gemini session sync", switchText: "Disabled" },
    ]);
    await unmount(component);
  });

  it("enables a disabled provider and confirms the change was applied", async () => {
    const save = vi.spyOn(settings, "save").mockImplementation(async (patch) => {
      settings.disabledAgents = patch.disabled_agents ?? [];
      return true;
    });
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const gemini = providerSwitch("Enable Gemini session sync");
    expect(gemini.checked).toBe(false);
    gemini.click();
    await tick();
    await tick();

    expect(save).toHaveBeenCalledWith({ disabled_agents: [] });
    expect(providerSwitch("Enable Gemini session sync").checked).toBe(true);
    expect(document.body.querySelector('[role="status"]')?.textContent).toContain(
      "Changes apply after the current sync finishes",
    );
    await unmount(component);
  });

  it("rolls back a rejected change and disables every row while saving", async () => {
    let finish!: (saved: boolean) => void;
    const save = vi.spyOn(settings, "save").mockReturnValue(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    providerSwitch("Enable Claude Code session sync").click();
    await tick();
    expect(save).toHaveBeenCalledWith({
      disabled_agents: ["gemini", "claude"],
    });
    expect(providerSwitch("Enable Claude Code session sync").disabled).toBe(true);
    expect(providerSwitch("Enable Gemini session sync").disabled).toBe(true);

    finish(false);
    await tick();
    await tick();

    expect(providerSwitch("Enable Claude Code session sync").checked).toBe(true);
    expect(document.body.querySelector('[role="alert"]')?.textContent).toContain(
      "previous selection",
    );
    await unmount(component);
  });

  it("disables provider switches and scan folder controls in read-only mode", async () => {
    settings.readOnly = true;
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    expect(providerSwitch("Enable Claude Code session sync").disabled).toBe(true);
    expect(providerSwitch("Enable Gemini session sync").disabled).toBe(true);
    expect(field("Claude Code scan folder /sessions/claude").disabled).toBe(true);
    expect(field("New Claude Code scan folder").disabled).toBe(true);
    expect(
      document.body.querySelector<HTMLButtonElement>(
        'button[aria-label="Remove Claude Code scan folder /sessions/claude"]',
      )?.disabled,
    ).toBe(true);
    await unmount(component);
  });

  it("disables provider switches while another settings save is active", async () => {
    settings.saving = true;
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    expect(providerSwitch("Enable Claude Code session sync").disabled).toBe(true);
    expect(providerSwitch("Enable Gemini session sync").disabled).toBe(true);
    await unmount(component);
  });

  it.each([
    {
      id: "antigravity-cli",
      name: "Antigravity CLI",
      env: "ANTIGRAVITY_CLI_DIR",
      dirs: ["/tmp/example/.gemini/antigravity-cli"],
      first: "~/.antigravity-cli-work",
      second: "~/.antigravity-cli-personal",
    },
    {
      id: "claude",
      name: "Claude Code",
      env: "CLAUDE_CONFIG_DIR",
      dirs: ["/tmp/example/.claude/projects"],
      first: "~/.claude-work",
      second: "~/.claude-personal",
    },
    {
      id: "codex",
      name: "Codex",
      env: "CODEX_HOME",
      dirs: ["/tmp/example/.codex/sessions", "/tmp/example/.codex/archived_sessions"],
      first: "~/.codex-work",
      second: "~/.codex-personal",
    },
    {
      id: "pi",
      name: "Pi",
      env: "PI_CODING_AGENT_DIR",
      dirs: ["/tmp/example/.pi/agent/sessions"],
      first: "~/.pi-work/agent",
      second: "~/.pi-personal/agent",
    },
  ])(
    "adds and removes alternate homes for $name",
    async ({ id, name, env, dirs, first, second }) => {
      settings.sessionProviders = [
        {
          id,
          display_name: name,
          dirs,
          found_dirs: [],
          scan_dirs: dirs,
          scan_dirs_state: "default",
          homes_supported: true,
          homes: [first],
        },
      ];
      const save = vi.spyOn(settings, "save").mockImplementation(async (patch) => {
        const homes = patch.agent_homes?.[id] ?? [];
        settings.sessionProviders = settings.sessionProviders.map((p) =>
          p.id === id ? { ...p, homes } : p,
        );
        return true;
      });
      const component = mount(AgentDirSettings, { target: document.body });
      await tick();

      expect(document.body.querySelector(".provider-homes-hint")?.textContent).toContain(env);
      const input = document.body.querySelector<HTMLInputElement>(
        `input[aria-label="New ${name} home directory"]`,
      );
      if (!input) throw new Error("missing home input");
      input.value = ` ${second} `;
      input.dispatchEvent(new Event("input", { bubbles: true }));
      await tick();
      input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
      await tick();
      await tick();

      expect(save).toHaveBeenCalledWith({
        agent_homes: { [id]: [first, second] },
      });
      const homes = [...document.body.querySelectorAll("code")].map((el) => el.textContent);
      expect(homes).toContain(second);
      expect(document.body.querySelector('[role="status"]')?.textContent).toContain(
        "Changes apply after the current sync finishes",
      );
      const remove = document.body.querySelector<HTMLButtonElement>(
        `button[aria-label="Remove ${name} home ${second}"]`,
      );
      if (!remove) throw new Error("missing remove button");
      remove.click();
      await tick();
      await tick();
      expect(save).toHaveBeenLastCalledWith({ agent_homes: { [id]: [first] } });
      expect([...document.body.querySelectorAll("code")].map((el) => el.textContent)).toContain(
        first,
      );
      expect(
        document.body.querySelector(`button[aria-label="Remove ${name} home ${second}"]`),
      ).toBeNull();
      await unmount(component);
    },
  );

  it("hides a directory and reloads the session list", async () => {
    const save = saveHiddenDirs();
    const invalidateProjects = vi
      .spyOn(sessions, "invalidateProjectCache")
      .mockImplementation(() => {});
    const load = vi.spyOn(sessions, "load").mockResolvedValue(undefined);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    expect(visibilityButton(HIDE_CLAUDE_DIR).getAttribute("aria-pressed")).toBe("false");
    expect(document.body.querySelector(".provider-dir-hidden")).toBeNull();
    visibilityButton(HIDE_CLAUDE_DIR).click();
    await tick();
    await tick();

    expect(save).toHaveBeenCalledWith({ agent_hidden_dirs: { claude: ["/sessions/claude"] } });
    expect(visibilityButton(HIDE_CLAUDE_DIR).getAttribute("aria-pressed")).toBe("true");
    expect(document.body.querySelector(".provider-dir-hidden")?.textContent?.trim()).toBe("Hidden");
    expect(invalidateProjects).toHaveBeenCalledOnce();
    expect(load).toHaveBeenCalledOnce();
    // Hiding changes no sync source, so the push-watch notice stays away.
    expect(document.body.querySelector('[role="status"]')).toBeNull();
    await unmount(component);
  });

  it("shows a hidden directory again", async () => {
    settings.sessionProviders = settings.sessionProviders.map((p) =>
      p.id === "claude" ? { ...p, hidden_dirs: ["/sessions/claude"] } : p,
    );
    const save = saveHiddenDirs();
    vi.spyOn(sessions, "invalidateProjectCache").mockImplementation(() => {});
    vi.spyOn(sessions, "load").mockResolvedValue(undefined);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    expect(visibilityButton(HIDE_CLAUDE_DIR).getAttribute("aria-pressed")).toBe("true");
    visibilityButton(HIDE_CLAUDE_DIR).click();
    await tick();
    await tick();

    expect(save).toHaveBeenCalledWith({ agent_hidden_dirs: { claude: [] } });
    expect(visibilityButton(HIDE_CLAUDE_DIR).getAttribute("aria-pressed")).toBe("false");
    expect(document.body.querySelector(".provider-dir-hidden")).toBeNull();
    await unmount(component);
  });

  it("leaves the session list alone when hiding fails", async () => {
    vi.spyOn(settings, "save").mockResolvedValue(false);
    const load = vi.spyOn(sessions, "load").mockResolvedValue(undefined);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    visibilityButton(HIDE_CLAUDE_DIR).click();
    await tick();
    await tick();

    expect(visibilityButton(HIDE_CLAUDE_DIR).getAttribute("aria-pressed")).toBe("false");
    expect(load).not.toHaveBeenCalled();
    expect(document.body.querySelector('[role="alert"]')?.textContent).toContain(
      "previous selection",
    );
    await unmount(component);
  });

  it("lets a read-only server hide directories", async () => {
    settings.readOnly = true;
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    expect(providerSwitch("Enable Claude Code session sync").disabled).toBe(true);
    expect(visibilityButton(HIDE_CLAUDE_DIR).disabled).toBe(false);
    await unmount(component);
  });

  it("hides an edited scan folder's saved directory without saving the edit", async () => {
    const save = saveHiddenDirs();
    vi.spyOn(sessions, "invalidateProjectCache").mockImplementation(() => {});
    vi.spyOn(sessions, "load").mockResolvedValue(undefined);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const input = field("Claude Code scan folder /sessions/claude");
    input.focus();
    type(input, "/sessions/edited");
    const button = visibilityButton(HIDE_CLAUDE_DIR);
    const pointerDown = new MouseEvent("pointerdown", {
      bubbles: true,
      cancelable: true,
      button: 0,
    });
    if (button.dispatchEvent(pointerDown)) button.focus();
    button.click();
    await tick();
    await tick();

    expect(save.mock.calls).toEqual([[{ agent_hidden_dirs: { claude: ["/sessions/claude"] } }]]);
    expect(field("Claude Code scan folder /sessions/claude").value).toBe("/sessions/edited");
    await unmount(component);
  });

  it("offers to hide every synced directory once, whatever added it", async () => {
    settings.sessionProviders = [
      {
        id: "claude",
        display_name: "Claude Code",
        dirs: [
          "/home/example/.claude/projects",
          "/mnt/drive/claude",
          "/sessions/other",
          "/home/example/.claude-work/projects",
        ],
        found_dirs: [],
        // The server lists the expanded path of a "~/" folder in dirs.
        scan_dirs: ["~/.claude/projects", "/mnt/drive/claude"],
        scan_dirs_state: "saved",
        session_sources: [{ agent: "claude", dir: "/sessions/other", machine: "host-a" }],
        homes_supported: true,
        homes: ["~/.claude-work"],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const hideButtons = [...document.body.querySelectorAll("button[aria-pressed]")];
    expect(hideButtons.map((button) => button.getAttribute("aria-label"))).toEqual([
      "Hide Claude Code sessions in /home/example/.claude/projects from lists and search",
      "Hide Claude Code sessions in /mnt/drive/claude from lists and search",
      "Hide Claude Code sessions in /sessions/other from lists and search",
      "Hide Claude Code sessions in /home/example/.claude-work/projects from lists and search",
    ]);
    // Only the directory the alternate home added has no row of its own.
    const other = [...document.body.querySelectorAll(".provider-homes")].find((block) =>
      block.textContent?.includes("Other session directories"),
    );
    expect([...(other?.querySelectorAll("code") ?? [])].map((path) => path.textContent)).toEqual([
      "/home/example/.claude-work/projects",
    ]);
    await unmount(component);
  });

  it("uses server resolved_scan_dirs for Windows ~/, trailing slashes, and symlinks without duplicating in other dirs", async () => {
    settings.sessionProviders = [
      {
        id: "claude",
        display_name: "Claude Code",
        dirs: ["C:\\Users\\example\\.claude\\projects", "/mnt/drive/claude", "/real/target/claude"],
        found_dirs: [],
        scan_dirs: ["~/.claude/projects", "/mnt/drive/claude/", "/links/claude"],
        resolved_scan_dirs: [
          "C:\\Users\\example\\.claude\\projects",
          "/mnt/drive/claude",
          "/real/target/claude",
        ],
        scan_dirs_state: "saved",
        hidden_dirs: ["C:\\Users\\example\\.claude\\projects"],
        homes_supported: true,
        homes: [],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const hideButtons = [...document.body.querySelectorAll("button[aria-pressed]")];
    expect(hideButtons.map((button) => button.getAttribute("aria-label"))).toEqual([
      "Hide Claude Code sessions in C:\\Users\\example\\.claude\\projects from lists and search",
      "Hide Claude Code sessions in /mnt/drive/claude from lists and search",
      "Hide Claude Code sessions in /real/target/claude from lists and search",
    ]);
    expect(hideButtons[0]?.getAttribute("aria-pressed")).toBe("true");
    expect(document.body.textContent).not.toContain("Other session directories");
    await unmount(component);
  });

  it("does not fall back to suffix guessing when resolved_scan_dirs marks an entry unmatched", async () => {
    settings.sessionProviders = [
      {
        id: "claude",
        display_name: "Claude Code",
        dirs: ["/elsewhere/unrelated/projects"],
        found_dirs: [],
        scan_dirs: ["~/projects"],
        resolved_scan_dirs: [""],
        scan_dirs_state: "saved",
        homes_supported: true,
        homes: [],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const scanRow = document.body.querySelector(".provider-scan-row");
    expect(scanRow?.querySelector("button[aria-pressed]")).toBeNull();
    const other = [...document.body.querySelectorAll(".provider-homes")].find((block) =>
      block.textContent?.includes("Other session directories"),
    );
    expect([...(other?.querySelectorAll("code") ?? [])].map((path) => path.textContent)).toEqual([
      "/elsewhere/unrelated/projects",
    ]);
    await unmount(component);
  });

  it("handles multiple scan_dirs resolving to the same canonical root without duplicating in other dirs", async () => {
    settings.sessionProviders = [
      {
        id: "claude",
        display_name: "Claude Code",
        dirs: ["/real/target/claude"],
        found_dirs: [],
        scan_dirs: ["/real/target/claude", "/links/claude"],
        resolved_scan_dirs: ["/real/target/claude", "/real/target/claude"],
        scan_dirs_state: "saved",
        hidden_dirs: ["/real/target/claude"],
        homes_supported: true,
        homes: [],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const hideButtons = [...document.body.querySelectorAll("button[aria-pressed]")];
    expect(hideButtons).toHaveLength(2);
    expect(hideButtons.map((button) => button.getAttribute("aria-pressed"))).toEqual([
      "true",
      "true",
    ]);
    expect(document.body.textContent).not.toContain("Other session directories");
    await unmount(component);
  });

  it("removes an alternate home", async () => {
    const save = vi.spyOn(settings, "save").mockImplementation(async (patch) => {
      const homes = patch.agent_homes?.claude ?? [];
      settings.sessionProviders = settings.sessionProviders.map((p) =>
        p.id === "claude" ? { ...p, homes } : p,
      );
      return true;
    });
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const remove = document.body.querySelector<HTMLButtonElement>(
      'button[aria-label="Remove Claude Code home ~/.claude-work"]',
    );
    if (!remove) throw new Error("missing remove button");
    remove.click();
    await tick();
    await tick();

    expect(save).toHaveBeenCalledWith({ agent_homes: { claude: [] } });
    expect(
      document.body.querySelector('button[aria-label="Remove Claude Code home ~/.claude-work"]'),
    ).toBeNull();
    await unmount(component);
  });

  it.each([
    {
      name: "saves an edited built-in folder as the agent's own list",
      run: async (save: ReturnType<typeof serveScanDirs>) => {
        expect(document.body.textContent).toContain(
          "Built-in folders. Editing saves your own list.",
        );
        const input = field("Claude Code scan folder /sessions/claude");
        expect(input.value).toBe("/sessions/claude");
        type(input, "  ");
        input.dispatchEvent(new FocusEvent("blur"));
        input.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
        await tick();
        expect(save).not.toHaveBeenCalled();
        expect(field("Claude Code scan folder /sessions/claude").value).toBe("/sessions/claude");
        const restored = field("Claude Code scan folder /sessions/claude");
        type(restored, " /mnt/drive/claude ");
        press(restored, "Enter");
        await tick();
        await tick();

        expect(save).toHaveBeenCalledWith({ scan_dirs: { claude: ["/mnt/drive/claude"] } });
        expect(field("Claude Code scan folder /mnt/drive/claude").value).toBe("/mnt/drive/claude");
        expect(document.body.textContent).toContain("Use defaults");
      },
    },
    {
      name: "resets while an edited scan folder has focus",
      run: async (save: ReturnType<typeof serveScanDirs>) => {
        settings.sessionProviders[0]!.scan_dirs_state = "saved";
        await tick();
        const input = field("Claude Code scan folder /sessions/claude");
        input.focus();
        type(input, "/sessions/edited");
        const reset = [...document.body.querySelectorAll("button")].find(
          (button) => button.textContent?.trim() === "Use defaults",
        )!;
        const pointerDown = new MouseEvent("pointerdown", {
          bubbles: true,
          cancelable: true,
          button: 0,
        });
        if (reset.dispatchEvent(pointerDown)) reset.focus();
        save.mockResolvedValueOnce(false);
        reset.click();
        await tick();
        await tick();
        expect(field("Claude Code scan folder /sessions/claude").value).toBe("/sessions/edited");

        reset.click();
        await tick();
        await tick();
        await tick();
        expect(save).toHaveBeenCalledTimes(2);
        expect(save).toHaveBeenLastCalledWith({ reset_scan_dirs: ["claude"] });
        const after = field("Claude Code scan folder /sessions/claude");
        expect(after.value).toBe("/sessions/claude");
        after.dispatchEvent(new FocusEvent("blur"));
        after.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
        await tick();
        expect(save).toHaveBeenCalledTimes(2);
      },
    },
    {
      name: "removes a scan folder while its edited field has focus",
      run: async (save: ReturnType<typeof serveScanDirs>) => {
        const input = field("Claude Code scan folder /sessions/claude");
        input.focus();
        type(input, "/sessions/edited");
        const remove = document.body.querySelector<HTMLButtonElement>(
          'button[aria-label="Remove Claude Code scan folder /sessions/claude"]',
        )!;
        const pointerDown = new MouseEvent("pointerdown", {
          bubbles: true,
          cancelable: true,
          button: 0,
        });
        if (remove.dispatchEvent(pointerDown)) remove.focus();
        remove.click();
        await tick();
        await tick();
        expect(save).toHaveBeenCalledTimes(1);
        expect(save).toHaveBeenCalledWith({ scan_dirs: { claude: [] } });
      },
    },
    {
      name: "adds, removes, and resets scan folders with whole-list saves",
      run: async (save: ReturnType<typeof serveScanDirs>) => {
        const add = field("New Claude Code scan folder");
        type(add, "/mnt/drive/claude");
        press(add, "Enter");
        await tick();
        await tick();
        expect(save).toHaveBeenLastCalledWith({
          scan_dirs: { claude: ["/sessions/claude", "/mnt/drive/claude"] },
        });
        await vi.waitFor(() => expect(field("New Claude Code scan folder").value).toBe(""));

        document.body
          .querySelector<HTMLButtonElement>(
            'button[aria-label="Remove Claude Code scan folder /sessions/claude"]',
          )!
          .click();
        await tick();
        await tick();
        expect(save).toHaveBeenLastCalledWith({ scan_dirs: { claude: ["/mnt/drive/claude"] } });

        document.body
          .querySelector<HTMLButtonElement>(
            'button[aria-label="Remove Claude Code scan folder /mnt/drive/claude"]',
          )!
          .click();
        await tick();
        await tick();
        expect(save).toHaveBeenLastCalledWith({ scan_dirs: { claude: [] } });

        const reset = [...document.body.querySelectorAll("button")].find(
          (button) => button.textContent?.trim() === "Use defaults",
        );
        if (!reset) throw new Error("missing Use defaults");
        reset.click();
        await tick();
        await tick();
        expect(save).toHaveBeenLastCalledWith({ reset_scan_dirs: ["claude"] });
        expect(field("Claude Code scan folder /sessions/claude").value).toBe("/sessions/claude");
        expect(document.body.textContent).not.toContain("Use defaults");
      },
    },
    {
      name: "flags a folder already listed without sending a request",
      run: async (save: ReturnType<typeof serveScanDirs>) => {
        const add = field("New Claude Code scan folder");
        type(add, "/sessions/claude");
        press(add, "Enter");
        await tick();

        expect(save).not.toHaveBeenCalled();
        expect(document.body.querySelector(".provider-field-error")?.textContent).toBe(
          "Folder already listed",
        );
        expect(add.getAttribute("aria-invalid")).toBe("true");

        type(add, "/sessions/claude2");
        await tick();
        expect(document.body.querySelector(".provider-field-error")).toBeNull();
      },
    },
  ])("$name", async ({ run }) => {
    const save = serveScanDirs(["/sessions/claude"]);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    await run(save);
    await unmount(component);
  });

  it("reports empty scan folders", async () => {
    settings.sessionProviders = [
      {
        id: "claude",
        display_name: "Claude Code",
        dirs: [],
        found_dirs: [],
        scan_dirs: [],
        scan_dirs_state: "saved",
        homes_supported: true,
        homes: [],
      },
    ];
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    expect(document.body.textContent).toContain("No scan folders configured");
    await unmount(component);
  });

  it.each([
    { field: "an edited scan folder", label: "Claude Code scan folder /sessions/claude" },
    { field: "a new scan folder", label: "New Claude Code scan folder" },
    { field: "a new home", label: "New Claude Code home directory" },
  ])("saves $field only once its name is confirmed in an input method", async ({ label }) => {
    const save = vi.spyOn(settings, "save").mockResolvedValue(true);
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();
    type(field(label), "/sessions/ceshi");

    press(field(label), "Enter", { isComposing: true });
    press(field(label), "Enter", { keyCode: 229 });
    await tick();
    expect(save).not.toHaveBeenCalled();
    expect(field(label).value).toBe("/sessions/ceshi");

    type(field(label), "/sessions/测试");
    press(field(label), "Enter");
    await tick();
    expect(save).toHaveBeenCalledTimes(1);
    expect(JSON.stringify(save.mock.calls[0])).toContain("/sessions/测试");
    await unmount(component);
  });

  it.each([
    { action: "an edit", label: "Claude Code scan folder /sessions/claude" },
    { action: "an add", label: "New Claude Code scan folder" },
  ])("shows a refusal of $action beside its field and keeps the draft", async ({ label }) => {
    const reason = 'scan_dirs: "relative/dir": use an absolute path or a path starting with ~/';
    vi.spyOn(settings, "save").mockImplementation(async () => {
      settings.saveError = reason;
      return false;
    });
    const component = mount(AgentDirSettings, { target: document.body });
    await tick();

    const input = field(label);
    type(input, "relative/dir");
    press(input, "Enter");
    await tick();
    await tick();

    expect(field(label).value).toBe("relative/dir");
    // The reason sits directly under the folder's row, not after the whole
    // provider list, and is shown only once.
    const row = field(label).closest(".provider-scan > *");
    expect(row?.nextElementSibling?.textContent?.trim()).toBe(reason);
    expect(document.body.textContent?.split(reason)).toHaveLength(2);
    expect(field(label).getAttribute("aria-invalid")).toBe("true");
    await unmount(component);
  });
});
