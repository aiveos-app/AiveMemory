package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

var (
	replyPreference    = regexp.MustCompile(`(?i)^(?:(?:请)?(?:以后|今后|默认|始终)(?:都|请|一律|统一)*(?:用|使用)(中文|英文|英语)(?:回复|回答|交流|沟通)(?:我)?|(?:always|by default) (?:reply|respond|answer) (?:to me )?in (chinese|english))[。.！!]?$`)
	personalPreference = regexp.MustCompile(`(?i)^(?:我(?:更)?(?:偏好|习惯)|(?:i (?:prefer|always want)|my default is) )\s*(.+?)\s*[。.!！]?$`)
	projectConvention  = regexp.MustCompile(`(?i)^(?:(?:本项目|本仓库|这个项目|这个仓库|当前项目|当前仓库|我们项目)\s*(?:以后|今后|始终|统一|默认|必须|请|一律)|in this (?:project|repository|repo)[, ]|(?:this|the) (?:project|repository|repo) (?:should|will|must) )\s*(.+?)\s*[。.!！]?$`)
	projectPackageTool = regexp.MustCompile(`(?i)^(?:(?:都|只|统一|请)?(?:用|使用|采用)\s*|(?:always |only )?(?:use|using) )(npm|pnpm|yarn|bun)(?:[。.!！]|$)`)
	questionPhrase     = regexp.MustCompile(`(?i)^(?:是否|能否|能不能|可以|如果|能用|有没有|请问|could\b|can\b|should\b|would\b|how\b|what\b|if\b)|(?:吗|么|呢|[?？])$`)
)

type learnedClaim = store.AutomaticClaim

// Test practices use observed exit codes and static command names. Tool output
// and assistant assertions never qualify as confirmation of a successful run.
func verifiedTestClaim(summary string) learnedClaim {
	command, _, found := strings.Cut(summary, " returned exit code ")
	if !found {
		return learnedClaim{}
	}
	labels := map[string]string{}
	switch command {
	case "npm test", "npm run test":
		labels["language"], labels["package_manager"] = "node", "npm"
	case "pnpm test", "pnpm run test":
		labels["language"], labels["package_manager"] = "node", "pnpm"
	case "yarn test":
		labels["language"], labels["package_manager"] = "node", "yarn"
	case "bun test", "bun run test":
		labels["language"], labels["package_manager"] = "node", "bun"
	case "go test":
		labels["language"] = "go"
	case "cargo test":
		labels["language"] = "rust"
	case "pytest", "uv run pytest":
		labels["language"] = "python"
	case "dotnet test":
		labels["language"] = "dotnet"
	case "mvn test", "gradle test":
		labels["language"] = "java"
	default:
		return learnedClaim{}
	}
	return learnedClaim{Topic: "auto:test:" + strings.ReplaceAll(command, " ", "-"), Title: "运行项目测试",
		Summary: "使用 `" + command + "` 验证项目更改。", Basis: "test_result", Applicability: labels}
}

func identifyClaim(in EventInput) (learnedClaim, bool) {
	if in.Scope.Kind != "project" {
		return learnedClaim{}, false
	}
	if in.Kind == "test_result" && in.ExitCode != nil {
		_, reported, found := strings.Cut(in.Summary, " returned exit code ")
		if !found || reported != strconv.Itoa(*in.ExitCode) {
			return learnedClaim{}, false
		}
		claim := verifiedTestClaim(in.Summary)
		for key, value := range claim.Applicability {
			if in.Environment[key] != value {
				return learnedClaim{}, false
			}
		}
		return claim, *in.ExitCode == 0
	}
	if in.Kind != "user_prompt" && in.Kind != "decision" && in.Kind != "correction" {
		return learnedClaim{}, false
	}
	claims := statementClaims(in.Summary)
	if len(claims) == 0 {
		return learnedClaim{}, false
	}
	return claims[0], true
}

func packageClaim(tool string) learnedClaim {
	tool = strings.ToLower(tool)
	return learnedClaim{Topic: "auto:project:package-manager", Title: "项目约定", Basis: "project", Value: tool, Summary: "此仓库使用 `" + tool + "` 管理依赖。"}
}

func statementClaim(line string) (learnedClaim, bool) {
	for i, rule := range []*regexp.Regexp{packageCorrection, packageInstead} {
		if m := rule.FindStringSubmatch(line); m != nil && !strings.EqualFold(m[1], m[2]) {
			return packageClaim(m[1+i]), true
		}
	}
	if match := replyPreference.FindStringSubmatch(line); len(match) != 0 {
		language := "英语"
		if match[1] == "中文" || strings.EqualFold(match[2], "chinese") {
			language = "中文"
		}
		return learnedClaim{Topic: "auto:preference:reply-language", Title: "回复语言偏好",
			Summary: "默认使用" + language + "回复。", Basis: "personal"}, true
	}
	if match := projectConvention.FindStringSubmatch(line); len(match) != 0 {
		text := strings.TrimSpace(match[1])
		if !questionPhrase.MatchString(text) && useableClaimText(text) {
			topic := "auto:project:" + digest(strings.ToLower(text))
			if tool := projectPackageTool.FindStringSubmatch(text); len(tool) != 0 {
				return packageClaim(tool[1]), true
			}
			return learnedClaim{Topic: topic, Title: "项目约定", Summary: text, Basis: "project"}, true
		}
	}
	if match := personalPreference.FindStringSubmatch(line); len(match) != 0 {
		text := strings.TrimSpace(match[1])
		if !questionPhrase.MatchString(text) && useableClaimText(text) {
			topic := "auto:preference:" + digest(strings.ToLower(text))
			return learnedClaim{Topic: topic, Title: "个人偏好", Summary: text, Basis: "personal"}, true
		}
	}
	return learnedClaim{}, false
}

func useableClaimText(text string) bool {
	// Runner redactions indicate an incomplete statement and should stay in the timeline.
	return text != "" && !strings.Contains(strings.ToLower(text), "[redacted") && reusableText(text, 1024)
}

func learnFromObservation(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string, in EventInput) error {
	if err := learnRecalledTestOutcome(ctx, tx, p, eventID, in); err != nil {
		return err
	}
	if in.Scope.Kind == "project" && (in.Kind == "user_prompt" || in.Kind == "decision" || in.Kind == "correction") {
		for _, claim := range statementClaims(in.Summary) {
			if err := recordClaim(ctx, tx, p, eventID, in, claim, true); err != nil {
				return err
			}
		}
		return nil
	}
	claim, supported := identifyClaim(in)
	if claim.Topic == "" {
		return nil
	}
	if err := recordClaim(ctx, tx, p, eventID, in, claim, supported); err != nil {
		return err
	}
	return learnEditWorkflow(ctx, tx, p, eventID, in, claim, supported)
}

func recordClaim(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string, in EventInput, claim learnedClaim, supported bool, sources ...string) error {
	sessionKey := digest([3]string{p.RunnerID, in.ProviderID, in.SessionID})
	claim.Trigger = practiceTrigger(claim.Topic, claim.Summary)
	details, err := json.Marshal(claim)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO observation_learning_evidence(event_id,owner_id,project_id,topic,session_key,outcome,claim)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(event_id,topic) DO NOTHING`, eventID, p.UserID, in.Scope.ProjectID, claim.Topic, sessionKey, supported, string(details))
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	for _, source := range sources {
		if _, err := tx.ExecContext(ctx, "INSERT INTO observation_learning_sources(event_id,topic,source_id) VALUES(?,?,?) ON CONFLICT DO NOTHING", eventID, claim.Topic, source); err != nil {
			return err
		}
	}
	return refreshObservationLearning(ctx, tx, p.UserID, in.Scope.ProjectID, claim)
}

func deleteObservationLearning(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string) error {
	if err := store.DeleteRecalledTestEvidence(ctx, tx, p, eventID); err != nil {
		return err
	}
	const predicate = `owner_id=? AND (event_id=? OR (event_id,topic) IN
		(SELECT event_id,topic FROM observation_learning_sources WHERE source_id=?))`
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT project_id,claim FROM observation_learning_evidence WHERE `+predicate, p.UserID, eventID, eventID)
	if err != nil {
		return err
	}
	var affected []struct {
		project string
		claim   learnedClaim
	}
	for rows.Next() {
		var found struct {
			project string
			claim   learnedClaim
		}
		var encoded string
		if err := rows.Scan(&found.project, &encoded); err != nil {
			_ = rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(encoded), &found.claim); err != nil {
			_ = rows.Close()
			return err
		}
		affected = append(affected, found)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(affected) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM observation_learning_evidence WHERE `+predicate, p.UserID, eventID, eventID); err != nil {
		return err
	}
	for _, entry := range affected {
		if err := refreshObservationLearning(ctx, tx, p.UserID, entry.project, entry.claim); err != nil {
			return err
		}
	}
	return nil
}

func refreshObservationLearning(ctx context.Context, tx *sql.Tx, owner, project string, claim learnedClaim) error {
	if claim.Basis != "personal" {
		if err := refreshAutomaticTopic(ctx, tx, owner, project, claim); err != nil {
			return err
		}
	}
	if claim.Basis == "personal" || claim.Basis == "test_result" {
		return refreshAutomaticTopic(ctx, tx, owner, "", claim)
	}
	return nil
}

func refreshAutomaticTopic(ctx context.Context, tx *sql.Tx, owner, project string, claim learnedClaim) error {
	scope := memory.Scope{Kind: "project", UserID: owner, ProjectID: project}
	if project == "" {
		scope.Kind = "user"
	}
	// This authority exists only inside the ingest/delete transaction for data
	// attributed to this owner. Provider and API callers cannot request it.
	actor := memory.Principal{ID: "automatic-learning", UserID: owner, Admin: true}
	return store.RefreshAutomaticMemory(ctx, tx, actor, scope, claim.Topic)
}
