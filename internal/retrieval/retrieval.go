// Package retrieval implements scoped hybrid search and context construction.
package retrieval

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

type Embedder interface {
	Fingerprint() string
	Dimension() int
	BatchSize() int
	Embed(context.Context, []string, bool) ([][]float32, error)
}

type Reranker interface {
	Rerank(context.Context, string, []string) ([]int, error)
}

type VectorIndex interface {
	UserEmbedding(context.Context, memory.Principal) (string, error)
	ScanEmbeddings(context.Context, memory.Principal, memory.Filter, string, int, int, func(string, int64, []float32) error) error
}

type Service struct {
	Store                                                      *store.Store
	Index                                                      VectorIndex
	Embedding                                                  Embedder
	Reranker                                                   Reranker
	TopK, CandidateLimit, RRFK, ContextBudget, VectorScanLimit int
	Timeout                                                    time.Duration
}

type Query struct {
	Query         string            `json:"query"`
	Scope         memory.Scope      `json:"scope,omitempty"`
	Type          string            `json:"type,omitempty"`
	Limit         int               `json:"limit,omitempty"`
	Offset        int               `json:"offset,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
	TokenBudget   int               `json:"token_budget,omitempty"`
}

type Hit struct {
	topicKey      string
	ID            string            `json:"id"`
	Revision      int64             `json:"revision"`
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Scope         memory.Scope      `json:"scope"`
	Confidence    float64           `json:"confidence"`
	Applicability map[string]string `json:"applicability,omitempty"`
	Matches       []string          `json:"matches"`
	Evidence      []Citation        `json:"evidence,omitempty"`
	Conflicts     []string          `json:"conflicts,omitempty"`
}

type Citation struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Reference string `json:"reference,omitempty"`
}

type Result struct {
	Hits     []Hit    `json:"hits"`
	HasMore  bool     `json:"has_more"`
	Total    int      `json:"total"`
	Degraded []string `json:"degraded"`
}

type rank struct {
	m       memory.Memory
	score   float64
	matches []string
}

func (s *Service) Search(ctx context.Context, p memory.Principal, q Query) (Result, error) {
	return s.search(ctx, p, q, true)
}

func (s *Service) search(ctx context.Context, p memory.Principal, q Query, useModels bool) (Result, error) {
	result := Result{Hits: []Hit{}, Degraded: []string{}}
	if !p.Can("memory:read") {
		return result, memory.ErrForbidden
	}
	q.Query = strings.TrimSpace(q.Query)
	if q.Query == "" || len(q.Query) > 4096 || q.Limit < 0 || q.Limit > 50 || q.Offset < 0 || len(q.Applicability) > 20 {
		return result, fmt.Errorf("%w: invalid search input", memory.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	candidateLimit := s.CandidateLimit
	if !useModels {
		candidateLimit = min(candidateLimit, 18)
	}
	filter := memory.Filter{Scope: q.Scope, Type: q.Type, Status: memory.Active, Limit: candidateLimit, Applicability: q.Applicability}
	lexical, err := s.Store.Lexical(ctx, p, q.Query, filter)
	if err != nil {
		return result, err
	}
	exact, err := s.Store.Exact(ctx, p, q.Query, filter)
	if err != nil {
		return result, err
	}
	ranks := make(map[string]*rank)
	add := func(m memory.Memory, pos int, kind string) {
		r := ranks[m.ID]
		if r == nil {
			r = &rank{m: m}
			ranks[m.ID] = r
		}
		if r.m.Version != m.Version {
			return
		}
		r.score += 1 / float64(s.RRFK+pos+1)
		r.matches = append(r.matches, kind)
	}
	for i, m := range lexical {
		add(m, i, "lexical")
	}
	for i, m := range exact {
		add(m, i, "identifier")
	}
	if useModels {
		if s.Embedding == nil {
			result.Degraded = append(result.Degraded, "embedding_disabled")
		} else {
			vector, degraded := s.vector(ctx, p, q.Query, filter)
			if degraded != "" {
				result.Degraded = append(result.Degraded, degraded)
			}
			for i, m := range vector {
				add(m, i, "vector")
			}
		}
	}
	ordered := make([]*rank, 0, len(ranks))
	for _, r := range ranks {
		r.score += (0.04*r.m.Confidence + 0.02*r.m.Importance) / float64(s.RRFK+1)
		ordered = append(ordered, r)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score == ordered[j].score {
			return ordered[i].m.ID < ordered[j].m.ID
		}
		return ordered[i].score > ordered[j].score
	})
	if useModels && s.Reranker != nil && len(ordered) > 1 {
		count := min(24, len(ordered))
		docs := make([]string, count)
		for i := range docs {
			docs[i] = ordered[i].m.Title + "\n" + ordered[i].m.Summary
		}
		order, err := s.Reranker.Rerank(ctx, q.Query, docs)
		if err != nil || len(order) != count {
			result.Degraded = append(result.Degraded, "rerank_unavailable")
		} else {
			prefix := make([]*rank, count)
			for i, j := range order {
				prefix[i] = ordered[j]
			}
			copy(ordered, prefix)
		}
	}
	limit := q.Limit
	if limit == 0 {
		limit = s.TopK
	}
	start := min(q.Offset, len(ordered))
	end := min(start+limit, len(ordered))
	result.Total = len(ordered)
	result.HasMore = end < result.Total
	for _, r := range ordered[start:end] {
		m := r.m
		result.Hits = append(result.Hits, hit(m, r.matches))
	}
	return result, nil
}

func hit(m memory.Memory, matches []string) Hit {
	h := Hit{topicKey: m.TopicKey, ID: m.ID, Revision: m.Version, Type: m.Type, Title: m.Title, Summary: m.Summary, Scope: m.Scope, Confidence: m.Confidence, Applicability: m.Applicability, Matches: matches}
	for _, e := range m.Evidence[:min(len(m.Evidence), 4)] {
		h.Evidence = append(h.Evidence, Citation{ID: e.ID, Kind: e.Kind, Reference: e.Reference})
	}
	for _, rel := range m.Relations {
		if rel.Kind == "conflict" && len(h.Conflicts) < 4 {
			h.Conflicts = append(h.Conflicts, rel.TargetID)
		}
	}
	return h
}

type neighbor struct {
	id      string
	version int64
	score   float32
}
type neighbors []neighbor

func (n neighbors) Len() int { return len(n) }
func (n neighbors) Less(i, j int) bool {
	if n[i].score == n[j].score {
		return n[i].id > n[j].id
	}
	return n[i].score < n[j].score
}
func (n neighbors) Swap(i, j int)   { n[i], n[j] = n[j], n[i] }
func (n *neighbors) Push(value any) { *n = append(*n, value.(neighbor)) }
func (n *neighbors) Pop() any {
	last := (*n)[len(*n)-1]
	*n = (*n)[:len(*n)-1]
	return last
}

func (s *Service) vector(ctx context.Context, p memory.Principal, query string, filter memory.Filter) ([]memory.Memory, string) {
	fingerprint, err := s.Index.UserEmbedding(ctx, p)
	if err != nil || fingerprint != s.Embedding.Fingerprint() {
		return nil, "embedding_index_not_ready"
	}
	// Give the lexical request and optional reranker time after the external call.
	deadline, _ := ctx.Deadline()
	vectorCtx, cancel := context.WithTimeout(ctx, time.Until(deadline)*3/4)
	defer cancel()
	vectors, err := s.Embedding.Embed(vectorCtx, []string{query}, true)
	if err != nil || len(vectors) != 1 || len(vectors[0]) != s.Embedding.Dimension() {
		return nil, "embedding_unavailable"
	}
	var best neighbors
	scanned := 0
	err = s.Index.ScanEmbeddings(vectorCtx, p, filter, fingerprint, s.Embedding.Dimension(), s.VectorScanLimit, func(id string, version int64, v []float32) error {
		scanned++
		var score float32
		for i, x := range v {
			score += x * vectors[0][i]
		}
		if score <= 0 {
			return nil
		}
		next := neighbor{id, version, score}
		if len(best) < s.CandidateLimit {
			heap.Push(&best, next)
		} else if score > best[0].score || (score == best[0].score && id < best[0].id) {
			best[0] = next
			heap.Fix(&best, 0)
		}
		return vectorCtx.Err()
	})
	if err != nil {
		return nil, "vector_scan_unavailable"
	}
	sort.Sort(sort.Reverse(best))
	result := make([]memory.Memory, 0, len(best))
	for _, n := range best {
		m, err := s.Store.Get(vectorCtx, p, n.id)
		if err != nil && !errors.Is(err, memory.ErrNotFound) {
			return nil, "vector_scan_unavailable"
		}
		if err == nil && m.Status == memory.Active && m.Version == n.version {
			result = append(result, m)
		}
	}
	if scanned >= s.VectorScanLimit {
		return result, "vector_scan_limit_reached"
	}
	if scanned == 0 {
		return result, "embedding_no_current_vectors"
	}
	return result, ""
}

type Context struct {
	ReferenceOnly bool     `json:"reference_only"`
	Preferences   []Hit    `json:"preferences"`
	Knowledge     []Hit    `json:"knowledge"`
	Lessons       []Hit    `json:"lessons"`
	Procedures    []Hit    `json:"procedures"`
	Tokens        int      `json:"estimated_tokens"`
	TokenBudget   int      `json:"token_budget"`
	Degraded      []string `json:"degraded"`
}

func (s *Service) BuildContext(ctx context.Context, p memory.Principal, q Query) (Context, error) {
	out := Context{ReferenceOnly: true, Preferences: []Hit{}, Knowledge: []Hit{}, Lessons: []Hit{}, Procedures: []Hit{}}
	out.TokenBudget = q.TokenBudget
	if out.TokenBudget == 0 {
		out.TokenBudget = s.ContextBudget
	}
	if out.TokenBudget < 128 || out.TokenBudget > 16000 {
		return out, fmt.Errorf("%w: token budget", memory.ErrInvalid)
	}
	q.Offset = 0
	result, err := s.Search(ctx, p, q)
	if err != nil {
		return out, err
	}
	out.Degraded = result.Degraded
	if !p.ProjectOnly && q.Scope.Kind != "" && q.Scope.Kind != "user" && q.Type == "" {
		prefs, err := s.Store.List(ctx, p, memory.Filter{Scope: memory.Scope{Kind: "user"}, Type: "preference", Status: memory.Active, Limit: 4, Applicability: q.Applicability})
		if err != nil {
			return out, err
		}
		for _, m := range prefs {
			now := time.Now()
			if (m.ValidUntil == nil || m.ValidUntil.After(now)) && (m.ValidFrom == nil || !m.ValidFrom.After(now)) {
				result.Hits = append(result.Hits, hit(m, []string{"preference"}))
			}
		}
	}
	category := map[string]int{"preferences": 300 * out.TokenBudget / 1800, "knowledge": 500 * out.TokenBudget / 1800, "experience": 800 * out.TokenBudget / 1800}
	sources := 200 * out.TokenBudget / 1800
	seen := map[string]bool{}
	var recalled []string
	for _, h := range result.Hits {
		if seen[h.ID] {
			continue
		}
		seen[h.ID] = true
		key, list := "knowledge", &out.Knowledge
		switch h.Type {
		case "preference":
			key, list = "preferences", &out.Preferences
		case "lesson":
			key, list = "experience", &out.Lessons
		case "procedural":
			key, list = "experience", &out.Procedures
		}
		textCost := estimate(h.ID) + estimate(h.Title) + estimate(h.Summary) + 18
		if textCost > category[key] {
			continue
		}
		category[key] -= textCost
		out.Tokens += textCost
		evidence := h.Evidence
		h.Evidence = nil
		for _, e := range evidence {
			cost := estimate(e.ID) + estimate(e.Kind) + estimate(e.Reference) + 8
			if cost > sources {
				continue
			}
			sources -= cost
			out.Tokens += cost
			h.Evidence = append(h.Evidence, e)
		}
		*list = append(*list, h)
		recalled = append(recalled, h.ID)
	}
	if len(recalled) > 0 {
		if err := s.Store.MarkRecalled(ctx, p, recalled); err != nil {
			out.Degraded = append(out.Degraded, "recall_tracking_unavailable")
		}
	}
	return out, nil
}

func estimate(text string) int {
	total := 0
	for _, r := range text {
		if r > 127 {
			total += 4
		} else {
			total++
		}
	}
	return (total + 2) / 3
}
