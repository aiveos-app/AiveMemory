package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

const (
	projectLearningConfidence = 70
	sharedLearningConfidence  = 80
)

var (
	replyPreference    = regexp.MustCompile(`(?i)^(?:(?:以后|今后|默认)(?:都|请|一律)?(?:用|使用)(中文|英文|英语)(?:回复|回答)|(?:always|by default) (?:reply|respond|answer) (?:to me )?in (chinese|english))(?:[。.！!]|$)`)
	personalPreference = regexp.MustCompile(`(?i)^(?:我(?:偏好|习惯)|(?:i (?:prefer|always want)|my default is) )\s*(.+?)\s*[。.!！]?$`)
	projectConvention  = regexp.MustCompile(`(?i)^(?:(?:本项目|本仓库|这个项目|这个仓库|当前项目)\s*(?:以后|今后|始终|统一|默认|必须|请)|in this (?:project|repository|repo)[, ]|(?:this|the) (?:project|repository|repo) (?:should|will|must) )\s*(.+?)\s*[。.!！]?$`)
	projectPackageTool = regexp.MustCompile(`(?i)^(?:(?:都|只|统一|请)?(?:用|使用|采用)\s*|(?:always |only )?(?:use|using) )(npm|pnpm|yarn|bun)(?:[。.!！]|$)`)
	questionPhrase     = regexp.MustCompile(`(?i)^(?:是否|能否|能不能|可以|如果|能用|有没有|请问|could\b|can\b|should\b|would\b|how\b|what\b|if\b)|(?:吗|么|呢|[?？])$`)
)

type learnedClaim struct {
	Topic         string            `json:"topic"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Basis         string            `json:"basis"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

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
	line := strings.TrimSpace(in.Summary)
	if strings.ContainsAny(line, "?？\r\n") || strings.HasSuffix(line, "吗。") {
		return learnedClaim{}, false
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
				topic = "auto:project:package-manager"
				text = "此仓库使用 `" + strings.ToLower(tool[1]) + "` 管理依赖。"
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
	claim, supported := identifyClaim(in)
	if claim.Topic == "" {
		return nil
	}
	sessionKey := digest([3]string{p.RunnerID, in.ProviderID, in.SessionID})
	details, err := json.Marshal(claim)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO observation_learning_evidence(event_id,owner_id,project_id,topic,session_key,outcome,claim)
		VALUES(?,?,?,?,?,?,?)`, eventID, p.UserID, in.Scope.ProjectID, claim.Topic, sessionKey, supported, string(details)); err != nil {
		return err
	}
	return refreshObservationLearning(ctx, tx, p.UserID, in.Scope.ProjectID, claim)
}

func deleteObservationLearning(ctx context.Context, tx *sql.Tx, p memory.Principal, eventID string) error {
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

type topicEvidence struct {
	sources   []memory.Evidence
	successes int64
	failures  int64
	projects  int
	latest    learnedClaim
}

func readTopicEvidence(ctx context.Context, tx *sql.Tx, owner, project string, claim learnedClaim) (topicEvidence, error) {
	const statement = `SELECT COALESCE((SELECT source_id FROM observation_learning_sources d
	          WHERE d.event_id=a.event_id AND d.topic=a.topic ORDER BY source_id LIMIT 1),a.event_id),
		a.project_id,a.session_key,a.outcome,a.claim,e.created_at
		FROM observation_learning_evidence a JOIN ingest_events e ON e.id=a.event_id
		WHERE a.owner_id=? AND a.topic=? AND (?='' OR a.project_id=?)
		ORDER BY e.rowid DESC`
	rows, err := tx.QueryContext(ctx, statement, owner, claim.Topic, project, project)
	if err != nil {
		return topicEvidence{}, err
	}
	defer rows.Close()
	result := topicEvidence{latest: claim}
	seenSession := map[[2]string]bool{}
	projects := map[string]bool{}
	for rows.Next() {
		var id, sourceProject, session, encoded string
		var passed bool
		var created int64
		if err := rows.Scan(&id, &sourceProject, &session, &passed, &encoded, &created); err != nil {
			return topicEvidence{}, err
		}
		sessionKey := [2]string{sourceProject, session}
		if seenSession[sessionKey] {
			continue
		}
		seenSession[sessionKey] = true
		if passed {
			result.successes++
			projects[sourceProject] = true
		} else {
			result.failures++
		}
		if len(result.sources) == 0 {
			if err := json.Unmarshal([]byte(encoded), &result.latest); err != nil {
				return topicEvidence{}, err
			}
		}
		if len(result.sources) < 20 {
			evidenceKind := "test_result"
			if claim.Basis == "model" {
				evidenceKind = "derived"
			} else if claim.Basis != "test_result" {
				evidenceKind = "user_confirmation"
			}
			result.sources = append(result.sources, memory.Evidence{
				Kind: evidenceKind, Reference: "observation:" + id, ObservedAt: time.UnixMilli(created).UTC(),
			})
		}
		if claim.Basis == "personal" {
			break
		}
	}
	result.projects = len(projects)
	return result, rows.Err()
}

func refreshAutomaticTopic(ctx context.Context, tx *sql.Tx, owner, project string, claim learnedClaim) error {
	support, err := readTopicEvidence(ctx, tx, owner, project, claim)
	if err != nil {
		return err
	}
	scope := memory.Scope{Kind: "project", UserID: owner, ProjectID: project}
	memoryType, threshold := "lesson", projectLearningConfidence
	if project == "" {
		scope.Kind, threshold = "user", sharedLearningConfidence
	}
	points := int64(0)
	if support.successes > 0 {
		switch claim.Basis {
		case "personal":
			memoryType, points = "preference", 90
		case "project":
			points = 85 + 5*(support.successes-1)
		case "model":
			points = 50 + 20*(support.successes-1)
		case "test_result":
			if project != "" {
				points = 50 + 20*(support.successes-1) - 20*support.failures
			} else if support.projects >= 2 {
				points = 80 + 5*int64(support.projects-2) - 15*support.failures
			}
		}
	} else if claim.Basis == "personal" {
		memoryType = "preference"
	}
	points = max(0, min(points, 95))
	draft := memory.Draft{
		Scope: scope, TopicKey: claim.Topic, Type: memoryType, Title: support.latest.Title,
		Summary: support.latest.Summary, Content: support.latest.Summary, Evidence: support.sources,
		Applicability: support.latest.Applicability, Activate: points >= int64(threshold), Importance: 0.7,
	}
	// This authority exists only inside the ingest/delete transaction for data
	// attributed to this owner. Provider and API callers cannot request it.
	actor := memory.Principal{ID: "automatic-learning", UserID: owner, Admin: true}
	return store.SaveAutomaticMemory(ctx, tx, actor, draft, float64(points)/100, support.successes, support.failures, claim.Basis == "model")
}
