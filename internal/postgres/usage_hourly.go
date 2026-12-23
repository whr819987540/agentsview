package postgres

import (
	"context"
	"fmt"

	"go.kenn.io/agentsview/internal/activity"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/export"
	"go.kenn.io/agentsview/internal/money"
)

// GetHourlyUsage returns token usage and cost aggregated into 1-hour buckets
// for the requested bounded date range.
func (s *Store) GetHourlyUsage(
	ctx context.Context, f db.UsageFilter,
) (db.HourlyUsageResult, error) {
	if err := s.checkUsageCountersReady(); err != nil {
		return db.HourlyUsageResult{}, err
	}
	if _, _, _, err := db.HourlyUsageWindow(f.From, f.To, f.Location()); err != nil {
		return db.HourlyUsageResult{}, err
	}
	slot := db.UsageSlot(f, true)
	load := s.readHourlyUsage
	var version string
	if s.deferUsage(ctx, f) {
		defer s.usageCache.HoldWarm()()
		load = s.readDirectHourlyUsage
		version = s.directUsageVersion(ctx, slot)
	} else if version = s.keptUsageVersion(ctx, slot); version == standbyUsageMarker {
		// A standby has no version that names its rows, so read them each time.
		version = ""
	}
	if version == "" {
		return load(ctx, f)
	}
	result, err := s.runtimeState().hourlyUsage.Do(
		ctx, slot, version,
		func(ctx context.Context) (db.HourlyUsageResult, error) {
			s.forgetPricingLoad()
			return load(ctx, f)
		},
	)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	return result.Clone(), nil
}

func (s *Store) readHourlyUsage(
	ctx context.Context, f db.UsageFilter,
) (db.HourlyUsageResult, error) {
	cached, release, handled, err := cachedUsage(ctx, s.usageCache, func(cache *db.UsageCacheReader) (db.HourlyUsageResult, error) {
		return cache.GetHourlyUsage(ctx, f)
	})
	if handled {
		return cached, err
	}
	defer release()
	return s.readDirectHourlyUsage(ctx, f)
}

func (s *Store) readDirectHourlyUsage(
	ctx context.Context, f db.UsageFilter,
) (db.HourlyUsageResult, error) {
	builder, err := db.NewHourlyUsageBuilder(f)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	pricing, err := s.loadPricingMap(ctx)
	if err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("loading pg pricing: %w", err)
	}
	rateResolver := export.NewPricingResolver(pricing)
	// Hourly usage has no branch breakdown, whose extra column the scan below
	// does not read.
	qf := f
	qf.BranchBreakdowns = false

	pb := &paramBuilder{}
	query := pgDailyUsageRowQuery(pb, qf, pgHasTable(ctx, s.pg, "cursor_usage_events"), s.sessionDialect())
	query += ` ORDER BY u.ts ASC, u.session_id ASC,
		COALESCE(u.message_ordinal, -1) ASC`

	rows, err := s.pg.QueryContext(ctx, query, pb.args...)
	if err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("querying hourly usage: %w", err)
	}
	defer rows.Close()

	seen := make(map[activity.UsageDedupToken]struct{})
	for rows.Next() {
		r, err := scanPGDailyUsageRowWithMachine(rows, qf.Breakdowns)
		if err != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("scanning hourly usage row: %w", err)
		}
		if !r.ts.Valid || !builder.Contains(r.ts.Time) {
			continue
		}
		if !activity.KeepSessionUsageRow(seen, r.UsageIdentity()) {
			continue
		}
		inputTok, outputTok, cacheCrTok, cacheRdTok, cost, savings, err := pgDailyUsageAmounts(r, rateResolver)
		if err != nil {
			return db.HourlyUsageResult{}, err
		}
		row := db.HourlyUsageRow{
			SessionID: r.sessionID, Project: r.project, Agent: r.agent, Machine: r.machine,
			Model: r.model, ProviderID: r.providerID, Time: r.ts.Time,
			InputTokens: inputTok, OutputTokens: outputTok,
			CacheCreationTokens: cacheCrTok, CacheReadTokens: cacheRdTok,
			Cost: cost, Savings: savings,
		}
		if r.costSource == db.CopilotReportedCostSource && r.cost.Valid {
			row.Authoritative = &money.Money{Microdollars: r.cost.Int64}
		}
		if err := builder.Add(row); err != nil {
			return db.HourlyUsageResult{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("iterating hourly usage rows: %w", err)
	}
	if err := rows.Close(); err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("closing hourly usage rows: %w", err)
	}
	return builder.Build(ctx, rateResolver, s.BuildProjectIdentityMap)
}
