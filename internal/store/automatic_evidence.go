package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type AutomaticClaim struct {
	Topic         string            `json:"topic"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Type          string            `json:"type,omitempty"`
	Content       string            `json:"content,omitempty"`
	Value         string            `json:"value,omitempty"`
	Trigger       string            `json:"trigger,omitempty"`
	Basis         string            `json:"basis"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

type automaticEvidence struct {
	sources               []memory.Evidence
	latest                AutomaticClaim
	successes             int64
	failures              int64
	projects              int
	sessions              map[string]bool
	latestSuccess         time.Time
	latestFeedbackFailure time.Time
}

func readAutomaticEvidence(ctx context.Context, tx *sql.Tx, scope memory.Scope, topic string) (automaticEvidence, error) {
	const statement = `SELECT a.event_id,(SELECT json_group_array(source_id ORDER BY source_id) FROM observation_learning_sources d
	          WHERE d.event_id=a.event_id AND d.topic=a.topic),
		a.project_id,a.session_key,a.outcome,a.claim,COALESCE(e.occurred_at,e.created_at)
		FROM observation_learning_evidence a JOIN ingest_events e ON e.id=a.event_id
		WHERE a.owner_id=? AND a.topic=? AND (?='' OR a.project_id=?)
		ORDER BY COALESCE(e.occurred_at,e.created_at) DESC,e.rowid DESC`
	rows, err := tx.QueryContext(ctx, statement, scope.UserID, topic, scope.ProjectID, scope.ProjectID)
	if err != nil {
		return automaticEvidence{}, err
	}
	defer rows.Close()
	result := automaticEvidence{sessions: map[string]bool{}}
	seenSession := map[[2]string]bool{}
	projects := map[string]bool{}
	for rows.Next() {
		var eventID, refs, project, session, encoded string
		var passed bool
		var occurred int64
		if err := rows.Scan(&eventID, &refs, &project, &session, &passed, &encoded, &occurred); err != nil {
			return automaticEvidence{}, err
		}
		key := [2]string{project, session}
		if seenSession[key] {
			continue
		}
		seenSession[key] = true
		result.sessions[session] = true
		var claim AutomaticClaim
		if err := json.Unmarshal([]byte(encoded), &claim); err != nil {
			return automaticEvidence{}, err
		}
		if len(result.sources) == 0 {
			result.latest = claim
		}
		if result.latest.Value != "" && claim.Value != result.latest.Value {
			// A contradictory setting starts a new run of independent evidence.
			break
		}
		if claim.Basis == "project" && claim.Summary != result.latest.Summary {
			// A project convention can change value without changing topic.
			continue
		}
		observedAt := time.UnixMilli(occurred).UTC()
		if passed {
			result.successes++
			projects[project] = true
			if result.latestSuccess.IsZero() {
				result.latestSuccess = observedAt
			}
		} else {
			result.failures++
		}
		if len(result.sources) < 20 {
			var sources []string
			if err := json.Unmarshal([]byte(refs), &sources); err != nil {
				return automaticEvidence{}, err
			}
			add := func(id, kind string) {
				if len(result.sources) < 20 {
					result.sources = append(result.sources, memory.Evidence{Kind: kind, Reference: "observation:" + id, ObservedAt: observedAt})
				}
			}
			switch claim.Basis {
			case "personal", "project":
				add(eventID, "user_confirmation")
			case "test_result":
				add(eventID, "test_result")
			case "workflow", "sequence", "recovery":
				add(eventID, "test_result")
				for _, id := range sources {
					add(id, "observed_result")
				}
			case "trace":
				for _, id := range sources {
					add(id, "observed_result")
				}
			case "model", "handoff":
				for _, id := range sources {
					add(id, "derived")
				}
				if len(sources) == 0 {
					add(eventID, "derived")
				}
			default:
				add(eventID, "derived")
			}
		}
		if claim.Basis == "personal" {
			break
		}
	}
	result.projects = len(projects)
	return result, rows.Err()
}

func (e automaticEvidence) score(scope memory.Scope) (float64, bool) {
	points, threshold := int64(0), int64(70)
	if scope.Kind == "user" {
		threshold = 80
	}
	if e.successes > 0 {
		switch e.latest.Basis {
		case "personal":
			points = 90 - 20*e.failures
		case "project":
			points = 85 + 5*(e.successes-1) - 20*e.failures
		case "handoff":
			points = 80
		case "habit", "workflow", "recovery", "sequence", "trace":
			points = 40 + 15*(e.successes-1) - 20*e.failures
		case "model":
			points = 50 + 20*(e.successes-1) - 20*e.failures
		case "test_result":
			if scope.Kind == "project" {
				points = 50 + 20*(e.successes-1) - 20*e.failures
			} else if e.projects >= 2 {
				points = 80 + 5*int64(e.projects-2) - 15*e.failures
			}
		}
	}
	// Age from evidence time, never from maintenance writes or mere recalls.
	points = min(points, 95)
	if !e.latestSuccess.IsZero() {
		days := int64(Now().Sub(e.latestSuccess) / (24 * time.Hour))
		switch e.latest.Basis {
		case "handoff":
			if days >= 30 {
				points = 0
			}
		case "habit", "workflow", "sequence", "recovery", "trace", "model", "test_result":
			period := int64(30) * min(e.successes, 4)
			points -= 10 * (max(0, days) / period)
		}
	}
	points = max(0, points)
	rebutted := !e.latestFeedbackFailure.IsZero() && !e.latestFeedbackFailure.Before(e.latestSuccess)
	return float64(points) / 100, points >= threshold && !rebutted
}

func feedbackClaimDigest(summary string) string {
	return digest(normalizedContent(summary))
}

func (e *automaticEvidence) addFeedback(ctx context.Context, tx *sql.Tx, id string) error {
	const query = `SELECT f.outcome,f.applicability,ev.payload FROM memory_feedback f
		JOIN memory_evidence ev ON ev.id=f.evidence_id AND ev.memory_id=f.memory_id
		WHERE f.memory_id=? AND f.outcome IN ('success','failure') AND f.claim_digest IN ('',?)
		ORDER BY json_extract(ev.payload,'$.observed_at') DESC,f.rowid DESC`
	rows, err := tx.QueryContext(ctx, query, id, feedbackClaimDigest(e.latest.Summary))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var outcome, labels, payload string
		if err := rows.Scan(&outcome, &labels, &payload); err != nil {
			return err
		}
		var applicability map[string]string
		if err := json.Unmarshal([]byte(labels), &applicability); err != nil {
			return err
		}
		if !maps.Equal(applicability, e.latest.Applicability) {
			continue
		}
		var evidence memory.Evidence
		if err := json.Unmarshal([]byte(payload), &evidence); err != nil {
			return err
		}
		if evidence.SessionID != "" {
			session := digest(serialized([3]string{evidence.RunnerID, evidence.ProviderID, evidence.SessionID}))
			if e.sessions[session] {
				continue
			}
			e.sessions[session] = true
		}
		if outcome == "success" {
			e.successes++
			if evidence.ObservedAt.After(e.latestSuccess) {
				e.latestSuccess = evidence.ObservedAt
			}
		} else {
			e.failures++
			if evidence.ObservedAt.After(e.latestFeedbackFailure) {
				e.latestFeedbackFailure = evidence.ObservedAt
			}
		}
	}
	return rows.Err()
}
