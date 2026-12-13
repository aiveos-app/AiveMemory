package engine

import (
	"context"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// The portable format contains no principal, evidence, score, active state,
// raw session, or executable artifact. Imports always require local review.
type Practice struct {
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Action        string            `json:"action"`
	Trigger       string            `json:"trigger"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

type PracticeBundle struct {
	ProjectID string     `json:"project_id"`
	Items     []Practice `json:"items"`
}

type ExportSelection struct {
	ProjectID string   `json:"project_id"`
	IDs       []string `json:"ids"`
}

func practiceTrigger(topic, summary string) string {
	switch {
	case strings.HasPrefix(topic, "auto:trace:"):
		return "tool_sequence"
	case strings.HasPrefix(topic, "auto:handoff:"):
		return "resume"
	case strings.HasPrefix(topic, "auto:recovery:"):
		return "test_failed"
	case strings.HasPrefix(topic, "auto:workflow:edit:"), strings.HasPrefix(topic, "auto:sequence:"):
		return "files_changed"
	case strings.HasPrefix(topic, "auto:test:"):
		return "validation"
	case topic == "auto:project:package-manager":
		return "dependencies"
	case strings.Contains(summary, "提交前"), strings.Contains(strings.ToLower(summary), "before committing"):
		return "before_commit"
	default:
		return "task"
	}
}

func validPractice(item Practice) bool {
	if item.Type != "procedural" && item.Type != "lesson" || !validLabels(item.Applicability) || len(item.Title) > 240 || !useableClaimText(item.Title) || !useableClaimText(item.Summary) || strings.TrimSpace(item.Action) == "" || !reusableText(item.Action, 6144) || memory.ContainsSecret(item.Title+" "+item.Summary+" "+item.Action) {
		return false
	}
	switch item.Trigger {
	case "tool_sequence", "test_failed", "files_changed", "validation", "dependencies", "before_commit", "task":
		return true
	}
	return false
}

func (s *Service) ExportPractices(ctx context.Context, p memory.Principal, in ExportSelection) (PracticeBundle, error) {
	var out PracticeBundle
	if !p.Admin {
		return out, memory.ErrForbidden
	}
	if !memory.ValidID(in.ProjectID) || len(in.IDs) == 0 || len(in.IDs) > 24 {
		return out, memory.ErrInvalid
	}
	out.ProjectID = in.ProjectID
	for _, id := range in.IDs {
		m, err := s.Store.Get(ctx, p, id)
		if err != nil {
			return PracticeBundle{}, err
		}
		if m.Scope.Kind != "project" || m.Scope.ProjectID != in.ProjectID || m.Status != memory.Active || m.ValidUntil != nil && !m.ValidUntil.After(time.Now()) || m.ValidFrom != nil && m.ValidFrom.After(time.Now()) {
			return PracticeBundle{}, memory.ErrForbidden
		}
		item := Practice{m.Type, m.Title, m.Summary, m.Content, practiceTrigger(m.TopicKey, m.Summary), m.Applicability}
		if !validPractice(item) {
			return PracticeBundle{}, memory.ErrInvalid
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (s *Service) ImportPractices(ctx context.Context, p memory.Principal, in PracticeBundle) ([]memory.Memory, error) {
	if !p.Admin {
		return nil, memory.ErrForbidden
	}
	if !memory.ValidID(in.ProjectID) || len(in.Items) == 0 || len(in.Items) > 24 {
		return nil, memory.ErrInvalid
	}
	var drafts []memory.Draft
	for _, item := range in.Items {
		if !validPractice(item) {
			return nil, memory.ErrInvalid
		}
		key := digest(item)
		drafts = append(drafts, memory.Draft{Scope: memory.Scope{Kind: "project", ProjectID: in.ProjectID}, Type: item.Type,
			TopicKey: "import:" + key, Title: item.Title, Summary: item.Summary, Content: item.Action, Applicability: item.Applicability,
			Tags: []string{"trigger:" + item.Trigger}, IdempotencyKey: "practice:" + digest([]string{in.ProjectID, key}),
			Evidence: []memory.Evidence{{Kind: "import", Reference: "practice:" + key}}})
	}
	return s.Store.CreateBatch(ctx, p, drafts)
}

type LearnedItem struct {
	ID         string  `json:"id"`
	Version    int64   `json:"revision"`
	Trigger    string  `json:"trigger"`
	Summary    string  `json:"summary"`
	Status     string  `json:"status"`
	Confidence float64 `json:"confidence"`
	Support    int     `json:"support"`
	Failures   int     `json:"failures"`
	Recalls    int     `json:"recalls"`
}

type LearningReport struct {
	Recent     []LearnedItem  `json:"recent"`
	Pending    int            `json:"pending_events"`
	Sessions   int            `json:"sessions"`
	Counts     map[string]int `json:"counts"`
	Promotions []string       `json:"promotion_candidates"`
}

func (s *Service) LearningReport(ctx context.Context, p memory.Principal, in LearningProject) (LearningReport, error) {
	out := LearningReport{Recent: []LearnedItem{}, Counts: map[string]int{}, Promotions: []string{}}
	if !p.Admin {
		return out, memory.ErrForbidden
	}
	if !memory.ValidID(in.ProjectID) {
		return out, memory.ErrInvalid
	}
	err := s.Store.Reader().QueryRowContext(ctx, `SELECT count(CASE WHEN pending>0 THEN 1 END),count(DISTINCT session_key)
 FROM observer_events WHERE owner_id=? AND project_id=?`, p.UserID, in.ProjectID).Scan(&out.Pending, &out.Sessions)
	if err != nil {
		return out, err
	}
	rows, err := s.Store.Reader().QueryContext(ctx, `SELECT m.status,count(*) FROM memories m JOIN automatic_memories a ON m.id=a.memory_id
 WHERE a.owner_id=? AND a.project_id=? GROUP BY m.status`, p.UserID, in.ProjectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return out, err
		}
		out.Counts[status] = n
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	recent, err := s.Store.Reader().QueryContext(ctx, `SELECT m.id,m.version,m.topic_key,m.summary,m.status,m.confidence,m.success_count,m.failure_count,m.recall_count
	FROM memories m JOIN automatic_memories a ON a.memory_id=m.id
	WHERE a.owner_id=? AND a.project_id=? ORDER BY m.updated_at DESC,m.id LIMIT 30`, p.UserID, in.ProjectID)
	if err != nil {
		return out, err
	}
	defer recent.Close()
	for recent.Next() {
		var item LearnedItem
		var topic string
		if err := recent.Scan(&item.ID, &item.Version, &topic, &item.Summary, &item.Status, &item.Confidence, &item.Support, &item.Failures, &item.Recalls); err != nil {
			return out, err
		}
		item.Trigger = practiceTrigger(topic, item.Summary)
		out.Recent = append(out.Recent, item)
	}
	if err := recent.Err(); err != nil {
		return out, err
	}
	// Require independent projects, the same action and matching environment.
	// Sharing remains an explicit versioned review, never an automatic scope change.
	candidates, err := s.Store.Reader().QueryContext(ctx, `SELECT m.id FROM memories m JOIN memories n
 ON m.user_id=n.user_id AND m.content_hash=n.content_hash AND m.applicability=n.applicability AND m.type=n.type
 WHERE m.user_id=? AND m.project_id=? AND m.scope_kind='project' AND n.scope_kind='project'
 AND m.status='active' AND n.status='active' AND m.type IN ('lesson','procedural')
 AND m.confidence>=0.8 AND n.confidence>=0.8 AND m.topic_key LIKE 'auto:%'
 AND n.topic_key=m.topic_key AND m.project_id<>n.project_id
 AND NOT EXISTS(SELECT 1 FROM memories u WHERE u.user_id=m.user_id AND u.scope_kind='user' AND u.status='active' AND u.topic_key=m.topic_key)
 GROUP BY m.id ORDER BY m.id LIMIT 50`, p.UserID, in.ProjectID)
	if err != nil {
		return out, err
	}
	defer candidates.Close()
	for candidates.Next() {
		var id string
		if err := candidates.Scan(&id); err != nil {
			return out, err
		}
		out.Promotions = append(out.Promotions, id)
	}
	return out, candidates.Err()
}
