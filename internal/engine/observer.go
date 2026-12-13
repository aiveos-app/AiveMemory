package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

type observed struct {
	id        string
	input     EventInput
	actor     memory.Principal
	directory string
}

type LearningProject struct {
	ProjectID string `json:"project_id"`
}

// Replay only locally eligible sources. It never resends a conversation to a model.
func (s *Service) Replay(ctx context.Context, p memory.Principal, in LearningProject) (map[string]int64, error) {
	if !p.Admin {
		return nil, memory.ErrForbidden
	}
	if !s.LearningEnabled {
		return nil, memory.ErrUnavailable
	}
	if !memory.ValidID(in.ProjectID) {
		return nil, memory.ErrInvalid
	}
	var n int64
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, "UPDATE observer_events SET pending=2 WHERE owner_id=? AND project_id=?", p.UserID, in.ProjectID)
		if err != nil {
			return err
		}
		n, err = r.RowsAffected()
		if err != nil {
			return err
		}
		return store.AuditTx(ctx, tx, p, "learning.replay", in.ProjectID)
	})
	return map[string]int64{"queued": n}, err
}

func (s *Service) observerLoop(ctx context.Context) {
	for ctx.Err() == nil {
		delay := 15 * time.Second
		for range 32 {
			found, err := s.observeNext(ctx, s.MaintenancePrincipal.UserID)
			if err != nil {
				s.report(err)
				break
			}
			if !found {
				break
			}
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// Hold one short transaction per turn. An interrupted batch remains pending
// and cannot produce partially attributed evidence.
func (s *Service) observeNext(ctx context.Context, owner string) (bool, error) {
	if !s.LearningEnabled {
		return false, nil
	}
	var found bool
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		var project, session, turn string
		var pending int
		err := tx.QueryRowContext(ctx, `SELECT project_id,session_key,turn_id,pending FROM observer_events WHERE owner_id=? AND pending>0 ORDER BY pending DESC,rowid LIMIT 1`, owner).Scan(&project, &session, &turn, &pending)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		args := []any{owner, project, session, turn}
		// Include a bounded session tail for failures that predate this turn.
		rows, err := tx.QueryContext(ctx, `WITH current AS (
			SELECT e.id,e.payload,o.actor,o.directory_id,COALESCE(e.occurred_at,e.created_at) stamp,e.rowid seq
			FROM observer_events o JOIN ingest_events e ON e.id=o.event_id
			WHERE o.owner_id=?1 AND o.project_id=?2 AND o.session_key=?3 AND o.turn_id=?4 AND e.payload<>'' AND e.expires_at>?5
			ORDER BY (o.pending>0) DESC,stamp DESC,seq DESC LIMIT 128
		), previous AS (
			SELECT e.id,e.payload,o.actor,o.directory_id,COALESCE(e.occurred_at,e.created_at) stamp,e.rowid seq
			FROM observer_events o JOIN ingest_events e ON e.id=o.event_id
			WHERE o.owner_id=?1 AND o.project_id=?2 AND o.session_key=?3 AND o.turn_id<>?4 AND e.payload<>'' AND e.expires_at>?5
			AND json_extract(CASE WHEN e.payload<>'' THEN e.payload ELSE '{}' END,'$.kind')='test_result'
			AND (COALESCE(e.occurred_at,e.created_at),e.rowid)<(SELECT stamp,seq FROM current ORDER BY stamp,seq LIMIT 1)
			AND COALESCE(e.occurred_at,e.created_at)>=(SELECT min(stamp) FROM current)-3600000
			ORDER BY stamp DESC,seq DESC LIMIT 12
		) SELECT id,payload,actor,directory_id FROM (SELECT * FROM current UNION ALL SELECT * FROM previous) ORDER BY stamp DESC,seq DESC`, append(args, store.Now().UnixMilli())...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var events []observed
		for rows.Next() {
			var ev observed
			var payload, actor string
			if err := rows.Scan(&ev.id, &payload, &actor, &ev.directory); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(payload), &ev.input); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(actor), &ev.actor); err != nil {
				return err
			}
			events = append(events, ev)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		var processed []string
		for _, ev := range events {
			if ev.input.TurnID == turn {
				processed = append(processed, ev.id)
			}
		}
		batch, _ := json.Marshal(processed)
		if _, err := tx.ExecContext(ctx, `UPDATE observer_events SET pending=0 WHERE owner_id=? AND project_id=? AND session_key=? AND turn_id=?
			AND (event_id IN (SELECT value FROM json_each(?)) OR event_id IN (SELECT id FROM ingest_events WHERE owner_id=? AND expires_at<=?))`, owner, project, session, turn, string(batch), owner, store.Now().UnixMilli()); err != nil {
			return err
		}
		slices.Reverse(events)
		checked := map[string]bool{}
		for _, ev := range events {
			key := digest([]any{ev.actor, ev.directory})
			if checked[key] {
				continue
			}
			if err := s.authorizeModelTurn(ctx, tx, ev.actor, ev.input, ev.directory); err != nil {
				if errors.Is(err, memory.ErrForbidden) || errors.Is(err, memory.ErrNotFound) {
					return nil
				}
				return err
			}
			checked[key] = true
		}
		if pending == 2 {
			for _, ev := range events {
				if ev.input.TurnID != turn {
					continue
				}
				if err := learnFromObservation(ctx, tx, ev.actor, ev.id, ev.input); err != nil {
					return err
				}
			}
		}
		return observePatterns(ctx, tx, session, turn, events)
	})
	return found, err
}

func shortExcerpt(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || !reusableText(text, 6144) || strings.Contains(strings.ToLower(text), "[redacted") || strings.Contains(text, "<INSTRUCTIONS>") || strings.Contains(text, "```") || memory.ContainsSecret(text) {
		return ""
	}
	r := []rune(text)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

func observePatterns(ctx context.Context, tx *sql.Tx, session, turn string, events []observed) error {
	var goal, report, verification string
	var ids []string
	var edited string
	failures := map[string]string{}
	var trace []observed
	var steps []string
	var stepIDs []string
	for _, ev := range events {
		in := ev.input
		if in.TurnID != turn {
			if _, ok := exactRecalledTest(in); ok {
				if *in.ExitCode != 0 {
					failures[in.ExactTestCommand] = ev.id
				} else {
					delete(failures, in.ExactTestCommand)
				}
			}
			continue
		}
		switch in.Kind {
		case "user_prompt", "decision", "correction":
			if excerpt := shortExcerpt(in.Summary, 64); excerpt != "" {
				goal = excerpt
				ids = append(ids, ev.id)
			}
		case "assistant_reply":
			if excerpt := shortExcerpt(in.Summary, 72); excerpt != "" {
				report = excerpt
				ids = append(ids, ev.id)
			}
		case "tool_activity":
			if in.Operation != nil {
				if in.Operation.Status != "done" {
					trace = nil
				} else if len(trace) == 0 || *trace[len(trace)-1].input.Operation != *in.Operation {
					trace = append(trace, ev)
				}
			}
			if fileChange.MatchString(in.Summary) {
				edited = ev.id
				ids = append(ids, ev.id)
			}
			step := toolStep(in.Summary)
			if step != "" && len(steps) > 0 && steps[len(steps)-1] == step {
				stepIDs[len(stepIDs)-1] = ev.id
			} else if step != "" {
				steps = append(steps, step)
				stepIDs = append(stepIDs, ev.id)
				if len(steps) > 4 {
					steps = steps[1:]
					stepIDs = stepIDs[1:]
				}
			}
		case "test_result":
			test, ok := exactRecalledTest(in)
			if !ok {
				continue
			}
			command := in.ExactTestCommand
			verification = fmt.Sprintf("%s 退出码 %d", command, *in.ExitCode)
			ids = append(ids, ev.id)
			if *in.ExitCode != 0 {
				failures[command] = ev.id
				continue
			}
			if edited != "" {
				if err := learnEditWorkflow(ctx, tx, ev.actor, ev.id, in, test, true); err != nil {
					return err
				}
			}
			if failure := failures[command]; failure != "" && edited != "" && slices.Index(ids, failure) < slices.Index(ids, edited) {
				claim := learnedClaim{Type: "procedural", Basis: "recovery", Topic: "auto:recovery:" + strings.TrimPrefix(test.Topic, "auto:test:"), Title: command + " 失败后的复验", Summary: command + " 失败后修改文件并复验通过。", Content: "1. " + command + " 失败时检查错误和相关文件。\n2. 修正后重新运行 " + command + "，以退出码确认结果。", Applicability: test.Applicability}
				if err := recordClaim(ctx, tx, ev.actor, ev.id, in, claim, true, failure, edited); err != nil {
					return err
				}
			}
			delete(failures, command)
			if len(trace) == 0 && len(steps) >= 2 && edited != "" && slices.Contains(stepIDs, edited) {
				path := strings.Join(steps, " → ") + " → " + command
				claim := learnedClaim{Type: "procedural", Basis: "sequence", Topic: "auto:sequence:" + digest(path), Title: "项目验证流程", Summary: path, Content: strings.Join(append(slices.Clone(steps), "运行 "+command+" 并检查结果"), "\n"), Applicability: test.Applicability}
				if err := recordClaim(ctx, tx, ev.actor, ev.id, in, claim, true, stepIDs...); err != nil {
					return err
				}
			}
		case "turn_status":
			if in.Summary != "Turn completed." {
				continue
			}
			if err := mineTrace(ctx, tx, ev, trace); err != nil {
				return err
			}
			if goal == "" || report == "" && verification == "" && edited == "" {
				continue
			}
			lines := []string{"目标：" + goal}
			if edited != "" {
				lines = append(lines, "已记录文件修改")
			}
			if verification != "" {
				lines = append(lines, "验证："+verification)
			}
			if report != "" {
				lines = append(lines, "助手自述："+report)
			}
			claim := learnedClaim{Type: "episodic", Basis: "handoff", Topic: "auto:handoff:" + session, Title: "最近会话交接", Summary: strings.Join(lines, "。"), Content: strings.Join(lines, "\n")}
			if err := recordClaim(ctx, tx, ev.actor, ev.id, in, claim, true, ids...); err != nil {
				return err
			}
		}
	}
	return nil
}

// Do not turn arbitrary tool names, paths, arguments or shell output into instructions.
func toolStep(summary string) string {
	switch {
	case fileChange.MatchString(summary):
		return "修改项目文件"
	case summary == "Web search was completed.":
		return "查阅相关资料"
	case summary == "Shell command (rg) was completed." || summary == "Shell command (grep) was completed.":
		return "检索项目代码"
	case summary == "Shell command (gofmt) was completed." || summary == "Shell command (prettier) was completed.":
		return "格式化修改"
	}
	return ""
}
