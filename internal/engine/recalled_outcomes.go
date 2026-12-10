package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

func exactRecalledTest(in EventInput) (learnedClaim, bool) {
	if in.Kind != "test_result" || in.ExactTestCommand == "" || in.ExitCode == nil ||
		in.Summary != in.ExactTestCommand+" returned exit code "+strconv.Itoa(*in.ExitCode) {
		return learnedClaim{}, false
	}
	claim, _ := identifyClaim(in)
	return claim, claim.Topic != ""
}

// Reconcile a result and its receipt even when they arrive in either order.
func learnRecalledTestOutcome(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string, in EventInput) error {
	if in.Scope.Kind != "project" || in.Kind != "lesson_recall" && in.ExactTestCommand == "" {
		return nil
	}
	const payload = "CASE WHEN payload<>'' THEN payload ELSE '{}' END"
	const query = "SELECT id,payload,COALESCE(occurred_at,created_at) FROM ingest_events " +
		"WHERE owner_id=? AND runner_id=? AND payload<>'' AND json_extract(" + payload + ",'$.scope.project_id')=? " +
		"AND json_extract(" + payload + ",'$.provider_id')=? AND json_extract(" + payload + ",'$.session_id')=? " +
		"AND json_extract(" + payload + ",'$.turn_id')=? AND (json_extract(" + payload + ",'$.kind')='lesson_recall' " +
		"OR json_extract(" + payload + ",'$.exact_test_command') IS NOT NULL) " +
		"ORDER BY json_extract(" + payload + ",'$.kind')='lesson_recall' DESC,COALESCE(occurred_at,created_at) DESC,rowid DESC LIMIT 64"
	type source struct {
		id       string
		event    EventInput
		occurred int64
	}
	var receipt source
	results := make([]source, 0, 4)
	rows, err := tx.QueryContext(ctx, query, p.UserID, p.RunnerID, in.Scope.ProjectID, in.ProviderID, in.SessionID, in.TurnID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var item source
		var payload string
		if err := rows.Scan(&item.id, &payload, &item.occurred); err != nil {
			_ = rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(payload), &item.event); err != nil {
			_ = rows.Close()
			return err
		}
		if item.event.Kind == "lesson_recall" {
			receipt = item
		} else if _, valid := exactRecalledTest(item.event); valid {
			results = append(results, item)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil || receipt.id == "" {
		return err
	}
	for _, result := range results {
		if in.Kind == "test_result" && result.id != eventID {
			continue
		}
		// If both sources provide a clock, a result preceding the recall is unrelated.
		if result.event.OccurredAt != nil && receipt.event.OccurredAt != nil && result.occurred < receipt.occurred {
			continue
		}
		claim, _ := exactRecalledTest(result.event)
		for _, ref := range receipt.event.LessonReferences {
			evidence := memory.Evidence{
				RunnerID: p.RunnerID, ProviderID: result.event.ProviderID, SessionID: result.event.SessionID,
				TurnID: result.event.TurnID, ItemID: result.event.ItemID,
				Kind: "test_result", Reference: "recalled-test:" + result.id, ObservedAt: time.UnixMilli(result.occurred).UTC(),
			}
			if err := store.RecordRecalledTest(ctx, tx, in.Scope, ref.MemoryID, ref.Version, claim.Summary, claim.Applicability,
				result.id, receipt.id, evidence, *result.event.ExitCode == 0); err != nil {
				return err
			}
		}
	}
	return nil
}
