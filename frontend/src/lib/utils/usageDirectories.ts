export const USAGE_SOURCE_DIR_PARAM = "source_dir";

export interface DecodedUsageSourceDir {
  agent: string;
  path: string;
}

export interface CompactDirectoryInput {
  agent: string;
  path: string;
  displayPath: string;
}

export interface SourceDirectoryFilterOption {
  token: string;
  agent: string;
  path: string;
  displayPath: string;
  label: string;
  sessionCount: number;
}

export interface ActiveSourceDirFilter {
  token: string;
  agent: string;
  label: string;
  title: string;
}

export function encodeUsageSourceDir(agent: string, path: string): string {
  return `${agent.trim().toLowerCase()}:${path.trim()}`;
}

export function decodeUsageSourceDir(token: string): DecodedUsageSourceDir | null {
  const trimmed = token.trim();
  if (!trimmed || /[\0\r\n]/.test(trimmed)) return null;
  const colon = trimmed.indexOf(":");
  if (colon <= 0) return null;
  const agent = trimmed.slice(0, colon).trim().toLowerCase();
  const path = trimmed.slice(colon + 1).trim();
  if (!agent || !path) return null;
  return { agent, path };
}

export function normalizeUsageSourceDirs(tokens: unknown): string[] {
  if (!Array.isArray(tokens)) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const raw of tokens) {
    if (typeof raw !== "string") continue;
    const decoded = decodeUsageSourceDir(raw);
    if (!decoded) continue;
    const canonical = `${decoded.agent}:${decoded.path}`;
    if (seen.has(canonical)) continue;
    seen.add(canonical);
    out.push(canonical);
  }
  return out;
}

function splitPathSegments(path: string): string[] {
  return path
    .split(/[\\/]+/)
    .map((part) => part.trim())
    .filter((part) => part.length > 0);
}

/** Computes the shortest disambiguated trailing path label for each directory
 *  so sibling profiles like ~/.local/share/agy-profiles/acc1 and .../acc2 show
 *  as "acc1" and "acc2", while colliding basenames like ~/work/.codex and
 *  ~/personal/.codex expand to "work/.codex" and "personal/.codex". */
export function compactDirectoryLabels(
  entries: ReadonlyArray<CompactDirectoryInput>,
): Map<string, string> {
  const items = entries.map((entry) => {
    const token = encodeUsageSourceDir(entry.agent, entry.path);
    const display = entry.displayPath || entry.path;
    const segments = splitPathSegments(display);
    return { token, display, segments, depth: 1 };
  });

  const labelFor = (item: (typeof items)[number]): string => {
    if (item.segments.length === 0) return item.display;
    if (item.depth >= item.segments.length) return item.display;
    return item.segments.slice(-item.depth).join("/");
  };

  let changed = true;
  while (changed) {
    changed = false;
    const groups = new Map<string, Array<(typeof items)[number]>>();
    for (const item of items) {
      const label = labelFor(item);
      const list = groups.get(label);
      if (list) list.push(item);
      else groups.set(label, [item]);
    }
    for (const group of groups.values()) {
      if (group.length <= 1) continue;
      for (const item of group) {
        if (item.depth < item.segments.length) {
          item.depth++;
          changed = true;
        }
      }
    }
  }

  const out = new Map<string, string>();
  for (const item of items) {
    out.set(item.token, labelFor(item));
  }
  return out;
}
