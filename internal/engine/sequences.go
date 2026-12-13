package engine

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
)

var actionID = regexp.MustCompile("^[a-z][a-z0-9.]{0,63}$")

func (o Operation) valid() bool {
	switch o.Tool {
	case "files", "shell", "tool", "mcp", "web":
	default:
		return false
	}
	return (o.Status == "done" || o.Status == "failed" || o.Status == "declined") && actionID.MatchString(o.Action) && useableClaimText(o.Action)
}

// Bound the number of distinct windows per turn. Singletons remain evidence,
// not visible candidates. Each session votes only once for a given window.
func mineTrace(ctx context.Context, tx *sql.Tx, end observed, trace []observed) error {
	if len(trace) < 2 {
		return nil
	}
	seen := map[string]bool{}
	var repeated []string
	for size := min(8, len(trace)); size >= 2; size-- {
		for i := len(trace) - size; i >= 0; i-- {
			var actions, refs []string
			for _, ev := range trace[i : i+size] {
				op := ev.input.Operation
				actions = append(actions, op.Tool+"."+op.Action)
				refs = append(refs, ev.id)
			}
			labels := trace[i+size-1].input.Environment
			topic := "auto:trace:" + digest([]any{actions, labels})
			if seen[topic] {
				continue
			}
			seen[topic] = true
			claim := learnedClaim{Topic: topic, Basis: "trace", Type: "procedural", Title: "重复工具流程", Summary: strings.Join(actions, " → "), Content: strings.Join(actions, "\n"), Applicability: labels}
			covered := false
			for _, longer := range repeated {
				if strings.Contains("\n"+longer+"\n", "\n"+claim.Content+"\n") {
					covered = true
					break
				}
			}
			if covered || len(claim.Summary) > 410 {
				continue
			}
			if err := recordClaim(ctx, tx, end.actor, end.id, end.input, claim, true, refs...); err != nil {
				return err
			}
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM automatic_memories WHERE owner_id=? AND project_id=? AND topic=? AND memory_id IS NOT NULL)`, end.actor.UserID, end.input.Scope.ProjectID, topic).Scan(&exists); err != nil {
				return err
			}
			if exists {
				repeated = append(repeated, claim.Content)
			}
			if len(seen) >= 48 {
				return nil
			}
		}
	}
	return nil
}
