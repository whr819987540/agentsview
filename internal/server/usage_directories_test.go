package server_test

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/config"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/parser"
	"go.kenn.io/agentsview/internal/server"
	"go.kenn.io/agentsview/internal/service"
)

func TestUsageDirectoriesAndSourceDirFilter(t *testing.T) {
	t.Parallel()

	agyAcc1 := filepath.FromSlash("/roots/agy-profiles/acc1")
	agyAcc2 := filepath.FromSlash("/roots/agy-profiles/acc2")
	agyUnused := filepath.FromSlash("/roots/agy-profiles/unused")
	codexHomeA := filepath.FromSlash("/roots/codex-a")
	codexHomeB := filepath.FromSlash("/roots/codex-b")
	hermesHome := filepath.FromSlash("/roots/hermes-home")
	hermesSessions := filepath.Join(hermesHome, "sessions")
	augureDB := filepath.FromSlash("/roots/augure-work/state.db")

	te := setup(t, func(cfg *config.Config) {
		cfg.AgentDirs = map[parser.AgentType][]string{
			parser.AgentAntigravityCLI: {agyAcc1, agyAcc2, agyUnused},
			parser.AgentCodex: {
				filepath.Join(codexHomeA, "sessions"),
				filepath.Join(codexHomeA, "archived_sessions"),
				filepath.Join(codexHomeB, "sessions"),
				filepath.Join(codexHomeB, "archived_sessions"),
			},
			parser.AgentHermes:        {hermesSessions},
			parser.AgentAugureDesktop: {augureDB},
		}
	})

	seedUsageSession := func(id, agent, path, ts string, inputTokens, userMsgs int, automated bool) {
		te.seedSession(t, id, "demo", 2, func(sess *db.Session) {
			sess.Agent = agent
			sess.FilePath = new(path)
			sess.StartedAt = new(ts)
			sess.EndedAt = new(ts)
			sess.UserMessageCount = userMsgs
			if automated {
				sess.FirstMessage = new("You are a code reviewer.")
			}
		})
		te.seedMessages(t, id, 2, func(i int, m *db.Message) {
			if i == 0 {
				m.Role = "user"
				m.Timestamp = ts
				return
			}
			m.Role = "assistant"
			m.Timestamp = ts
			m.Model = "claude-sonnet-4-20250514"
			m.TokenUsage = []byte(`{"input_tokens":` + strconv.Itoa(inputTokens) + `,"output_tokens":20}`)
		})
	}

	// Current window: 2024-06-10; prior window for 1-day comparison: 2024-06-09.
	seedUsageSession("agy-acc1-cur", "antigravity-cli", filepath.Join(agyAcc1, "conversations", "c1.db"), "2024-06-10T10:00:00Z", 100, 2, false)
	seedUsageSession("agy-acc1-prior", "antigravity-cli", filepath.Join(agyAcc1, "conversations", "c0.db"), "2024-06-09T10:00:00Z", 50, 2, false)
	seedUsageSession("agy-acc1-auto", "antigravity-cli", filepath.Join(agyAcc1, "conversations", "c-auto.db"), "2024-06-10T10:30:00Z", 40, 1, true)
	seedUsageSession("agy-acc2-cur", "antigravity-cli", filepath.Join(agyAcc2, "conversations", "c2.db"), "2024-06-10T11:00:00Z", 300, 1, false)
	seedUsageSession("codex-a-live", "codex", filepath.Join(codexHomeA, "sessions", "2024", "s1.jsonl"), "2024-06-10T12:00:00Z", 200, 2, false)
	seedUsageSession("codex-a-arch", "codex", filepath.Join(codexHomeA, "archived_sessions", "s2.jsonl"), "2024-06-10T13:00:00Z", 400, 2, false)
	seedUsageSession("codex-b-live", "codex", filepath.Join(codexHomeB, "sessions", "2024", "s3.jsonl"), "2024-06-10T14:00:00Z", 500, 2, false)
	seedUsageSession("hermes-state-1", "hermes", filepath.Join(hermesHome, "state.db")+"#h1", "2024-06-10T15:00:00Z", 60, 2, false)
	seedUsageSession("augure-state-1", "augure-desktop", augureDB+"#a1", "2024-06-10T16:00:00Z", 70, 2, false)

	// 1. Directory listing merges Codex sessions + archived_sessions under one home,
	//    matches Hermes sibling state.db#<id> and RootDBFile virtual containers,
	//    and omits configured directories with zero sessions.
	w := te.get(t, "/api/v1/usage/directories")
	assertStatus(t, w, http.StatusOK)
	dirResp := decode[server.UsageDirectoriesResponse](t, w)
	assert.Equal(t, []server.UsageDirectoryEntry{
		{Agent: "antigravity-cli", Path: agyAcc1, DisplayPath: agyAcc1, SessionCount: 2},
		{Agent: "codex", Path: codexHomeA, DisplayPath: codexHomeA, SessionCount: 2},
		{Agent: "antigravity-cli", Path: agyAcc2, DisplayPath: agyAcc2, SessionCount: 1},
		{Agent: "augure-desktop", Path: augureDB, DisplayPath: augureDB, SessionCount: 1},
		{Agent: "codex", Path: codexHomeB, DisplayPath: codexHomeB, SessionCount: 1},
		{Agent: "hermes", Path: hermesSessions, DisplayPath: hermesSessions, SessionCount: 1},
	}, dirResp.Directories)

	// include_one_shot=false hides agy-acc2 (userMsgs=1); include_automated=true adds agy-acc1-auto.
	w = te.get(t, "/api/v1/usage/directories?include_one_shot=false&include_automated=true")
	assertStatus(t, w, http.StatusOK)
	dirFiltered := decode[server.UsageDirectoriesResponse](t, w)
	assert.Equal(t, []server.UsageDirectoryEntry{
		{Agent: "antigravity-cli", Path: agyAcc1, DisplayPath: agyAcc1, SessionCount: 3},
		{Agent: "codex", Path: codexHomeA, DisplayPath: codexHomeA, SessionCount: 2},
		{Agent: "augure-desktop", Path: augureDB, DisplayPath: augureDB, SessionCount: 1},
		{Agent: "codex", Path: codexHomeB, DisplayPath: codexHomeB, SessionCount: 1},
		{Agent: "hermes", Path: hermesSessions, DisplayPath: hermesSessions, SessionCount: 1},
	}, dirFiltered.Directories)

	// 2. Summary filtered to one Antigravity CLI account directory.
	qAcc1 := url.Values{
		"from":       {"2024-06-10"},
		"to":         {"2024-06-10"},
		"timezone":   {"UTC"},
		"source_dir": {"antigravity-cli:" + agyAcc1},
	}
	w = te.get(t, "/api/v1/usage/summary?"+qAcc1.Encode())
	assertStatus(t, w, http.StatusOK)
	acc1Summary := decode[service.UsageSummaryResult](t, w)
	assert.Equal(t, 100, acc1Summary.Totals.InputTokens)
	assert.Equal(t, 1, acc1Summary.SessionCounts.Total)

	// 3. Summary filtered to a Codex home includes both sessions and archived_sessions.
	qCodexA := url.Values{
		"from":       {"2024-06-10"},
		"to":         {"2024-06-10"},
		"timezone":   {"UTC"},
		"source_dir": {"codex:" + codexHomeA},
	}
	w = te.get(t, "/api/v1/usage/summary?"+qCodexA.Encode())
	assertStatus(t, w, http.StatusOK)
	codexASummary := decode[service.UsageSummaryResult](t, w)
	assert.Equal(t, 600, codexASummary.Totals.InputTokens)
	assert.Equal(t, 2, codexASummary.SessionCounts.Total)

	// 3b. Summary filtered to default Hermes sessions dir matches sibling state.db#<id>,
	//     and RootDBFile augure-desktop matches state.db#<id>.
	qHermes := url.Values{
		"from":       {"2024-06-10"},
		"to":         {"2024-06-10"},
		"timezone":   {"UTC"},
		"source_dir": {"hermes:" + hermesSessions},
	}
	w = te.get(t, "/api/v1/usage/summary?"+qHermes.Encode())
	assertStatus(t, w, http.StatusOK)
	hermesSummary := decode[service.UsageSummaryResult](t, w)
	assert.Equal(t, 60, hermesSummary.Totals.InputTokens)
	assert.Equal(t, 1, hermesSummary.SessionCounts.Total)

	qAugure := url.Values{
		"from":       {"2024-06-10"},
		"to":         {"2024-06-10"},
		"timezone":   {"UTC"},
		"source_dir": {"augure-desktop:" + augureDB},
	}
	w = te.get(t, "/api/v1/usage/summary?"+qAugure.Encode())
	assertStatus(t, w, http.StatusOK)
	augureSummary := decode[service.UsageSummaryResult](t, w)
	assert.Equal(t, 70, augureSummary.Totals.InputTokens)
	assert.Equal(t, 1, augureSummary.SessionCounts.Total)

	// 4. Repeatable source_dir combines multiple accounts across agents.
	qMulti := url.Values{
		"from":       {"2024-06-10"},
		"to":         {"2024-06-10"},
		"timezone":   {"UTC"},
		"source_dir": {"antigravity-cli:" + agyAcc1, "codex:" + codexHomeB},
	}
	w = te.get(t, "/api/v1/usage/summary?"+qMulti.Encode())
	assertStatus(t, w, http.StatusOK)
	multiSummary := decode[service.UsageSummaryResult](t, w)
	assert.Equal(t, 600, multiSummary.Totals.InputTokens)
	assert.Equal(t, 2, multiSummary.SessionCounts.Total)

	// 5. Hourly, top-sessions, comparison, and pairwise all honor source_dir.
	w = te.get(t, "/api/v1/usage/hourly?"+qAcc1.Encode())
	assertStatus(t, w, http.StatusOK)
	hourlyResp := decode[server.HourlyUsageResponse](t, w)
	assert.Equal(t, 100, hourlyResp.Totals.InputTokens)

	w = te.get(t, "/api/v1/usage/top-sessions?"+qAcc1.Encode())
	assertStatus(t, w, http.StatusOK)
	topResp := decode[[]db.TopSessionEntry](t, w)
	require.Len(t, topResp, 1)
	assert.Equal(t, "agy-acc1-cur", topResp[0].SessionID)

	qCompare := url.Values{
		"from":                 {"2024-06-10"},
		"to":                   {"2024-06-10"},
		"timezone":             {"UTC"},
		"source_dir":           {"antigravity-cli:" + agyAcc1},
		"current_microdollars": {strconv.FormatInt(acc1Summary.Totals.TotalCost.Microdollars, 10)},
	}
	w = te.get(t, "/api/v1/usage/comparison?"+qCompare.Encode())
	assertStatus(t, w, http.StatusOK)
	cmpResp := decode[server.Comparison](t, w)
	assert.Equal(t, "2024-06-09", cmpResp.PriorFrom)
	assert.Positive(t, cmpResp.PriorTotalCost.Microdollars)

	// 6. Malformed and unknown-agent source_dir values fail with HTTP 400
	//    (including on the SSE stream before starting a 200 response).
	for _, endpoint := range []string{
		"/api/v1/usage/summary?source_dir=missing-colon",
		"/api/v1/usage/summary?source_dir=nonexistent:/tmp/foo",
		"/api/v1/usage/summary/stream?source_dir=missing-colon",
		"/api/v1/usage/hourly?from=2024-06-10&to=2024-06-10&source_dir=codex:",
	} {
		w := te.get(t, endpoint)
		assertStatus(t, w, http.StatusBadRequest)
	}
}
