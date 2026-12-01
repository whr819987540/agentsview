package sync

import (
	"cmp"
	"context"
	"log"
	"slices"
	"time"

	"go.kenn.io/agentsview/internal/parser"
)

// lineageCycleMaxSteps bounds the ancestor walk that checks a lineage link.
// A family deeper than this is not checked past that depth.
const lineageCycleMaxSteps = 64

// lineageLink is a fork or continuation parent link a batch proposes.
type lineageLink struct {
	index         int
	child, parent string
	childStart    time.Time
	// forward reports a child that started before its parent. A fork or
	// continuation starts after the session it came from, so such a link
	// is the likelier mistake.
	forward bool
}

// refuseLineageParentCycles drops every fork or continuation parent link in
// batch that would close a parent cycle with the links already stored or
// accepted earlier in the batch. Parsers resolve lineage one transcript at
// a time from content and records the sibling transcripts hold, so two
// transcripts can each name the other, or a longer loop can form across
// files; the archive must stay a forest.
//
// Links are accepted in order: links to a parent that started no later
// than the child first, the older child first, then links that point to a
// younger parent. A link that would reach its own child within
// lineageCycleMaxSteps parent steps is refused, so the link nearer the
// family's root is the one kept. A refused session is stored without a
// parent, as a transcript whose lineage could not be resolved is.
func (e *Engine) refuseLineageParentCycles(
	ctx context.Context, batch []pendingWrite,
) error {
	proposed := make(map[string]string, len(batch))
	starts := make(map[string]time.Time, len(batch))
	var links []lineageLink
	for i, pw := range batch {
		id := applyIDPrefixToID(e.idPrefix, pw.sess.ID)
		starts[id] = pw.sess.StartedAt
		parent := applyIDPrefixToID(e.idPrefix, pw.sess.ParentSessionID)
		switch pw.sess.RelationshipType {
		case parser.RelFork, parser.RelContinuation:
			if parent != "" && parent != id {
				// Not linked until accepted below.
				proposed[id] = ""
				links = append(links, lineageLink{
					index: i, child: id, parent: parent,
					childStart: pw.sess.StartedAt,
				})
				continue
			}
		case parser.RelNone, parser.RelSubagent:
			// The guard covers fork and continuation links only; a
			// subagent's parent is stored as parsed.
		}
		proposed[id] = parent
	}
	if len(links) == 0 {
		return nil
	}

	stored := make(map[string]string)
	storedStart := make(map[string]time.Time)
	lookup := func(id string) (string, time.Time, error) {
		if parent, ok := stored[id]; ok {
			return parent, storedStart[id], nil
		}
		sess, err := e.db.GetSession(ctx, id)
		if err != nil {
			return "", time.Time{}, err
		}
		var parent string
		var started time.Time
		if sess != nil {
			parent = derefString(sess.ParentSessionID)
			if sess.StartedAt != nil {
				started, _ = time.Parse(time.RFC3339Nano, *sess.StartedAt)
			}
		}
		stored[id], storedStart[id] = parent, started
		return parent, started, nil
	}
	parentOf := func(id string) (string, error) {
		if parent, ok := proposed[id]; ok {
			return parent, nil
		}
		parent, _, err := lookup(id)
		return parent, err
	}

	for i := range links {
		link := &links[i]
		parentStart, ok := starts[link.parent]
		if !ok {
			var err error
			if _, parentStart, err = lookup(link.parent); err != nil {
				return err
			}
		}
		link.forward = !link.childStart.IsZero() && !parentStart.IsZero() &&
			link.childStart.Before(parentStart)
	}
	slices.SortStableFunc(links, func(a, b lineageLink) int {
		if a.forward != b.forward {
			if a.forward {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.childStart.UnixNano(), b.childStart.UnixNano())
	})

	for _, link := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		cyclic := false
		seen := make(map[string]bool)
		at := link.parent
		for range lineageCycleMaxSteps {
			if at == "" || seen[at] {
				break
			}
			if at == link.child {
				cyclic = true
				break
			}
			seen[at] = true
			next, err := parentOf(at)
			if err != nil {
				return err
			}
			at = next
		}
		if !cyclic {
			proposed[link.child] = link.parent
			continue
		}
		log.Printf(
			"session %s: dropping %s link to %s, which would make it its own ancestor",
			link.child, batch[link.index].sess.RelationshipType, link.parent,
		)
		sess := &batch[link.index].sess
		sess.ParentSessionID = ""
		sess.RelationshipType = parser.RelNone
		if sess.ForkPointUUID != nil {
			sess.ForkPointUUID = new(string)
		}
	}
	return nil
}
