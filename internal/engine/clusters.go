package engine

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type Cluster struct {
	Members    []SkillSource `json:"members"`
	Method     string        `json:"method"`
	Similarity float64       `json:"similarity"`
}

var polarity = regexp.MustCompile(`(?i)不|禁止|勿|避免|别|不能|\b(no|never|not|avoid|without|disable|don't)\b`)
var invariant = regexp.MustCompile(`(?i)[a-z0-9_.-]+/[a-z0-9_./-]+|\b(npm|pnpm|bun|yarn|pytest|uv|cargo|windows|linux|darwin|prod|staging)\b|[0-9]+(?:\.[0-9]+)*`)

func grams(text string) map[string]bool {
	r := []rune(strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToLower(c)
		}
		return -1
	}, text))
	out := map[string]bool{}
	for i := 1; i < len(r); i++ {
		out[string(r[i-1:i+1])] = true
	}
	return out
}

func (s *Service) Clusters(ctx context.Context, p memory.Principal, in LearningProject) ([]Cluster, error) {
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	if !memory.ValidID(in.ProjectID) {
		return nil, memory.ErrInvalid
	}
	scope, err := p.Resolve(memory.Scope{Kind: "project", ProjectID: in.ProjectID})
	if err != nil {
		return nil, err
	}
	return s.clusterScope(ctx, p, scope)
}

// A cluster suggests review. It cannot pool support or silently change an
// instruction. Each member must match the seed, preventing similarity chains.
func (s *Service) clusterScope(ctx context.Context, p memory.Principal, scope memory.Scope) ([]Cluster, error) {
	var items []memory.Memory
	for _, kind := range []string{"lesson", "procedural"} {
		for _, status := range []string{memory.Active, memory.Candidate} {
			batch, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: kind, Status: status, Limit: 48})
			if err != nil {
				return nil, err
			}
			items = append(items, batch...)
		}
	}
	vec := map[string][]float32{}
	if len(items) > 1 && s.Embedder != nil {
		// Read only the active index and current revisions. No external request.
		wanted := map[string]int64{}
		for _, m := range items {
			wanted[m.ID] = m.Version
		}
		_ = s.Store.ScanEmbeddings(ctx, p, memory.Filter{Scope: scope, Status: memory.Active}, s.Embedder.Fingerprint(), s.Embedder.Dimension(), 4096, func(id string, v int64, data []float32) error {
			if wanted[id] == v {
				vec[id] = slices.Clone(data)
			}
			return nil
		})
	}
	return clusterItems(items, vec), ctx.Err()
}

func clusterItems(items []memory.Memory, vec map[string][]float32) []Cluster {
	type feature struct {
		negative  bool
		constants []string
		terms     map[string]bool
	}
	fs := make([]feature, len(items))
	for i, m := range items {
		text := m.Summary
		if m.Type == "procedural" {
			text = m.Content
		}
		fs[i] = feature{polarity.MatchString(text), invariant.FindAllString(text, -1), grams(text)}
	}
	used := map[int]bool{}
	out := []Cluster{}
	for i, a := range items {
		if used[i] {
			continue
		}
		group := Cluster{Members: []SkillSource{{MemoryID: a.ID, Version: a.Version}}, Method: "bigrams", Similarity: 1}
		for j := i + 1; j < len(items) && len(group.Members) < 12; j++ {
			b := items[j]
			x, y := fs[i], fs[j]
			if used[j] || a.Scope != b.Scope || a.Type != b.Type || !maps.Equal(a.Applicability, b.Applicability) || x.negative != y.negative || !slices.Equal(x.constants, y.constants) {
				continue
			}
			common := 0
			for key := range x.terms {
				if y.terms[key] {
					common++
				}
			}
			sim := float64(common) / float64(max(1, len(x.terms)+len(y.terms)-common))
			if sim < .65 || common < 4 {
				v, w := vec[a.ID], vec[b.ID]
				if len(v) == 0 || len(v) != len(w) {
					continue
				}
				sim = 0
				for k := range v {
					sim += float64(v[k]) * float64(w[k])
				}
				if sim < .91 {
					continue
				}
				group.Method = "embedding"
			}
			group.Similarity = min(group.Similarity, sim)
			group.Members = append(group.Members, SkillSource{MemoryID: b.ID, Version: b.Version})
			used[j] = true
		}
		if len(group.Members) > 1 {
			out = append(out, group)
		}
	}
	return out
}
