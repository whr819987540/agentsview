---
last_edited: 2026-11-09
title: Quality
description: Deterministic quality signals and recommendations computed from session data
---

Use **Quality** to review observable patterns in your session archive. Unlike
[Generated insights](/docs/recall/#current-surface), every score, count, and
recommendation on this page comes directly from stored session data without
calling a model.

Open **Quality** from the header or go to `/quality`.

![Quality page](/docs/assets/generated/screenshots/quality.png)

For day-by-day corrections, tool errors, workarounds, deferrals, frustration,
and interruptions, read the [Friction Log](#friction-log) from the command line
or through MCP.

## Scope

The toolbar sets the scope for the entire page:

- Date range
- Project
- Session agent
- Human, automated, or combined sessions

Quality keeps its date range separate from other pages unless you enable
date-range yoking. When yoking is on, changing the range can update other
analytical pages that participate in the shared range.

## Recommendations and patterns

The first section turns measured patterns into rule-based next actions. A
recommendation appears only when your sessions meet its threshold.

The quality-pattern section shows aggregate scores, session coverage, severity,
affected-session counts, and calibration context. Expand a pattern to inspect
its source sessions and jump to the relevant transcript evidence. Sessions that
cannot be scored remain visible in the coverage counts instead of being silently
treated as healthy.

Use Generated insights when you want a model-written report over a chosen scope,
and use Quality when you need repeatable metrics whose results do not depend on
a model response.

## Friction Log

The Friction Log shows where sessions went wrong each day, so you can fix what
keeps failing. Each finding links to the exact message. Because findings come
from rules rather than a model, check the session before acting on one.

AgentsView has no Friction Log page in the web interface. Read the log with
[`agentsview friction`](/docs/commands/#agentsview-friction) or the MCP tools
described below.

To turn on the Friction Log:

1. Add the following to `config.toml`:

   ```toml
   [friction]
   enabled = true
   ```

1. Restart the daemon.
1. Run `agentsview friction digest` to print the latest digest as Markdown.

AgentsView builds one digest for each completed day and never builds today's. To
build missing days without waiting for the hourly job, run
`agentsview friction run`.

Each digest puts the most urgent items first:

- **Tools failing across sessions.** Tools with repeated failures.
- **New patterns.** Problems first seen that day.
- **Recurring patterns.** Problems seen before, along with how often they
  happened and in how many sessions.

Later sections of the digest list every finding by kind, each linked to its
message.

From the command line, you can:

- Read another day with `agentsview friction digest --date YYYY-MM-DD`.
- List findings with `agentsview friction findings` and recurring patterns with
  `agentsview friction patterns`.
- File a pattern to Kata with `agentsview friction file`, or set and remove its
  issue with `agentsview friction link` and `agentsview friction unlink`. These
  commands require a
  [Kata connection](/docs/kata/#file-friction-log-patterns).

Agents can read the same data with the `get_friction_digest` and
`list_friction_patterns` [MCP tools](/docs/mcp/). For backfill, time zones, and
size limits, see [Friction Log settings](/docs/configuration/#friction-log).
