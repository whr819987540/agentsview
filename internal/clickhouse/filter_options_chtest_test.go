//go:build chtest

package clickhouse

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.kenn.io/agentsview/internal/clickhouse/chtest"
	"go.kenn.io/agentsview/internal/db"
	"go.kenn.io/agentsview/internal/dbtest"
	"go.kenn.io/agentsview/internal/storage"
)

// The filter menus list the same machines, projects, agents, and branches
// from the mirror as from the SQLite archive it was pushed from. Every
// session here is the only one of its machine, project, agent, and branch,
// so each list shows which sessions its query counts.
func TestFilterOptionsMatchSQLite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	local := dbtest.OpenTestDB(t)
	seed := func(name string, messages, userMessages int, opts ...func(*db.Session)) {
		dbtest.SeedSession(t, local, name, "project-"+name, append([]func(*db.Session){
			func(s *db.Session) {
				s.Machine, s.Agent, s.GitBranch = "machine-"+name, "agent-"+name, "branch-"+name
				s.MessageCount, s.UserMessageCount = messages, userMessages
			},
		}, opts...)...)
	}
	child := func(relationship string) func(*db.Session) {
		return func(s *db.Session) {
			s.ParentSessionID, s.RelationshipType = new("root"), relationship
		}
	}
	seed("root", 4, 2)
	seed("oneshot", 2, 1)
	seed("automated", 2, 1, func(s *db.Session) { s.IsAutomated = true })
	seed("empty", 0, 0)
	seed("subagent", 4, 2, child("subagent"))
	seed("fork", 4, 2, child("fork"))
	seed("trashed", 4, 2)
	require.NoError(t, local.SoftDeleteSession(ctx, "trashed"))

	dsn, database := chtest.FreshDatabase(t)
	target := Target{URL: dsn, Database: database}
	_, err := newTestSync(t, local, target, storage.PusherOptions{}).Push(ctx, false, nil)
	require.NoError(t, err)
	store, err := NewStore(ctx, target)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	for _, excludeOneShot := range []bool{false, true} {
		for _, excludeAutomated := range []bool{false, true} {
			t.Run(fmt.Sprintf("one-shot=%t automated=%t", !excludeOneShot, !excludeAutomated), func(t *testing.T) {
				wantMachines, err := local.GetMachines(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				require.Subset(t, wantMachines, []string{"machine-root", "machine-subagent", "machine-fork"})
				require.NotContains(t, wantMachines, "machine-trashed")
				machines, err := store.GetMachines(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				assert.Equal(t, wantMachines, machines)

				wantProjects, err := local.GetProjects(ctx, excludeOneShot, excludeAutomated, nil)
				require.NoError(t, err)
				projects, err := store.GetProjects(ctx, excludeOneShot, excludeAutomated, nil)
				require.NoError(t, err)
				assert.Equal(t, wantProjects, projects)

				wantAgents, err := local.GetAgents(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				agents, err := store.GetAgents(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				assert.Equal(t, wantAgents, agents)

				wantBranches, err := local.GetBranches(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				branches, err := store.GetBranches(ctx, excludeOneShot, excludeAutomated)
				require.NoError(t, err)
				assert.Equal(t, wantBranches, branches)
			})
		}
	}
}
