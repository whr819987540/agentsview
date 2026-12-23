<script lang="ts">
  import LoadError from "../shared/LoadError.svelte";
  import { Card } from "@kenn-io/kit-ui";
  import { usage } from "../../stores/usage.svelte.js";
  import { m } from "../../i18n/index.js";
  import { formatCount } from "../../utils/format.js";
  import { ZERO_MONEY, compareMoney, divideMoney, formatMoney } from "../../money.js";
  import {
    ALL_TOKEN_TYPES,
    sumSelectedTokens,
  } from "../../stores/usageTokenTypes.js";

  // Token totals keep the fork's compact form ("7.9B", "343.1M"), floored to
  // one decimal; plain counts use formatCount.
  function fmtTokens(v: number): string {
    if (v >= 1_000_000_000) {
      const g = Math.floor(v / 100_000_000) / 10;
      return `${g}B`;
    }
    if (v >= 1_000_000) {
      const m = Math.floor(v / 100_000) / 10;
      return `${m}M`;
    }
    if (v >= 1_000) {
      const k = Math.floor(v / 100) / 10;
      return `${k}K`;
    }
    return String(v);
  }

  function fmtPct(v: number): string {
    return `${(v * 100).toFixed(1)}%`;
  }

  const isTokenMode = $derived(usage.mode === "token");

  const inputTokens = $derived(
    usage.summary?.totals.inputTokens ?? 0,
  );

  const outputTokens = $derived(
    usage.summary?.totals.outputTokens ?? 0,
  );

  const cacheCreationTokens = $derived(
    usage.summary?.totals.cacheCreationTokens ?? 0,
  );

  const cacheReadTokens = $derived(
    usage.summary?.totals.cacheReadTokens ?? 0,
  );

  // Everything the model read: uncached input plus cache writes and reads.
  const totalInputTokens = $derived(
    inputTokens + cacheCreationTokens + cacheReadTokens,
  );

  const totalTokens = $derived(
    usage.summary
      ? sumSelectedTokens(
          usage.summary.totals,
          usage.selectedTokenTypes,
        )
      : 0,
  );

  // "cached" here means input tokens that were actually
  // served from cache, i.e. cacheReadTokens. Cache-creation
  // tokens are cache writes — fresh input paying the
  // cache-write surcharge rather than being replayed from
  // cache — so folding them in would overstate cache usage
  // on workloads that only warm the cache.
  const cachedTokens = $derived(
    usage.summary?.totals.cacheReadTokens ?? 0,
  );

  const dailyBurnCost = $derived.by(() => {
    const s = usage.summary;
    if (!s || !s.daily || s.daily.length === 0) return ZERO_MONEY;
    return divideMoney(s.totals.totalCost, s.daily.length);
  });

  const dailyBurnTokens = $derived.by(() => {
    const daily = usage.summary?.daily;
    if (!daily || daily.length === 0) return 0;
    return daily.reduce(
      (total, day) =>
        total + breakdownTokens(day),
      0,
    ) / daily.length;
  });

  const peakCost = $derived.by(() => {
    const s = usage.summary;
    if (!s || !s.daily || s.daily.length === 0) {
      return { date: "", cost: ZERO_MONEY };
    }
    let best = s.daily[0]!;
    for (const d of s.daily) {
      if (compareMoney(d.totalCost, best.totalCost) > 0) best = d;
    }
    return { date: best.date, cost: best.totalCost };
  });

  const peakTokens = $derived.by(() => {
    const daily = usage.summary?.daily;
    if (!daily || daily.length === 0) {
      return { date: "", value: 0 };
    }
    let best = daily[0]!;
    let bestTokens = breakdownTokens(best);
    for (const day of daily) {
      const tokens = breakdownTokens(day);
      if (tokens > bestTokens) {
        best = day;
        bestTokens = tokens;
      }
    }
    return { date: best.date, value: bestTokens };
  });

  function breakdownTokens(day: {
    inputTokens: number;
    outputTokens: number;
    cacheCreationTokens: number;
    cacheReadTokens: number;
  }): number {
    return sumSelectedTokens(day, usage.selectedTokenTypes);
  }

  function selectedTokenLabel(): string {
    if (usage.selectedTokenTypes.length === ALL_TOKEN_TYPES.length) {
      return m.usage_summary_total_tokens();
    }
    if (usage.selectedTokenTypes.length !== 1) {
      return m.usage_selected_tokens();
    }
    switch (usage.selectedTokenTypes[0]) {
      case "input":
        return m.usage_uncached_input();
      case "cache_write":
        return m.usage_cache_writes();
      case "cache_read":
        return m.usage_cache_reads();
      case "output":
        return m.analytics_metric_output_tokens();
    }
    return m.usage_selected_tokens();
  }

  const activeDays = $derived.by(() => {
    const daily = usage.summary?.daily;
    if (!daily) return 0;
    return daily.filter((day) =>
      isTokenMode
        ? breakdownTokens(day) > 0
        : day.totalCost.microdollars > 0
    ).length;
  });

  const vsPrior = $derived.by(() => {
    const summary = usage.summary;
    const c = summary?.comparison;
    if (!summary || !c) return null;
    const current = summary.totals.totalCost.microdollars;
    const prior = c.priorTotalCost.microdollars;
    const deltaPct = prior > 0 ? (current - prior) / prior : 0;
    const sign = deltaPct >= 0 ? "+" : "";
    return m.usage_summary_vs_prior({
      value: `${sign}${(deltaPct * 100).toFixed(0)}%`,
    });
  });

  // Saved totals stay readable beside the error when the exact refresh fails.
  const hideValues = $derived(!!usage.errors.summary && !usage.catchingUp);

  function fmtCredits(v: number): string {
    return String(v.toFixed(0));
  }

  function hiddenNote() {
    const cost = usage.hiddenCost;
    if (!cost) return undefined;
    const value = formatMoney(cost, { exactCents: true });
    const { automated, oneShot } = usage.hiddenKinds;
    const both = automated && oneShot;
    const kind = both ? "both" : automated ? "automated" : "oneShot";
    return usage.hiddenCounted
      ? {
          prefix: m.usage_hidden_counted({ value }),
          action: m.usage_hidden_hide(),
          title: {
            both: m.usage_hidden_hide_title_both(),
            automated: m.usage_hidden_hide_title_automated(),
            oneShot: m.usage_hidden_hide_title_one_shot(),
          }[kind],
          onAction: () => usage.hideHiddenSessions(),
        }
      : {
          action: m.usage_hidden_cost({ value }),
          title: {
            both: m.usage_hidden_title_both(),
            automated: m.usage_hidden_title_automated(),
            oneShot: m.usage_hidden_title_one_shot(),
          }[kind],
          onAction: () => usage.countHiddenSessions(),
        };
  }

  interface Card {
    label: () => string;
    value: () => string;
    sub?: () => string;
    featured?: boolean;
    /** A muted line under the sublabel, with an action link. */
    note?: () => { prefix?: string; action: string; title: string; onAction: () => void } | undefined;
  }

  const cards = $derived.by(() => {
    if (isTokenMode) {
      return [
        {
          label: selectedTokenLabel,
          value: () => fmtTokens(totalTokens),
          featured: true,
        },
        {
          label: () => m.usage_summary_total_input(),
          value: () => fmtTokens(totalInputTokens),
        },
        {
          label: () => m.usage_uncached_input(),
          value: () => fmtTokens(inputTokens),
          sub: () =>
            cachedTokens > 0
              ? m.usage_summary_cached_tokens({
                  value: `+${fmtTokens(cachedTokens)}`,
                })
              : "",
        },
        {
          label: () => m.analytics_metric_output_tokens(),
          value: () => fmtTokens(outputTokens),
        },
        {
          label: () => m.usage_summary_daily_burn_tokens(),
          value: () => fmtTokens(dailyBurnTokens),
          sub: () => m.usage_summary_avg_day(),
        },
        {
          label: () => m.usage_summary_peak_day_tokens(),
          value: () => fmtTokens(peakTokens.value),
          sub: () => peakTokens.date,
        },
        {
          label: () => m.usage_summary_cache_hit(),
          value: () => fmtPct(usage.summary?.cacheStats.hitRate ?? 0),
        },
        {
          label: () => m.analytics_summary_projects(),
          value: () =>
            formatCount(usage.summary?.projectTotals.length ?? 0),
        },
        {
          label: () => m.usage_models(),
          value: () => formatCount(usage.summary?.modelTotals.length ?? 0),
        },
        {
          label: () => m.analytics_summary_active_days(),
          value: () => formatCount(activeDays),
        },
      ] satisfies Card[];
    }

    const baseCards: Card[] = [
      {
        label: () => m.usage_summary_total_cost(),
        value: () => formatMoney(usage.summary?.totals.totalCost ?? ZERO_MONEY),
        sub: () => vsPrior ?? "",
        note: hiddenNote,
        featured: true,
      },
      ...(usage.colorSummary?.totals.copilotAICredits
        ? [
            {
              label: () => m.usage_summary_copilot_ai_credits(),
              value: () => fmtCredits(usage.summary?.totals.copilotAICredits ?? 0),
            },
          ]
        : []),
      {
        label: () => m.usage_summary_total_input(),
        value: () => fmtTokens(totalInputTokens),
      },
      {
        label: () => m.usage_uncached_input(),
        value: () => fmtTokens(inputTokens),
        sub: () =>
          cachedTokens > 0
            ? m.usage_summary_cached_tokens({
                value: `+${fmtTokens(cachedTokens)}`,
              })
            : "",
      },
      {
        label: () => m.analytics_metric_output_tokens(),
        value: () => fmtTokens(outputTokens),
      },
      {
        label: () => m.usage_summary_daily_burn(),
        value: () => formatMoney(dailyBurnCost),
        sub: () => m.usage_summary_avg_day(),
      },
      {
        label: () => m.usage_summary_peak_day(),
        value: () => formatMoney(peakCost.cost),
        sub: () => peakCost.date,
      },
      {
        label: () => m.usage_summary_cache_hit(),
        value: () =>
          fmtPct(usage.summary?.cacheStats.hitRate ?? 0),
      },
      {
        label: () => m.analytics_summary_projects(),
        value: () =>
          formatCount(usage.summary?.projectTotals.length ?? 0),
      },
      {
        label: () => m.usage_models(),
        value: () =>
          formatCount(usage.summary?.modelTotals.length ?? 0),
      },
      {
        label: () => m.analytics_summary_active_days(),
        value: () => formatCount(activeDays),
      },
    ];
    return baseCards;
  });
</script>

<div class="summary-cards">
  {#each cards as card}
    <Card
      level="default"
      padding="none"
      class={card.featured ? "card featured" : "card"}
    >
      {#if hideValues}
        <span class="card-value error">--</span>
        <span class="card-label">{card.label()}</span>
      {:else}
        <span class="card-value">{card.value()}</span>
        <span class="card-label">{card.label()}</span>
        {#if card.sub}
          {@const subtext = card.sub()}
          {#if subtext}
            <span class="card-sub">{subtext}</span>
          {/if}
        {/if}
        {@const note = card.note?.()}
        {#if note}
          <span class="card-note">
            {#if note.prefix}{note.prefix}{" "}<span class="card-note-tail">· <button type="button" class="card-note-action" title={note.title} onclick={note.onAction}>{note.action}</button></span>{:else}<button type="button" class="card-note-action" title={note.title} onclick={note.onAction}>{note.action}</button>{/if}
          </span>
        {/if}
      {/if}
    </Card>
  {/each}
</div>

{#if usage.errors.summary}
  <LoadError
    message={usage.errors.summary}
    label={hideValues ? undefined : m.usage_summary_refresh_failed()}
    onRetry={() => void usage.fetchAll({ preserveTimeRange: true })}
    telemetry="analytics"
  />
{/if}

<style>
  .summary-cards {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }

  .summary-cards :global(.card) {
    flex: 1;
    min-width: 120px;
    min-height: 90px;
    padding: 12px;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .summary-cards :global(.card > .kit-card__body) {
    display: contents;
  }

  .summary-cards :global(.card.featured) {
    border-width: 2px;
    border-color: var(--accent-blue);
  }

  .card-value {
    font-size: 20px;
    font-weight: 600;
    color: var(--text-primary);
    line-height: 1.2;
  }

  .card-value.error {
    color: var(--text-muted);
  }

  .card-label {
    font-size: 11px;
    color: var(--text-muted);
    font-weight: 500;
  }

  .card-sub {
    font-size: 10px;
    color: var(--text-muted);
    margin-top: 2px;
  }

  .card-note {
    min-width: 0;
    font-size: 10px;
    color: var(--text-muted);
  }

  /* The separator stays with its action when the line wraps. */
  .card-note-tail {
    white-space: nowrap;
  }

  .card-note-action {
    padding: 0;
    border: 0;
    border-bottom: 1px dotted var(--text-muted);
    background: none;
    color: var(--text-secondary);
    font: inherit;
    cursor: pointer;
  }

  .card-note-action:hover {
    color: var(--accent-blue, var(--text-primary));
  }
</style>
