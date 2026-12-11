import { describe, expect, it } from "vite-plus/test";
import {
  compactMachineLabel,
  hasMultipleCanonicalMachines,
  sessionMachineDisplay,
} from "./machines.js";

describe("compactMachineLabel", () => {
  it("strips DNS domain suffixes from dotted hostnames", () => {
    expect(compactMachineLabel("workstation.local")).toBe("workstation");
    expect(compactMachineLabel("worker-01.us-east.internal")).toBe("worker-01");
  });

  it("keeps plain hostnames, IPv4 addresses, and labels with spaces intact", () => {
    expect(compactMachineLabel("dev-box")).toBe("dev-box");
    expect(compactMachineLabel("192.168.1.10")).toBe("192.168.1.10");
    expect(compactMachineLabel("Workstation A")).toBe("Workstation A");
    expect(compactMachineLabel("Dr. Smith")).toBe("Dr. Smith");
    expect(compactMachineLabel(".hidden")).toBe(".hidden");
  });
});

describe("hasMultipleCanonicalMachines", () => {
  it("returns false for empty or single-machine catalogs", () => {
    expect(hasMultipleCanonicalMachines([], {})).toBe(false);
    expect(hasMultipleCanonicalMachines(["inst-a"], {})).toBe(false);
    expect(hasMultipleCanonicalMachines(["local"], {})).toBe(false);
  });

  it("collapses aliased keys to one canonical machine", () => {
    expect(hasMultipleCanonicalMachines(["local", "inst-a"], { local: "inst-a" })).toBe(false);
  });

  it("returns true when catalog or extra hosted devices span multiple canonical machines", () => {
    expect(hasMultipleCanonicalMachines(["inst-a", "inst-b"], {})).toBe(true);
    expect(hasMultipleCanonicalMachines(["local", "inst-a", "inst-b"], { local: "inst-a" })).toBe(
      true,
    );
    expect(hasMultipleCanonicalMachines([], {}, ["raw-device:61", "raw-device:62"])).toBe(true);
  });
});

describe("sessionMachineDisplay", () => {
  it("keeps all contributing device labels and identifies duplicate labels", () => {
    expect(
      sessionMachineDisplay(
        {
          machine: "hosted",
          source_machines: ["raw-device:61", "raw-device:62"],
        },
        {
          "raw-device:61": "Workstation",
          "raw-device:62": "Workstation",
        },
      ),
    ).toEqual({
      ids: ["raw-device:61", "raw-device:62"],
      label: "Workstation, Workstation",
      shortLabel: "Workstation, Workstation",
      title: "Workstation (raw-device:61), Workstation (raw-device:62)",
    });
  });

  it("compacts dotted hostnames in shortLabel while keeping full label and title", () => {
    expect(
      sessionMachineDisplay(
        { machine: "installation-a" },
        { "installation-a": "devbox.corp.internal" },
      ),
    ).toEqual({
      ids: ["installation-a"],
      label: "devbox.corp.internal",
      shortLabel: "devbox",
      title: "devbox.corp.internal (installation-a)",
    });
  });

  it.each([undefined, []])("falls back to the legacy machine for %j sources", (source_machines) => {
    expect(
      sessionMachineDisplay(
        { machine: "installation-a", source_machines },
        {
          "installation-a": "Laptop",
        },
      ),
    ).toEqual({
      ids: ["installation-a"],
      label: "Laptop",
      shortLabel: "Laptop",
      title: "Laptop (installation-a)",
    });
  });

  it("uses stable IDs when device labels are unavailable", () => {
    expect(
      sessionMachineDisplay({ machine: "hosted", source_machines: ["raw-device:61"] }, {}),
    ).toEqual({
      ids: ["raw-device:61"],
      label: "raw-device:61",
      shortLabel: "raw-device:61",
      title: "raw-device:61",
    });
  });
});
