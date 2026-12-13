package api

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/store"
)

func TestObservationAPIUsesProjectScopeAndReportsPagination(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	owner := memory.Principal{ID: "owner", UserID: "u1", Admin: true, RunnerID: "runner-a"}
	foreign := memory.Principal{ID: "owner", UserID: "u2", Admin: true, RunnerID: "runner-a"}
	projectToken := memory.Principal{ID: "integration", UserID: owner.UserID, Projects: []string{"project-a"},
		ProjectOnly: true, Capabilities: []string{"memory:read"}}
	service := &engine.Service{Store: db}
	seed := func(p memory.Principal, project, item, summary string) {
		t.Helper()
		if _, err := service.Ingest(t.Context(), p, engine.EventInput{
			Scope: memory.Scope{Kind: "project", ProjectID: project}, ProviderID: "codex", SessionID: "session-a",
			TurnID: "turn-a", ItemID: item, Kind: "user_prompt", Title: "User prompt", Summary: summary,
			Reference: "aiveos://runner/runner-a/codex/session-a/turn-a/" + item,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, project := range []string{"project-a", "project-b"} {
		if _, err := db.CreateProject(t.Context(), owner, memory.Project{ID: project, Name: project}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreateProject(t.Context(), foreign, memory.Project{ID: "foreign-project", Name: "Foreign"}); err != nil {
		t.Fatal(err)
	}
	seed(owner, "project-a", "item-a", "Inspect compilation settings")
	seed(owner, "project-a", "item-b", "Inspect compilation logs")
	seed(owner, "project-b", "item-c", "Inspect compilation in project B")
	seed(foreign, "foreign-project", "item-a", "Inspect compilation for another owner")
	ownerKey, projectKey := strings.Repeat("a", 32), strings.Repeat("b", 32)
	a := API{Store: db, Engine: service, Retrieval: &retrieval.Service{Store: db},
		Auth:   &Auth{credentials: []credential{{sha256.Sum256([]byte(ownerKey)), owner}, {sha256.Sum256([]byte(projectKey)), projectToken}}},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), MaxBody: 4096}
	handler := a.Handler()
	service.LearningEnabled = true
	for _, tc := range []struct {
		op, token string
		code      int
	}{{"report", ownerKey, 200}, {"replay", ownerKey, 202}, {"report", projectKey, 404}, {"replay", projectKey, 404}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/learning/"+tc.op, strings.NewReader(`{"project_id":"project-a"}`))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("learning %s: %d %s", tc.op, w.Code, w.Body)
		}
		if tc.op == "replay" && tc.code == 202 && !strings.Contains(w.Body.String(), `"queued":0`) {
			t.Fatalf("disabled collection was replayed: %s", w.Body)
		}
	}
	request := func(method, url, token string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, url, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, url, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	var list struct {
		Items      []engine.Observation `json:"items"`
		HasMore    bool                 `json:"has_more"`
		NextOffset int                  `json:"next_offset"`
		Total      int                  `json:"total"`
	}
	body := request(http.MethodGet, "/v1/observations?project_id=project-a&runner_id=runner-a&query=compilation&limit=1", projectKey, 200)
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 1 || !list.HasMore || list.NextOffset != 1 || list.Total != 2 {
		t.Fatalf("unexpected observations page: %s, %v", body, err)
	}
	if item := list.Items[0]; item.ProjectID != "project-a" || !strings.HasPrefix(item.Summary, "Inspect compilation") {
		t.Fatalf("unexpected observation: %+v", item)
	}
	request(http.MethodGet, "/v1/observations?project_id=project-b", projectKey, 404)
	ownerBody := request(http.MethodGet, "/v1/observations?query=another%20owner", ownerKey, 200)
	if strings.Contains(string(ownerBody), "Inspect compilation") {
		t.Fatalf("another owner's observation was returned: %s", ownerBody)
	}
	request(http.MethodDelete, "/v1/observations/"+list.Items[0].ID, projectKey, 404)
	request(http.MethodDelete, "/v1/observations/"+list.Items[0].ID, ownerKey, 204)
	list.Items = nil
	body = request(http.MethodGet, "/v1/observations?project_id=project-a", ownerKey, 200)
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 1 || list.HasMore || list.Total != 1 {
		t.Fatalf("unexpected observations after deletion: %s, %v", body, err)
	}
	body = request(http.MethodGet, "/v1/observations?project_id=project-a&offset=40", ownerKey, 200)
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 0 || list.HasMore || list.Total != 1 {
		t.Fatalf("unexpected observations past the last page: %s, %v", body, err)
	}
}
