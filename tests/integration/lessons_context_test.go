package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
)

func TestFirstTurnLessons(t *testing.T) {
	var modelCalls atomic.Int64
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(endpoint.Close)
	s := open(t, func(c *config.Config) {
		c.Rerank.Enabled = true
		c.Rerank.Model = "unused"
		c.Rerank.BaseURL = endpoint.URL
		c.Embedding.Enabled = true
		c.Embedding.Model = "unused"
		c.Embedding.BaseURL = endpoint.URL
		c.Embedding.Dimension = 2
	})
	owner := memory.Principal{ID: "admin", UserID: "local", Admin: true}
	fingerprint := s.r.Retrieval.Embedding.Fingerprint()
	project := memory.Scope{Kind: "project", ProjectID: "project-a"}
	insert := func(scope memory.Scope, kind, title, summary string, active bool, end *time.Time, applicability map[string]string) memory.Memory {
		t.Helper()
		draft := memory.Draft{
			Scope: scope, Type: kind, Title: title, Summary: summary, Activate: active, ValidUntil: end, Applicability: applicability,
			Content:  "Full private record for " + title,
			Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "synthetic:lesson-source"}},
		}
		var saved memory.Memory
		call(t, s.admin, http.MethodPost, "/v1/memories", draft, &saved)
		if active {
			if err := s.r.Store.PutEmbedding(t.Context(), saved.ID, saved.Version, fingerprint, []float32{1, 0}); err != nil {
				t.Fatal(err)
			}
		}
		return saved
	}
	approved := make(map[string]int64)
	for i := 0; i < 5; i++ {
		title := fmt.Sprintf("Invoice %d ROUNDING_CHECK", i)
		m := insert(project, "lesson", title, "Repeat invoice regression.\n"+strings.Repeat("発票", 90), true, nil, nil)
		approved[m.ID] = m.Version
	}
	expired := time.Now().UTC().Add(-time.Hour)
	insert(project, "lesson", "Pending ROUNDING_CHECK", "Only a candidate", false, nil, nil)
	insert(project, "lesson", "Expired ROUNDING_CHECK", "No longer applies", true, &expired, nil)
	insert(project, "lesson", "Environment ROUNDING_CHECK", "Specific to another environment", true, nil, map[string]string{"platform": "other"})
	insert(project, "decision", "Decision ROUNDING_CHECK", "This is a decision", true, nil, nil)
	insert(memory.Scope{Kind: "user"}, "lesson", "Global ROUNDING_CHECK", "This is a global lesson", true, nil, nil)
	insert(memory.Scope{Kind: "project", ProjectID: "project-b"}, "lesson", "Foreign ROUNDING_CHECK", "Another project lesson", true, nil, nil)
	stale := insert(project, "lesson", "Stale ROUNDING_CHECK", "Deprecated result", true, nil, nil)
	call(t, s.admin, http.MethodPost, "/v1/memories/"+stale.ID+"/review", memory.Review{Version: stale.Version, Decision: "stale", Reason: "Retired"}, &stale)
	if err := s.r.Store.ActivateUserEmbedding(t.Context(), owner, fingerprint); err != nil {
		t.Fatal(err)
	}

	const route = "/v1/lessons/context"
	input := retrieval.LessonContextQuery{ProjectID: "project-a", Query: "Please check invoice ROUNDING_CHECK"}
	var result retrieval.LessonContext
	call(t, s.agent, http.MethodPost, route, input, &result)
	if len(result.Items) < 2 || len(result.Items) > 3 {
		t.Fatalf("expected bounded lesson list, got %+v", result)
	}
	bytes := 0
	for _, item := range result.Items {
		if approved[item.ID] != item.Revision || !utf8.ValidString(item.Summary) || len(item.Summary) > 280 || strings.Contains(item.Summary, "\n") {
			t.Fatalf("unexpected lesson reference %+v", item)
		}
		bytes += len(item.ID) + len(item.Title) + len(item.Summary)
	}
	if bytes > 1100 {
		t.Fatalf("lesson context exceeds byte budget: %d", bytes)
	}
	status(t, s.other.Do(t.Context(), http.MethodPost, route, input, nil), http.StatusNotFound)
	status(t, s.other.Do(t.Context(), http.MethodPost, route, retrieval.LessonContextQuery{ProjectID: "project-a"}, nil), http.StatusNotFound)
	status(t, s.admin.Do(t.Context(), http.MethodPost, route, retrieval.LessonContextQuery{Query: input.Query}, nil), http.StatusBadRequest)
	for _, query := range []string{"", "how do I", "How do I plant a cypress?", "password=synthetic_example_password ROUNDING_CHECK"} {
		call(t, s.agent, http.MethodPost, route, retrieval.LessonContextQuery{ProjectID: "project-a", Query: query}, &result)
		if len(result.Items) != 0 || result.Items == nil {
			t.Fatalf("query should return an empty list: %+v", result)
		}
	}
	if modelCalls.Load() != 0 {
		t.Fatalf("startup recall contacted a model: %d", modelCalls.Load())
	}
}
