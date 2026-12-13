package retrieval

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
)

var resumeRequest = regexp.MustCompile(`(?i)^(?:继续(?:上次|之前|昨天|上一个|未完成|刚才|工作|任务|$)|接着上次|恢复上次|上次做到哪|resume\b|continue (?:from|where|the previous)|pick up where)`)
var commitRequest = regexp.MustCompile(`(?i)提交(?:代码|修改|更改|变更|前)|\bcommit\b`)

const (
	lessonContextMaxItems = 3
	lessonContextMaxBytes = 1100
	lessonContextMaxTime  = 200 * time.Millisecond
)

type LessonContextQuery struct {
	ProjectID     string            `json:"project_id"`
	Query         string            `json:"query,omitempty"`
	DirectoryID   string            `json:"directory_id,omitempty"`
	RunnerID      string            `json:"runner_id,omitempty"`
	ProviderID    string            `json:"provider_id,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

type LessonReference struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
}

type LessonContext struct {
	Items []LessonReference `json:"items"`
}

// ProjectLessons selects scoped references for an authorized project's first turn.
func (s *Service) ProjectLessons(ctx context.Context, p memory.Principal, q LessonContextQuery) (LessonContext, error) {
	out := LessonContext{Items: []LessonReference{}}
	if !p.Can("memory:read") {
		return out, memory.ErrForbidden
	}
	if !memory.ValidID(q.ProjectID) || len(q.Query) > 4096 || !utf8.ValidString(q.Query) || strings.ContainsRune(q.Query, 0) {
		return out, fmt.Errorf("%w: invalid lesson context query", memory.ErrInvalid)
	}
	scope, err := p.Resolve(memory.Scope{Kind: "project", ProjectID: q.ProjectID})
	if err != nil {
		return out, err
	}
	if memory.ContainsSecret(q.Query) {
		return out, nil
	}
	query := lessonSearchTerms(q.Query)
	if commitRequest.MatchString(q.Query) {
		query += " 提交前 before commit"
	}
	if strings.Contains(q.Query, "依赖") || strings.Contains(q.Query, "安装包") {
		query += " 管理依赖 包管理器"
	}
	if query == "" {
		return out, nil
	}

	ctx, cancel := context.WithTimeout(ctx, lessonContextMaxTime)
	defer cancel()
	if q.DirectoryID != "" {
		if err := s.Store.CheckDirectory(ctx, p, q.DirectoryID, q.RunnerID, q.ProviderID, q.ProjectID); err != nil {
			return out, err
		}
	}
	result, err := s.search(ctx, p, Query{Query: query, Scope: scope, Type: "lesson", Limit: 12, Applicability: q.Applicability}, false)
	if err != nil {
		return out, err
	}
	hits := result.Hits
	procedures, err := s.search(ctx, p, Query{Query: query, Scope: scope, Type: "procedural", Limit: 3, Applicability: q.Applicability}, false)
	if err != nil {
		return out, err
	}
	if len(procedures.Hits) > 0 && len(hits) > 0 {
		// Keep a relevant workflow near the top. Prefer its complete steps
		// when the leading lesson is the same test command.
		prioritized := []Hit{hits[0], procedures.Hits[0]}
		if cmd, ok := strings.CutPrefix(prioritized[1].topicKey, "auto:workflow:edit:"); ok && prioritized[0].topicKey == "auto:test:"+cmd {
			prioritized[0], prioritized[1] = prioritized[1], prioritized[0]
		}
		hits = append(prioritized, hits[1:]...)
		hits = append(hits, procedures.Hits[1:]...)
	} else {
		hits = append(hits, procedures.Hits...)
	}
	if trigger := taskTrigger(q.Query); trigger != "" {
		matched, err := s.triggeredLessons(ctx, p, scope, trigger, q.Applicability)
		if err != nil {
			return out, err
		}
		hits = append(matched, hits...)
	}
	if resumeRequest.MatchString(strings.TrimSpace(q.Query)) {
		// Select by event time rather than import or maintenance order.
		var id string
		err := s.Store.Reader().QueryRowContext(ctx, `SELECT m.id FROM memories m JOIN automatic_memories a ON a.memory_id=m.id
		JOIN observation_learning_evidence l ON l.owner_id=a.owner_id AND l.project_id=a.project_id AND l.topic=a.topic
		JOIN ingest_events e ON e.id=l.event_id WHERE m.user_id=? AND m.project_id=? AND m.scope_kind='project'
		AND m.status='active' AND m.type='episodic' AND a.topic LIKE 'auto:handoff:%' AND a.manual_override=0
		AND COALESCE(e.occurred_at,e.created_at)>? ORDER BY COALESCE(e.occurred_at,e.created_at) DESC,e.rowid DESC LIMIT 1`, p.UserID, q.ProjectID, time.Now().Add(-30*24*time.Hour).UnixMilli()).Scan(&id)
		if err == nil {
			if m, err := s.Store.Get(ctx, p, id); err == nil && m.Status == memory.Active && m.Scope == scope && len(m.Applicability) == 0 {
				hits = append([]Hit{hit(m, []string{"handoff"})}, hits...)
			}
		}
	}
	userScope := memory.Scope{Kind: "user", UserID: p.UserID}
	if p.Allows(userScope) {
		userHits, err := s.userLessons(ctx, p, query, scope, userScope, q.Applicability)
		if err != nil {
			return out, err
		}
		if len(userHits) > 0 && len(hits) >= lessonContextMaxItems {
			// Leave one item for relevant reusable guidance or a personal preference.
			combined := make([]Hit, 0, len(hits)+len(userHits))
			combined = append(combined, hits[0], hits[1], userHits[0])
			combined = append(combined, hits[2:]...)
			hits = append(combined, userHits[1:]...)
		} else {
			hits = append(hits, userHits...)
		}
	}
	// A learned edit workflow already includes its underlying test command.
	// Reserve only one slot even when the command also matches at user scope.
	seenTests := map[string]bool{}
	seenIDs := map[string]bool{}
	budget := lessonContextMaxBytes
	for _, hit := range hits {
		if len(hit.Conflicts) > 0 || seenIDs[hit.ID] {
			continue
		}
		command, isTest := strings.CutPrefix(hit.topicKey, "auto:test:")
		if !isTest {
			command, isTest = strings.CutPrefix(hit.topicKey, "auto:workflow:edit:")
		}
		if isTest && seenTests[command] {
			continue
		}
		title := lessonExcerpt(hit.Title, 140)
		summary := lessonExcerpt(hit.Summary, 280)
		if hit.Type == "procedural" {
			procedure, err := s.Store.Get(ctx, p, hit.ID)
			if err != nil || procedure.Version != hit.Revision || procedure.Status != memory.Active {
				continue
			}
			// Emit the complete workflow when it fits in the remaining context budget.
			steps := strings.Join(strings.Fields(procedure.Content), " ")
			if len(steps) > 420 {
				continue
			}
			summary = steps
		}
		size := len(hit.ID) + len(title) + len(summary)
		if title == "" || summary == "" || size > budget {
			continue
		}
		out.Items = append(out.Items, LessonReference{ID: hit.ID, Revision: hit.Revision, Title: title, Summary: summary})
		if isTest {
			seenTests[command] = true
		}
		seenIDs[hit.ID] = true
		budget -= size
		if len(out.Items) == lessonContextMaxItems {
			break
		}
	}
	if q.DirectoryID != "" && len(out.Items) > 0 {
		// Recheck before returning so a disable committed during the search
		// cannot expose references selected under the previous preference.
		if err := s.Store.CheckDirectory(ctx, p, q.DirectoryID, q.RunnerID, q.ProviderID, q.ProjectID); err != nil {
			return LessonContext{Items: []LessonReference{}}, err
		}
	}
	return out, nil
}

func (s *Service) userLessons(ctx context.Context, p memory.Principal, query string, project, user memory.Scope, applicability map[string]string) ([]Hit, error) {
	var candidates []Hit
	preferences, err := s.Store.List(ctx, p, memory.Filter{
		Scope: user, Type: "preference", Status: memory.Active, Limit: 4, Applicability: applicability,
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, preference := range preferences {
		if (preference.ValidFrom != nil && preference.ValidFrom.After(now)) ||
			(preference.ValidUntil != nil && !preference.ValidUntil.After(now)) {
			continue
		}
		// List intentionally shows memories with labels in the management UI.
		// Automatic context requires every label to be satisfied.
		if len(applicability) == 0 && len(preference.Applicability) != 0 {
			continue
		}
		candidates = append(candidates, hit(preference, []string{"preference"}))
	}
	for _, kind := range []string{"lesson", "procedural"} {
		result, err := s.search(ctx, p, Query{Query: query, Scope: user, Type: kind, Limit: 8, Applicability: applicability}, false)
		if err != nil {
			return nil, err
		}
		for _, h := range result.Hits {
			if len(h.Applicability) != 0 && len(applicability) != 0 || strings.HasPrefix(h.topicKey, "auto:") && len(h.Applicability) == 0 {
				candidates = append(candidates, h)
			}
		}
	}
	topics := make([]string, 0, len(candidates))
	for _, h := range candidates {
		if h.topicKey != "" {
			topics = append(topics, h.topicKey)
		}
	}
	overridden, err := s.Store.ActiveKnowledgeTopics(ctx, p, project, topics, applicability)
	if err != nil {
		return nil, err
	}
	hits := candidates[:0]
	for _, h := range candidates {
		if !overridden[h.topicKey] && len(h.Conflicts) == 0 {
			hits = append(hits, h)
		}
	}
	return hits, nil
}

func lessonSearchTerms(query string) string {
	var terms []string
	for _, term := range strings.Fields(query) {
		switch strings.ToLower(strings.TrimFunc(term, unicode.IsPunct)) {
		case "", "a", "an", "and", "are", "as", "at", "be", "by", "can", "could", "do", "for", "from", "how", "i", "in", "is", "it", "me", "of", "on", "or", "please", "should", "that", "the", "this", "to", "what", "when", "where", "which", "will", "with", "would", "you":
			continue
		}
		terms = append(terms, term)
	}
	return strings.Join(terms, " ")
}

func lessonExcerpt(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if len(text) <= limit {
		return text
	}
	const ellipsis = "…"
	index := limit - len(ellipsis)
	for !utf8.RuneStart(text[index]) {
		index--
	}
	return strings.TrimSpace(text[:index]) + ellipsis
}

func taskTrigger(query string) string {
	q := strings.ToLower(query)
	switch {
	case strings.Contains(q, "测试失败") || strings.Contains(q, "test failed") || strings.Contains(q, "pytest 失败"):
		return "test_failed"
	case commitRequest.MatchString(q):
		return "before_commit"
	case strings.Contains(q, "依赖") || strings.Contains(q, "安装包") || strings.Contains(q, "dependencies"):
		return "dependencies"
	case strings.Contains(q, "改完") || strings.Contains(q, "修改后") || strings.Contains(q, "after editing"):
		return "files_changed"
	case strings.Contains(q, "运行测试") || strings.Contains(q, "run tests"):
		return "validation"
	}
	return ""
}

func (s *Service) triggeredLessons(ctx context.Context, p memory.Principal, scope memory.Scope, trigger string, labels map[string]string) ([]Hit, error) {
	rows, err := s.Store.Reader().QueryContext(ctx, `SELECT m.id FROM memories m WHERE m.user_id=? AND m.project_id=? AND m.scope_kind='project'
	 AND m.status='active' AND m.type IN ('lesson','procedural') AND EXISTS(SELECT 1 FROM json_each(m.tags) WHERE value=?)
	 ORDER BY m.confidence DESC,m.updated_at DESC,m.id LIMIT 12`, p.UserID, scope.ProjectID, "trigger:"+trigger)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var hits []Hit
	now := time.Now()
	for _, id := range ids {
		m, err := s.Store.Get(ctx, p, id)
		if err != nil || m.Scope != scope || m.Status != memory.Active || m.ValidFrom != nil && m.ValidFrom.After(now) || m.ValidUntil != nil && !m.ValidUntil.After(now) {
			continue
		}

		valid := true
		for k, v := range m.Applicability {
			if actual, ok := labels[k]; !ok || actual != v {
				valid = false
				break
			}
		}
		if valid {
			h := hit(m, []string{trigger})
			if len(h.Conflicts) == 0 {
				hits = append(hits, h)
				break
			}
		}
	}
	return hits, nil
}
