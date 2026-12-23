# Product

## Register

product

## Users

agentsview is for developers who run multiple AI coding agents and need to
inspect, search, compare, and audit their local session history. They are
usually in a debugging, review, or cost-monitoring workflow where dense,
trustworthy data is more useful than promotional framing.

## Product Purpose

agentsview syncs agent session files into a local archive and serves a fast web
UI for browsing sessions, searching transcripts, tracking usage, and reviewing
costs across projects, models, and agents. Success means users can understand
what happened across their agent runs without sending data to an external
account or re-parsing raw files by hand.

## Brand Personality

Local-first, technical, focused. The interface should feel like an operational
tool: direct, compact, and calm enough for repeated daily use.

## Anti-references

Avoid marketing-site hero patterns, decorative SaaS dashboards, vague
assistant-themed illustrations, and visual treatments that make local developer
data feel like a hosted analytics product. Avoid hiding density behind oversized
cards or ornamental motion.

## Design Principles

- Put the session data first.
- Preserve local-first trust.
- Keep repeated workflows compact and predictable.
- Make freshness, filtering, and state legible.
- Prefer familiar product affordances over novelty.

## Accessibility & Inclusion

agentsview targets [WCAG 2.2](https://www.w3.org/TR/WCAG22/) level AA in light,
dark, and high-contrast themes, at every interface zoom level the app offers.

`frontend/e2e/axe-routes.spec.ts` runs axe-core against every main route with
the WCAG 2.2 A and AA rules and fails on any serious or critical violation. It
excludes a kit-ui gap on `StatusDot` that
[DESIGN.md](DESIGN.md#known-kit-ui-gaps-tracked-upstream) tracks with its
removal condition, and the fork's own gaps listed under
[Known gaps in this fork](#known-gaps-in-this-fork).
`frontend/e2e/appearance-a11y.spec.ts` and `frontend/e2e/text-contrast.spec.ts`
cover zoom and contrast cases that axe cannot see. Automated checks catch only
part of WCAG, so review new controls with a keyboard and a screen reader too.

### Everywhere

- Every control works from the keyboard. Tab moves between controls and
  composite widgets; inside a composite widget such as the command palette's
  results, arrow keys move between items. Enter or Space activates. Focus is
  always visible, and its order follows the reading order.
- A control's accessible name contains its visible text, so speech input can
  find it. Icon-only controls carry a localized `aria-label`.
- Interactive elements are never nested inside each other. A row with a primary
  action and secondary buttons makes the primary action its own link or
  button.
- Click targets are at least 24 by 24 CSS pixels, or have that much clear space
  around them. Dense rows can keep a small look by growing the hit box with
  padding and a matching negative margin.
- Text meets 4.5:1 contrast, and status marks and focus rings meet 3:1.
- Hover-only detail, such as chart tooltips, is also exposed as visible text, an
  accessible name, or a screen-reader table.
- Overlays (command palette, menus, dialogs) close with Escape.
- Transitions respect `prefers-reduced-motion`. Chart labels stay visible at
  every supported viewport size.

### Main routes

- **Sessions list:** each session row is one link to the session. Its expand
  toggle, select checkbox, later and ended marks, and star are separate
  controls beside the link. Its other actions (rename, change project, move to
  folder, the later and ended marks, open in a new tab, delete) open from the
  context menu. `[` and `]` move between sessions, and `s` stars the open
  session.
- **Session transcript:** the header's copy, grade, and usage controls are
  buttons named by their visible text. Long tool previews are focusable
  scrolling regions with a label. Folded harness instructions, such as
  `<t3_code_instructions ... />`, are rows of muted text at the text's own
  line height, so adjacent folds are shorter than 24px and have no clear space
  between them. That is a deliberate exception: they are injected noise to
  read past, and a full-size target would give them the emphasis they exist to
  drop. Each is still a keyboard-reachable `summary` with an accessible name.
- **Command palette** (`Ctrl+K` or `Cmd+K`): a modal dialog. The search box is a
  combobox; arrow keys move through the results, Enter opens one, and the
  right arrow reaches its copy-ID button.
- **Analytics, Usage, Activity, Quality:** rows that filter or open something
  are buttons. Charts expose their numbers as accessible names or a
  screen-reader table, the hour-of-week heatmap provides full-size day and
  hour pickers alongside a roving-tabindex grid, and selection controls have
  keyboard equivalents.
- **Settings, Data, Recent edits, Pinned, Trash, Recall, Trends:** standard
  forms and tables, named by their headings.

### Known gaps in this fork

This fork keeps its own colors and layout on the screens it already had, as
[the merge preferences](docs/fork/merge-preferences.md) require. The automated
checks skip or exclude these cases, each marked in its spec:

- In the normal light theme, muted and secondary text, such as row metadata,
  settings descriptions, and placeholders, reads at about 2.8 to 3.3:1 instead
  of 4.5:1. axe's `color-contrast` rule is excluded in the light theme.
- In the light theme, with or without high contrast, amber marks such as the
  dashboard's unclean count and the find overview ticks read at about 2.9:1.
- Sidebar rows paint agent and machine tags in their identity colors, which can
  fall below 4.5:1 in every theme.
- Transcript role labels paint in the role color itself, so a custom role color
  can read below 4.5:1.
- Usage treemap tiles keep the fork's series fills, and some tile labels read
  at about 2 to 4.2:1.
- The sidebar row's star button (20px) and tree toggle (16px wide) are smaller
  than 24px. The row's context menu offers neither, so WCAG 2.5.8's
  equivalent-control exception does not apply. The toggle is reachable from the
  keyboard, and `s` stars the open session.
- The session header's actions button is 22px and sits next to the 22px find
  button, below the 24px target size.
- Usage attribution rows keep the fork's dense padding and are under 24px tall.

Known kit-ui gaps and their removal conditions are tracked in
[DESIGN.md](DESIGN.md#known-kit-ui-gaps-tracked-upstream).
