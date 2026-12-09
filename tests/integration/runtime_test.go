package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/runtime"
	"github.com/aiveos-app/aivememory/pkg/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	adminKey  = "synthetic-local-admin-token"
	writerKey = "synthetic-runner-one-token"
	readerKey = "synthetic-runner-two-token"
	otherKey  = "synthetic-unrelated-runner-token"
)

type testServer struct {
	r      *runtime.Runtime
	server *httptest.Server
	admin  *client.Client
	agent  *client.Client
	other  *client.Client
}

func open(t *testing.T, change func(*config.Config)) testServer {
	t.Helper()
	t.Setenv("AIVEMEM_ADMIN_TOKEN", adminKey)
	t.Setenv("TEST_WRITER_TOKEN", writerKey)
	t.Setenv("TEST_READER_TOKEN", readerKey)
	t.Setenv("TEST_OTHER_TOKEN", otherKey)
	c := config.Defaults()
	c.Server.DataDir = t.TempDir()
	c.Auth.Profiles = []config.Profile{
		{ID: "writer", TokenEnv: "TEST_WRITER_TOKEN", Projects: []string{"project-a"}, RunnerID: "runner-a", ProviderID: "claude"},
		{ID: "reader", TokenEnv: "TEST_READER_TOKEN", Projects: []string{"project-a"}, RunnerID: "runner-b", ProviderID: "opencode"},
		{ID: "outsider", TokenEnv: "TEST_OTHER_TOKEN", Projects: []string{"project-b"}},
	}
	if change != nil {
		change(&c)
	}
	r, err := runtime.Open(c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Store.Close() })
	server := httptest.NewServer(r.API.Handler())
	t.Cleanup(server.Close)
	connect := func(token string) *client.Client {
		cl, err := client.New(server.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	test := testServer{r, server, connect(adminKey), connect(writerKey), connect(otherKey)}
	for _, p := range []memory.Project{{ID: "project-a", Name: "Primary"}, {ID: "project-b", Name: "Unrelated"}} {
		call(t, test.admin, http.MethodPost, "/v1/projects", p, new(memory.Project))
	}
	return test
}

func call(t *testing.T, c *client.Client, method, path string, input, out any) {
	t.Helper()
	if err := c.Do(t.Context(), method, path, input, out); err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
}

func status(t *testing.T, err error, want int) {
	t.Helper()
	var e *client.Error
	if !errors.As(err, &e) || e.Status != want || e.RequestID == "" {
		t.Fatalf("expected HTTP %d and request ID, got %v", want, err)
	}
}

func TestCrossRunnerHTTPAndMCP(t *testing.T) {
	s := open(t, nil)
	var draft memory.Memory
	input := memory.Draft{
		Scope: memory.Scope{Kind: "project", ProjectID: "project-a"}, Type: "lesson", TopicKey: "build-sync",
		Title: "修复编译缓存 E_BUILD_0042", Content: "When the build cache becomes stale, refresh the validated dependency index.",
		Evidence: []memory.Evidence{{Kind: "observation", Reference: "synthetic:report/a"}}, IdempotencyKey: "source-turn-1",
	}
	call(t, s.agent, http.MethodPost, "/v1/memories", input, &draft)
	var replay memory.Memory
	call(t, s.agent, http.MethodPost, "/v1/memories", input, &replay)
	if replay.ID != draft.ID || draft.Status != memory.Candidate {
		t.Fatalf("candidate replay: %+v", replay)
	}
	reader, err := client.New(s.server.URL, readerKey)
	if err != nil {
		t.Fatal(err)
	}
	q := retrieval.Query{Query: "编译缓存 E_BUILD_0042", Scope: input.Scope}
	var search retrieval.Result
	call(t, reader, http.MethodPost, "/v1/search", q, &search)
	if len(search.Hits) != 0 {
		t.Fatalf("candidate leaked into recall: %+v", search)
	}
	call(t, s.admin, http.MethodPost, "/v1/memories/"+draft.ID+"/review", memory.Review{Version: draft.Version, Decision: "approve", Reason: "Independent review"}, &draft)
	call(t, reader, http.MethodPost, "/v1/search", q, &search)
	if len(search.Hits) != 1 || search.Hits[0].ID != draft.ID || len(search.Hits[0].Evidence) == 0 {
		t.Fatalf("cross-runner recall %+v", search)
	}
	status(t, s.other.Do(t.Context(), http.MethodGet, "/v1/memories/"+draft.ID, nil, nil), 404)
	status(t, s.other.Do(t.Context(), http.MethodPost, "/v1/search", q, nil), 404)
	status(t, reader.Do(t.Context(), http.MethodPost, "/v1/memories/"+draft.ID+"/review", memory.Review{Version: draft.Version, Decision: "reject", Reason: "forged review"}, nil), 404)
	var built retrieval.Context
	q.TokenBudget = 512
	call(t, reader, http.MethodPost, "/v1/context", q, &built)
	if !built.ReferenceOnly || len(built.Lessons) != 1 || built.Tokens > built.TokenBudget {
		t.Fatalf("unexpected context %+v", built)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: s.server.URL + "/mcp", HTTPClient: &http.Client{Transport: authRoundTripper{readerKey}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 7 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	for _, tc := range []struct {
		project   string
		forbidden bool
	}{{"project-a", false}, {"project-b", true}} {
		out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{
			"query": "E_BUILD_0042", "scope": map[string]any{"kind": "project", "project_id": tc.project},
		}})
		if err != nil || out.IsError != tc.forbidden {
			t.Fatalf("MCP search %+v: %+v %v", tc, out, err)
		}
		if !tc.forbidden {
			body, err := json.Marshal(out.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var result retrieval.Result
			if err := json.Unmarshal(body, &result); err != nil || len(result.Hits) != 1 || result.Hits[0].ID != draft.ID {
				t.Fatalf("MCP result %s: %v", body, err)
			}
		}
	}
}

func TestSearchPagination(t *testing.T) {
	s := open(t, func(c *config.Config) {
		c.Retrieval.TopK = 2
	})
	const route = "/v1/search"
	scope := memory.Scope{Kind: "project", ProjectID: "project-a"}
	evidence := []memory.Evidence{{Kind: "user_confirmation", Reference: "synthetic:search-pagination"}}
	for i := range 5 {
		call(t, s.admin, http.MethodPost, "/v1/memories", memory.Draft{
			Scope: scope, Type: "semantic", Title: fmt.Sprintf("Release checklist %d", i),
			Content: fmt.Sprintf("Confirm step %d in the release checklist.", i), Activate: true, Evidence: evidence,
		}, new(memory.Memory))
	}
	call(t, s.admin, http.MethodPost, "/v1/memories", memory.Draft{
		Scope: memory.Scope{Kind: "project", ProjectID: "project-b"}, Type: "semantic",
		Title: "Unrelated release checklist", Content: "Another project has a release checklist.", Activate: true,
		Evidence: evidence,
	}, new(memory.Memory))

	q := retrieval.Query{Query: "release checklist", Scope: scope, Limit: 10}
	var all retrieval.Result
	call(t, s.agent, http.MethodPost, route, q, &all)
	if len(all.Hits) != 5 || all.HasMore {
		t.Fatalf("full result: %+v", all)
	}

	q.Limit = 0
	var first retrieval.Result
	call(t, s.agent, http.MethodPost, route, q, &first)
	if !first.HasMore || !reflect.DeepEqual(first.Hits, all.Hits[:2]) {
		t.Fatalf("default-sized first page: %+v", first)
	}

	q.Limit = 2
	for _, offset := range []int{0, 2, 4, 6} {
		q.Offset = offset
		var page retrieval.Result
		call(t, s.agent, http.MethodPost, route, q, &page)
		start, end := min(offset, 5), min(offset+q.Limit, 5)
		if !reflect.DeepEqual(page.Hits, all.Hits[start:end]) || page.HasMore != (end < 5) {
			t.Fatalf("page at offset %d: %+v", offset, page)
		}
	}
	q.Offset = -1
	status(t, s.agent.Do(t.Context(), http.MethodPost, route, q, nil), http.StatusBadRequest)

	q.Offset = 6
	var built retrieval.Context
	call(t, s.agent, http.MethodPost, "/v1/context", q, &built)
	if !reflect.DeepEqual(built.Knowledge, first.Hits) {
		t.Fatalf("search offset affected context: %+v", built)
	}
}

func TestJobPaginationUsesProjectScope(t *testing.T) {
	s := open(t, nil)
	for _, project := range []string{"project-a", "project-b", "project-a", "project-b", "project-a"} {
		call(t, s.admin, http.MethodPost, "/v1/jobs", engine.JobInput{
			Scope: memory.Scope{Kind: "project", ProjectID: project}, Type: "mark_stale",
		}, new(engine.Job))
	}
	get := func(route string) []engine.Job {
		t.Helper()
		var page struct {
			Items []engine.Job `json:"items"`
		}
		call(t, s.admin, http.MethodGet, route, nil, &page)
		return page.Items
	}
	all := get("/v1/jobs")
	if len(all) != 5 {
		t.Fatalf("unfiltered job count = %d, want 5", len(all))
	}
	var expected []engine.Job
	for _, job := range all {
		if job.Scope.ProjectID == "project-a" {
			expected = append(expected, job)
		}
	}
	const filtered = "/v1/jobs?kind=project&project_id=project-a&limit=2"
	first := get(filtered)
	second := get(filtered + "&offset=2")
	if !reflect.DeepEqual(first, expected[:2]) || !reflect.DeepEqual(second, expected[2:]) {
		t.Fatalf("project jobs paginated incorrectly: first %+v second %+v", first, second)
	}
	if page := get("/v1/jobs?project_id=project-a"); !reflect.DeepEqual(page, expected) {
		t.Fatalf("project_id shortcut: %+v", page)
	}
	status(t, s.other.Do(t.Context(), http.MethodGet, filtered, nil, nil), http.StatusNotFound)
}

type authRoundTripper struct{ token string }

func (r authRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+r.token)
	return http.DefaultTransport.RoundTrip(req)
}

func TestVectorSwitchAndUnavailableProvider(t *testing.T) {
	embedding := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		rows := make([]map[string]any, len(in.Input))
		for i := range rows {
			rows[i] = map[string]any{"index": i, "embedding": []float32{3, 4}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}))
	defer embedding.Close()
	s := open(t, func(c *config.Config) {
		c.Embedding.Enabled = true
		c.Embedding.BaseURL = embedding.URL + "/v1"
		c.Embedding.Dimension = 2
	})
	scope := memory.Scope{Kind: "project", ProjectID: "project-a"}
	var m memory.Memory
	call(t, s.admin, http.MethodPost, "/v1/memories", memory.Draft{
		Scope: scope, Type: "semantic", Title: "Configuration synchronization", Content: "Synchronize configuration between runners",
		Activate: true, Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "synthetic:confirmation"}},
	}, &m)
	var result retrieval.Result
	query := retrieval.Query{Query: "unrelated phrasing", Scope: scope}
	call(t, s.agent, http.MethodPost, "/v1/search", query, &result)
	if !reflect.DeepEqual(result.Degraded, []string{"embedding_index_not_ready"}) {
		t.Fatalf("initial result: %+v", result)
	}
	p := memory.Principal{ID: "admin", UserID: "local", Admin: true}
	if _, err := s.r.Engine.Callbacks["reindex"](context.Background(), p, engine.Job{}); err != nil {
		t.Fatal(err)
	}
	call(t, s.agent, http.MethodPost, "/v1/search", query, &result)
	if len(result.Hits) != 1 || result.Hits[0].ID != m.ID || !reflect.DeepEqual(result.Hits[0].Matches, []string{"vector"}) {
		t.Fatalf("vector result: %+v", result)
	}
	status(t, s.other.Do(t.Context(), http.MethodPost, "/v1/search", query, nil), 404)
	content := "New authoritative synchronization method"
	call(t, s.admin, http.MethodPatch, "/v1/memories/"+m.ID, memory.Update{Version: m.Version, Content: &content, Reason: "Verified revision"}, &m)
	call(t, s.agent, http.MethodPost, "/v1/search", query, &result)
	if len(result.Hits) != 0 {
		t.Fatalf("old embeddings survived update %+v", result)
	}
	embedding.Close()
	query.Query = "synchronization"
	call(t, s.agent, http.MethodPost, "/v1/search", query, &result)
	if len(result.Hits) != 1 || !reflect.DeepEqual(result.Degraded, []string{"embedding_unavailable"}) {
		t.Fatalf("expected FTS fallback: %+v", result)
	}
}

func TestAuthenticatedBackupJob(t *testing.T) {
	s := open(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.r.Engine.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	status(t, s.agent.Do(t.Context(), http.MethodPost, "/v1/backup", nil, nil), 404)
	var job engine.Job
	call(t, s.admin, http.MethodPost, "/v1/backup", nil, &job)
	jobID := job.ID
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		call(t, s.admin, http.MethodGet, "/v1/jobs/"+jobID, nil, &job)
		switch job.Status {
		case "succeeded":
			var info struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			}
			if err := json.Unmarshal(job.Result, &info); err != nil || info.Path != "memory-"+jobID+".db" || len(info.SHA256) != 64 {
				t.Fatalf("invalid snapshot info: %+v %v", info, err)
			}
			p := memory.Principal{ID: "admin", UserID: "local", Admin: true}
			replayed, err := s.r.Engine.Callbacks["backup"](ctx, p, job)
			if err != nil {
				t.Fatalf("replayed backup job: %v", err)
			}
			raw, err := json.Marshal(replayed)
			if err != nil || string(raw) != string(job.Result) {
				t.Fatalf("replayed backup must keep the same snapshot: %s %v", raw, err)
			}
			return
		case "failed", "canceled":
			t.Fatalf("backup job failed: %+v", job)
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("backup job did not complete: %+v", job)
}
