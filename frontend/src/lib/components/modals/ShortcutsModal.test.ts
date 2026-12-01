// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
// @ts-ignore
import ShortcutsModal from "./ShortcutsModal.svelte";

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
});
