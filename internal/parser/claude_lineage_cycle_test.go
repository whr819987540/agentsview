package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claudeFamilyParents parses every transcript of a family with sibling
// lineage and returns the parent and relationship of each file's session.
func claudeFamilyParents(
	t *testing.T, paths map[string]string,
) (map[string]string, map[string]RelationshipType) {
	t.Helper()
	parents := map[string]string{}
	rels := map[string]RelationshipType{}
	for id, path := range paths {
		results, _, err := claudeParseFile(
			t.Context(), path, "my_app", "local",
			claudeParseOptions{siblingLineage: true},
		)
		require.NoError(t, err)
		require.Len(t, results, 1, id)
		require.Equal(t, id, results[0].Session.ID)
		parents[id] = results[0].Session.ParentSessionID
		rels[id] = results[0].Session.RelationshipType
	}
	return parents, rels
}

// assertNoParentCycle follows every session's parent links and fails when
// one comes back to a session it already passed.
func assertNoParentCycle(t *testing.T, parents map[string]string) {
	t.Helper()
	for start := range parents {
		seen := map[string]bool{}
		for id := start; id != ""; id = parents[id] {
			if !assert.False(t, seen[id], "parent cycle through %s", id) {
				return
			}
			seen[id] = true
		}
	}
}

// prependDerivedFrom writes a derived-from record, as newer Claude Code
// versions write it, ahead of the transcript at path.
func prependDerivedFrom(t *testing.T, path string, links ...string) {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	id := filepath.Base(path)
	id = id[:len(id)-len(".jsonl")]
	record := lineageDerivedFromLine(id, links...) + "\n"
	require.NoError(t, os.WriteFile(path, append([]byte(record), content...), 0o644))
}

// appendDerivedFrom writes a late derived-from record after the transcript's
// chain entries, outside the leading head-sniff window.
func appendDerivedFrom(t *testing.T, path string, links ...string) {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	id := filepath.Base(path)
	id = id[:len(id)-len(".jsonl")]
	record := lineageDerivedFromLine(id, links...) + "\n"
	require.NoError(t, os.WriteFile(path, append(content, []byte(record)...), 0o644))
}

// A handoff that was later forked shares nearly all of its history with
// its own fork. Upstream's overlap election linked the two to each other
// on real transcripts of this shape. Every combination of lineage
// evidence must leave the family's parent links acyclic, and the evidence
// it carries must orient them.
func TestClaudeForkOfHandoffFamilyHasNoParentCycle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		opts        ptrFamilyOpts
		record      func(t *testing.T, paths map[string]string)
		wantParents map[string]string
		wantRels    map[string]RelationshipType
	}{
		{
			name: "pointers and interleaved records",
			opts: ptrFamilyOpts{
				continuedIn: true, forkCommand: true, interleave: true,
				trailingTurn: true,
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: ptrOrigID, ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrContID: RelContinuation,
				ptrFork2ID: RelFork,
			},
		},
		{
			// Without pointers or interleaved records, the handoff's
			// longest shared run is with its own fork, and the fork's is
			// with the handoff. Content cannot orient the pair, so the
			// fork's own <fork-source> notice decides it: the fork keeps
			// its link and the handoff fails open instead of linking back.
			name: "no evidence beyond content",
			opts: ptrFamilyOpts{trailingTurn: true},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: "", ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrFork2ID: RelFork,
			},
		},
		{
			// A fork that records its parent is never another
			// transcript's ancestor by content, so the unrecorded
			// handoff links to the original.
			name: "only the newest fork records its parent",
			opts: ptrFamilyOpts{trailingTurn: true},
			record: func(t *testing.T, paths map[string]string) {
				t.Helper()
				prependDerivedFrom(t, paths[ptrFork2ID], "fork:"+ptrContID)
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: ptrOrigID, ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrContID: RelContinuation,
				ptrFork2ID: RelFork,
			},
		},
		{
			// A late derived-from record on the newest fork must rule it
			// out as an ancestor of the unrecorded handoff, just like a
			// leading record.
			name: "only the newest fork records its parent late",
			opts: ptrFamilyOpts{trailingTurn: true},
			record: func(t *testing.T, paths map[string]string) {
				t.Helper()
				appendDerivedFrom(t, paths[ptrFork2ID], "fork:"+ptrContID)
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: ptrOrigID, ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrContID: RelContinuation,
				ptrFork2ID: RelFork,
			},
		},
		{
			// Even when the late-recorded descendant carries no bg stamp
			// (so reverse content election cannot catch the cycle), the
			// unrecorded handoff must not elect its own descendant.
			name: "non-bg descendant records its parent late",
			opts: ptrFamilyOpts{trailingTurn: true},
			record: func(t *testing.T, paths map[string]string) {
				t.Helper()
				raw, err := os.ReadFile(paths[ptrFork2ID])
				require.NoError(t, err)
				stripped := strings.ReplaceAll(string(raw), `"sessionKind":"bg",`, "")
				require.NoError(t, os.WriteFile(paths[ptrFork2ID], []byte(stripped), 0o644))
				appendDerivedFrom(t, paths[ptrFork2ID], "fork:"+ptrContID)
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: ptrOrigID, ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrContID: RelContinuation,
				ptrFork2ID: RelFork,
			},
		},
		{
			// Every copy records its parent. The handoff stays a
			// continuation because the original's continued-in record
			// names it; the /fork children are forks.
			name: "every copy records its parent",
			opts: ptrFamilyOpts{
				continuedIn: true, forkCommand: true, interleave: true,
				trailingTurn: true,
			},
			record: func(t *testing.T, paths map[string]string) {
				t.Helper()
				prependDerivedFrom(t, paths[ptrFork1ID], "fork:"+ptrOrigID)
				prependDerivedFrom(t, paths[ptrContID], "fork:"+ptrOrigID)
				prependDerivedFrom(t, paths[ptrFork2ID],
					"fork:"+ptrOrigID, "fork:"+ptrContID)
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: ptrOrigID, ptrFork2ID: ptrContID,
			},
			wantRels: map[string]RelationshipType{
				ptrFork1ID: RelFork, ptrContID: RelContinuation,
				ptrFork2ID: RelFork,
			},
		},
		{
			// Records naming each other cannot both hold. The larger
			// stem keeps its link, as the election does for twins.
			name: "two copies record each other",
			opts: ptrFamilyOpts{forkCommand: true, interleave: true},
			record: func(t *testing.T, paths map[string]string) {
				t.Helper()
				prependDerivedFrom(t, paths[ptrContID], "fork:"+ptrFork2ID)
				prependDerivedFrom(t, paths[ptrFork2ID], "fork:"+ptrContID)
			},
			wantParents: map[string]string{
				ptrOrigID: "", ptrFork1ID: ptrOrigID,
				ptrContID: "", ptrFork2ID: ptrContID,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			paths := ptrFamilyWith(t, tt.opts)
			if tt.record != nil {
				tt.record(t, paths)
			}
			parents, rels := claudeFamilyParents(t, paths)
			assertNoParentCycle(t, parents)
			assert.Equal(t, tt.wantParents, parents)
			for id, want := range tt.wantRels {
				assert.Equal(t, want, rels[id], id)
			}
		})
	}
}
