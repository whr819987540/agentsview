package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.kenn.io/agentsview/internal/export"
	"go.kenn.io/agentsview/internal/money"
	"go.kenn.io/agentsview/internal/timeutil"
	"go.kenn.io/agentsview/internal/usagefacts"
)

// MaxHourlyUsageDays is the maximum inclusive calendar-day span served by
// hourly usage queries.
const MaxHourlyUsageDays = 31

// HourlyUsageEntry holds token counts and cost for one local hour bucket.
// Hour is the UTC RFC3339 instant at the start of the bucket.
type HourlyUsageEntry struct {
	Hour string `json:"hour"`
	// Start and End bound the bucket in the requested timezone, and Date is
	// the local calendar date of Start. End is exclusive.
	Start               string             `json:"start" required:"false"`
	End                 string             `json:"end" required:"false"`
	Date                string             `json:"date" required:"false"`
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
	SchemaVersion int                               `json:"schema_version,omitempty,omitzero"`
	Pricing       *export.PricingBlock              `json:"pricing,omitempty"`
	From          string                            `json:"from"`
	To            string                            `json:"to"`
	Timezone      string                            `json:"timezone"`
	Start         string                            `json:"start"`
	End           string                            `json:"end"`
	Projects      map[string]export.ProjectMapEntry `json:"projects"`
	Hourly        []HourlyUsageEntry                `json:"hourly"`
	Totals        UsageTotals                       `json:"totals"`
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
// to, the civil day bounds daily usage buckets by, so a local midnight that
// daylight saving time skips moves neither end into a neighboring day. The
// day count comes from the calendar dates alone.
func HourlyUsageWindow(
	from, to string, loc *time.Location,
) (start, end time.Time, days int, err error) {
	if from == "" || to == "" {
		return time.Time{}, time.Time{}, 0, errors.New("hourly usage requires from and to")
	}
	if loc == nil {
		loc = time.UTC
	}
	fromDay, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid from date %q: %w", from, err)
	}
	toDay, err := time.Parse(time.DateOnly, to)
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
	start, _, err = timeutil.DateBounds(from, loc)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid from date %q: %w", from, err)
	}
	_, end, err = timeutil.DateBounds(to, loc)
	if err != nil {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid to date %q: %w", to, err)
	}
	return start.UTC(), end.UTC(), days, nil
}

// HourlyBucketForTime returns the UTC start of the 1-hour bucket holding t
// within the half-open [rangeStart, rangeEnd) window. Buckets are anchored at
// rangeStart, which keeps them on local hour boundaries across whole-hour DST
// transitions and in fractional-hour timezones such as UTC+05:30. The usage
// chart steps through the window by exact hours, so a bucket never shrinks at
// a 30-minute transition; only the window's end can shorten the last one.
func HourlyBucketForTime(t, rangeStart, rangeEnd time.Time) (time.Time, bool) {
	utc := t.UTC()
	if utc.Before(rangeStart) || !utc.Before(rangeEnd) {
		return time.Time{}, false
	}
	return rangeStart.Add(utc.Sub(rangeStart).Truncate(time.Hour)).UTC(), true
}

// hourlyUsageInstant parses a stored usage timestamp. Date-only fallback values
// land at the first instant of that local calendar date, matching LocalDate
// even when daylight saving time skips its midnight.
func hourlyUsageInstant(ts string, loc *time.Location) (time.Time, bool) {
	if t, ok := LocalTime(ts, loc); ok {
		return t, true
	}
	if len(ts) >= len(time.DateOnly) {
		if day, _, err := timeutil.DateBounds(ts[:len(time.DateOnly)], loc); err == nil {
			return day, true
		}
	}
	return time.Time{}, false
}

// HourlyUsageRow is one deduplicated, priced usage contribution.
type HourlyUsageRow struct {
	// SessionID is the session the row is charged to. Leave it empty for
	// account rows and for sessions known to report no authoritative total:
	// their cost then goes straight into its bucket.
	SessionID                                  string
	Project, Agent, Machine, Model, ProviderID string
	Time                                       time.Time
	InputTokens, OutputTokens                  int
	CacheCreationTokens, CacheReadTokens       int
	Cost, Savings                              money.Money
	// Authoritative is the session total this row reports, or nil. The last
	// one added for a session wins.
	Authoritative *money.Money
}

// hourlyUsageKey is one breakdown slice of one bucket; hour is the Unix time
// of the bucket's start.
type hourlyUsageKey struct {
	hour                                       int64
	project, agent, machine, model, providerID string
}

type hourlyBucketMeta struct {
	start, end time.Time // In the requested timezone.
	date       string
	// splitDate marks a bucket with local midnight inside it, which happens
	// after a daylight saving shift that is not a whole number of hours.
	splitDate bool
}

func (m hourlyBucketMeta) localDate(t time.Time) string {
	if m.splitDate {
		return t.In(m.start.Location()).Format(time.DateOnly)
	}
	return m.date
}

type hourlySessionCost struct {
	// estimated maps each daily allocation group to its cost per bucket hour.
	estimated     map[usageCostAllocationKey]map[int64]money.Money
	authoritative *money.Money
}

// HourlyUsageBuilder accumulates deduplicated, priced usage rows into hourly
// buckets with agent, model, project, and machine breakdowns, and splits an
// authoritative session cost so hourly sums match daily usage. SQLite,
// PostgreSQL, and ClickHouse share it for identical semantics.
type HourlyUsageBuilder struct {
	filter           UsageFilter
	loc              *time.Location
	start, end       time.Time
	useAuthoritative bool
	hours            map[int64]hourlyBucketMeta
	buckets          map[hourlyUsageKey]*usageDailyFactsBucket
	sessionCosts     map[string]hourlySessionCost
	projectLabels    map[string]struct{}
	totalSavings     money.Money
}

// NewHourlyUsageBuilder starts an hourly aggregation for the filter's local
// dates. It fails when HourlyUsageWindow rejects them.
func NewHourlyUsageBuilder(filter UsageFilter) (*HourlyUsageBuilder, error) {
	loc := filter.Location()
	start, end, _, err := HourlyUsageWindow(filter.From, filter.To, loc)
	if err != nil {
		return nil, err
	}
	return &HourlyUsageBuilder{
		filter: filter,
		loc:    loc,
		start:  start,
		end:    end,
		// A model filter uses estimates even when Copilot reports a session total.
		useAuthoritative: !filter.HasModelFilter(),
		hours:            make(map[int64]hourlyBucketMeta),
		buckets:          make(map[hourlyUsageKey]*usageDailyFactsBucket),
		sessionCosts:     make(map[string]hourlySessionCost),
		projectLabels:    make(map[string]struct{}),
	}, nil
}

// Window returns the UTC [start, end) range the builder accepts.
func (b *HourlyUsageBuilder) Window() (start, end time.Time) { return b.start, b.end }

// Contains reports whether t falls in the window. Readers check it before
// deduplicating, so a copy outside the window cannot claim a row inside it.
func (b *HourlyUsageBuilder) Contains(t time.Time) bool {
	return !t.Before(b.start) && t.Before(b.end)
}

func (b *HourlyUsageBuilder) bucketMeta(start time.Time) hourlyBucketMeta {
	hour := start.Unix()
	meta, ok := b.hours[hour]
	if !ok {
		end := start.Add(time.Hour)
		if end.After(b.end) {
			end = b.end
		}
		meta = hourlyBucketMeta{
			start: start.In(b.loc), end: end.In(b.loc),
			date: start.In(b.loc).Format(time.DateOnly),
		}
		meta.splitDate = meta.end.Add(-time.Nanosecond).Format(time.DateOnly) != meta.date
		b.hours[hour] = meta
	}
	return meta
}

// Add records one row. Rows outside the window are ignored.
func (b *HourlyUsageBuilder) Add(row HourlyUsageRow) error {
	start, ok := HourlyBucketForTime(row.Time, b.start, b.end)
	if !ok {
		return nil
	}
	meta := b.bucketMeta(start)
	hour := start.Unix()
	key := hourlyUsageKey{hour, row.Project, row.Agent, row.Machine, row.Model, row.ProviderID}
	bucket := b.buckets[key]
	if bucket == nil {
		bucket = &usageDailyFactsBucket{}
		b.buckets[key] = bucket
	}
	bucket.input += row.InputTokens
	bucket.output += row.OutputTokens
	bucket.cacheWrite += row.CacheCreationTokens
	bucket.cacheRead += row.CacheReadTokens
	if row.Project != "" {
		b.projectLabels[row.Project] = struct{}{}
	}
	var err error
	if b.totalSavings, err = money.Add(b.totalSavings, row.Savings); err != nil {
		return fmt.Errorf("summing hourly usage cache savings: %w", err)
	}
	if !b.useAuthoritative || row.SessionID == "" {
		if bucket.cost, err = money.Add(bucket.cost, row.Cost); err != nil {
			return fmt.Errorf("summing hourly usage cost: %w", err)
		}
		return nil
	}
	group := usageCostAllocationKey{
		date: meta.localDate(row.Time), project: row.Project, agent: row.Agent,
		machine: row.Machine, model: row.Model, providerID: row.ProviderID,
	}
	session := b.sessionCosts[row.SessionID]
	if session.estimated == nil {
		session.estimated = make(map[usageCostAllocationKey]map[int64]money.Money)
	}
	byHour := session.estimated[group]
	if byHour == nil {
		byHour = make(map[int64]money.Money)
		session.estimated[group] = byHour
	}
	if byHour[hour], err = money.Add(byHour[hour], row.Cost); err != nil {
		return fmt.Errorf("summing hourly usage session cost: %w", err)
	}
	if row.Authoritative != nil {
		session.authoritative = new(*row.Authoritative)
	}
	b.sessionCosts[row.SessionID] = session
	return nil
}

func (b *HourlyUsageBuilder) addGroupCost(group usageCostAllocationKey, hour int64, cost money.Money) error {
	bucket := b.buckets[hourlyUsageKey{hour, group.project, group.agent, group.machine, group.model, group.providerID}]
	if bucket == nil {
		return errors.New("hourly usage cost has no token bucket")
	}
	var err error
	if bucket.cost, err = money.Add(bucket.cost, cost); err != nil {
		return fmt.Errorf("summing hourly usage cost: %w", err)
	}
	return nil
}

func (b *HourlyUsageBuilder) allocateSession(ctx context.Context, session hourlySessionCost, resolver *export.PricingResolver) error {
	if session.authoritative == nil {
		for group, byHour := range session.estimated {
			for hour, cost := range byHour {
				if err := b.addGroupCost(group, hour, cost); err != nil {
					return err
				}
			}
		}
		return nil
	}
	resolver.RecordUnattributedReported()
	// Allocate across daily groups first (matching GetDailyUsage), then divide
	// each daily allocation across its hours so hourly sums match daily totals.
	daily := make(map[usageCostAllocationKey]money.Money, len(session.estimated))
	for group, byHour := range session.estimated {
		var sum money.Money
		for _, cost := range byHour {
			var err error
			if sum, err = money.Add(sum, cost); err != nil {
				return fmt.Errorf("summing hourly usage daily session cost: %w", err)
			}
		}
		daily[group] = sum
	}
	groups := sortedUsageCostAllocationKeys(daily)
	weights := make([]money.Money, len(groups))
	for i, group := range groups {
		weights[i] = daily[group]
	}
	dailyCosts, err := export.AllocateCostByWeightContext(ctx, *session.authoritative, weights)
	if err != nil {
		return err
	}
	for i, group := range groups {
		byHour := session.estimated[group]
		hours := slices.Sorted(maps.Keys(byHour))
		hourWeights := make([]money.Money, len(hours))
		for j, hour := range hours {
			hourWeights[j] = byHour[hour]
		}
		hourCosts, err := export.AllocateCostByWeightContext(ctx, dailyCosts[i], hourWeights)
		if err != nil {
			return err
		}
		for j, hour := range hours {
			if err := b.addGroupCost(group, hour, hourCosts[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// Build allocates authoritative session costs and returns the hourly entries in
// time order with range totals. identities resolves the raw project labels the
// rows used.
func (b *HourlyUsageBuilder) Build(
	ctx context.Context, resolver *export.PricingResolver,
	identities func(context.Context, []string) (map[string]export.ProjectMapEntry, error),
) (HourlyUsageResult, error) {
	for _, sessionID := range slices.Sorted(maps.Keys(b.sessionCosts)) {
		if err := b.allocateSession(ctx, b.sessionCosts[sessionID], resolver); err != nil {
			return HourlyUsageResult{}, err
		}
	}
	hourly, totals, err := b.entries()
	if err != nil {
		return HourlyUsageResult{}, err
	}
	pricing, err := resolver.BuildBlock()
	if err != nil {
		return HourlyUsageResult{}, fmt.Errorf("building hourly usage pricing block: %w", err)
	}
	projects, err := identities(ctx, SortedKeys(b.projectLabels))
	if err != nil {
		return HourlyUsageResult{}, err
	}
	timezone := b.filter.Timezone
	if timezone == "" {
		timezone = b.loc.String()
	}
	result := HourlyUsageResult{
		SchemaVersion: export.UsageDailySchemaVersion,
		Pricing:       &pricing,
		From:          b.filter.From,
		To:            b.filter.To,
		Timezone:      timezone,
		Start:         b.start.Format(time.RFC3339),
		End:           b.end.Format(time.RFC3339),
		Projects:      export.ProjectMapForWire(projects),
		Hourly:        hourly,
		Totals:        totals,
	}
	SanitizeHourlyUsageProjectLabelsWithCatalog(&result, projects)
	return result, nil
}

// entries folds the buckets into one entry per hour, sorted by time.
func (b *HourlyUsageBuilder) entries() ([]HourlyUsageEntry, UsageTotals, error) {
	type hourFacts struct {
		models, projects, agents, machines map[string]usageDailyFactsBucket
	}
	byHour := make(map[int64]*hourFacts)
	for key, bucket := range b.buckets {
		facts := byHour[key.hour]
		if facts == nil {
			facts = &hourFacts{
				models:   make(map[string]usageDailyFactsBucket),
				projects: make(map[string]usageDailyFactsBucket),
				agents:   make(map[string]usageDailyFactsBucket),
				machines: make(map[string]usageDailyFactsBucket),
			}
			byHour[key.hour] = facts
		}
		for _, slice := range []struct {
			buckets map[string]usageDailyFactsBucket
			name    string
		}{
			{facts.models, key.model},
			{facts.projects, key.project},
			{facts.agents, key.agent},
			{facts.machines, key.machine},
		} {
			sum, err := addUsageDailyFactsBucket(slice.buckets[slice.name], *bucket)
			if err != nil {
				return nil, UsageTotals{}, err
			}
			slice.buckets[slice.name] = sum
		}
	}

	hours := slices.Sorted(maps.Keys(byHour))
	hourly := make([]HourlyUsageEntry, 0, len(hours))
	totals := UsageTotals{CacheSavings: b.totalSavings}
	for _, hour := range hours {
		facts, meta := byHour[hour], b.hours[hour]
		if facts == nil {
			continue
		}
		entry := HourlyUsageEntry{
			Hour:              meta.start.UTC().Format(time.RFC3339),
			Start:             meta.start.Format(time.RFC3339),
			End:               meta.end.Format(time.RFC3339),
			Date:              meta.date,
			ModelsUsed:        sortedUsageDailyBucketNames(facts.models),
			ModelBreakdowns:   make([]ModelBreakdown, 0, len(facts.models)),
			ProjectBreakdowns: []ProjectBreakdown{},
			AgentBreakdowns:   []AgentBreakdown{},
			MachineBreakdowns: []MachineBreakdown{},
		}
		for _, model := range entry.ModelsUsed {
			bucket := facts.models[model]
			entry.InputTokens += bucket.input
			entry.OutputTokens += bucket.output
			entry.CacheCreationTokens += bucket.cacheWrite
			entry.CacheReadTokens += bucket.cacheRead
			var err error
			if entry.TotalCost, err = money.Add(entry.TotalCost, bucket.cost); err != nil {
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
		agents := usageDailyAgentBreakdowns(facts.agents)
		for _, agent := range agents {
			totals.CopilotAICredits += AICreditsFromCost(agent.Agent, agent.Cost)
		}
		if b.filter.Breakdowns {
			entry.ProjectBreakdowns = usageDailyProjectBreakdowns(facts.projects)
			entry.AgentBreakdowns = agents
			entry.MachineBreakdowns = usageDailyMachineBreakdowns(facts.machines)
		}
		var err error
		if totals.TotalCost, err = money.Add(totals.TotalCost, entry.TotalCost); err != nil {
			return nil, UsageTotals{}, fmt.Errorf("summing hourly usage total: %w", err)
		}
		totals.InputTokens += entry.InputTokens
		totals.OutputTokens += entry.OutputTokens
		totals.CacheCreationTokens += entry.CacheCreationTokens
		totals.CacheReadTokens += entry.CacheReadTokens
		hourly = append(hourly, entry)
	}
	return hourly, totals, nil
}

// GetHourlyUsage returns token usage and cost aggregated into 1-hour buckets
// for the requested bounded date range. Warm reads come from the usage cache
// without scanning the archive's messages table, and a finished result is kept
// until usage, pricing, or project identity changes.
func (db *DB) GetHourlyUsage(ctx context.Context, f UsageFilter) (HourlyUsageResult, error) {
	if _, _, _, err := HourlyUsageWindow(f.From, f.To, f.Location()); err != nil {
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

func (db *DB) getHourlyUsageUncached(ctx context.Context, filter UsageFilter) (HourlyUsageResult, error) {
	builder, err := NewHourlyUsageBuilder(filter)
	if err != nil {
		return HourlyUsageResult{}, err
	}
	kind := usageQueryKindToken
	if filter.ActiveSince == "" && filter.Termination == "" {
		kind = usageQueryKindDayTotals
	}
	var facts []usageRollupFact
	var sessions map[string]*usageQuerySession
	snapshot, resolver, err := db.runUsageCacheWindow(ctx, filter, kind, true, "",
		func(cache *usageCache, prepared usagePreparedWindow, resolver *export.PricingResolver) (usageQuerySnapshot, bool, error) {
			return cache.readHourlyUsageFacts(ctx, prepared, filter, resolver, &facts, &sessions)
		},
	)
	if err != nil {
		return HourlyUsageResult{}, err
	}
	if err := aggregateHourlyUsageFacts(builder, facts, sessions, snapshot, filter, resolver); err != nil {
		return HourlyUsageResult{}, err
	}
	return builder.Build(ctx, resolver, db.usageProjectIdentityMap)
}

func (cache *usageCache) readHourlyUsageFacts(
	ctx context.Context, prepared usagePreparedWindow, filter UsageFilter,
	resolver *export.PricingResolver,
	outFacts *[]usageRollupFact, outSessions *map[string]*usageQuerySession,
) (usageQuerySnapshot, bool, error) {
	*outFacts = nil
	*outSessions = make(map[string]*usageQuerySession)
	return cache.withVerifiedUsageRead(ctx, prepared, filter, resolver,
		func(conn *sql.Conn, timezoneID int64, snapshot *usageQuerySnapshot) error {
			from, to := usageRollupDateBounds(*snapshot)
			useCachedMeta := prepared.journaled && prepared.kind == usageQueryKindDayTotals
			var sessions map[string]*usageQuerySession
			if !useCachedMeta {
				sessions = usageRollupSessionMap(*snapshot)
			}
			sessions, candidateIDs, err := readHourlyWindowSessions(ctx, conn, timezoneID, from, to, filter, sessions)
			if err != nil {
				return err
			}
			minPadMs, maxPadMs, hasPadBounds := hourlyPaddedMillisBounds(from, to, snapshot.location)
			var facts []usageRollupFact
			if len(candidateIDs) > 0 {
				if facts, err = readHourlySessionFacts(ctx, conn, candidateIDs, sessions, snapshot.location, minPadMs, maxPadMs, hasPadBounds); err != nil {
					return err
				}
			}
			if snapshot.CursorHighWater > 0 && usageCursorIncluded(filter) {
				cursorFacts, err := readHourlyCursorFacts(ctx, conn, *snapshot, minPadMs, maxPadMs, hasPadBounds)
				if err != nil {
					return err
				}
				facts = append(facts, cursorFacts...)
			}
			*outFacts, *outSessions = facts, sessions
			return nil
		},
	)
}

func hourlyPaddedMillisBounds(from, to string, loc *time.Location) (minMs, maxMs int64, ok bool) {
	if from == "" && to == "" {
		return 0, 0, false
	}
	if loc == nil {
		loc = time.UTC
	}
	const pad = 24 * time.Hour
	if t, err := time.ParseInLocation(time.DateOnly, from, loc); from != "" && err == nil {
		minMs, ok = t.Add(-pad).UnixMilli(), true
	}
	if t, err := time.ParseInLocation(time.DateOnly, to, loc); to != "" && err == nil {
		maxMs, ok = t.AddDate(0, 0, 1).Add(pad).UnixMilli(), true
	}
	return minMs, maxMs, ok
}

func hourlyDatePred(b *QueryBuilder, from, to string) string {
	cond := "1=1"
	if from != "" {
		cond += ` AND local_date>=` + b.Add(from)
	}
	if to != "" {
		cond += ` AND local_date<=` + b.Add(to)
	}
	return cond
}

func hourlyPadMillisPred(b *QueryBuilder, col string, minPadMs, maxPadMs int64) []string {
	var conds []string
	if minPadMs != 0 {
		conds = append(conds, col+` >= `+b.Add(minPadMs))
	}
	if maxPadMs != 0 {
		conds = append(conds, col+` < `+b.Add(maxPadMs))
	}
	return conds
}

// readHourlyWindowSessions discovers candidate sessions in [from, to] and
// verifies each candidate's cached fact revision inside the active read
// transaction. When presetSessions is nil (journaled day-totals path),
// session metadata and PassesFilter are read from usage_rollup_installs;
// otherwise presetSessions supplies archive-evaluated metadata and filters.
func readHourlyWindowSessions(
	ctx context.Context, conn *sql.Conn, timezoneID int64,
	from, to string, filter UsageFilter, presetSessions map[string]*usageQuerySession,
) (map[string]*usageQuerySession, []string, error) {
	b := NewQueryBuilder(SQLiteQueryDialect(), 0)
	fromCache := presetSessions == nil
	var passing string
	if fromCache {
		if passing = strings.Join(BuildUsageSessionFilter(filter, b, ""), " AND "); passing == "" {
			passing = "1=1"
		}
	}
	selectCols := `s.session_id, s.fact_install_revision, cs.install_revision`
	if fromCache {
		selectCols = `s.session_id, s.project, s.baked_agent, s.machine, s.baked_started_at, s.git_branch, s.fact_install_revision, cs.install_revision, (` + passing + `)`
	}
	var query string
	if from != "" || to != "" {
		dailyCond, excCond := hourlyDatePred(b, from, to), hourlyDatePred(b, from, to)
		tzArg := b.Add(timezoneID)
		where := `s.timezone_id = ` + tzArg
		if fromCache {
			if wp := strings.Join(BuildUsageSessionFilter(filter, b, ""), " AND "); wp != "" {
				where += ` AND (w.is_exc = 1 OR (` + wp + `))`
			}
		}
		query = `SELECT ` + selectCols + `
			FROM (
				SELECT rollup_install_id, 0 AS is_exc FROM usage_daily_rollups WHERE ` + dailyCond + `
				UNION ALL
				SELECT rollup_install_id, 1 AS is_exc FROM usage_rollup_exceptions WHERE ` + excCond + `
			) w
			JOIN (SELECT *, baked_agent AS agent FROM usage_rollup_installs) s ON s.id = w.rollup_install_id
			LEFT JOIN usage_cached_sessions cs ON cs.session_id = s.session_id
			WHERE ` + where + ` GROUP BY s.id`
	} else {
		query = `SELECT ` + selectCols + `
			FROM (SELECT *, baked_agent AS agent FROM usage_rollup_installs) s
			LEFT JOIN usage_cached_sessions cs ON cs.session_id = s.session_id
			WHERE s.timezone_id = ` + b.Add(timezoneID)
	}
	rows, err := conn.QueryContext(ctx, query, b.Args()...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	sessions := presetSessions
	if fromCache {
		sessions = make(map[string]*usageQuerySession)
	}
	var candidateIDs []string
	for rows.Next() {
		var id string
		var factRev int64
		var cachedRev sql.NullInt64
		if fromCache {
			s := &usageQuerySession{}
			if err := rows.Scan(&s.ID, &s.Project, &s.Agent, &s.Machine, &s.StartedAt, &s.GitBranch, &factRev, &cachedRev, &s.PassesFilter); err != nil {
				return nil, nil, err
			}
			if s.ID == usageRollupCursorSessionID {
				continue
			}
			if millis, _, _ := usagefacts.ParseTimestamp(s.StartedAt); millis != nil {
				s.StartedAtMillis = millis
				s.StartedAtNanos = usagefacts.ParseTimestampNanos(s.StartedAt)
			}
			sessions[s.ID], id = s, s.ID
		} else {
			if err := rows.Scan(&id, &factRev, &cachedRev); err != nil {
				return nil, nil, err
			}
			if id == usageRollupCursorSessionID {
				continue
			}
			if _, ok := sessions[id]; !ok {
				continue
			}
		}
		if !cachedRev.Valid || cachedRev.Int64 != factRev {
			return nil, nil, fmt.Errorf("%w: cached facts changed for session %s", errUsageCacheSourceChanged, id)
		}
		candidateIDs = append(candidateIDs, id)
	}
	return sessions, candidateIDs, rows.Err()
}

func readHourlySessionFacts(
	ctx context.Context, conn *sql.Conn,
	candidateIDs []string, sessions map[string]*usageQuerySession,
	loc *time.Location, minPadMs, maxPadMs int64, hasPadBounds bool,
) ([]usageRollupFact, error) {
	encoded, err := json.Marshal(candidateIDs)
	if err != nil {
		return nil, fmt.Errorf("encoding hourly usage session IDs: %w", err)
	}
	b := NewQueryBuilder(SQLiteQueryDialect(), 0)
	idsArg := b.Add(string(encoded))
	where := `f.token_eligible = 1`
	if hasPadBounds {
		if timeConds := hourlyPadMillisPred(b, "f.timestamp_ms", minPadMs, maxPadMs); len(timeConds) > 0 {
			where += ` AND (f.uses_session_start = 1 OR f.timestamp_ms IS NULL OR (` + strings.Join(timeConds, " AND ") + `))`
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT `+usageFactSelectCols+`
		FROM json_each(`+idsArg+`) ids
		CROSS JOIN usage_cached_sessions cs ON cs.session_id = ids.value
		CROSS JOIN usage_facts f ON f.cached_session_id = cs.id
		WHERE `+where+` ORDER BY f.cached_session_id, f.fact_index`, b.Args()...)
	if err != nil {
		return nil, fmt.Errorf("querying hourly usage facts: %w", err)
	}
	defer rows.Close()
	var facts []usageRollupFact
	for rows.Next() {
		item, err := scanUsageRollupFactRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning hourly usage fact: %w", err)
		}
		session := sessions[item.SourceSessionID]
		if session == nil {
			continue
		}
		bindUsageRollupFactSession(&item, *session)
		item.LocalDate = usageRollupLocalDate(item, loc)
		facts = append(facts, item)
	}
	return facts, rows.Err()
}

func buildHourlyCursorFactsSQL(snapshot usageQuerySnapshot, minPadMs, maxPadMs int64, hasPadBounds bool) (string, []any) {
	b := NewQueryBuilder(SQLiteQueryDialect(), 0)
	hwPred := func() string {
		if snapshot.exactAccountRevision {
			return ""
		}
		return `source_id <= ` + b.Add(snapshot.CursorHighWater)
	}
	if !hasPadBounds || (minPadMs == 0 && maxPadMs == 0) {
		where := hwPred()
		if where == "" {
			where = `1=1`
		}
		return `SELECT ` + cursorFactSelectCols + ` FROM cursor_usage_facts WHERE ` + where + ` ORDER BY source_id`, b.Args()
	}
	// Separate the timestamp-ranged and NULL branches via UNION ALL so SQLite
	// seeks cursor_usage_facts_timestamp on both instead of scanning all rows.
	rangeConds := hourlyPadMillisPred(b, "timestamp_ms", minPadMs, maxPadMs)
	if hw := hwPred(); hw != "" {
		rangeConds = append(rangeConds, hw)
	}
	nullWhere := `timestamp_ms IS NULL`
	if hw := hwPred(); hw != "" {
		nullWhere += ` AND ` + hw
	}
	return `SELECT ` + cursorFactSelectCols + ` FROM cursor_usage_facts WHERE ` + strings.Join(rangeConds, " AND ") + `
		UNION ALL
		SELECT ` + cursorFactSelectCols + ` FROM cursor_usage_facts WHERE ` + nullWhere, b.Args()
}

func readHourlyCursorFacts(
	ctx context.Context, conn *sql.Conn, snapshot usageQuerySnapshot,
	minPadMs, maxPadMs int64, hasPadBounds bool,
) ([]usageRollupFact, error) {
	query, args := buildHourlyCursorFactsSQL(snapshot, minPadMs, maxPadMs, hasPadBounds)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("querying hourly cursor usage facts: %w", err)
	}
	defer rows.Close()
	var facts []usageRollupFact
	for rows.Next() {
		fact, err := scanCursorUsageFactRow(rows, snapshot.location)
		if err != nil {
			return nil, fmt.Errorf("scanning hourly cursor usage fact: %w", err)
		}
		facts = append(facts, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(facts, func(a, b usageRollupFact) int { return cmp.Compare(a.FactIndex, b.FactIndex) })
	return facts, nil
}

func aggregateHourlyUsageFacts(
	builder *HourlyUsageBuilder, facts []usageRollupFact,
	sessions map[string]*usageQuerySession, snapshot usageQuerySnapshot,
	filter UsageFilter, resolver *export.PricingResolver,
) error {
	useAuthoritative := !filter.HasModelFilter()
	// Restrict to the requested local dates before deduplication so cross-midnight
	// snapshots match GetDailyUsage while still attributing before owner filters.
	inWindow := facts[:0]
	for _, fact := range facts {
		if ts, ok := hourlyUsageFactTime(fact, snapshot.location); ok && builder.Contains(ts) {
			inWindow = append(inWindow, fact)
		}
	}
	facts = inWindow
	if len(facts) == 0 {
		return nil
	}
	plain, general, _ := rankUsageRollupSnapshots(facts)
	plain = filterUsageRollupOwners(plain, sessions, filter)
	general = deduplicateUsageRollupGeneral(filterUsageRollupOwners(general, sessions, filter), sessions, nil, snapshot.MissingTimestampsLast)
	survivors := plain
	if len(plain) == 0 {
		survivors = general
	} else if len(general) > 0 {
		survivors = slices.Concat(plain, general)
	}

	rateMemo := newUsageRateMemo(resolver)
	// Resolve winning authoritative session costs upfront so ordinary sessions
	// fold directly into hourly buckets without per-session allocation maps.
	type authoritativeCandidate struct {
		fact usageRollupFact
		cost money.Money
	}
	var authoritative map[string]authoritativeCandidate
	if useAuthoritative {
		orderAuth := usageFactTimestampOrder(snapshot.MissingTimestampsLast, compareUsageAuthoritativeOrder)
		for _, fact := range survivors {
			if !usageFactHasAuthoritativeCost(fact) {
				continue
			}
			if authoritative == nil {
				authoritative = make(map[string]authoritativeCandidate)
			}
			cost := money.Money{Microdollars: *fact.Fact.ReportedCostMicrodollars}
			if candidate, exists := authoritative[fact.AttributionSessionID]; !exists || orderAuth(candidate.fact, fact) < 0 {
				authoritative[fact.AttributionSessionID] = authoritativeCandidate{fact: fact, cost: cost}
			}
		}
	}
	for _, fact := range survivors {
		ts, ok := hourlyUsageFactTime(fact, snapshot.location)
		if !ok {
			continue
		}
		priced, err := priceUsageFactWithMemo(usagePriceInput{
			Fact: fact.Fact, Timestamp: fact.Fact.RawTimestamp, ReportedModel: fact.Model, ProviderID: fact.Fact.ProviderID,
		}, resolver, rateMemo)
		if err != nil {
			return err
		}
		if err := recordHourlyFactPricing(resolver, fact, priced, rateMemo); err != nil {
			return err
		}
		row := HourlyUsageRow{
			Agent: fact.Agent, Model: fact.Model, ProviderID: fact.Fact.ProviderID, Time: ts,
			InputTokens: int(fact.Fact.InputTokens), OutputTokens: int(fact.Fact.OutputTokens),
			CacheCreationTokens: int(fact.Fact.CacheCreationTokens), CacheReadTokens: int(fact.Fact.CacheReadTokens),
			Cost: priced.Cost, Savings: priced.Savings,
		}
		// Account rows have no session, so like daily usage they carry no
		// project or machine.
		if session := sessions[fact.AttributionSessionID]; session != nil {
			row.Project, row.Machine = session.Project, session.Machine
		}
		if candidate, ok := authoritative[fact.AttributionSessionID]; ok {
			row.SessionID = fact.AttributionSessionID
			row.Authoritative = &candidate.cost
		}
		if err := builder.Add(row); err != nil {
			return err
		}
	}
	return nil
}

// hourlyUsageFactTime returns the instant a fact is bucketed by. It reads the
// same fields as usageRollupLocalDate, so a fact lands in an hour of the date
// daily usage counts it under.
func hourlyUsageFactTime(fact usageRollupFact, loc *time.Location) (time.Time, bool) {
	if millis := fact.effectiveMillis(); millis != nil {
		ts := time.UnixMilli(*millis)
		if fact.EffectiveNanos != nil {
			ts = ts.Add(time.Duration(*fact.EffectiveNanos))
		}
		return ts, true
	}
	raw := fact.DedupTimestamp
	if raw == "" {
		raw = fact.Fact.RawTimestamp
	}
	return hourlyUsageInstant(raw, loc)
}

func recordHourlyFactPricing(resolver *export.PricingResolver, fact usageRollupFact, priced usagePriceResult, memo *usageRateMemo) error {
	if resolver == nil {
		return nil
	}
	rate, _ := memo.resolve(fact.Fact.ProviderID, fact.Model, fact.Fact.RawTimestamp)
	if priced.Reported > 0 {
		resolver.RecordResolvedCounts(fact.Model, priced.PricedModel, rate.Catalog, priced.Reported, 0, 0, nil)
	}
	requestCount := priced.ComputedRequest
	if priced.BandThreshold == nil {
		requestCount = priced.BaseRequest
	}
	if priced.ComputedAggregate == 0 && requestCount == 0 {
		return nil
	}
	if rate.BilledErr != nil {
		return fmt.Errorf("resolving billed pricing for model %q: %w", fact.Model, rate.BilledErr)
	}
	resolver.RecordResolvedCounts(fact.Model, priced.PricedModel, rate.Billed, 0, requestCount, priced.ComputedAggregate, priced.BandThreshold)
	return nil
}
