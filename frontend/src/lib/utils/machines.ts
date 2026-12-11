interface SessionMachines {
  machine: string;
  source_machines?: string[];
}

/**
 * Compresses a hostname-like machine label for tight sidebar rows by stripping
 * trailing DNS domain segments (e.g. "workstation.local" -> "workstation") while
 * leaving human labels with spaces and numeric IPv4 addresses untouched.
 */
export function compactMachineLabel(label: string): string {
  const trimmed = label.trim();
  if (!trimmed || /\s/.test(trimmed)) return trimmed;
  if (/^\d+(?:\.\d+)+$/.test(trimmed)) return trimmed;
  const dot = trimmed.indexOf(".");
  if (dot > 0) return trimmed.slice(0, dot);
  return trimmed;
}

/**
 * Reports whether the machine catalog (plus any additional hosted source device
 * IDs) spans more than one canonical machine after resolving machine aliases
 * such as mapping legacy "local" to the local installation ID.
 */
export function hasMultipleCanonicalMachines(
  machines: readonly string[],
  aliases: Readonly<Record<string, string>>,
  extraIds: readonly string[] = [],
): boolean {
  const canonical = new Set<string>();
  const add = (raw: string | null | undefined) => {
    const id = raw?.trim();
    if (!id) return;
    canonical.add(aliases[id] ?? id);
  };
  for (const id of machines) {
    add(id);
    if (canonical.size > 1) return true;
  }
  for (const id of extraIds) {
    add(id);
    if (canonical.size > 1) return true;
  }
  return false;
}

/** Hosted copies can share one session while retaining several source devices. */
export function sessionMachineDisplay(
  session: SessionMachines,
  labels: Record<string, string>,
): { ids: string[]; label: string; shortLabel: string; title: string } {
  const sources = session.source_machines ?? [];
  const ids = sources.length ? sources : session.machine ? [session.machine] : [];
  const resolved = ids.map((id) => labels[id] ?? id);
  return {
    ids,
    label: resolved.join(", "),
    shortLabel: resolved.map(compactMachineLabel).join(", "),
    title: ids
      .map((id) => (labels[id] && labels[id] !== id ? `${labels[id]} (${id})` : id))
      .join(", "),
  };
}
