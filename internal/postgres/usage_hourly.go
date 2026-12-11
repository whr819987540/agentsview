package postgres

import (
	"context"
	"fmt"
	"time"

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
	loc := f.Location()
	if _, _, _, err := db.HourlyUsageWindow(f.From, f.To, loc); err != nil {
		return db.HourlyUsageResult{}, err
	}
	slot := db.UsageSlot(f, true)
	version := s.directUsageVersion(ctx, slot)
	if version == "" {
		return s.readDirectHourlyUsage(ctx, f)
	}
	res, err := s.runtimeState().hourlyUsage.Do(
		ctx, slot, version,
		func(ctx context.Context) (db.HourlyUsageResult, error) {
			s.forgetPricingLoad()
			return s.readDirectHourlyUsage(ctx, f)
		},
	)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	return res.Clone(), nil
}

func (s *Store) readDirectHourlyUsage(
	ctx context.Context, f db.UsageFilter,
) (db.HourlyUsageResult, error) {
	loc := f.Location()
	rangeStart, rangeEnd, _, err := db.HourlyUsageWindow(f.From, f.To, loc)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}

	pricing, err := s.loadPricingMap(ctx)
	if err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("loading pg pricing: %w", err)
	}
	rateResolver := export.NewPricingResolver(pricing)

	pb := &paramBuilder{}
	query := pgDailyUsageRowQuery(pb, f, pgHasTable(ctx, s.pg, "cursor_usage_events"), s.sessionDialect())
	query += ` ORDER BY u.ts ASC, u.session_id ASC,
		COALESCE(u.message_ordinal, -1) ASC`

	rows, err := s.pg.QueryContext(ctx, query, pb.args...)
	if err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("querying hourly usage: %w", err)
	}
	defer rows.Close()

	accum := make(map[db.HourlyUsageBucketKey]*db.HourlyUsageBucket)
	sessionCosts := make(map[string]db.HourlyUsageSessionCost)
	useAuthoritativeCost := !f.HasModelFilter()
	seen := make(map[activity.UsageDedupToken]struct{})
	projectLabels := make(map[string]struct{})
	var totalSavings money.Money

	for rows.Next() {
		r, scanErr := scanPGDailyUsageRowWithMachine(rows, f.Breakdowns)
		if scanErr != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("scanning hourly usage row: %w", scanErr)
		}
		if !r.ts.Valid {
			continue
		}
		hourKey, ok := db.HourlyBucketForTime(r.ts.Time, rangeStart, rangeEnd)
		if !ok {
			continue
		}
		if !activity.KeepSessionUsageRow(seen, r.UsageIdentity()) {
			continue
		}

		if r.project != "" {
			projectLabels[r.project] = struct{}{}
		}

		inputTok, outputTok, cacheCrTok, cacheRdTok, cost, savings, priceErr := pgDailyUsageAmounts(r, rateResolver)
		if priceErr != nil {
			return db.HourlyUsageResult{}, priceErr
		}
		totalSavings, priceErr = money.Add(totalSavings, savings)
		if priceErr != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("summing pg hourly usage cache savings: %w", priceErr)
		}

		key := db.HourlyUsageBucketKey{
			Hour:       hourKey,
			Project:    r.project,
			Agent:      r.agent,
			Machine:    r.machine,
			Model:      r.model,
			ProviderID: r.providerID,
		}
		b := accum[key]
		if b == nil {
			b = &db.HourlyUsageBucket{}
			accum[key] = b
		}
		b.InputTokens += inputTok
		b.OutputTokens += outputTok
		b.CacheCreationTokens += cacheCrTok
		b.CacheReadTokens += cacheRdTok

		sc := sessionCosts[r.sessionID]
		if sc.Estimated == nil {
			sc.Estimated = make(map[db.HourlyUsageBucketKey]money.Money)
		}
		sc.Estimated[key], priceErr = money.Add(sc.Estimated[key], cost)
		if priceErr != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("summing pg hourly usage session cost: %w", priceErr)
		}
		if useAuthoritativeCost && r.costSource == db.CopilotReportedCostSource && r.cost.Valid {
			v := money.Money{Microdollars: r.cost.Int64}
			sc.Authoritative = &v
			rateResolver.RecordUnattributedReported()
		}
		sessionCosts[r.sessionID] = sc
	}
	if err := rows.Err(); err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("iterating hourly usage rows: %w", err)
	}

	if err := db.AllocateHourlyUsageSessionCosts(ctx, sessionCosts, accum); err != nil {
		return db.HourlyUsageResult{}, err
	}
	hourly, totals, err := db.BuildHourlyUsageEntries(accum, f.Breakdowns, totalSavings)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}

	projects, err := s.BuildProjectIdentityMap(ctx, db.SortedKeys(projectLabels))
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	tzName := f.Timezone
	if tzName == "" {
		tzName = loc.String()
	}
	result := db.HourlyUsageResult{
		From:     f.From,
		To:       f.To,
		Timezone: tzName,
		Start:    rangeStart.UTC().Format(time.RFC3339),
		End:      rangeEnd.UTC().Format(time.RFC3339),
		Projects: export.ProjectMapForWire(projects),
		Hourly:   hourly,
		Totals:   totals,
	}
	db.SanitizeHourlyUsageProjectLabelsWithCatalog(&result, projects)
	return result, nil
}
