package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const turnLearningPrompt = extractionPrompt + " Extract at most two durable, project-specific engineering practices stated by the user or tied to a cited test result. Use type lesson and operation new. Cite the exact observations supporting the practice. Skip ordinary tasks, responses, speculation, commands lacking a reusable rationale, and observations about personal preferences. Use a short canonical topic_key and one canonical sentence in summary; equivalent practices should use the same wording. An empty proposals array is valid."

func (s *Service) learnCompletedTurn(ctx context.Context, job Job, turn EventInput) (any, error) {
	var processed int
	err := s.Store.Reader().QueryRowContext(ctx, `SELECT 1 FROM automatic_model_turns WHERE event_id=?`, job.eventID).Scan(&processed)
	if err == nil {
		return map[string]int{"learned_topics": 0}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	sources, kinds, err := s.turnLearningSources(ctx, job, turn)
	if err != nil {
		return nil, err
	}
	var out proposalEnvelope
	if len(sources) > 0 {
		if err := s.complete(ctx, turnLearningPrompt, sources, &out); err != nil {
			return nil, err
		}
	}
	learned := 0
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		// Revocation or source deletion can win while the model is running.
		var current string
		err := tx.QueryRowContext(ctx, `SELECT payload FROM ingest_events WHERE id=? AND owner_id=?`, job.eventID, job.actor.UserID).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) || err == nil && current == "" {
			return nil
		}
		if err != nil {
			return err
		}
		stamp, err := tx.ExecContext(ctx, `INSERT INTO automatic_model_turns(event_id) VALUES(?) ON CONFLICT DO NOTHING`, job.eventID)
		if err != nil {
			return err
		}
		if inserted, err := stamp.RowsAffected(); err != nil || inserted == 0 {
			return err
		}
		session := digest([3]string{job.actor.RunnerID, turn.ProviderID, turn.SessionID})
		for _, item := range out.Proposals[:min(len(out.Proposals), 2)] {
			claim, err := validateTurnClaim(ctx, tx, job.actor.UserID, item, kinds)
			if err != nil {
				return err
			}
			if claim.Topic == "" {
				continue
			}
			encoded, err := json.Marshal(claim)
			if err != nil {
				return err
			}
			result, err := tx.ExecContext(ctx, `INSERT INTO observation_learning_evidence(event_id,owner_id,project_id,topic,session_key,outcome,claim)
				VALUES(?,?,?,?,?,1,?) ON CONFLICT DO NOTHING`, job.eventID, job.actor.UserID, turn.Scope.ProjectID, claim.Topic, session, string(encoded))
			if err != nil {
				return err
			}
			if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
				if err != nil {
					return err
				}
				continue
			}
			for _, source := range item.EvidenceRefs {
				if _, err := tx.ExecContext(ctx, `INSERT INTO observation_learning_sources(event_id,topic,source_id) VALUES(?,?,?)`, job.eventID, claim.Topic, source); err != nil {
					return err
				}
			}
			if err := refreshObservationLearning(ctx, tx, job.actor.UserID, turn.Scope.ProjectID, claim); err != nil {
				return err
			}
			learned++
		}
		return nil
	})
	return map[string]int{"learned_topics": learned}, err
}

func (s *Service) turnLearningSources(ctx context.Context, job Job, turn EventInput) ([]modelSource, map[string]string, error) {
	const payload = "CASE WHEN payload<>'' THEN payload ELSE '{}' END"
	const selectSources = "SELECT id,payload FROM ingest_events WHERE owner_id=? AND runner_id=? AND payload<>'' " +
		"AND json_extract(" + payload + ",'$.scope.project_id')=? AND json_extract(" + payload + ",'$.provider_id')=? " +
		"AND json_extract(" + payload + ",'$.session_id')=? AND json_extract(" + payload + ",'$.turn_id')=? " +
		"AND json_extract(" + payload + ",'$.kind') IN ('user_prompt','assistant_reply','test_result') " +
		"ORDER BY CASE json_extract(" + payload + ",'$.kind') WHEN 'user_prompt' THEN 0 WHEN 'test_result' THEN 1 ELSE 2 END,id LIMIT 24"
	rows, err := s.Store.Reader().QueryContext(ctx, selectSources, job.actor.UserID, job.actor.RunnerID, turn.Scope.ProjectID, turn.ProviderID, turn.SessionID, turn.TurnID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	budget := s.MaxInputTokens
	if budget <= 0 {
		budget = 8000
	}
	used := len(turnLearningPrompt) + 2
	var sources []modelSource
	kinds := map[string]string{}
	userEvidence := false
	for rows.Next() {
		var id, encoded string
		if err := rows.Scan(&id, &encoded); err != nil {
			return nil, nil, err
		}
		var event EventInput
		if err := json.Unmarshal([]byte(encoded), &event); err != nil {
			return nil, nil, err
		}
		if !useableClaimText(event.Summary) {
			continue
		}
		if event.Kind == "test_result" {
			claim, successful := identifyClaim(event)
			if claim.Topic == "" || !successful {
				continue
			}
		}
		source := modelSource{ID: id, Kind: event.Kind, Title: event.Title, Summary: event.Summary, ExitCode: event.ExitCode}
		encodedSource, err := json.Marshal(source)
		if err != nil {
			return nil, nil, fmt.Errorf("encode automatic learning source: %w", err)
		}
		if used+len(encodedSource)+1 > budget {
			continue
		}
		used += len(encodedSource) + 1
		kinds[id] = source.Kind
		userEvidence = userEvidence || source.Kind == "user_prompt"
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if !userEvidence {
		return nil, nil, nil
	}
	return sources, kinds, nil
}

func validateTurnClaim(ctx context.Context, tx *sql.Tx, owner string, item proposal, kinds map[string]string) (learnedClaim, error) {
	title, summary := strings.TrimSpace(item.Title), strings.TrimSpace(item.Summary)
	topic := strings.ToLower(strings.Join(strings.Fields(item.TopicKey), " "))
	if item.Operation != "new" || item.Type != "lesson" || item.TargetID != "" ||
		title == "" || !useableClaimText(title) || len(title) > 240 ||
		topic == "" || !reusableText(topic, 120) || !useableClaimText(summary) ||
		len(item.EvidenceRefs) < 1 || len(item.EvidenceRefs) > 6 {
		return learnedClaim{}, nil
	}
	seen := map[string]bool{}
	anchored := false
	for _, id := range item.EvidenceRefs {
		kind := kinds[id]
		if kind == "" || seen[id] {
			return learnedClaim{}, nil
		}
		seen[id] = true
		var payload string
		err := tx.QueryRowContext(ctx, `SELECT payload FROM ingest_events WHERE owner_id=? AND id=?`, owner, id).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) || err == nil && payload == "" {
			return learnedClaim{}, nil
		}
		if err != nil {
			return learnedClaim{}, err
		}
		anchored = anchored || kind == "user_prompt" || kind == "test_result"
	}
	if !anchored {
		return learnedClaim{}, nil
	}
	canonical := strings.ToLower(strings.Join(strings.Fields(strings.TrimRight(summary, ".。!！")), " "))
	// An exact normalized statement must recur in independent sessions. A
	// model's shared title alone cannot combine different or contradictory advice.
	return learnedClaim{Topic: "auto:model:" + digest([2]string{topic, canonical}), Title: title, Summary: summary, Basis: "model"}, nil
}
