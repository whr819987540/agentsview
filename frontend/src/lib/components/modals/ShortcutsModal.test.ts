// @vitest-environment jsdom
import { afterEach, describe, expect, it, onTestFinished } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
// @ts-ignore
import ShortcutsModal from "./ShortcutsModal.svelte";
import { m, setLocale } from "../../i18n/index.js";

let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  document.body.innerHTML = "";
});

async function render(): Promise<void> {
  component = mount(ShortcutsModal, { target: document.body });
  await tick();
}

function rows(): Array<{ key: string; action: string }> {
  return [...document.querySelectorAll(".shortcut-row")].map((row) => ({
    key: row.querySelector(".shortcut-key")?.textContent?.trim() ?? "",
    action: row.querySelector(".shortcut-action")?.textContent?.trim() ?? "",
  }));
}

// The fork keeps its single flat shortcut list instead of upstream's
// labelled families; upstream's `t` prompt picker joins the message rows.
describe("ShortcutsModal", () => {
  it("lists the prompt picker with the message shortcuts", async () => {
    await render();

    const actions = rows().map((row) => row.action);
    expect(actions.slice(4, 9)).toEqual([
      "Next message",
      "Previous message",
      "Next user prompt",
      "Previous user prompt",
      "Jump to a prompt",
    ]);
    expect(rows()[8]).toEqual({ key: "t", action: "Jump to a prompt" });
    expect(actions).toContain("Open command palette");
    expect(actions.at(-1)).toBe("Show this modal");
  });

  it("names the search box in the app's language", async () => {
    onTestFinished(() => setLocale("en"));
    setLocale("fr");
    await render();

    expect(document.querySelector("input")?.placeholder).toBe(m.shortcuts_search());
  });

  it("filters the flat list by action or key and says when nothing matches", async () => {
    await render();
    const input = document.querySelector<HTMLInputElement>("input")!;
    const search = async (value: string) => {
      input.value = value;
      input.dispatchEvent(new Event("input", { bubbles: true }));
      await tick();
    };

    await search("user prompt");
    expect(rows()).toEqual([
      { key: "Shift J", action: "Next user prompt" },
      { key: "Shift K", action: "Previous user prompt" },
    ]);

    await search("ctrl+k");
    expect(rows()).toEqual([{ key: "Ctrl K", action: "Open command palette" }]);

    await search("no such shortcut");
    expect(rows()).toEqual([]);
    expect(document.querySelector('[role="status"]')?.textContent).toBe(m.shortcuts_no_match());

    await search("");
    expect(rows()).toHaveLength(20);
  });
});
