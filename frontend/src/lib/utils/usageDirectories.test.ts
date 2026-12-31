import { describe, expect, it } from "vite-plus/test";
import {
  compactDirectoryLabels,
  decodeUsageSourceDir,
  encodeUsageSourceDir,
  normalizeUsageSourceDirs,
} from "./usageDirectories.js";

describe("usageDirectories", () => {
  it("encodes and decodes tokens preserving colons in Windows and S3 paths", () => {
    const winToken = encodeUsageSourceDir("codex", "C:\\Users\\alice\\.codex");
    expect(winToken).toBe("codex:C:\\Users\\alice\\.codex");
    expect(decodeUsageSourceDir(winToken)).toEqual({
      agent: "codex",
      path: "C:\\Users\\alice\\.codex",
    });

    const s3Token = encodeUsageSourceDir("claude", "s3://bucket/prefix");
    expect(decodeUsageSourceDir(s3Token)).toEqual({
      agent: "claude",
      path: "s3://bucket/prefix",
    });

    expect(decodeUsageSourceDir("missing-separator")).toBeNull();
    expect(decodeUsageSourceDir(":/only/path")).toBeNull();
    expect(decodeUsageSourceDir("codex:")).toBeNull();
    expect(decodeUsageSourceDir("codex:/bad\npath")).toBeNull();
  });

  it("deduplicates and normalizes token arrays in first-seen order", () => {
    expect(
      normalizeUsageSourceDirs([
        "Antigravity-CLI:/home/u/.local/share/agy-profiles/acc1",
        "bad-entry",
        "antigravity-cli:/home/u/.local/share/agy-profiles/acc1",
        "codex:/home/u/.codex-work",
      ]),
    ).toEqual([
      "antigravity-cli:/home/u/.local/share/agy-profiles/acc1",
      "codex:/home/u/.codex-work",
    ]);
  });

  it("disambiguates colliding basenames while keeping distinct profiles compact", () => {
    const labels = compactDirectoryLabels([
      {
        agent: "antigravity-cli",
        path: "/home/u/.local/share/agy-profiles/acc1",
        displayPath: "~/.local/share/agy-profiles/acc1",
      },
      {
        agent: "antigravity-cli",
        path: "/home/u/.local/share/agy-profiles/acc2",
        displayPath: "~/.local/share/agy-profiles/acc2",
      },
      {
        agent: "codex",
        path: "/home/u/work/.codex",
        displayPath: "~/work/.codex",
      },
      {
        agent: "codex",
        path: "/home/u/personal/.codex",
        displayPath: "~/personal/.codex",
      },
    ]);

    expect(labels.get("antigravity-cli:/home/u/.local/share/agy-profiles/acc1")).toBe("acc1");
    expect(labels.get("antigravity-cli:/home/u/.local/share/agy-profiles/acc2")).toBe("acc2");
    expect(labels.get("codex:/home/u/work/.codex")).toBe("work/.codex");
    expect(labels.get("codex:/home/u/personal/.codex")).toBe("personal/.codex");
  });
});
