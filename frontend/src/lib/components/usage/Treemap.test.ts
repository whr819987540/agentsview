// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { mount, tick, unmount } from "svelte";
import { setLocale } from "../../i18n/index.js";
import Treemap from "./Treemap.svelte";

describe("Treemap", () => {
  afterEach(() => {
    setLocale("en");
    document.body.innerHTML = "";
  });

  it("names a plain tile by its label, value, and share", async () => {
    setLocale("en");
    const component = mount(Treemap, {
      target: document.body,
      props: {
        items: [
          {
            id: "alpha",
            label: "Alpha",
            value: 42,
            style: { color: "#1f77b4", fill: "solid" as const },
            meta: "Meta",
          },
        ],
      },
    });
    await tick();

    const value = document.querySelector(".tile-value")?.textContent?.trim();
    expect(value).toBeTruthy();
    // A tile that cannot be selected does not tell people to click it.
    expect(document.querySelector(".tile title")?.textContent).toBe(`Alpha, ${value}, Meta`);
    expect(document.querySelector(".tile desc")).toBeNull();
    const tile = document.querySelector<SVGGElement>(".tile");
    expect(tile?.hasAttribute("role")).toBe(false);
    expect(tile?.hasAttribute("tabindex")).toBe(false);
    expect(tile?.hasAttribute("aria-pressed")).toBe(false);
    // A role-less <g> takes its name from <title>; an aria-label there is not exposed reliably.
    expect(tile?.hasAttribute("aria-label")).toBe(false);
    const clipPath = tile?.getAttribute("clip-path");
    expect(typeof clipPath).toBe("string");
    if (typeof clipPath !== "string") {
      unmount(component);
      return;
    }
    expect(clipPath).toMatch(/^url\(#.+\)$/);
    const clipId = clipPath.slice(5, -1);
    expect(document.getElementById(clipId)?.querySelector("rect")).not.toBeNull();

    unmount(component);
  });
  // The fork paints each tile in its exact series color with white labels;
  // upstream darkens light tiles for label contrast (#2767), which changes
  // the colors on this existing screen.
  it("paints every tile in its exact series color", async () => {
    const component = mount(Treemap, {
      target: document.body,
      props: {
        items: [
          {
            id: "lime",
            label: "Lime",
            value: 60,
            style: { color: "#a3e635", fill: "solid" as const },
          },
          {
            id: "navy",
            label: "Navy",
            value: 40,
            style: { color: "var(--accent-blue)", fill: "solid" as const },
          },
        ],
      },
    });
    await tick();

    const tiles = [...document.querySelectorAll<SVGGElement>(".tile")];
    expect(tiles.map((tile) => tile.querySelector("rect")?.getAttribute("fill"))).toEqual([
      "#a3e635",
      "var(--accent-blue)",
    ]);
    for (const tile of tiles) {
      expect(tile.style.getPropertyValue("--tile-fill")).toBe("");
    }

    unmount(component);
  });

  it("names a selectable tile from its visible label and describes the click", async () => {
    const component = mount(Treemap, {
      target: document.body,
      props: {
        onSelect: vi.fn(),
        items: [
          {
            id: "delta",
            label: "project-delta",
            value: 42,
            style: { color: "#1f77b4", fill: "solid" as const },
            meta: "60.0%",
            hint: "Click to focus project-delta; double-click to open it",
          },
          {
            id: "echo",
            label: "project-echo",
            value: 28,
            style: { color: "#ff7f0e", fill: "solid" as const },
          },
        ],
      },
    });
    await tick();

    const [delta, echo] = [...document.querySelectorAll<SVGGElement>(".tile")];
    const value = delta!.querySelector(".tile-value")?.textContent?.trim();
    expect(delta!.getAttribute("role")).toBe("button");
    // An aria-label would replace the tile text and stop matching it once
    // the label truncates; the <title> name starts with the full label.
    expect(delta!.hasAttribute("aria-label")).toBe(false);
    expect(delta!.querySelector("title")?.textContent).toBe(`project-delta, ${value}, 60.0%`);
    expect(delta!.querySelector("desc")?.textContent).toBe(
      "Click to focus project-delta; double-click to open it",
    );
    // Without a caller hint the description falls back to the click action.
    expect(echo!.querySelector("desc")?.textContent).toBe("Click to focus project-echo");

    unmount(component);
  });

  it("selects with Enter and opens on double click", async () => {
    const onSelect = vi.fn();
    const onOpen = vi.fn();
    const items = [
      {
        id: "alpha",
        label: "Alpha",
        value: 42,
        style: { color: "#1f77b4", fill: "solid" as const },
        selected: true,
      },
      {
        id: "beta",
        label: "Beta",
        value: 21,
        style: { color: "#ff7f0e", fill: "solid" as const },
        dimmed: true,
      },
    ];
    const component = mount(Treemap, { target: document.body, props: { items, onSelect } });
    await tick();
    const tiles = document.querySelectorAll(".tile");
    expect(tiles).toHaveLength(2);
    expect(tiles[0]!.getAttribute("aria-pressed")).toBe("true");
    expect(tiles[1]!.classList.contains("dimmed")).toBe(true);
    expect(tiles[1]!.querySelector("rect")!.getAttribute("fill")).toBe("#ff7f0e");
    tiles[1]!.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
    );
    expect(onSelect).toHaveBeenCalledWith("beta");
    tiles[0]!.dispatchEvent(new MouseEvent("click", { detail: 2, bubbles: true }));
    await unmount(component);
    const project = mount(Treemap, { target: document.body, props: { items, onSelect, onOpen } });
    await tick();
    const tile = document.querySelector(".tile")!;
    tile.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
    );
    expect(onOpen).not.toHaveBeenCalled();
    tile.dispatchEvent(new MouseEvent("click", { detail: 2, bubbles: true }));
    tile.dispatchEvent(new MouseEvent("dblclick", { detail: 2, bubbles: true }));
    expect(onOpen).toHaveBeenCalledWith("alpha");
    expect(onSelect.mock.calls).toEqual([["beta"], ["alpha"], ["alpha"]]);
    await unmount(project);
  });
  it("sizes tile areas on the chosen scale and keeps the real values in the labels", async () => {
    const items = [
      {
        id: "big",
        label: "Big",
        value: 999,
        style: { color: "#1f77b4", fill: "solid" as const },
      },
      {
        id: "small",
        label: "Small",
        value: 1,
        style: { color: "#ff7f0e", fill: "solid" as const },
      },
    ];
    // The clip rect of each tile matches the tile's laid-out box.
    const smallShare = () => {
      const areas = [...document.querySelectorAll("clipPath rect")].map(
        (rect) => Number(rect.getAttribute("width")) * Number(rect.getAttribute("height")),
      );
      return areas[1]! / (areas[0]! + areas[1]!);
    };

    const linear = mount(Treemap, {
      target: document.body,
      props: { items, scale: "linear", formatValue: String },
    });
    await tick();
    // 1 / 1000 of the area.
    expect(smallShare()).toBeLessThan(0.01);
    unmount(linear);

    const sqrt = mount(Treemap, {
      target: document.body,
      props: { items, scale: "sqrt", formatValue: String },
    });
    await tick();
    // sqrt(999) = 31.6 against 1, so about 3%.
    expect(smallShare()).toBeGreaterThan(0.02);
    expect(smallShare()).toBeLessThan(0.05);
    unmount(sqrt);

    const log = mount(Treemap, {
      target: document.body,
      props: { items, scale: "log", formatValue: String },
    });
    await tick();
    // 1 + ln(999) = 7.9 against 1, so about 11%.
    expect(smallShare()).toBeGreaterThan(0.09);
    expect(smallShare()).toBeLessThan(0.14);
    expect(
      [...document.querySelectorAll(".tile-value")].map((value) => value.textContent?.trim()),
    ).toEqual(["999", "1"]);
    unmount(log);
  });
});
