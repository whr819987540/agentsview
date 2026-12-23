import { expect, it } from "vite-plus/test";
import { render } from "@testing-library/svelte";
import { sync } from "../../stores/sync.svelte.js";
import UpdateModal from "./UpdateModal.svelte";

// Upstream names no command here, because its users install from several
// sources. The fork updates itself from its rolling builds, so it does.
it("tells people which command installs the update", () => {
  sync.updateAvailable = true;
  sync.latestVersion = "9.9.9";
  render(UpdateModal);

  const text = document.body.textContent;
  expect(text).toContain("9.9.9");
  expect(text).toContain("Run agentsview update on the command line to install.");
});
