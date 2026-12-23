// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { mount, unmount } from "svelte";
import { setLocale } from "../../i18n/index.js";

// The page and the sessions store share these endpoints; the store itself
// is real, so the test sees what the session view would show.
const api = vi.hoisted(() => ({
  getApiV1Trash: vi.fn(),
  postApiV1SessionsByIdRestore: vi.fn(),
  getApiV1SessionsById: vi.fn(),
  getApiV1SessionsSidebarIndex: vi.fn(),
}));

vi.mock("../../api/generated/index", async (importOriginal) => {
  const orig = await importOriginal<typeof import("../../api/generated/index")>();
  return {
    ...orig,
    SessionsService: { ...orig.SessionsService, ...api },
    DataService: {
      ...orig.DataService,
      getApiV1DataProjects: vi.fn().mockResolvedValue({ total_sessions: 1 }),
    },
  };
});

import { events } from "../../stores/events.svelte.js";
import { sessions } from "../../stores/sessions.svelte.js";
// @ts-ignore
import TrashPage from "./TrashPage.svelte";

const live = {
  id: "s1",
  project: "agentsview",
  machine: "local",
  agent: "claude",
  display_name: "Fix the sync watcher",
  first_message: "Why does the watcher stall?",
  started_at: "2026-06-24T11:00:00Z",
  ended_at: "2026-06-24T11:30:00Z",
  created_at: "2026-06-24T11:00:00Z",
  message_count: 8,
  user_message_count: 4,
  is_automated: false,
};
const trashed = { ...live, deleted_at: "2026-06-24T12:00:00Z" };

describe("TrashPage restoring the open session", () => {
  let component: ReturnType<typeof mount> | undefined;

  afterEach(async () => {
    if (component) await unmount(component);
    component = undefined;
    sessions.deselectSession();
    sessions.sessions = [];
    sessions.details.clear();
    document.body.innerHTML = "";
    vi.clearAllMocks();
  });

  // Opened from search, then restored from the Trash page: going back must
  // show a live session, not the Trash notice with Delete hidden.
  it("clears the open session's trashed state", async () => {
    setLocale("en");
    events.settleStartup();
    api.getApiV1SessionsById.mockResolvedValueOnce(trashed);
    await sessions.navigateToSession("s1");
    expect(sessions.activeSession?.deleted_at).toBe("2026-06-24T12:00:00Z");

    // The page reads the trash again after a restore, and the server no longer
    // lists the session then.
    api.getApiV1Trash
      .mockResolvedValueOnce({ sessions: [trashed] })
      .mockResolvedValue({ sessions: [] });
    api.postApiV1SessionsByIdRestore.mockResolvedValue(undefined);
    api.getApiV1SessionsSidebarIndex.mockResolvedValue({
      sessions: [live],
      total: 1,
      next_cursor: null,
    });
    api.getApiV1SessionsById.mockResolvedValue(live);

    component = mount(TrashPage, { target: document.body });
    await vi.waitFor(() => expect(document.querySelector(".restore-btn")).not.toBeNull());
    document.querySelector<HTMLButtonElement>(".restore-btn")!.click();

    await vi.waitFor(() => expect(api.getApiV1SessionsSidebarIndex).toHaveBeenCalled());
    await vi.waitFor(() => {
      expect(sessions.activeSession).toMatchObject({
        id: "s1",
        display_name: "Fix the sync watcher",
      });
      expect(sessions.activeSession?.deleted_at).toBeUndefined();
    });
    expect(sessions.activeSessionTrashed).toBe(false);
    expect(api.postApiV1SessionsByIdRestore).toHaveBeenCalledWith({ id: "s1" });
    expect(document.querySelector(".restore-btn")).toBeNull();
  });
});
