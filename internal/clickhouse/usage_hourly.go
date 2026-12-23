package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/export"
	"go.kenn.io/agentsview/internal/money"
)

const chHourlyMicros = int64(time.Hour / time.Microsecond)

// GetHourlyUsage returns token usage and cost aggregated into 1-hour buckets
// for the requested bounded date range.
func (s *Store) GetHourlyUsage(
	ctx context.Context, f db.UsageFilter,
) (db.HourlyUsageResult, error) {
	if err := s.checkUsageBackfillReady(); err != nil {
		return db.HourlyUsageResult{}, err
	}
	if _, _, _, err := db.HourlyUsageWindow(f.From, f.To, f.Location()); err != nil {
		return db.HourlyUsageResult{}, err
	}
	ctx, err := s.withPartsSnapshot(ctx)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	snapshot, err := s.pricingSnapshot(ctx)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	return retryUsagePriceContexts(snapshot, func(snapshot *pricingSnapshot) (db.HourlyUsageResult, error) {
		return s.hourlyUsageForCatalog(ctx, f, snapshot)
	})
}

func (s *Store) hourlyUsageForCatalog(
	ctx context.Context, f db.UsageFilter, snapshot *pricingSnapshot,
) (db.HourlyUsageResult, error) {
	builder, err := db.NewHourlyUsageBuilder(f)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	catalog := snapshot.catalog
	rateResolver, priceContexts, customModels, err := s.usagePricingForCatalog(ctx, snapshot)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	state, err := s.preparedUsageState(ctx)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	readCtx, err := withUsageDeltaTables(ctx, state)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	// Hourly usage has no branch breakdown or pairwise evidence.
	qf := f
	qf.BranchBreakdowns, qf.PairwiseSides = false, false
	start, end := builder.Window()
	query, args, err := s.hourlyUsageGroupSQL(ctx, state, qf, catalog.digest, customModels, start, end)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	if err := s.scanDailyUsageGroups(readCtx, query, args, false, func(r chDailyUsageGroupRow) error {
		ts, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			return fmt.Errorf("parsing clickhouse hourly usage timestamp %q: %w", r.TS, err)
		}
		cost, savings, err := chUsageGroupCost(r, priceContexts, catalog.digest, rateResolver)
		if err != nil {
			return err
		}
		row := db.HourlyUsageRow{
			SessionID: r.SessionID, Project: r.Project, Agent: r.Agent, Machine: r.Machine,
			Model: r.Model, ProviderID: r.ProviderID, Time: ts,
			InputTokens: r.InputTok, OutputTokens: r.OutputTok,
			CacheCreationTokens: r.CacheCr, CacheReadTokens: r.CacheRd,
			Cost: cost, Savings: savings,
		}
		if r.AuthoritativeCostRows > 0 {
			row.Authoritative = &money.Money{Microdollars: r.AuthoritativeCost}
		}
		return builder.Add(row)
	}); err != nil {
		return db.HourlyUsageResult{}, err
	}
	return builder.Build(ctx, rateResolver, func(ctx context.Context, labels []string) (map[string]export.ProjectMapEntry, error) {
		projects, err := s.BuildProjectIdentityMap(ctx, labels)
		if errors.Is(err, errNotImplemented) {
			return map[string]export.ProjectMapEntry{}, nil
		}
		return projects, err
	})
}

// hourlyUsageGroupSQL renders the daily usage group query with groups split at
// the hour boundaries db.HourlyBucketForTime uses. Groups stay split by local
// date too, so any row's timestamp gives a group both its bucket and its day.
func (s *Store) hourlyUsageGroupSQL(
	ctx context.Context, state preparedUsageState, f db.UsageFilter,
	pricingDigest string, customModels [][2]string,
	start, end time.Time,
) (string, []any, error) {
	source, err := s.dailyUsageCTE(ctx, state, f, nil)
	if err != nil {
		return "", nil, err
	}
	machineSelect := "''"
	if f.Breakdowns {
		machineSelect = "machine"
	}
	customPred, customArgs := chUsageCustomPred(customModels)
	pricedSQL, pricedArgs := chUsagePricedCTE(source, pricingDigest)
	args := append(append(source.args, pricedArgs...), customArgs...)
	startMicros := start.UnixMicro()
	args = append(args, startMicros, end.UnixMicro(), startMicros, chHourlyMicros)
	query := source.cte + pricedSQL + chUsageClassifiedCTE(machineSelect, customPred) + chUsageGroupSelectCols + `
		FROM usage_classified
		WHERE ts IS NOT NULL
			AND toUnixTimestamp64Micro(assumeNotNull(ts)) >= toInt64(?)
			AND toUnixTimestamp64Micro(assumeNotNull(ts)) < toInt64(?)
		GROUP BY session_id, local_date,
			intDiv(toUnixTimestamp64Micro(assumeNotNull(ts)) - toInt64(?), toInt64(?)),
			project, agent, group_machine, model, provider_id,
			explicit_key, group_kind, group_context, group_band
		` + chUsageGroupOrder(false, "any(usage_dedup_key)")
	return query, args, nil
}
