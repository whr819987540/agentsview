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
	loc := f.Location()
	if _, _, _, err := db.HourlyUsageWindow(f.From, f.To, loc); err != nil {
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
	loc := f.Location()
	rangeStart, rangeEnd, _, err := db.HourlyUsageWindow(f.From, f.To, loc)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}
	totalHours := int64(rangeEnd.Sub(rangeStart) / time.Hour)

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

	query, args, err := s.hourlyUsageGroupSQL(
		ctx, state, f, catalog.digest, customModels, rangeStart, rangeEnd,
	)
	if err != nil {
		return db.HourlyUsageResult{}, err
	}

	accum := make(map[db.HourlyUsageBucketKey]*db.HourlyUsageBucket)
	sessionCosts := make(map[string]db.HourlyUsageSessionCost)
	useAuthoritativeCost := !f.HasModelFilter()
	projectLabels := make(map[string]struct{})
	var totalSavings money.Money

	rows, err := s.queryContext(readCtx, query, args...)
	if err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("querying clickhouse hourly usage aggregates: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var r chDailyUsageGroupRow
		var hourIdx int64
		var explicitKey string
		var ts, pricingTS any
		if err := rows.Scan(
			&r.SessionID, &hourIdx, &r.Project, &r.Agent, &r.Machine, &r.Model,
			&r.ProviderID,
			&explicitKey, &r.Kind, &r.ContextID, &r.BandAbove, &r.Events,
			&r.InputTok, &r.OutputTok, &r.CacheCr, &r.CacheRd,
			&r.TokenCost, &r.Savings,
			&r.ExplicitCost, &r.BillableWebSearch,
			&r.PriceError, &r.Overflow,
			&r.PriceModel, &r.Source, &r.MessageOrdinal, &ts, &pricingTS,
			&r.CacheCr1h,
			&r.BillableInput, &r.BillableOutput, &r.BillableReason,
			&r.BillableCacheCr, &r.BillableCacheCr1h, &r.BillableCacheRd,
			&r.ReportedCostRows,
			&r.AuthoritativeCost, &r.AuthoritativeCostRows,
			&r.RecordedCost,
		); err != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("scanning clickhouse hourly usage aggregate: %w", err)
		}
		if hourIdx < 0 || hourIdx >= totalHours {
			continue
		}
		r.Explicit = explicitKey != ""
		r.TS = formatDBTime(ts)
		r.PricingTS = formatDBTime(pricingTS)
		hourKey := rangeStart.Add(time.Duration(hourIdx) * time.Hour).UTC().Format(time.RFC3339)

		if r.Project != "" {
			projectLabels[r.Project] = struct{}{}
		}
		cost, savings, priceErr := chUsageGroupCost(r, priceContexts, catalog.digest, rateResolver)
		if priceErr != nil {
			return db.HourlyUsageResult{}, priceErr
		}
		totalSavings, priceErr = money.Add(totalSavings, savings)
		if priceErr != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("summing clickhouse hourly cache savings: %w", priceErr)
		}

		key := db.HourlyUsageBucketKey{
			Hour:       hourKey,
			Project:    r.Project,
			Agent:      r.Agent,
			Machine:    r.Machine,
			Model:      r.Model,
			ProviderID: r.ProviderID,
		}
		b := accum[key]
		if b == nil {
			b = &db.HourlyUsageBucket{}
			accum[key] = b
		}
		b.InputTokens += r.InputTok
		b.OutputTokens += r.OutputTok
		b.CacheCreationTokens += r.CacheCr
		b.CacheReadTokens += r.CacheRd

		sc := sessionCosts[r.SessionID]
		if sc.Estimated == nil {
			sc.Estimated = make(map[db.HourlyUsageBucketKey]money.Money)
		}
		sc.Estimated[key], priceErr = money.Add(sc.Estimated[key], cost)
		if priceErr != nil {
			return db.HourlyUsageResult{}, fmt.Errorf("summing clickhouse hourly usage: %w", priceErr)
		}
		if useAuthoritativeCost && r.AuthoritativeCostRows > 0 {
			v := money.Money{Microdollars: r.AuthoritativeCost}
			sc.Authoritative = &v
			rateResolver.RecordUnattributedReported()
		}
		sessionCosts[r.SessionID] = sc
	}
	if err := rows.Err(); err != nil {
		return db.HourlyUsageResult{}, fmt.Errorf("iterating clickhouse hourly usage aggregates: %w", err)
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
		if !errors.Is(err, errNotImplemented) {
			return db.HourlyUsageResult{}, err
		}
		projects = map[string]export.ProjectMapEntry{}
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

func (s *Store) hourlyUsageGroupSQL(
	ctx context.Context, state preparedUsageState, f db.UsageFilter,
	pricingDigest string, customModels [][2]string,
	rangeStart, rangeEnd time.Time,
) (string, []any, error) {
	source, err := s.dailyUsageCTE(ctx, state, f, nil)
	if err != nil {
		return "", nil, err
	}
	cte, args := source.cte, source.args
	machineSelect := "''"
	if f.Breakdowns {
		machineSelect = "machine"
	}
	customPred, customArgs := chUsageCustomPred(customModels)
	pricedSQL, pricedArgs := chUsagePricedCTE(source, pricingDigest)
	args = append(args, pricedArgs...)
	args = append(args, customArgs...)

	startMicros := rangeStart.UnixMicro()
	endMicros := rangeEnd.UnixMicro()
	args = append(args, startMicros, chHourlyMicros, startMicros, endMicros)

	query := cte + pricedSQL + chUsageClassifiedCTE(machineSelect, customPred) + `
		SELECT session_id,
			toInt64(intDiv(toUnixTimestamp64Micro(assumeNotNull(ts)) - toInt64(?), toInt64(?))) AS local_hour_idx,
			project, agent, group_machine, model, provider_id,
			` + chUsageGroupKeySelect + `,
			toInt64(count()) AS events,
			sum(input_tokens_norm), sum(output_tokens_norm),
			sum(cache_create_norm), sum(cache_read_norm),
			toInt64(sum(toInt128(p_token_cost))), toInt64(sum(toInt128(p_savings))),
			toInt64(sum(toInt128(explicit_cost))), sum(billable_web_search_requests),
			` + chUsageGroupPriceErrorSQL + `,
			arrayExists(total -> total < toInt128('-9223372036854775808')
				OR total > toInt128('9223372036854775807'),
				[sum(toInt128(p_token_cost)), sum(toInt128(p_savings)), sum(toInt128(explicit_cost))]),
			any(price_model) AS row_price_model, any(source) AS row_source,
			any(message_ordinal) AS row_message_ordinal,
			any(ts) AS row_ts, any(pricing_ts),
			any(cache_create_1h_norm),
			any(billable_input_tokens), any(billable_output_tokens),
			any(billable_reasoning_tokens), any(billable_cache_creation_tokens),
			any(billable_cache_creation_1h_tokens), any(billable_cache_read_tokens),
			toInt64(any(reported_cost_rows)),
			any(authoritative_cost), toInt64(any(authoritative_cost_rows)),
			any(recorded_cost_microdollars)
		FROM usage_classified
		WHERE ts IS NOT NULL
			AND toUnixTimestamp64Micro(assumeNotNull(ts)) >= toInt64(?)
			AND toUnixTimestamp64Micro(assumeNotNull(ts)) < toInt64(?)
		GROUP BY session_id, local_hour_idx, project, agent, group_machine, model, provider_id,
			explicit_key, group_kind, group_context, group_band
		ORDER BY session_id ASC, local_hour_idx ASC, row_ts ASC,
			COALESCE(row_message_ordinal, -1) ASC, row_source ASC,
			any(usage_dedup_key) ASC, model ASC, row_price_model ASC`
	return query, args, nil
}
