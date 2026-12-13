// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { flushSync, mount, unmount } from "svelte";
import type { DbSessionContinuationNode } from "../../api/generated/index.js";
import LogicalContinuationBanner from "./LogicalContinuationBanner.svelte";
import { router } from "../../stores/router.svelte.js";
import { sessionContinuations } from "../../stores/sessionContinuations.svelte.js";

function node(
  overrides: Partial<DbSessionContinuationNode> & { id: string },
): DbSessionContinuationNode {
  return {
    agent: "claude",
    children: [],
    created_at: "2026-10-01T10:00:00Z",
    depth: 0,
    is_active: false,
    message_count: 6,
    project: "alpha",
    display_name: overrides.id,
    ...overrides,
  };
}

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("LogicalContinuationBanner", () => {
  it("renders the previous session link, supports left-click navigation and modified new-tab clicks, and unlinks when editable", () => {
    const navSpy = vi.spyOn(router, "navigateToSession").mockImplementation(() => {});
    const clearSpy = vi.spyOn(sessionContinuations, "clearPrevious").mockResolvedValue();

    component = mount(LogicalContinuationBanner, {
      target: document.body,
      props: {
        position: "top",
        sessionId: "exec-1",
        previous: node({ id: "plan-1", display_name: "Architecture plan", agent: "claude" }),
        editable: true,
      },
    });
    flushSync();

    expect(document.body.textContent).toContain("Continued from Architecture plan");
    const openLink = document.body.querySelector<HTMLAnchorElement>("a.banner-link")!;
    expect(openLink.getAttribute("href")).toContain("plan-1");

    // Ctrl/Cmd-click lets the browser open the session in a new tab.
    const modifiedClick = new MouseEvent("click", {
      bubbles: true,
      cancelable: true,
      ctrlKey: true,
    });
    openLink.dispatchEvent(modifiedClick);
    expect(navSpy).not.toHaveBeenCalled();
    expect(modifiedClick.defaultPrevented).toBe(false);

    // Plain left-click navigates in-app.
    const plainClick = new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 });
    openLink.dispatchEvent(plainClick);
    expect(navSpy).toHaveBeenCalledWith("plan-1");
    expect(plainClick.defaultPrevented).toBe(true);

    const unlinkBtn = document.body.querySelector<HTMLButtonElement>("button.banner-unlink")!;
    unlinkBtn.click();
    expect(clearSpy).toHaveBeenCalledWith("exec-1");
  });

  it("hides the unlink button when read-only", () => {
    component = mount(LogicalContinuationBanner, {
      target: document.body,
      props: {
        position: "top",
        sessionId: "exec-1",
        previous: node({ id: "plan-1", display_name: "Plan" }),
        editable: false,
      },
    });
    flushSync();

    expect(document.querySelector("button.banner-unlink")).toBeNull();
  });

  it("marks an inactive link as inactive and still lets the user open and unlink it", () => {
    const navSpy = vi.spyOn(router, "navigateToSession").mockImplementation(() => {});
    const clearSpy = vi.spyOn(sessionContinuations, "clearPrevious").mockResolvedValue();
    component = mount(LogicalContinuationBanner, {
      target: document.body,
      props: {
        position: "top",
        sessionId: "exec-1",
        previous: node({ id: "plan-1", display_name: "Plan" }),
        inactive: true,
        editable: true,
      },
    });
    flushSync();

    const banner = document.querySelector(".logical-continuation-banner")!;
    expect(banner.classList.contains("inactive")).toBe(true);
    expect(banner.querySelector(".banner-label")?.textContent?.trim()).toBe(
      "Inactive link from Plan: this session now has its own parent or is a subagent",
    );
    document.querySelector<HTMLAnchorElement>("a.banner-link")!.click();
    expect(navSpy).toHaveBeenCalledWith("plan-1");
    document.querySelector<HTMLButtonElement>("button.banner-unlink")!.click();
    expect(clearSpy).toHaveBeenCalledWith("exec-1");
  });

  it("renders bottom follow-up session links in order and navigates on click", () => {
    const navSpy = vi.spyOn(router, "navigateToSession").mockImplementation(() => {});
    component = mount(LogicalContinuationBanner, {
      target: document.body,
      props: {
        position: "bottom",
        sessionId: "plan-1",
        next: [
          node({ id: "exec-2", display_name: "Phase 2", agent: "codex" }),
          node({ id: "exec-1", display_name: "Phase 1", agent: "gemini" }),
        ],
        editable: true,
      },
    });
    flushSync();

    const links = Array.from(document.querySelectorAll<HTMLAnchorElement>("a.banner-next-item"));
    expect(links.map((a) => a.querySelector(".banner-next-title")?.textContent)).toEqual([
      "Phase 2",
      "Phase 1",
    ]);
    links[0]!.click();
    expect(navSpy).toHaveBeenCalledWith("exec-2");
  });
});
