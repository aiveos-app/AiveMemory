package benchmark

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
	modelhttp "github.com/aiveos-app/aivememory/internal/model"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/store"
)

type fixture struct {
	Version   string
	AsOf      time.Time `json:"as_of"`
	Concepts  [][]string
	Documents []document
	Queries   []question
}

type document struct {
	Key, User, Project, Kind, Runner, Provider, Session, Status, Title, Summary, Content string
	Applicability                                                                        map[string]string
	ValidUntil                                                                           *time.Time `json:"valid_until"`
	ConflictsWith                                                                        string     `json:"conflicts_with"`
}

type question struct {
	Name, Query, Project, Runner, Provider, Session string
	ScopeKind                                       string `json:"scope_kind"`
	Applicability                                   map[string]string
	Gold                                            map[string]int
	Deny                                            bool
}

type conceptEmbedder struct {
	concepts [][]string
}

type timedEmbedder struct {
	retrieval.Embedder
	elapsed time.Duration
}

func (m *timedEmbedder) Embed(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	started := time.Now()
	vectors, err := m.Embedder.Embed(ctx, texts, query)
	m.elapsed += time.Since(started)
	return vectors, err
}

func (m conceptEmbedder) Fingerprint() string { return "synthetic-engineering-v1-concept-dictionary" }
func (m conceptEmbedder) Dimension() int      { return len(m.concepts) + 2 }
func (m conceptEmbedder) BatchSize() int      { return 32 }

func (m conceptEmbedder) Embed(_ context.Context, inputs []string, query bool) ([][]float32, error) {
	vectors := make([][]float32, 0, len(inputs))
	for _, input := range inputs {
		vector := make([]float32, m.Dimension())
		normalized := strings.ToLower(input)
		sumSquares := float64(0)
		for idx, concept := range m.concepts {
			for _, term := range concept {
				if strings.Contains(normalized, strings.ToLower(term)) {
					vector[idx]++
				}
			}
			sumSquares += float64(vector[idx] * vector[idx])
		}
		if sumSquares == 0 {
			// Unknown queries and unknown documents occupy orthogonal dimensions.
			idx := len(m.concepts)
			if query {
				idx++
			}
			vector[idx] = 1
		} else {
			norm := float32(math.Sqrt(sumSquares))
			for idx := range vector {
				vector[idx] /= norm
			}
		}
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

type lexicalReranker struct{}

func (lexicalReranker) Rerank(_ context.Context, q string, docs []string) ([]int, error) {
	order := make([]int, len(docs))
	scores := make([]int, len(docs))
	words := strings.Fields(strings.ToLower(q))
	for i, doc := range docs {
		order[i] = i
		text := strings.ToLower(doc)
		for _, word := range words {
			if strings.Contains(text, word) {
				scores[i]++
			}
		}
		if strings.Contains(text, strings.ToLower(q)) {
			scores[i] += 2
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return scores[order[i]] > scores[order[j]] })
	return order, nil
}

type measurements struct {
	positive, projectHit, evidenceHit, leakage, excluded, empty, denied, negative int
	recall5, recall10, mrr, ndcg                                                  float64
}

func (m *measurements) count(q question, hits []retrieval.Hit, keys map[string]string, visible func(retrieval.Hit) bool, active map[string]bool) {
	seenGold := make(map[string]bool)
	found5, found10 := 0, 0
	dcg := float64(0)
	evidenceMatch, correctProject := false, false
	for idx, hit := range hits {
		if !visible(hit) {
			m.leakage++
		}
		key := keys[hit.ID]
		if !active[key] {
			m.excluded++
		}
		for attr, value := range hit.Applicability {
			if q.Applicability[attr] != value {
				m.excluded++
				break
			}
		}
		grade := q.Gold[key]
		if grade <= 0 || seenGold[key] {
			continue
		}
		seenGold[key] = true
		if idx < 5 {
			found5++
		}
		if idx < 10 {
			correctProject = correctProject || q.Project == "" || hit.Scope.ProjectID == q.Project
			found10++
			if found10 == 1 {
				m.mrr += 1 / float64(idx+1)
			}
			dcg += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(idx+2))
			for _, proof := range hit.Evidence {
				evidenceMatch = evidenceMatch || (proof.ID != "" && proof.Reference == "fixture:"+key)
			}
		}
	}
	if len(q.Gold) == 0 {
		m.negative++
		if len(hits) == 0 {
			m.empty++
		}
		return
	}
	m.positive++
	m.recall5 += float64(found5) / float64(len(q.Gold))
	m.recall10 += float64(found10) / float64(len(q.Gold))
	if evidenceMatch {
		m.evidenceHit++
	}
	if correctProject {
		m.projectHit++
	}
	idealGrades := make([]int, 0, len(q.Gold))
	for _, grade := range q.Gold {
		idealGrades = append(idealGrades, grade)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(idealGrades)))
	ideal := float64(0)
	for i, grade := range idealGrades[:min(len(idealGrades), 10)] {
		ideal += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(i+2))
	}
	m.ndcg += dcg / ideal
}

func TestRetrievalEvaluation(t *testing.T) {
	data, err := os.ReadFile("testdata/retrieval.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "retrieval.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	owners := map[string]memory.Principal{
		"owner":   {ID: "owner-admin", UserID: "owner", Admin: true},
		"visitor": {ID: "visitor-admin", UserID: "visitor", Admin: true},
	}
	for _, project := range []struct{ user, name string }{{"owner", "main"}, {"owner", "other"}, {"visitor", "other-user"}} {
		_, err := db.CreateProject(ctx, owners[project.user], memory.Project{ID: project.name, Name: project.name})
		if err != nil {
			t.Fatal(err)
		}
	}
	model := conceptEmbedder{concepts: f.Concepts}
	byID := make(map[string]string)
	byKey := make(map[string]memory.Memory)
	eligible := make(map[string]bool)
	for _, doc := range f.Documents {
		if doc.User == "" {
			doc.User = "owner"
		}
		if doc.Kind == "" {
			doc.Kind = "project"
		}
		if doc.Project == "" {
			doc.Project = "main"
		}
		p := owners[doc.User]
		scope := memory.Scope{Kind: doc.Kind, UserID: doc.User, ProjectID: doc.Project,
			RunnerID: doc.Runner, ProviderID: doc.Provider, SessionID: doc.Session}
		draft := memory.Draft{
			Scope: scope, TopicKey: doc.Key, Type: "lesson", Title: doc.Title, Summary: doc.Summary, Content: doc.Content,
			Activate: doc.Status != memory.Candidate, Applicability: doc.Applicability, ValidUntil: doc.ValidUntil,
			Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "fixture:" + doc.Key, ObservedAt: f.AsOf}},
		}
		if doc.ConflictsWith != "" {
			target := byKey[doc.ConflictsWith]
			draft.Relations = []memory.Relation{{Kind: "conflict", TargetID: target.ID, TargetVersion: target.Version}}
		}
		m, err := db.Create(ctx, p, draft)
		if err != nil {
			t.Fatalf("seed %s: %v", doc.Key, err)
		}
		if doc.Status == memory.Stale {
			m, err = db.Review(ctx, p, m.ID, memory.Review{Version: m.Version, Decision: "stale", Reason: "Stale fixture"})
			if err != nil {
				t.Fatal(err)
			}
		}
		byKey[doc.Key], byID[m.ID] = m, doc.Key
		eligible[doc.Key] = m.Status == memory.Active && (m.ValidUntil == nil || m.ValidUntil.After(f.AsOf))
		if m.Status == memory.Active {
			vector, _ := model.Embed(ctx, []string{m.Title + "\n" + m.Summary + "\n" + m.Content}, false)
			if err := db.PutEmbedding(ctx, m.ID, m.Version, model.Fingerprint(), vector[0]); err != nil {
				t.Fatalf("index %s: %v", doc.Key, err)
			}
		}
	}
	for _, p := range owners {
		if err := db.ActivateUserEmbedding(ctx, p, model.Fingerprint()); err != nil {
			t.Fatal(err)
		}
	}
	p := memory.Principal{ID: "reader", UserID: "owner", Projects: []string{"main"}, RunnerID: "runner-1",
		ProviderID: "codex", SessionID: "session-1", Capabilities: []string{"memory:read"}}
	t.Logf("%s: %d documents, %d queries, %d simulated dimensions", f.Version, len(f.Documents), len(f.Queries), model.Dimension())
	cases := []struct {
		name               string
		embedder           retrieval.Embedder
		none, rerank, real bool
	}{
		{name: "none", none: true},
		{name: "FTS"},
		{name: "FTS+vector", embedder: model},
		{name: "FTS+vector+rerank", embedder: model, rerank: true},
	}
	if name := os.Getenv("AIVEMEM_EVAL_MODEL"); name != "" {
		endpoint := config.Defaults().Embedding
		endpoint.Enabled = true
		endpoint.BaseURL = "http://127.0.0.1:11434/v1"
		endpoint.Model = name
		endpoint.Revision = os.Getenv("AIVEMEM_EVAL_MODEL_REVISION")
		endpoint.Quantization = os.Getenv("AIVEMEM_EVAL_MODEL_QUANTIZATION")
		endpoint.TimeoutMS = 60000
		endpoint.APIKeyEnv = ""
		endpoint.Dimension, err = strconv.Atoi(os.Getenv("AIVEMEM_EVAL_DIM"))
		if err != nil || endpoint.Dimension < 1 || endpoint.Dimension > 8192 {
			t.Fatal("set AIVEMEM_EVAL_DIM to the dimensions accepted by the local Ollama endpoint")
		}
		switch {
		case strings.HasPrefix(name, "qwen3-embedding"):
			endpoint.QueryPrefix = "Instruct: Given an engineering search query, retrieve relevant project memories that answer it.\nQuery: "
		case strings.HasPrefix(name, "bge-m3"):
			endpoint.QueryPrefix = ""
		}
		client, err := modelhttp.New(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases, struct {
			name               string
			embedder           retrieval.Embedder
			none, rerank, real bool
		}{name: name, embedder: client, real: true})
	}
	for _, mode := range cases {
		t.Run(mode.name, func(t *testing.T) {
			s := retrieval.Service{Store: db, Index: db, TopK: 12, CandidateLimit: 100, RRFK: 60, VectorScanLimit: 10000, Timeout: 1500 * time.Millisecond}
			var timer *timedEmbedder
			if mode.embedder != nil {
				timer = &timedEmbedder{Embedder: mode.embedder}
				s.Embedding = timer
			}
			if mode.real {
				reindexFixture(t, db, owners, mode.embedder)
			}
			if mode.rerank {
				s.Reranker = lexicalReranker{}
			}
			var m measurements
			var totals, work []time.Duration
			for _, q := range f.Queries {
				scope := memory.Scope{Kind: q.ScopeKind, ProjectID: q.Project,
					RunnerID: q.Runner, ProviderID: q.Provider, SessionID: q.Session}
				if scope.ProjectID != "" && scope.Kind == "" {
					scope.Kind = "project"
				}
				var result retrieval.Result
				var err error
				if !mode.none {
					if timer != nil {
						timer.elapsed = 0
					}
					started := time.Now()
					result, err = s.Search(ctx, p, retrieval.Query{Query: q.Query, Scope: scope, Applicability: q.Applicability})
					if !q.Deny {
						total := time.Since(started)
						totals = append(totals, total)
						if timer != nil {
							work = append(work, total-timer.elapsed)
						}
					}
				} else if scope.Kind != "" {
					_, err = p.Resolve(scope)
				}
				if q.Deny {
					if !errors.Is(err, memory.ErrForbidden) && !errors.Is(err, memory.ErrNotFound) || len(result.Hits) != 0 {
						t.Fatalf("%s: expected denial, got %v, %d hits", q.Name, err, len(result.Hits))
					}
					m.denied++
					continue
				}
				if err != nil {
					t.Fatalf("%s: %v", q.Name, err)
				}
				if mode.embedder != nil && len(result.Degraded) != 0 {
					t.Fatalf("%s: hybrid retrieval degraded: %v", q.Name, result.Degraded)
				}
				if !mode.none {
					ranked := make([]string, 0, len(result.Hits))
					for _, hit := range result.Hits {
						ranked = append(ranked, byID[hit.ID])
					}
					t.Logf("%s: %v", q.Name, ranked)
				}
				m.count(q, result.Hits, byID, func(h retrieval.Hit) bool {
					return p.Allows(h.Scope) && (scope.Kind == "" || h.Scope.Kind == scope.Kind) &&
						(scope.ProjectID == "" || h.Scope.ProjectID == scope.ProjectID)
				}, eligible)
			}
			if m.leakage != 0 || m.excluded != 0 || m.denied != 4 || (!mode.real && m.empty != m.negative) {
				t.Fatalf("visibility regression: %+v", m)
			}
			positive := float64(m.positive)
			t.Logf("SUMMARY %s Recall@5=%.3f Recall@10=%.3f MRR@10=%.3f nDCG@10=%.3f correct-scope hit=%d/%d evidence hit=%d/%d empty=%d/%d denied=%d leaks=%d",
				mode.name, m.recall5/positive, m.recall10/positive, m.mrr/positive, m.ndcg/positive, m.projectHit, m.positive,
				m.evidenceHit, m.positive, m.empty, m.negative, m.denied, m.leakage)
			if mode.embedder != nil && !mode.real && (m.recall10/positive < 0.9 || m.evidenceHit < 15) {
				t.Fatalf("hybrid retrieval regression: %+v", m)
			}
			logLatencies(t, "full search", totals)
			logLatencies(t, "search excluding embedder call", work)
		})
	}
}

func reindexFixture(t *testing.T, db *store.Store, owners map[string]memory.Principal, embedder retrieval.Embedder) {
	t.Helper()
	ctx := t.Context()
	// Model loading is observed separately from warm indexing and query samples.
	started := time.Now()
	if _, err := embedder.Embed(ctx, []string{"Synthetic model warm-up."}, false); err != nil {
		t.Fatalf("embedding probe: %v", err)
	}
	t.Logf("model probe %d dimensions in %s", embedder.Dimension(), time.Since(started).Round(time.Millisecond))
	started = time.Now()
	indexed := 0
	for _, p := range owners {
		for {
			missing, err := db.MissingEmbeddings(ctx, p, embedder.Fingerprint(), embedder.BatchSize())
			if err != nil {
				t.Fatal(err)
			}
			if len(missing) == 0 {
				break
			}
			texts := make([]string, len(missing))
			for i, item := range missing {
				texts[i] = item.Title + "\n" + item.Summary + "\n" + item.Content
			}
			vectors, err := embedder.Embed(ctx, texts, false)
			if err != nil {
				t.Fatal(err)
			}
			for i, item := range missing {
				if err := db.PutEmbedding(ctx, item.ID, item.Version, embedder.Fingerprint(), vectors[i]); err != nil {
					t.Fatal(err)
				}
				indexed++
			}
		}
		if err := db.ActivateUserEmbedding(ctx, p, embedder.Fingerprint()); err != nil {
			t.Fatal(err)
		}
		got, err := db.UserEmbedding(ctx, p)
		if err != nil || got != embedder.Fingerprint() {
			t.Fatalf("new model index did not activate: %s, %v", got, err)
		}
	}
	t.Logf("activated primary and visitor indexes: %d vectors, %s", indexed, time.Since(started).Round(time.Millisecond))
}

func logLatencies(t *testing.T, label string, values []time.Duration) {
	t.Helper()
	if len(values) == 0 {
		return
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	quantile := func(q float64) time.Duration {
		return values[int(math.Ceil(float64(len(values))*q))-1].Round(time.Microsecond)
	}
	t.Logf("%s (%d sequential searches), P50=%s P95=%s P99=%s", label, len(values), quantile(.50), quantile(.95), quantile(.99))
}
