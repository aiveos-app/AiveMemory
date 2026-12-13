package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// RefreshAutomaticMemory synchronizes one evidence-based topic inside the event transaction.
// An empty evidence set removes the derived record and its text from the search index.
func RefreshAutomaticMemory(ctx context.Context, tx *sql.Tx, p memory.Principal, scope memory.Scope, topic string) error {
	support, err := readAutomaticEvidence(ctx, tx, scope, topic)
	if err != nil {
		return err
	}
	confidence, activate := support.score(scope)
	claim := support.latest
	memoryType := "lesson"
	if claim.Basis == "personal" {
		memoryType = "preference"
	} else if claim.Type == "procedural" || claim.Type == "episodic" {
		memoryType = claim.Type
	}
	content := claim.Content
	if content == "" {
		content = claim.Summary
	}
	draft := memory.Draft{
		Scope: scope, TopicKey: topic, Type: memoryType, Title: claim.Title,
		Summary: claim.Summary, Content: content, Evidence: support.sources,
		Applicability: claim.Applicability, Activate: activate, Importance: 0.7,
	}
	if claim.Trigger != "" {
		draft.Tags = []string{"trigger:" + claim.Trigger}
	}
	const find = `SELECT memory_id,manual_override FROM automatic_memories WHERE owner_id=? AND project_id=? AND topic=?`
	var memoryID sql.NullString
	var manualOverride bool
	err = tx.QueryRowContext(ctx, find, scope.UserID, scope.ProjectID, topic).Scan(&memoryID, &manualOverride)
	if errors.Is(err, sql.ErrNoRows) {
		candidate := (claim.Basis == "trace" && support.successes >= 2) || claim.Basis == "model" || claim.Basis == "habit" || claim.Basis == "recovery" || claim.Basis == "sequence" ||
			(claim.Basis == "workflow" || claim.Basis == "test_result" && scope.Kind == "project") && support.successes > 0
		if !(draft.Activate || candidate && confidence > 0) || len(draft.Evidence) == 0 {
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
	if manualOverride || m.Status != memory.Active && m.Status != memory.Stale && m.Status != memory.Candidate {
		return nil
	}
	if err := support.addFeedback(ctx, tx, m.ID); err != nil {
		return err
	}
	confidence, activate = support.score(scope)
	status := automaticStatus(m.Status, activate)
	if confidence == 0 {
		status = memory.Stale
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
	if m.Summary == draft.Summary && m.Content == draft.Content && m.Status == status && m.Confidence == confidence &&
		m.SuccessCount == support.successes && m.FailureCount == support.failures {
		return nil
	}
	m.Summary, m.Content, m.Status = draft.Summary, draft.Content, status
	m.Confidence, m.SuccessCount, m.FailureCount = confidence, support.successes, support.failures
	if err := validateMemory(m); err != nil {
		return err
	}
	return saveChange(ctx, tx, p, &m, "Refreshed automatic learning evidence", "memory.auto_learn")
}

func automaticStatus(current string, activate bool) string {
	if activate {
		return memory.Active
	}
	if current == memory.Candidate {
		return memory.Candidate
	}
	return memory.Stale
}

func scoreAutomaticFeedback(ctx context.Context, tx *sql.Tx, m *memory.Memory) (bool, error) {
	var overridden bool
	err := tx.QueryRowContext(ctx, `SELECT manual_override FROM automatic_memories WHERE memory_id=?`, m.ID).Scan(&overridden)
	if errors.Is(err, sql.ErrNoRows) || overridden {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	support, err := readAutomaticEvidence(ctx, tx, m.Scope, m.TopicKey)
	if err != nil {
		return false, err
	}
	if err := support.addFeedback(ctx, tx, m.ID); err != nil {
		return false, err
	}
	confidence, activate := support.score(m.Scope)
	m.Confidence, m.SuccessCount, m.FailureCount = confidence, support.successes, support.failures
	m.Status = automaticStatus(m.Status, activate)
	return true, nil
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
