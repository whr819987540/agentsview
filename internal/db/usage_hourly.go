package db

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"go.kenn.io/agentsview/internal/activity"
	"go.kenn.io/agentsview/internal/export"
	"go.kenn.io/agentsview/internal/money"
)

// MaxHourlyUsageDays is the maximum inclusive calendar-day span served by
// hourly usage queries.
const MaxHourlyUsageDays = 31

// HourlyUsageEntry holds token counts and cost for one local hour bucket.
// Hour is the UTC RFC3339 instant at the start of the bucket.
type HourlyUsageEntry struct {
	Hour                string             `json:"hour"`
	InputTokens         int                `json:"inputTokens"`
	OutputTokens        int                `json:"outputTokens"`
	CacheCreationTokens int                `json:"cacheCreationTokens"`
	CacheReadTokens     int                `json:"cacheReadTokens"`
	TotalCost           money.Money        `json:"totalCost"`
	ModelsUsed          []string           `json:"modelsUsed"`
	ModelBreakdowns     []ModelBreakdown   `json:"modelBreakdowns"`
	ProjectBreakdowns   []ProjectBreakdown `json:"projectBreakdowns"`
	AgentBreakdowns     []AgentBreakdown   `json:"agentBreakdowns"`
	MachineBreakdowns   []MachineBreakdown `json:"machineBreakdowns"`
}

func (e HourlyUsageEntry) MarshalJSON() ([]byte, error) {
	type alias HourlyUsageEntry
	out := alias(e)
	if out.ModelsUsed == nil {
		out.ModelsUsed = []string{}
	}
	if out.ModelBreakdowns == nil {
		out.ModelBreakdowns = []ModelBreakdown{}
	}
	if out.ProjectBreakdowns == nil {
		out.ProjectBreakdowns = []ProjectBreakdown{}
	}
	if out.AgentBreakdowns == nil {
		out.AgentBreakdowns = []AgentBreakdown{}
	}
	if out.MachineBreakdowns == nil {
		out.MachineBreakdowns = []MachineBreakdown{}
	}
	return json.Marshal(out)
}

// HourlyUsageResult wraps hourly usage entries and the resolved UTC window
// boundaries [Start, End) covering the requested local calendar dates [From, To].
type HourlyUsageResult struct {
	From     string                            `json:"from"`
	To       string                            `json:"to"`
	Timezone string                            `json:"timezone"`
	Start    string                            `json:"start"`
	End      string                            `json:"end"`
	Projects map[string]export.ProjectMapEntry `json:"projects"`
	Hourly   []HourlyUsageEntry                `json:"hourly"`
	Totals   UsageTotals                       `json:"totals"`
}

// Clone copies the slices and maps that response builders may mutate.
func (r HourlyUsageResult) Clone() HourlyUsageResult {
	r.Hourly = slices.Clone(r.Hourly)
	for i := range r.Hourly {
		r.Hourly[i].ModelsUsed = slices.Clone(r.Hourly[i].ModelsUsed)
		r.Hourly[i].ModelBreakdowns = slices.Clone(r.Hourly[i].ModelBreakdowns)
		r.Hourly[i].ProjectBreakdowns = slices.Clone(r.Hourly[i].ProjectBreakdowns)
		r.Hourly[i].AgentBreakdowns = slices.Clone(r.Hourly[i].AgentBreakdowns)
		r.Hourly[i].MachineBreakdowns = slices.Clone(r.Hourly[i].MachineBreakdowns)
	}
	r.Projects = maps.Clone(r.Projects)
	return r
}

// SanitizeHourlyUsageProjectLabelsWithCatalog rewrites raw project labels on
// hourly project breakdowns into display labels plus opaque project keys.
func SanitizeHourlyUsageProjectLabelsWithCatalog(
	result *HourlyUsageResult,
	projects map[string]export.ProjectMapEntry,
) {
	for i := range result.Hourly {
		for j := range result.Hourly[i].ProjectBreakdowns {
			raw := result.Hourly[i].ProjectBreakdowns[j].Project
			result.Hourly[i].ProjectBreakdowns[j].ProjectKey = export.ProjectKeyForEntry(projects[raw])
			result.Hourly[i].ProjectBreakdowns[j].Project = export.SafeProjectDisplayLabel(raw)
		}
	}
}

// HourlyUsageWindow resolves the half-open UTC [start, end) window and
// inclusive calendar-day span for local dates [from, to] in loc. The window
// runs from the first instant of from to the first instant of the day after
// to, the day bounds FrictionDayBounds gives and daily usage buckets by, so a
// local midnight that daylight saving time skips moves neither end into a
// neighboring day. The day count comes from the calendar dates alone.
func HourlyUsageWindow(
	from, to string, loc *time.Location,
) (start, end time.Time, days int, err error) {
	if from == "" || to == "" {
		return time.Time{}, time.Time{}, 0, errors.New("hourly usage requires from and to")
	}
	if loc == nil {
		loc = time.UTC
	}
	fromDay, err := time.Parse("2006-01-02", from)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid from date %q: %w", from, err)
	}
	toDay, err := time.Parse("2006-01-02", to)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid to date %q: %w", to, err)
	}
	days = int(toDay.Sub(fromDay)/(24*time.Hour)) + 1
	if days <= 0 {
		return time.Time{}, time.Time{}, 0, errors.New("from must not be after to")
	}
	if days > MaxHourlyUsageDays {
		return time.Time{}, time.Time{}, days, fmt.Errorf("hourly usage supports at most %d days", MaxHourlyUsageDays)
	}
	start = frictionDateStart(fromDay, loc)
	end = frictionDateStart(toDay.AddDate(0, 0, 1), loc)
	return start.UTC(), end.UTC(), days, nil
}

// HourlyBucketForTime maps t into its 1-hour bucket anchored at rangeStart
// within the half-open [rangeStart, rangeEnd) window. Anchoring at rangeStart
// preserves local hour boundaries across DST transitions and fractional-hour
// timezones such as UTC+05:30.
func HourlyBucketForTime(t, rangeStart, rangeEnd time.Time) (string, bool) {
	utc := t.UTC()
	if utc.Before(rangeStart) || !utc.Before(rangeEnd) {
		return "", false
	}
	return rangeStart.Add(utc.Sub(rangeStart).Truncate(time.Hour)).UTC().Format(time.RFC3339), true
}

// HourlyBucketForTimestamp parses ts in loc and maps it into its 1-hour bucket
// within [rangeStart, rangeEnd). Date-only fallback values land at the first
// instant of that local calendar date, matching LocalDate even when daylight
// saving time skips its midnight.
func HourlyBucketForTimestamp(
	ts string, loc *time.Location, rangeStart, rangeEnd time.Time,
) (string, bool) {
	if t, ok := LocalTime(ts, loc); ok {
		return HourlyBucketForTime(t, rangeStart, rangeEnd)
	}
	if len(ts) >= 10 {
		if d, _, err := FrictionDayBounds(ts[:10], loc); err == nil {
			return HourlyBucketForTime(d, rangeStart, rangeEnd)
		}
	}
	return "", false
}

// HourlyUsageBucketKey identifies one breakdown slice for hourly aggregation.
type HourlyUsageBucketKey struct {
	Hour       string
	Project    string
	Agent      string
	Machine    string
	Model      string
	ProviderID string
}

// HourlyUsageBucket holds summed token counters and allocated cost for one key.
type HourlyUsageBucket struct {
	InputTokens         int
	OutputTokens        int
	CacheCreationTokens int
	CacheReadTokens     int
	Cost                money.Money
}

// HourlyUsageSessionCost tracks per-session estimated and authoritative costs
// prior to final allocation across hourly buckets.
type HourlyUsageSessionCost struct {
	Estimated     map[HourlyUsageBucketKey]money.Money
	Authoritative *money.Money
}

// AllocateHourlyUsageSessionCosts distributes each session's authoritative or
// estimated cost across its hourly buckets.
func AllocateHourlyUsageSessionCosts(
	ctx context.Context,
	sessionCosts map[string]HourlyUsageSessionCost,
	accum map[HourlyUsageBucketKey]*HourlyUsageBucket,
) error {
	sessionIDs := make([]string, 0, len(sessionCosts))
	for sessionID := range sessionCosts {
		sessionIDs = append(sessionIDs, sessionID)
	}
	sort.Strings(sessionIDs)
	for _, sessionID := range sessionIDs {
		sc := sessionCosts[sessionID]
		if sc.Authoritative != nil {
			keys := make([]HourlyUsageBucketKey, 0, len(sc.Estimated))
			for key := range sc.Estimated {
				keys = append(keys, key)
			}
			sort.Slice(keys, func(i, j int) bool {
				a, b := keys[i], keys[j]
				if a.Hour != b.Hour {
					return a.Hour < b.Hour
				}
				if a.Project != b.Project {
					return a.Project < b.Project
				}
				if a.Agent != b.Agent {
					return a.Agent < b.Agent
				}
				if a.Machine != b.Machine {
					return a.Machine < b.Machine
				}
				if a.ProviderID != b.ProviderID {
					return a.ProviderID < b.ProviderID
				}
				return a.Model < b.Model
			})
			weights := make([]money.Money, len(keys))
			for i, key := range keys {
				weights[i] = sc.Estimated[key]
			}
			costs, err := export.AllocateCostByWeightContext(ctx, *sc.Authoritative, weights)
			if err != nil {
				return err
			}
			for i, key := range keys {
				b := accum[key]
				if b == nil {
					b = &HourlyUsageBucket{}
					accum[key] = b
				}
				b.Cost, err = money.Add(b.Cost, costs[i])
				if err != nil {
					return fmt.Errorf("summing allocated hourly usage cost: %w", err)
				}
			}
		} else {
			for key, cost := range sc.Estimated {
				b := accum[key]
				if b == nil {
					b = &HourlyUsageBucket{}
					accum[key] = b
				}
				var err error
				b.Cost, err = money.Add(b.Cost, cost)
				if err != nil {
					return fmt.Errorf("summing estimated hourly usage cost: %w", err)
				}
			}
		}
	}
	return nil
}

// BuildHourlyUsageEntries turns accumulated hourly buckets into sorted
// HourlyUsageEntry rows and range totals.
func BuildHourlyUsageEntries(
	accum map[HourlyUsageBucketKey]*HourlyUsageBucket,
	breakdowns bool,
	totalSavings money.Money,
) ([]HourlyUsageEntry, UsageTotals, error) {
	type hourFacts struct {
		models, projects, agents, machines map[string]usageDailyFactsBucket
	}
	hours := make(map[string]*hourFacts)
	for key, bucket := range accum {
		if bucket == nil {
			continue
		}
		fb := usageDailyFactsBucket{
			input:      bucket.InputTokens,
			output:     bucket.OutputTokens,
			cacheWrite: bucket.CacheCreationTokens,
			cacheRead:  bucket.CacheReadTokens,
			cost:       bucket.Cost,
		}
		hour := hours[key.Hour]
		if hour == nil {
			hour = &hourFacts{models: make(map[string]usageDailyFactsBucket)}
			if breakdowns {
				hour.projects = make(map[string]usageDailyFactsBucket)
				hour.agents = make(map[string]usageDailyFactsBucket)
				hour.machines = make(map[string]usageDailyFactsBucket)
			}
			hours[key.Hour] = hour
		}
		var err error
		hour.models[key.Model], err = addUsageDailyFactsBucket(hour.models[key.Model], fb)
		if err != nil {
			return nil, UsageTotals{}, err
		}
		if breakdowns {
			hour.projects[key.Project], err = addUsageDailyFactsBucket(hour.projects[key.Project], fb)
			if err == nil {
				hour.agents[key.Agent], err = addUsageDailyFactsBucket(hour.agents[key.Agent], fb)
			}
			if err == nil {
				hour.machines[key.Machine], err = addUsageDailyFactsBucket(hour.machines[key.Machine], fb)
			}
			if err != nil {
				return nil, UsageTotals{}, err
			}
		}
	}

	hourKeys := make([]string, 0, len(hours))
	for hour := range hours {
		hourKeys = append(hourKeys, hour)
	}
	sort.Strings(hourKeys)

	hourly := make([]HourlyUsageEntry, 0, len(hourKeys))
	var totals UsageTotals
	for _, hourKey := range hourKeys {
		hour := hours[hourKey]
		if hour == nil {
			continue
		}
		entry := HourlyUsageEntry{Hour: hourKey}
		models := sortedUsageDailyBucketNames(hour.models)
		entry.ModelsUsed = append([]string(nil), models...)
		entry.ModelBreakdowns = make([]ModelBreakdown, 0, len(models))
		for _, model := range models {
			bucket := hour.models[model]
			entry.InputTokens += bucket.input
			entry.OutputTokens += bucket.output
			entry.CacheCreationTokens += bucket.cacheWrite
			entry.CacheReadTokens += bucket.cacheRead
			var err error
			entry.TotalCost, err = money.Add(entry.TotalCost, bucket.cost)
			if err != nil {
				return nil, UsageTotals{}, fmt.Errorf("summing hourly entry cost: %w", err)
			}
			entry.ModelBreakdowns = append(entry.ModelBreakdowns, ModelBreakdown{
				ModelName:           model,
				InputTokens:         bucket.input,
				OutputTokens:        bucket.output,
				CacheCreationTokens: bucket.cacheWrite,
				CacheReadTokens:     bucket.cacheRead,
				Cost:                bucket.cost,
			})
		}
		if breakdowns {
			entry.ProjectBreakdowns = usageDailyProjectBreakdowns(hour.projects)
			entry.AgentBreakdowns = usageDailyAgentBreakdowns(hour.agents)
			entry.MachineBreakdowns = usageDailyMachineBreakdowns(hour.machines)
		} else {
			entry.ProjectBreakdowns = []ProjectBreakdown{}
			entry.AgentBreakdowns = []AgentBreakdown{}
			entry.MachineBreakdowns = []MachineBreakdown{}
		}
		var err error
		totals.TotalCost, err = money.Add(totals.TotalCost, entry.TotalCost)
		if err != nil {
			return nil, UsageTotals{}, fmt.Errorf("summing hourly usage total: %w", err)
		}
		totals.InputTokens += entry.InputTokens
		totals.OutputTokens += entry.OutputTokens
		totals.CacheCreationTokens += entry.CacheCreationTokens
		totals.CacheReadTokens += entry.CacheReadTokens
		hourly = append(hourly, entry)
	}
	totals.CacheSavings = totalSavings
	for key, bucket := range accum {
		if bucket == nil {
			continue
		}
		totals.CopilotAICredits += AICreditsFromCost(key.Agent, bucket.Cost)
	}
	return hourly, totals, nil
}

// GetHourlyUsage returns token usage and cost aggregated into 1-hour buckets
// for the requested bounded date range.
func (db *DB) GetHourlyUsage(
	ctx context.Context, f UsageFilter,
) (HourlyUsageResult, error) {
	loc := f.Location()
	if _, _, _, err := HourlyUsageWindow(f.From, f.To, loc); err != nil {
		return HourlyUsageResult{}, err
	}
	slot := UsageSlot(f, true)
	version := ""
	if slot != "" {
		version = db.dailyUsageVersion(ctx)
	}
	if err := ctx.Err(); err != nil {
		return HourlyUsageResult{}, err
	}
	result, err := db.hourlyUsageKept.DoChecked(
		ctx, slot, version,
		func(ctx context.Context) (HourlyUsageResult, bool, error) {
			res, err := db.getHourlyUsageUncached(ctx, f)
			if err != nil {
				return HourlyUsageResult{}, false, err
			}
			retain := version != "" && db.dailyUsageVersion(ctx) == version
			return res, retain, nil
		},
	)
	if err != nil {
		return HourlyUsageResult{}, err
	}
	return result.Clone(), nil
}

func (db *DB) getHourlyUsageUncached(
	ctx context.Context, f UsageFilter,
) (HourlyUsageResult, error) {
	loc := f.Location()
	rangeStart, rangeEnd, _, err := HourlyUsageWindow(f.From, f.To, loc)
	if err != nil {
		return HourlyUsageResult{}, err
	}

	accum, sessionCosts, projectLabels, totalSavings, err := db.scanHourlyUsageRows(
		ctx, f, loc, rangeStart, rangeEnd,
	)
	if err != nil {
		return HourlyUsageResult{}, err
	}

	if err := AllocateHourlyUsageSessionCosts(ctx, sessionCosts, accum); err != nil {
		return HourlyUsageResult{}, err
	}
	hourly, totals, err := BuildHourlyUsageEntries(accum, f.Breakdowns, totalSavings)
	if err != nil {
		return HourlyUsageResult{}, err
	}

	projects, err := db.usageProjectIdentityMap(ctx, SortedKeys(projectLabels))
	if err != nil {
		return HourlyUsageResult{}, err
	}
	tzName := f.Timezone
	if tzName == "" {
		tzName = loc.String()
	}
	result := HourlyUsageResult{
		From:     f.From,
		To:       f.To,
		Timezone: tzName,
		Start:    rangeStart.UTC().Format(time.RFC3339),
		End:      rangeEnd.UTC().Format(time.RFC3339),
		Projects: export.ProjectMapForWire(projects),
		Hourly:   hourly,
		Totals:   totals,
	}
	SanitizeHourlyUsageProjectLabelsWithCatalog(&result, projects)
	return result, nil
}

func (db *DB) scanHourlyUsageRows(
	ctx context.Context,
	f UsageFilter,
	loc *time.Location,
	rangeStart, rangeEnd time.Time,
) (
	map[HourlyUsageBucketKey]*HourlyUsageBucket,
	map[string]HourlyUsageSessionCost,
	map[string]struct{},
	money.Money,
	error,
) {
	release, err := db.acquireBulkRead(ctx)
	if err != nil {
		return nil, nil, nil, money.Money{}, err
	}
	defer release()

	pricing, err := db.loadPricingMap(ctx)
	if err != nil {
		return nil, nil, nil, money.Money{}, fmt.Errorf("loading pricing: %w", err)
	}
	rateResolver := export.NewPricingResolver(pricing)

	bounds := usageBoundsForFilter(f)
	query, rowsArgs := dailyUsageRowsSQLForBounds(
		f, bounds, db.hasCursorUsageTable(ctx))
	query, args := snapshotRankedDailyUsageRowsSQL(query, rowsArgs, f, bounds)
	query = dailyUsageRowSelectFromSnapshotRowsWithMachine(query, f.Breakdowns)
	query += ` ORDER BY u.ts ASC, u.session_id ASC,
		COALESCE(u.message_ordinal, -1) ASC`

	rows, err := db.getReader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, nil, money.Money{}, fmt.Errorf("querying hourly usage: %w", err)
	}
	defer rows.Close()

	accum := make(map[HourlyUsageBucketKey]*HourlyUsageBucket)
	sessionCosts := make(map[string]HourlyUsageSessionCost)
	useAuthoritativeCost := !f.HasModelFilter()
	seen := make(map[activity.UsageDedupToken]struct{})
	projectLabels := make(map[string]struct{})
	var totalSavings money.Money

	for rows.Next() {
		r, scanErr := scanDailyUsageRowWithMachine(rows, f.Breakdowns)
		if scanErr != nil {
			return nil, nil, nil, money.Money{}, fmt.Errorf("scanning hourly usage row: %w", scanErr)
		}

		hourKey, ok := HourlyBucketForTimestamp(r.ts, loc, rangeStart, rangeEnd)
		if !ok {
			continue
		}
		if !activity.KeepSessionUsageRow(seen, r.UsageIdentity()) {
			continue
		}

		if r.project != "" {
			projectLabels[r.project] = struct{}{}
		}

		inputTok, outputTok, cacheCrTok, cacheRdTok, cost, savings, priceErr := dailyUsageAmounts(r, rateResolver)
		if priceErr != nil {
			return nil, nil, nil, money.Money{}, priceErr
		}
		totalSavings, priceErr = money.Add(totalSavings, savings)
		if priceErr != nil {
			return nil, nil, nil, money.Money{}, fmt.Errorf("summing hourly usage cache savings: %w", priceErr)
		}

		key := HourlyUsageBucketKey{
			Hour:       hourKey,
			Project:    r.project,
			Agent:      r.agent,
			Machine:    r.machine,
			Model:      r.model,
			ProviderID: r.providerID,
		}
		b := accum[key]
		if b == nil {
			b = &HourlyUsageBucket{}
			accum[key] = b
		}
		b.InputTokens += inputTok
		b.OutputTokens += outputTok
		b.CacheCreationTokens += cacheCrTok
		b.CacheReadTokens += cacheRdTok

		sc := sessionCosts[r.sessionID]
		if sc.Estimated == nil {
			sc.Estimated = make(map[HourlyUsageBucketKey]money.Money)
		}
		sc.Estimated[key], priceErr = money.Add(sc.Estimated[key], cost)
		if priceErr != nil {
			return nil, nil, nil, money.Money{}, fmt.Errorf("summing hourly usage session cost: %w", priceErr)
		}
		if useAuthoritativeCost && r.costSource == CopilotReportedCostSource && r.cost.Valid {
			v := money.Money{Microdollars: r.cost.Int64}
			sc.Authoritative = &v
			rateResolver.RecordUnattributedReported()
		}
		sessionCosts[r.sessionID] = sc
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, money.Money{}, fmt.Errorf("iterating hourly usage rows: %w", err)
	}
	return accum, sessionCosts, projectLabels, totalSavings, nil
}
