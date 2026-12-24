// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { Session } from "../../api/types.js";
import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";
import { sessions } from "../../stores/sessions.svelte.js";
import SessionContinuationPicker from "./SessionContinuationPicker.svelte";

const listSessions = vi.hoisted(() => vi.fn());

vi.mock("../../api/generated/index.js", async (importOriginal) => {
  const original = await importOriginal<typeof import("../../api/generated/index.js")>();
  return {
    ...original,
    SessionsService: { ...original.SessionsService, getApiV1Sessions: listSessions },
  };
});

function row(id: string, project: string, overrides: Partial<Session> = {}): Session {
  return {
    id,
    project,
    machine: "local",
    agent: "claude",
    first_message: null,
    display_name: id,
    started_at: "2026-10-01T10:00:00Z",
    ended_at: "2026-10-01T10:00:00Z",
    created_at: "2026-10-01T10:00:00Z",
    message_count: 4,
    user_message_count: 2,
    is_automated: false,
    ...overrides,
  } as Session;
}

/** Serve archive in pages of pageSize, filtered by project as the server does. */
function serve(archive: Session[], pageSize: number) {
  listSessions.mockImplementation(async (params: { project?: string; cursor?: string }) => {
    const matching = archive.filter((s) => !params.project || s.project === params.project);
    const start = Number(params.cursor ?? "0");
    const end = start + pageSize;
    return {
      sessions: matching.slice(start, end),
      total: matching.length,
      next_cursor: end < matching.length ? String(end) : undefined,
    };
  });
}

async function settle(): Promise<void> {
  for (let i = 0; i < 12; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0));
    flushSync();
  }
}

function titles(): string[] {
  return [...document.querySelectorAll(".picker-option-title")].map((el) => el.textContent ?? "");
}

function search(text: string) {
  const input = document.querySelector<HTMLInputElement>(".continuation-picker input")!;
  input.value = text;
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

function chooseAllProjects() {
  const button = [...document.querySelectorAll<HTMLElement>(".picker-scope button")].find(
    (el) => el.textContent?.trim() === "All projects",
  );
  button!.click();
}

const anchor = row("anchor", "alpha");
let component: ReturnType<typeof mount> | undefined;

function open(onclose: () => void = () => {}) {
  component = mount(SessionContinuationPicker, {
    target: document.body,
    props: { x: 0, y: 0, session: anchor, mode: "set-previous", onclose },
  });
}

beforeEach(() => {
  sessionContinuations.continuations = [];
  // The sidebar is filtered to project alpha, so it never loaded beta.
  sessions.sessions = [anchor, row("alpha-listed", "alpha")];
});

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  sessions.sessions = [];
  document.body.innerHTML = "";
  listSessions.mockReset();
});

describe("SessionContinuationPicker", () => {
  it("offers sessions the sidebar has not loaded, in the chosen scope", async () => {
    serve(
      [anchor, row("alpha-listed", "alpha"), row("alpha-old", "alpha"), row("beta-plan", "beta")],
      500,
    );
    open();
    await settle();
    expect(titles().sort()).toEqual(["alpha-listed", "alpha-old"]);

    chooseAllProjects();
    await settle();
    expect(titles().sort()).toEqual(["alpha-listed", "alpha-old", "beta-plan"]);
  });

  it("reads further pages until a search finds an untitled session by its first prompt", async () => {
    const filler = Array.from({ length: 120 }, (_, i) => row(`filler-${i}`, "alpha"));
    const target = row("old-plan", "alpha", {
      display_name: undefined,
      first_message: "Plan the storage migration",
    });
    serve([anchor, ...filler, target], 60);
    open();
    await settle();
    // The first page already fills the list, so the picker stops there.
    expect(listSessions).toHaveBeenCalledTimes(1);

    search("storage migration");
    await settle();
    expect(titles()).toEqual(["Plan the storage migration"]);
    expect(listSessions).toHaveBeenCalledTimes(3);
  });

  it.each([{ isComposing: true }, { keyCode: 229 }])(
    "stays open for the Escape that cancels a composition (%o)",
    async (composing) => {
      serve([anchor], 500);
      const onclose = vi.fn();
      open(onclose);
      await settle();
      // Safari empties the field before this Escape arrives.
      const input = document.querySelector<HTMLInputElement>(".continuation-picker input")!;
      const press = (init: KeyboardEventInit = {}) =>
        input.dispatchEvent(
          new KeyboardEvent("keydown", {
            key: "Escape",
            bubbles: true,
            cancelable: true,
            ...init,
          }),
        );
      press(composing);
      expect(onclose).not.toHaveBeenCalled();
      press();
      expect(onclose).toHaveBeenCalledTimes(1);
    },
  );

  it("keeps the sidebar's sessions and says so when the server read fails", async () => {
    listSessions.mockRejectedValue(new Error("offline"));
    open();
    await settle();

    expect(titles()).toEqual(["alpha-listed"]);
    expect(document.querySelector("[role=alert]")?.textContent).toBe("Failed to load");
    expect(listSessions).toHaveBeenCalledTimes(1);
  });
});
