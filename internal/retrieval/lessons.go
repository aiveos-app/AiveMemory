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
	ProjectID   string `json:"project_id"`
	Query       string `json:"query,omitempty"`
	DirectoryID string `json:"directory_id,omitempty"`
	RunnerID    string `json:"runner_id,omitempty"`
	ProviderID  string `json:"provider_id,omitempty"`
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

// ProjectLessons selects short references for an authorized project's first turn.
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
	result, err := s.search(ctx, p, Query{Query: query, Scope: scope, Type: "lesson", Limit: 12}, false)
	if err != nil {
		return out, err
	}
	budget := lessonContextMaxBytes
	for _, hit := range result.Hits {
		if len(hit.Conflicts) > 0 {
			continue
		}
		title := lessonExcerpt(hit.Title, 140)
		summary := lessonExcerpt(hit.Summary, 280)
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
