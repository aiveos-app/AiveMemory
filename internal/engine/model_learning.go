package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
)

const turnLearningPrompt = extractionPrompt + " Extract at most two durable, project-specific engineering practices stated by the user or tied to a cited test result. Use type lesson and operation new. Use topic_key project-test-command when the user explicitly states the default test command and a successful test confirms it. Cite both observations. For a reusable multi-step workflow grounded in both user instructions and a successful test, type procedural is also allowed. Put the verified steps on separate lines in content. Cite the exact observations supporting the practice. Skip ordinary tasks, responses, speculation, commands lacking a reusable rationale, and observations about personal preferences. Use a short canonical topic_key and a canonical sentence in summary. An empty proposals array is valid." + briefInstruction

var projectTestCommand = regexp.MustCompile("(?i)^(?:the (?:default|project) test command is|(?:本项目|本仓库)(?:默认)?测试命令(?:是|为|[:：]))\\s*(.+?)\\s*[。.]?$")

func canonicalTestCommand(command string) string {
	command = strings.ToLower(strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(command), "`'\"")), " "))
	switch command {
	case "npm run test", "pnpm run test", "yarn run test", "bun run test":
		command = strings.Replace(command, " run test", " test", 1)
	}
	return command
}

func (s *Service) learnCompletedTurn(ctx context.Context, job Job, turn EventInput) (any, error) {
	var processed int
	err := s.Store.Reader().QueryRowContext(ctx, `SELECT 1 FROM automatic_model_turns WHERE event_id=?`, job.eventID).Scan(&processed)
	if err == nil {
		return map[string]int{"learned_topics": 0}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := s.checkTurnLearning(ctx, job); err != nil {
		return nil, err
	}
	sources, kinds, err := s.turnLearningSources(ctx, job, turn)
	if err != nil {
		return nil, err
	}
	var out proposalEnvelope
	if len(sources) > 0 {
		sources, err = s.priorBrief(ctx, job, turn, sources)
		if err != nil {
			return nil, err
		}
		kinds = map[string]string{}
		for _, src := range sources {
			if src.Kind != "previous_handoff" {
				kinds[src.ID] = src.Kind
			}
		}
		if err := s.complete(ctx, turnLearningPrompt, sources, &out); err != nil {
			return nil, err
		}
	}
	learned := 0
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := s.checkTurnLearningTx(ctx, tx, job); err != nil {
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
		if err := saveBrief(ctx, tx, job, turn, session, out.Handoff, sources, kinds); err != nil {
			return err
		}
		for _, item := range out.Proposals[:min(len(out.Proposals), 2)] {
			claim, err := validateTurnClaim(ctx, tx, job.actor.UserID, item, kinds)
			if err != nil {
				return err
			}
			if claim.Topic == "" {
				continue
			}
			claim.Trigger = practiceTrigger(claim.Topic, claim.Summary)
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
		"AND EXISTS (SELECT 1 FROM observer_events o JOIN observer_events c ON c.event_id=? AND c.actor=o.actor AND c.directory_id=o.directory_id WHERE o.event_id=ingest_events.id) " +
		"AND json_extract(" + payload + ",'$.scope.project_id')=? AND json_extract(" + payload + ",'$.provider_id')=? " +
		"AND json_extract(" + payload + ",'$.session_id')=? AND json_extract(" + payload + ",'$.turn_id')=? " +
		"AND json_extract(" + payload + ",'$.kind') IN ('user_prompt','assistant_reply','test_result','tool_activity','correction','decision') " +
		"ORDER BY CASE json_extract(" + payload + ",'$.kind') WHEN 'user_prompt' THEN 0 WHEN 'assistant_reply' THEN 1 WHEN 'test_result' THEN 2 ELSE 3 END,COALESCE(occurred_at,created_at),rowid LIMIT 24"
	rows, err := s.Store.Reader().QueryContext(ctx, selectSources, job.actor.UserID, job.actor.RunnerID, job.eventID, turn.Scope.ProjectID, turn.ProviderID, turn.SessionID, turn.TurnID)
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
		if event.Kind == "correction" || event.Kind == "decision" {
			event.Kind = "user_prompt"
		}
		if !useableClaimText(event.Summary) {
			continue
		}
		if event.Kind == "test_result" {
			claim, successful := identifyClaim(event)
			if claim.Topic == "" {
				continue
			}
			if !successful {
				event.Kind = "failed_test"
			}
		}
		if event.Kind == "tool_activity" {
			if event.Operation == nil {
				continue
			}
			event.Summary = event.Operation.Tool + "." + event.Operation.Action + " " + event.Operation.Status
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
	if item.Operation != "new" || (item.Type != "lesson" && item.Type != "procedural") || item.TargetID != "" ||
		title == "" || !useableClaimText(title) || len(title) > 240 ||
		topic == "" || !reusableText(topic, 120) || !useableClaimText(summary) ||
		len(item.EvidenceRefs) < 1 || len(item.EvidenceRefs) > 6 {
		return learnedClaim{}, nil
	}
	seen := map[string]bool{}
	var (
		anchored, stated, tested  bool
		testApplicability         map[string]string
		defaultTest, verifiedTest string
	)
	defaultCommand := item.Type == "lesson" && topic == "project-test-command"
	for _, id := range item.EvidenceRefs {
		kind := kinds[id]
		if kind == "" || kind == "failed_test" || seen[id] {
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
		stated = stated || kind == "user_prompt"
		if (item.Type == "procedural" || defaultCommand) && kind == "test_result" {
			var event EventInput
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				return learnedClaim{}, err
			}
			claim, valid := exactRecalledTest(event)
			if !valid || *event.ExitCode != 0 || tested && !maps.Equal(testApplicability, claim.Applicability) {
				return learnedClaim{}, nil
			}
			command := canonicalTestCommand(event.ExactTestCommand)
			if defaultCommand && tested && command != verifiedTest {
				return learnedClaim{}, nil
			}
			verifiedTest = command
			tested, testApplicability = true, claim.Applicability
		}
		if defaultCommand && kind == "user_prompt" {
			var event EventInput
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				return learnedClaim{}, err
			}
			if match := projectTestCommand.FindStringSubmatch(strings.TrimSpace(event.Summary)); len(match) > 0 {
				command := canonicalTestCommand(match[1])
				if defaultTest != "" && defaultTest != command {
					return learnedClaim{}, nil
				}
				defaultTest = command
			}
		}
	}
	if !anchored {
		return learnedClaim{}, nil
	}
	canonical := strings.ToLower(strings.Join(strings.Fields(strings.TrimRight(summary, ".。!！")), " "))
	if defaultCommand {
		if defaultTest == "" || !tested || defaultTest != verifiedTest {
			return learnedClaim{}, nil
		}
		claim := verifiedTestClaim(verifiedTest + " returned exit code 0")
		claim.Topic = "auto:model:project-test-command:" + digest(testApplicability)
		claim.Title = "项目默认测试命令"
		claim.Summary = "此项目默认使用 `" + verifiedTest + "` 验证更改。"
		claim.Basis, claim.Value = "model", verifiedTest
		return claim, nil
	}
	if item.Type == "procedural" {
		content := strings.TrimSpace(item.Content)
		if !stated || !tested || !reusableText(content, 2048) || !strings.Contains(content, "\n") {
			return learnedClaim{}, nil
		}
		steps := strings.Join(strings.Fields(content), " ")
		if len(steps) > 420 {
			return learnedClaim{}, nil
		}
		return learnedClaim{Topic: "auto:procedure:" + digest([]any{topic, canonical, steps, testApplicability}), Title: title,
			Summary: summary, Content: content, Type: "procedural", Basis: "model", Applicability: testApplicability}, nil
	}
	if beforeCommit.MatchString(canonical) {
		canonical = "提交前运行测试"
		topic = "before-commit-testing"
	}
	// An exact normalized statement must recur in independent sessions. A
	// model's shared title alone cannot combine different or contradictory advice.
	return learnedClaim{Topic: "auto:model:" + digest([2]string{topic, canonical}), Title: title, Summary: summary, Basis: "model"}, nil
}
