package engine

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

var (
	packageCorrection = regexp.MustCompile(`(?i)^(?:(?:不对|更正|纠正|错了|correction|actually)[,，:： ]*)?(?:(?:这个项目|本项目|本仓库|这个仓库|这里|当前项目)\s*)?(?:请|应该|统一|只|改为)?(?:使用|改用|用|use )\s*(npm|pnpm|yarn|bun)\s*[,， ]+\s*(?:不要再?用|别再?用|不要再?使用|而不是|instead of |not )\s*(npm|pnpm|yarn|bun)[.]?$`)
	packageInstead    = regexp.MustCompile(`(?i)^(?:不要再?用|别再?用|不要再?使用|do not use )\s*(npm|pnpm|yarn|bun)\s*[,， ]+\s*(?:请)?(?:改用|使用|用|use )\s*(npm|pnpm|yarn|bun)[.]?$`)
	beforeCommit      = regexp.MustCompile(`(?i)^(?:(?:在)?提交(?:代码)?前(?:请|先|都|必须)?(?:跑|运行|执行)(?:一下|项目|全部|所有)?测试|(?:run (?:the )?tests before committing|before committing,? run (?:the )?tests))$`)
	sentenceEnd       = regexp.MustCompile("[。！？!?；;]|\\.([ \\t]+|$)")
	habitPrefix       = regexp.MustCompile("(?i)^(?:请|以后|今后|每次|都|始终|一律|务必|记得|please |always )+")
	habitStart        = regexp.MustCompile("(?i)^(?:请|please )?(?:以后|今后|每次|始终|一律|务必|不要再|记得|提交前|修改后|改完后|合并前|发布前|always |never |before committing|after editing|remember to )")
	transient         = regexp.MustCompile("(?i)本次|这次|这一次|暂时|仅限今天|临时|just this time|for now|this time only|[?？…]|[.]{3}$")
	fileChange        = regexp.MustCompile("^File changes \\([1-9][0-9]* files\\) was completed\\.$")
)

// Extract independent statements from the same event. Keep delimiters until
// questions are excluded. A later correction wins within a single message.
func statementClaims(summary string) []learnedClaim {
	if strings.Contains(strings.ToLower(summary), "[redacted") || strings.Contains(summary, "```") ||
		strings.Contains(summary, "~~~") || strings.Contains(summary, "<INSTRUCTIONS>") {
		return nil
	}
	var out []learnedClaim
	positions := map[string]int{}
	for _, line := range strings.Split(summary, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ">") || strings.ContainsAny(line, "“”\"「」") {
			continue
		}
		for _, raw := range strings.Split(sentenceEnd.ReplaceAllString(line, "$0\n"), "\n") {
			text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "-*• "))
			text = strings.TrimSpace(strings.TrimRight(text, "。！!；;"))
			if !useableClaimText(text) || transient.MatchString(text) || questionPhrase.MatchString(strings.TrimSuffix(text, ".")) {
				continue
			}
			claim, explicit := statementClaim(text)
			if !explicit {
				if !habitStart.MatchString(text) || len([]rune(text)) < 5 {
					continue
				}
				text = strings.TrimSuffix(strings.Join(strings.Fields(text), " "), ".")
				body := strings.TrimSpace(habitPrefix.ReplaceAllString(text, ""))
				if len([]rune(body)) < 3 {
					continue
				}
				if beforeCommit.MatchString(body) {
					body = "提交前运行测试"
					text = body
				}
				claim = learnedClaim{Basis: "habit", Title: "项目工作习惯", Summary: text,
					Topic: "auto:habit:" + digest(body)}
			}
			if i, ok := positions[claim.Topic]; ok {
				out[i] = claim
			} else if len(out) < 8 {
				positions[claim.Topic] = len(out)
				out = append(out, claim)
			}
		}
	}
	return out
}

// Only pair a successful file edit with an exact, environment-checked test.
// The test anchors the evidence. Deleting either event retracts the pair.
func learnEditWorkflow(ctx context.Context, tx *sql.Tx, p memory.Principal, id string, in EventInput, test learnedClaim, passed bool) error {
	if in.ExactTestCommand == "" || test.Basis != "test_result" {
		return nil
	}
	const payload = "CASE WHEN payload<>'' THEN payload ELSE '{}' END"
	const query = "SELECT id,json_extract(" + payload + ",'$.summary') FROM ingest_events " +
		"WHERE owner_id=? AND runner_id=? AND payload<>'' AND EXISTS(SELECT 1 FROM observer_events o WHERE o.event_id=ingest_events.id) AND json_extract(" + payload + ",'$.scope.project_id')=? " +
		"AND json_extract(" + payload + ",'$.provider_id')=? AND json_extract(" + payload + ",'$.session_id')=? " +
		"AND json_extract(" + payload + ",'$.turn_id')=? AND json_extract(" + payload + ",'$.kind')='tool_activity' " +
		"AND json_extract(" + payload + ",'$.summary') LIKE 'File changes (%) was completed.' " +
		"AND (occurred_at IS NOT NULL OR COALESCE(json_extract(" + payload + ",'$.historical'),0)=0) " +
		"AND (COALESCE(occurred_at,created_at),rowid)<(SELECT COALESCE(occurred_at,created_at),rowid FROM ingest_events WHERE id=?) " +
		"ORDER BY COALESCE(occurred_at,created_at) DESC,rowid DESC LIMIT 1"
	var source, summary string
	err := tx.QueryRowContext(ctx, query, p.UserID, p.RunnerID, in.Scope.ProjectID, in.ProviderID, in.SessionID, in.TurnID, id).Scan(&source, &summary)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !fileChange.MatchString(summary) {
		return nil
	}
	if err != nil {
		return err
	}
	claim := learnedClaim{Basis: "workflow", Type: "procedural", Topic: "auto:workflow:edit:" + strings.TrimPrefix(test.Topic, "auto:test:"),
		Title: "修改文件后的测试流程", Summary: "修改文件后" + test.Summary,
		Content: "1. 完成项目文件修改。\n2. " + test.Summary, Applicability: test.Applicability}
	return recordClaim(ctx, tx, p, id, in, claim, passed, source)
}
