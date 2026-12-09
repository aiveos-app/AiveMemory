package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// SaveAutomaticMemory synchronizes one evidence-based topic inside the event transaction.
// An empty evidence set removes the derived record and its text from the search index.
func SaveAutomaticMemory(ctx context.Context, tx *sql.Tx, p memory.Principal, draft memory.Draft, confidence float64, success, failure int64, retainCandidate bool) error {
	const find = `SELECT memory_id FROM automatic_memories WHERE owner_id=? AND project_id=? AND topic=?`
	scope := draft.Scope
	var memoryID sql.NullString
	err := tx.QueryRowContext(ctx, find, scope.UserID, scope.ProjectID, draft.TopicKey).Scan(&memoryID)
	if errors.Is(err, sql.ErrNoRows) {
		if !(draft.Activate || retainCandidate) || len(draft.Evidence) == 0 {
			return nil
		}
		// A manually configured rule for this topic has precedence.
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT id FROM memories WHERE user_id=? AND project_id IS ? AND scope_kind=? AND topic_key=? AND status='active'`,
			scope.UserID, nullableString(scope.ProjectID), scope.Kind, draft.TopicKey).Scan(&existing)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		record, err := createMemory(ctx, tx, p, draft, "Verified automatic learning", false)
		if err != nil {
			return err
		}
		memoryID = sql.NullString{String: record.ID, Valid: true}
		if _, err := tx.ExecContext(ctx, `INSERT INTO automatic_memories(owner_id,project_id,topic,memory_id) VALUES(?,?,?,?)`,
			scope.UserID, scope.ProjectID, draft.TopicKey, record.ID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// NULL is a tombstone following a manual permanent deletion.
	if !memoryID.Valid {
		return nil
	}
	m, err := get(ctx, tx, p, memoryID.String)
	if err != nil {
		return err
	}
	if len(draft.Evidence) == 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM automatic_memories WHERE memory_id=?`, m.ID); err != nil {
			return err
		}
		return deleteMemory(ctx, tx, p, m.ID, "memory.automatic_source_deleted")
	}
	if m.Status != memory.Active && m.Status != memory.Stale && m.Status != memory.Candidate {
		return nil
	}
	var editor string
	if err := tx.QueryRowContext(ctx, `SELECT author FROM memory_revisions WHERE memory_id=? AND version=?`, m.ID, m.Version).Scan(&editor); err != nil {
		return err
	}
	if editor != p.ID {
		return nil
	}
	status := memory.Stale
	if draft.Activate {
		status = memory.Active
	} else if m.Status == memory.Candidate {
		status = memory.Candidate
	}
	if status == memory.Active && m.Status != memory.Active {
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT id FROM memories WHERE user_id=? AND project_id IS ? AND scope_kind=? AND topic_key=? AND status='active'`,
			scope.UserID, nullableString(scope.ProjectID), scope.Kind, draft.TopicKey).Scan(&existing)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := refreshAutomaticEvidence(ctx, tx, p, m.ID, draft.Evidence); err != nil {
		return err
	}
	if m.Summary == draft.Summary && m.Status == status && m.Confidence == confidence &&
		m.SuccessCount == success && m.FailureCount == failure {
		return nil
	}
	m.Summary, m.Content, m.Status = draft.Summary, draft.Content, status
	m.Confidence, m.SuccessCount, m.FailureCount = confidence, success, failure
	if err := validateMemory(m); err != nil {
		return err
	}
	return saveChange(ctx, tx, p, &m, "Refreshed automatic learning evidence", "memory.auto_learn")
}

func refreshAutomaticEvidence(ctx context.Context, tx *sql.Tx, p memory.Principal, id string, sources []memory.Evidence) error {
	desired := map[string]bool{}
	for _, source := range sources {
		evidence, err := normalizeEvidence(p, source)
		if err != nil {
			return err
		}
		desired[evidence.Digest] = true
		if _, err := addEvidence(ctx, tx, id, evidence); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT digest FROM memory_evidence WHERE memory_id=? AND json_extract(payload,'$.reference') LIKE 'observation:%'`, id)
	if err != nil {
		return err
	}
	var obsolete []string
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			_ = rows.Close()
			return err
		}
		if !desired[digest] {
			obsolete = append(obsolete, digest)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, digest := range obsolete {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_evidence WHERE memory_id=? AND digest=?`, id, digest); err != nil {
			return err
		}
	}
	return nil
}
