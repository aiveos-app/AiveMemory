package retrieval

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
)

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
	if len(procedures.Hits) > 0 && len(hits) >= 2 {
		// Keep room for a relevant workflow alongside the highest-ranked lesson.
		prioritized := []Hit{hits[0], procedures.Hits[0]}
		hits = append(prioritized, hits[1:]...)
		hits = append(hits, procedures.Hits[1:]...)
	} else {
		hits = append(hits, procedures.Hits...)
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
	budget := lessonContextMaxBytes
	for _, hit := range hits {
		if len(hit.Conflicts) > 0 {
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
	if len(applicability) != 0 {
		result, err := s.search(ctx, p, Query{Query: query, Scope: user, Type: "lesson", Limit: 8, Applicability: applicability}, false)
		if err != nil {
			return nil, err
		}
		for _, h := range result.Hits {
			if len(h.Applicability) != 0 {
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
