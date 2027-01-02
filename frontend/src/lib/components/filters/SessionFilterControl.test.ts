// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import { fireEvent, screen } from "@testing-library/svelte";
import SessionFilterControl from "./SessionFilterControl.svelte";
import SessionActiveFilters from "./SessionActiveFilters.svelte";
import { sessions } from "../../stores/sessions.svelte.js";
import { filtersToParams } from "../../stores/sessionFilters.js";
import { ApiError } from "../../api/runtime.js";
import { MetadataService } from "../../api/generated/index.js";
import { branchFilterToken } from "../../branchFilters.js";

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  sessions.agents = [];
  sessions.filters.agent = "";
  sessions.machines = [];
  sessions.machineLabels = {};
  sessions.filters.machine = "";
  sessions.filters.minUserMessages = 0;
  sessions.filters.labels = [];
  sessions.filters.pr = "";
  sessions.filters.branch = "";
  vi.restoreAllMocks();
});

it("names the project on the branch picker when the filter is one project's branch", async () => {
  vi.spyOn(sessions, "loadAgents").mockResolvedValue();
  vi.spyOn(sessions, "loadMachines").mockResolvedValue();
  vi.spyOn(sessions, "load").mockResolvedValue();
  sessions.filters.branch = branchFilterToken("alpha", "main");

  component = mount(SessionFilterControl, { target: document.body });
  await fireEvent.click(screen.getByRole("button", { name: "Filters" }));

  const trigger = document.querySelector<HTMLButtonElement>(".branch-picker-trigger")!;
  expect(trigger.textContent?.trim()).toBe("alpha/main");

  sessions.filters.branch = "main";
  flushSync();
  expect(trigger.textContent?.trim()).toBe("main");
});

it("shows and searches machine labels while selecting the stored machine key", async () => {
  const response = {
    machines: ["installation-a", "historical-host", "source-a", "source-b", "source-c", "source-d"],
    machine_labels: { "installation-a": "Workstation A" },
    machine_aliases: {},
  };
  vi.spyOn(MetadataService, "getApiV1Machines").mockImplementation(async (params) =>
    params?.machine ? { ...response, resolved_machines: ["installation-a"] } : response,
  );
  vi.spyOn(sessions, "loadAgents").mockResolvedValue();
  vi.spyOn(sessions, "load").mockResolvedValue();
  await sessions.loadMachines();

  component = mount(SessionFilterControl, { target: document.body });
  await fireEvent.click(screen.getByRole("button", { name: "Filters" }));

  expect(screen.getByRole("button", { name: "historical-host" })).toBeTruthy();
  await fireEvent.input(screen.getByPlaceholderText("Search machines..."), {
    target: { value: "workstation" },
  });
  await fireEvent.click(screen.getByRole("button", { name: "Workstation A" }));

  expect(sessions.filters.machine).toBe("installation-a");
  expect(filtersToParams(sessions.filters).machine).toBe("installation-a");

  await unmount(component);
  component = mount(SessionActiveFilters, { target: document.body });
  await fireEvent.click(screen.getByRole("button", { name: "Workstation A" }));
  expect(sessions.filters.machine).toBe("");
});

it("shows a temporary machine failure, disables rows, and retries when reopened", async () => {
  vi.spyOn(sessions, "loadAgents").mockResolvedValue();
  vi.spyOn(sessions, "load").mockResolvedValue();
  sessions.setMachineFilter("Retry label");
  let fail!: (reason: unknown) => void;
  vi.spyOn(MetadataService, "getApiV1Machines")
    .mockReturnValueOnce(
      new Promise((_, reject) => {
        fail = reject;
      }),
    )
    .mockResolvedValue({
      machines: ["retry-machine", "another-machine"],
      resolved_machines: ["retry-machine"],
      machine_labels: {},
      machine_aliases: {},
    });
  sessions.machines = ["retry-machine", "another-machine"];
  component = mount(SessionFilterControl, { target: document.body });
  await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
  expect(screen.getByRole("status").textContent).toBe("Loading machines...");
  expect(
    (screen.getByRole("button", { name: "another-machine" }) as HTMLButtonElement).disabled,
  ).toBe(true);
  fail(new ApiError(500, "internal error"));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "Couldn't update the machine filter. Try again.",
  );
  expect(
    (screen.getByRole("button", { name: "another-machine" }) as HTMLButtonElement).disabled,
  ).toBe(true);
  sessions.machines = [];
  flushSync();
  expect(screen.queryByText("No machines")).toBeNull();
  await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
  await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
  await vi.waitFor(() =>
    expect(
      (screen.getByRole("button", { name: "another-machine" }) as HTMLButtonElement).disabled,
    ).toBe(false),
  );
  expect(screen.queryByRole("alert")).toBeNull();
});

describe("SessionFilterControl agent options", () => {
  it("refreshes agent and machine options when reopened after an import", async () => {
    const agents = vi
      .spyOn(MetadataService, "getApiV1Agents")
      .mockResolvedValueOnce({ agents: [{ name: "claude", session_count: 1 }] })
      .mockResolvedValueOnce({ agents: [{ name: "codex", session_count: 1 }] });
    const machines = vi
      .spyOn(MetadataService, "getApiV1Machines")
      .mockResolvedValueOnce({ machines: ["old-machine"], machine_labels: {}, machine_aliases: {} })
      .mockResolvedValueOnce({
        machines: ["new-machine"],
        machine_labels: {},
        machine_aliases: {},
      });
    vi.spyOn(sessions, "loadProjects").mockResolvedValue();
    component = mount(SessionFilterControl, { target: document.body });

    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    await screen.findByRole("button", { name: "old-machine" });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));

    expect(await screen.findByRole("button", { name: "new-machine" })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Codex/ })).toBeTruthy();
    expect(agents).toHaveBeenCalledTimes(2);
    expect(machines).toHaveBeenCalledTimes(2);
  });

  it("keeps custom session labels under one base Claude option", () => {
    sessions.agents = [{ name: "claude", session_count: 2 }];
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();

    component = mount(SessionFilterControl, { target: document.body });
    document.querySelector<HTMLButtonElement>(".filter-btn")?.click();
    flushSync();

    const rows = document.querySelectorAll(".agent-select-row");
    expect(rows).toHaveLength(2);
    expect(document.querySelectorAll(".agent-select-name")[1]?.textContent).toBe("Claude");

    (rows[1] as HTMLButtonElement).click();
    flushSync();
    expect(sessions.filters.agent).toBe("claude");
  });
});

describe("SessionFilterControl minimum prompt filter", () => {
  async function openControl() {
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();
    vi.spyOn(sessions, "load").mockResolvedValue();

    component = mount(SessionFilterControl, { target: document.body });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
  }

  it("turns the filter off when the active pill is clicked again", async () => {
    await openControl();

    await fireEvent.click(screen.getByRole("button", { name: "5" }));
    expect(sessions.filters.minUserMessages).toBe(5);
    expect(filtersToParams(sessions.filters).min_user_messages).toBe("5");

    await fireEvent.click(screen.getByRole("button", { name: "5" }));
    expect(sessions.filters.minUserMessages).toBe(0);
    expect(filtersToParams(sessions.filters).min_user_messages).toBeUndefined();
  });

  it("keeps the other filters when the minimum prompt filter is cleared", async () => {
    sessions.agents = [{ name: "claude", session_count: 2 }];
    await openControl();

    await fireEvent.click(screen.getByRole("button", { name: /Claude/ }));
    await fireEvent.click(screen.getByRole("button", { name: "5" }));
    expect(sessions.filters.agent).toBe("claude");
    expect(sessions.filters.minUserMessages).toBe(5);

    await fireEvent.click(screen.getByRole("button", { name: "5" }));
    expect(sessions.filters.minUserMessages).toBe(0);
    expect(sessions.filters.agent).toBe("claude");
    expect(filtersToParams(sessions.filters).agent).toBe("claude");
    expect(filtersToParams(sessions.filters).min_user_messages).toBeUndefined();
  });
});

describe("SessionFilterControl label and pull request filters", () => {
  async function openControl(props: Record<string, unknown> = {}) {
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();
    vi.spyOn(sessions, "load").mockResolvedValue();

    component = mount(SessionFilterControl, { target: document.body, props });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
  }

  async function submit(input: HTMLElement, value: string) {
    await fireEvent.input(input, { target: { value } });
    await fireEvent.keyDown(input, { key: "Enter" });
  }

  // The fork keeps upstream's label and pull request inputs out of its
  // popover until one of those filters is active (set from a session's
  // labels or a link); then the section lists and clears it.
  it("hides the label and pull request sections while neither is active", async () => {
    await openControl();
    expect(screen.queryByRole("textbox", { name: "Filter by label" })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Filter by pull request" })).toBeNull();
  });

  it.each([{ isComposing: true }, { keyCode: 229 }])(
    "leaves Enter to an input method that is composing (%o)",
    async (composing) => {
      sessions.filters.labels = ["ticket=example"];
      sessions.filters.pr = "acme/widgets";
      await openControl();
      for (const name of ["Filter by label", "Filter by pull request"]) {
        const input = screen.getByRole<HTMLInputElement>("textbox", { name });
        await fireEvent.input(input, { target: { value: "ceshi" } });
        await fireEvent.keyDown(input, { key: "Enter", ...composing });
        expect(input.value).toBe("ceshi");
      }
      expect(sessions.filters.labels).toEqual(["ticket=example"]);
      expect(sessions.filters.pr).toBe("acme/widgets");
    },
  );

  it("adds labels on Enter and removes one from its row once one is active", async () => {
    sessions.filters.labels = ["ticket=example"];
    await openControl();
    const input = screen.getByRole("textbox", { name: "Filter by label" });

    await submit(input, "role=reviewer");
    expect(sessions.filters.labels).toEqual(["ticket=example", "role=reviewer"]);
    expect((input as HTMLInputElement).value).toBe("");

    await fireEvent.click(screen.getByRole("button", { name: "ticket=example" }));
    expect(sessions.filters.labels).toEqual(["role=reviewer"]);
  });

  it("replaces an active pull request filter and clears it from its row", async () => {
    sessions.filters.pr = "acme/widgets#1";
    await openControl();
    const input = screen.getByRole("textbox", { name: "Filter by pull request" });

    await submit(input, "acme/widgets#42");
    expect(sessions.filters.pr).toBe("acme/widgets#42");

    await fireEvent.click(screen.getByRole("button", { name: "acme/widgets#42" }));
    expect(sessions.filters.pr).toBe("");
  });

  it("preserves hidden label and pull request filters when shared filters clear", async () => {
    sessions.filters.labels = ["ticket=example"];
    sessions.filters.pr = "acme/widgets#42";
    await openControl({ showLabelFilters: false });

    expect(screen.queryByRole("textbox", { name: "Filter by label" })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Filter by pull request" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull();

    sessions.filters.agent = "claude";
    flushSync();
    await fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(sessions.filters.agent).toBe("");
    expect(sessions.filters.labels).toEqual(["ticket=example"]);
    expect(sessions.filters.pr).toBe("acme/widgets#42");
  });
});

describe("SessionFilterControl source directory section", () => {
  it("renders Directory directly beneath Agent, filters by selected agent, and toggles selections", async () => {
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();
    vi.spyOn(sessions, "load").mockResolvedValue();
    sessions.agents = [
      { name: "antigravity-cli", session_count: 15 },
      { name: "codex", session_count: 8 },
    ];
    const sourceDirectories = [
      {
        token: "antigravity-cli:/home/u/.local/share/agy-profiles/acc1",
        agent: "antigravity-cli",
        path: "/home/u/.local/share/agy-profiles/acc1",
        displayPath: "~/.local/share/agy-profiles/acc1",
        label: "acc1",
        sessionCount: 10,
      },
      {
        token: "antigravity-cli:/home/u/.local/share/agy-profiles/acc2",
        agent: "antigravity-cli",
        path: "/home/u/.local/share/agy-profiles/acc2",
        displayPath: "~/.local/share/agy-profiles/acc2",
        label: "acc2",
        sessionCount: 5,
      },
      {
        token: "codex:/home/u/.codex-work",
        agent: "codex",
        path: "/home/u/.codex-work",
        displayPath: "~/.codex-work",
        label: ".codex-work",
        sessionCount: 8,
      },
    ];
    const onToggleSourceDir = vi.fn();
    const onClearSourceDirs = vi.fn();
    const onOpenPopover = vi.fn();

    component = mount(SessionFilterControl, {
      target: document.body,
      props: {
        sourceDirectories,
        selectedSourceDirs: ["codex:/home/u/.codex-work"],
        onToggleSourceDir,
        onClearSourceDirs,
        onOpenPopover,
      },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    expect(onOpenPopover).toHaveBeenCalledOnce();

    // Directory section sits directly below Agent in section order.
    const labels = [...document.querySelectorAll(".filter-section-label")].map((el) =>
      el.textContent?.trim(),
    );
    expect(labels.indexOf("Directory")).toBe(labels.indexOf("Agent") + 1);

    // Selecting Antigravity CLI keeps its directories plus any already-selected directory.
    sessions.filters.agent = "antigravity-cli";
    flushSync();
    const rowLabels = [...document.querySelectorAll(".dir-select-label")].map((el) =>
      el.textContent?.trim(),
    );
    expect(rowLabels).toEqual(["acc1", "acc2", ".codex-work"]);

    await fireEvent.click(screen.getByRole("button", { name: /acc2/ }));
    expect(onToggleSourceDir).toHaveBeenCalledWith(
      "antigravity-cli:/home/u/.local/share/agy-profiles/acc2",
    );

    await fireEvent.click(screen.getByRole("button", { name: "All directories" }));
    expect(onClearSourceDirs).toHaveBeenCalledOnce();
  });

  it("omits Directory section when sourceDirectories prop is not provided", async () => {
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();
    component = mount(SessionFilterControl, { target: document.body });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    expect(screen.queryByText("Directory")).toBeNull();
  });

  it("passes apply_hidden_dirs=true when searching sidebar branches", async () => {
    vi.spyOn(sessions, "loadAgents").mockResolvedValue();
    vi.spyOn(sessions, "loadMachines").mockResolvedValue();
    const branchSpy = vi
      .spyOn(MetadataService, "getApiV1BranchNames")
      .mockResolvedValue({ branches: [{ branch: "main" }], has_more: false });

    component = mount(SessionFilterControl, { target: document.body });
    await fireEvent.click(screen.getByRole("button", { name: "Filters" }));
    const trigger = document.querySelector<HTMLButtonElement>(".branch-picker-trigger")!;
    await fireEvent.click(trigger);

    await vi.waitFor(() => expect(branchSpy).toHaveBeenCalled());
    expect(branchSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: "roots",
        apply_hidden_dirs: true,
      }),
    );
  });
});
