package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func transitionAllowed(current, next string) bool {
	if current == next {
		return true
	}
	switch current {
	case memory.Candidate:
		return next == memory.Active || next == memory.Rejected
	case memory.Active:
		return next == memory.Stale || next == memory.Superseded || next == memory.Archived
	case memory.Stale:
		return next == memory.Active || next == memory.Archived
	case memory.Superseded, memory.Rejected:
		return next == memory.Archived
	case memory.Archived:
		return next == memory.Active
	default:
		return false
	}
}

func saveChange(ctx context.Context, tx *sql.Tx, p memory.Principal, m *memory.Memory, reason, action string) error {
	prior := m.Version
	m.Version++
	m.UpdatedAt = Now()
	result, err := tx.ExecContext(ctx, `UPDATE memories SET title=?,summary=?,content=?,tags=?,applicability=?,status=?,importance=?,confidence=?,success_count=?,failure_count=?,version=?,updated_at=?,valid_from=?,valid_until=?,content_hash=? WHERE id=? AND version=?`,
		m.Title, m.Summary, m.Content, serialized(m.Tags), serialized(m.Applicability), m.Status, m.Importance, m.Confidence, m.SuccessCount, m.FailureCount, m.Version, timestamp(m.UpdatedAt),
		nullableTime(m.ValidFrom), nullableTime(m.ValidUntil), digest(normalizedContent(m.Content)), m.ID, prior)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count != 1 {
		return memory.ErrConflict
	}
	if action == "memory.update" || action == "memory.supersede" || strings.HasPrefix(action, "memory.review.") {
		if _, err := tx.ExecContext(ctx, `UPDATE automatic_memories SET manual_override=1 WHERE memory_id=?`, m.ID); err != nil {
			return err
		}
	}
	if err := indexMemory(ctx, tx, *m); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_embeddings WHERE memory_id=? AND revision<>?`, m.ID, m.Version); err != nil {
		return err
	}
	if err := snapshot(ctx, tx, p, *m, reason); err != nil {
		return err
	}
	return AuditTx(ctx, tx, p, action, m.ID)
}

func (s *Store) Update(ctx context.Context, p memory.Principal, id string, u memory.Update) (memory.Memory, error) {
	if !p.Can("memory:update") {
		return memory.Memory{}, memory.ErrForbidden
	}
	if u.Status != nil && !p.Can("memory:review") {
		return memory.Memory{}, memory.ErrForbidden
	}
	if u.Version < 1 || !validText(u.Reason, 1024, true) || len(u.Evidence) > 24 || len(u.Relations) > 24 {
		return memory.Memory{}, fmt.Errorf("%w: update requires version and reason", memory.ErrInvalid)
	}
	var m memory.Memory
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		m, err = get(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if m.Version != u.Version {
			return memory.ErrConflict
		}
		if u.Status != nil {
			if *u.Status == memory.Active && m.Status != memory.Active || !transitionAllowed(m.Status, *u.Status) {
				return memory.ErrConflict
			}
			m.Status = *u.Status
		}
		if u.Title != nil {
			m.Title = *u.Title
		}
		if u.Summary != nil {
			m.Summary = *u.Summary
		}
		if u.Content != nil {
			if u.Summary == nil && m.Summary == preview(m.Content, 480) {
				m.Summary = preview(*u.Content, 480)
			}
			m.Content = *u.Content
		}
		if u.Tags != nil {
			m.Tags = *u.Tags
		}
		if u.Applicability != nil {
			m.Applicability = *u.Applicability
		}
		if u.Importance != nil {
			m.Importance = *u.Importance
		}
		if u.ValidFrom != nil {
			m.ValidFrom = u.ValidFrom
		}
		if u.ValidUntil != nil {
			m.ValidUntil = u.ValidUntil
		}
		if err := validateMemory(m); err != nil {
			return err
		}
		for _, item := range u.Evidence {
			e, err := normalizeEvidence(p, item)
			if err != nil {
				return err
			}
			if _, err := addEvidence(ctx, tx, m.ID, e); err != nil {
				return err
			}
		}
		for _, relation := range u.Relations {
			if err := linkRelation(ctx, tx, p, m, relation); err != nil {
				return err
			}
		}
		if err := saveChange(ctx, tx, p, &m, u.Reason, "memory.update"); err != nil {
			return err
		}
		return hydrateMemory(ctx, tx, p, &m)
	})
	return m, err
}

func (s *Store) Review(ctx context.Context, p memory.Principal, id string, r memory.Review) (memory.Memory, error) {
	if !p.Can("memory:review") {
		return memory.Memory{}, memory.ErrForbidden
	}
	if r.Version < 1 || !validText(r.Reason, 1024, true) {
		return memory.Memory{}, fmt.Errorf("%w: review requires version and reason", memory.ErrInvalid)
	}
	if r.Decision == "promote" {
		return s.promote(ctx, p, id, r)
	}
	if r.TargetScope != nil {
		return memory.Memory{}, fmt.Errorf("%w: only promotion takes a target scope", memory.ErrInvalid)
	}
	var next string
	switch r.Decision {
	case "approve", "activate", "restore", "replace":
		next = memory.Active
	case "reject":
		next = memory.Rejected
	case "stale":
		next = memory.Stale
	case "archive":
		next = memory.Archived
	default:
		return memory.Memory{}, fmt.Errorf("%w: unknown review decision", memory.ErrInvalid)
	}
	var m memory.Memory
	err := s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		m, err = get(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if m.Version != r.Version || m.Status == next || !transitionAllowed(m.Status, next) {
			return memory.ErrConflict
		}
		if next == memory.Active && m.ValidUntil != nil && !m.ValidUntil.After(Now()) {
			return fmt.Errorf("%w: extend validity before restoring an expired memory", memory.ErrConflict)
		}
		if r.Decision == "replace" {
			old, err := get(ctx, tx, p, r.TargetID)
			if err != nil {
				return err
			}
			if old.Version != r.TargetVersion || old.Scope != m.Scope || old.TopicKey == "" || old.TopicKey != m.TopicKey || old.Status != memory.Active {
				return memory.ErrConflict
			}
			old.Status = memory.Superseded
			if err := saveChange(ctx, tx, p, &old, r.Reason, "memory.supersede"); err != nil {
				return err
			}
			if err := linkRelation(ctx, tx, p, m, memory.Relation{TargetID: old.ID, Kind: "supersedes"}); err != nil {
				return err
			}
		}
		if next == memory.Active {
			e, err := normalizeEvidence(p, memory.Evidence{Kind: "user_confirmation", Reference: "review:" + m.ID + ":" + fmt.Sprint(m.Version)})
			if err != nil {
				return err
			}
			if _, err := addEvidence(ctx, tx, m.ID, e); err != nil {
				return err
			}
		}
		m.Status = next
		if err := saveChange(ctx, tx, p, &m, r.Reason, "memory.review."+r.Decision); err != nil {
			return err
		}
		return hydrateMemory(ctx, tx, p, &m)
	})
	return m, err
}

func (s *Store) promote(ctx context.Context, p memory.Principal, id string, r memory.Review) (memory.Memory, error) {
	if !p.Admin {
		return memory.Memory{}, memory.ErrForbidden
	}
	if r.TargetScope == nil || r.TargetScope.Kind != "project" && r.TargetScope.Kind != "user" {
		return memory.Memory{}, fmt.Errorf("%w: promotion requires a project or user scope", memory.ErrInvalid)
	}
	target, err := p.Resolve(*r.TargetScope)
	if err != nil {
		return memory.Memory{}, err
	}
	var promoted memory.Memory
	err = s.Write(ctx, func(tx *sql.Tx) error {
		source, err := get(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if source.Version != r.Version || source.Status != memory.Active || source.Scope == target ||
			source.ValidUntil != nil && !source.ValidUntil.After(Now()) {
			return memory.ErrConflict
		}
		key := digest(serialized([]any{source.ID, source.Version, target, r.Reason}))
		promoted, err = createMemory(ctx, tx, p, memory.Draft{
			Scope: target, TopicKey: source.TopicKey, Type: source.Type, Title: source.Title, Summary: source.Summary,
			Content: source.Content, Tags: source.Tags, Applicability: source.Applicability, Importance: source.Importance,
			ValidFrom: source.ValidFrom, ValidUntil: source.ValidUntil, Activate: true, IdempotencyKey: "promote:" + key,
			Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "promotion:" + key}},
		}, r.Reason, false)
		if err != nil {
			return err
		}
		// Link the same owner's two scopes in this explicit review path. The normal
		// relation API remains scope-exact and hydration filters the source's ID.
		result, err := tx.ExecContext(ctx, `INSERT INTO memory_relations(memory_id,target_id,kind) VALUES(?,?,'derived_from') ON CONFLICT DO NOTHING`, promoted.ID, source.ID)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		if err := AuditTx(ctx, tx, p, "memory.promote", promoted.ID); err != nil {
			return err
		}
		promoted.Relations = append(promoted.Relations, memory.Relation{MemoryID: promoted.ID, TargetID: source.ID, Kind: "derived_from"})
		return nil
	})
	return promoted, err
}

func (s *Store) Feedback(ctx context.Context, p memory.Principal, f memory.Feedback) (memory.Memory, error) {
	if !p.Can("memory:feedback") {
		return memory.Memory{}, memory.ErrForbidden
	}
	if !validText(f.IdempotencyKey, 256, false) {
		return memory.Memory{}, fmt.Errorf("%w: invalid feedback key", memory.ErrInvalid)
	}
	if f.Outcome == "not_applicable" {
		f.Outcome = "inapplicable"
	}
	if f.Outcome != "success" && f.Outcome != "failure" && f.Outcome != "inapplicable" {
		return memory.Memory{}, fmt.Errorf("%w: unknown feedback outcome", memory.ErrInvalid)
	}
	if err := validApplicability(f.Applicability); err != nil {
		return memory.Memory{}, err
	}
	e, err := normalizeEvidence(p, f.Evidence)
	if err != nil {
		return memory.Memory{}, err
	}
	if f.Outcome != "inapplicable" && e.Trust != "verified" {
		return memory.Memory{}, fmt.Errorf("%w: independent verified evidence is required", memory.ErrForbidden)
	}
	eventKey := f.IdempotencyKey
	if eventKey == "" {
		eventKey = e.Digest
	}
	eventDigest := digest(serialized([]any{e.Digest, f.Outcome, f.Applicability}))
	var m memory.Memory
	err = s.Write(ctx, func(tx *sql.Tx) error {
		var err error
		m, err = get(ctx, tx, p, f.MemoryID)
		if err != nil {
			return err
		}
		var existing string
		err = tx.QueryRowContext(ctx, `SELECT event_digest FROM memory_feedback WHERE memory_id=? AND (event_key=? OR evidence_id IN (SELECT id FROM memory_evidence WHERE memory_id=? AND digest=?)) LIMIT 1`, m.ID, eventKey, m.ID, e.Digest).Scan(&existing)
		if err == nil {
			if existing != eventDigest {
				return memory.ErrConflict
			}
			return hydrateMemory(ctx, tx, p, &m)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if f.Version > 0 && m.Version != f.Version || m.Status != memory.Active && m.Status != memory.Stale && m.Status != memory.Candidate {
			return memory.ErrConflict
		}
		var seen int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_evidence WHERE memory_id=? AND digest=?)`, m.ID, e.Digest).Scan(&seen); err != nil {
			return err
		}
		if seen == 1 {
			return fmt.Errorf("%w: source evidence cannot independently validate the same memory", memory.ErrConflict)
		}
		if f.Outcome != "inapplicable" {
			for key, value := range m.Applicability {
				if f.Applicability[key] != value {
					return fmt.Errorf("%w: feedback environment does not match memory", memory.ErrInvalid)
				}
			}
		}
		e, err = addEvidence(ctx, tx, m.ID, e)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_feedback(memory_id,evidence_id,event_key,event_digest,outcome,applicability,claim_digest) VALUES(?,?,?,?,?,?,?)`,
			m.ID, e.ID, eventKey, eventDigest, f.Outcome, serialized(f.Applicability), feedbackClaimDigest(m.Summary)); err != nil {
			return err
		}
		action := "memory.feedback." + f.Outcome
		if f.Outcome == "inapplicable" {
			if err := AuditTx(ctx, tx, p, action, m.ID); err != nil {
				return err
			}
			return hydrateMemory(ctx, tx, p, &m)
		}
		automatic, err := scoreAutomaticFeedback(ctx, tx, &m)
		if err != nil {
			return err
		}
		if !automatic {
			applyFeedbackOutcome(&m, f.Outcome, f.Applicability)
		}
		if err := saveChange(ctx, tx, p, &m, "independent feedback", action); err != nil {
			return err
		}
		return hydrateMemory(ctx, tx, p, &m)
	})
	return m, err
}

func applyFeedbackOutcome(m *memory.Memory, outcome string, applicability map[string]string) {
	if outcome == "success" {
		m.SuccessCount++
	} else {
		m.FailureCount++
		if m.Status == memory.Active && maps.Equal(m.Applicability, applicability) {
			m.Status = memory.Stale
		}
	}
	m.Confidence = confidenceFromFeedback(*m)
}

func confidenceFromFeedback(m memory.Memory) float64 {
	return float64(1+m.SuccessCount) / float64(2+m.SuccessCount+m.FailureCount)
}

func (s *Store) Delete(ctx context.Context, p memory.Principal, id string, version int64) error {
	if !p.Can("memory:delete") {
		return memory.ErrForbidden
	}
	if version < 1 {
		return fmt.Errorf("%w: delete requires version", memory.ErrInvalid)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		m, err := get(ctx, tx, p, id)
		if err != nil {
			return err
		}
		if m.Version != version {
			return memory.ErrConflict
		}
		return deleteMemory(ctx, tx, p, id, "memory.delete")
	})
}

func deleteMemory(ctx context.Context, tx *sql.Tx, p memory.Principal, id, action string) error {
	cte := `WITH RECURSIVE affected(id) AS (VALUES(?) UNION SELECT r.memory_id FROM memory_relations r JOIN affected a ON a.id=r.target_id WHERE r.kind='derived_from') `
	// Compute the closure before cascades remove the relations that connect it.
	if _, err := tx.ExecContext(ctx, cte+`DELETE FROM memory_fts WHERE rowid IN (SELECT m.rowid FROM memories m JOIN affected a ON a.id=m.id)`, id); err != nil {
		return err
	}
	if err := AuditTx(ctx, tx, p, action, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, cte+`DELETE FROM memories WHERE id IN (SELECT id FROM affected)`, id)
	return err
}
