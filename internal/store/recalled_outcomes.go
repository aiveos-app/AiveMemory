package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// RecordRecalledTest accepts an ingest-verified result for an exact, current test instruction.
// Receipts and general turn outcomes never establish that an instruction was followed.
func RecordRecalledTest(ctx context.Context, tx *sql.Tx, scope memory.Scope, id string, version int64,
	summary string, applicability map[string]string, resultEventID, receiptEventID string, source memory.Evidence, passed bool) error {
	p := memory.Principal{ID: "automatic-learning", UserID: scope.UserID, Admin: true}
	m, err := get(ctx, tx, p, id)
	if errors.Is(err, memory.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Version != version || m.Scope != scope || m.Type != "lesson" || m.Status != memory.Active ||
		m.Summary != summary || m.Content != summary || strings.HasPrefix(m.TopicKey, "auto:test:") ||
		!maps.Equal(m.Applicability, applicability) || m.ValidUntil != nil && !m.ValidUntil.After(Now()) ||
		m.ValidFrom != nil && m.ValidFrom.After(Now()) {
		return nil
	}
	var verified bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_evidence WHERE memory_id=? AND json_extract(payload,'$.trust')='verified')`, id).Scan(&verified); err != nil || !verified {
		return err
	}
	evidence, err := normalizeEvidence(p, source)
	if err != nil {
		return err
	}
	session := digest(serialized([3]string{evidence.RunnerID, evidence.ProviderID, evidence.SessionID}))
	eventKey := "recalled-test:" + session
	var recorded bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_feedback WHERE memory_id=? AND event_key=?)`, id, eventKey).Scan(&recorded); err != nil || recorded {
		return err
	}
	evidence, err = addEvidence(ctx, tx, id, evidence)
	if err != nil {
		return err
	}
	outcome := "failure"
	if passed {
		outcome = "success"
	}
	eventDigest := digest(serialized([]any{evidence.Digest, outcome, applicability}))
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_feedback(memory_id,evidence_id,event_key,event_digest,outcome,applicability,claim_digest,result_event_id,recall_event_id,applied_version)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, id, evidence.ID, eventKey, eventDigest, outcome, serialized(applicability),
		feedbackClaimDigest(m.Summary), resultEventID, receiptEventID, m.Version+1); err != nil {
		return err
	}
	automatic, err := scoreAutomaticFeedback(ctx, tx, &m)
	if err != nil {
		return err
	}
	if !automatic {
		applyFeedbackOutcome(&m, outcome, applicability)
	}
	return saveChange(ctx, tx, p, &m, "Test result verified recalled instruction", "memory.feedback."+outcome)
}

func DeleteRecalledTestEvidence(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string) error {
	const find = `SELECT f.memory_id,f.evidence_id,f.outcome,f.applied_version FROM memory_feedback f
		JOIN memories m ON m.id=f.memory_id WHERE m.user_id=? AND (f.result_event_id=? OR f.recall_event_id=?)`
	rows, err := tx.QueryContext(ctx, find, p.UserID, eventID, eventID)
	if err != nil {
		return err
	}
	type deletion struct {
		id, evidenceID, outcome string
		version                 int64
	}
	var removals []deletion
	for rows.Next() {
		var item deletion
		if err := rows.Scan(&item.id, &item.evidenceID, &item.outcome, &item.version); err != nil {
			_ = rows.Close()
			return err
		}
		removals = append(removals, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range removals {
		m, err := get(ctx, tx, p, item.id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_evidence WHERE id=? AND memory_id=?`, item.evidenceID, m.ID); err != nil {
			return err
		}
		automatic, err := scoreAutomaticFeedback(ctx, tx, &m)
		if err != nil {
			return err
		}
		if !automatic {
			if item.outcome == "success" {
				m.SuccessCount = max(0, m.SuccessCount-1)
			} else {
				m.FailureCount = max(0, m.FailureCount-1)
				if m.Status == memory.Stale && m.Version == item.version && (m.ValidUntil == nil || m.ValidUntil.After(Now())) {
					m.Status = memory.Active
				}
			}
			m.Confidence = confidenceFromFeedback(m)
		}
		if err := saveChange(ctx, tx, p, &m, "Source for recalled test removed", "memory.feedback.source_deleted"); err != nil {
			return err
		}
	}
	return nil
}
