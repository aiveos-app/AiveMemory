package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
)

func TestDirectoryPolicyRoutes(t *testing.T) {
	s := open(t, nil)
	const directories = "/v1/project-directories"
	input := memory.DirectoryDiscovery{RunnerID: "runner-a", ProviderID: "claude", CWD: "/work/project"}
	var d memory.Directory
	status(t, s.agent.Do(t.Context(), http.MethodPost, directories+"/discover", input, nil), 404)
	call(t, s.admin, http.MethodPost, directories+"/discover", input, &d)
	if !d.Enabled || d.ProjectID == "" || len(d.Providers) != 1 {
		t.Fatalf("new directory: %+v", d)
	}
	scope := memory.Scope{Kind: "project", ProjectID: d.ProjectID}
	var lesson memory.Memory
	call(t, s.admin, http.MethodPost, "/v1/memories", memory.Draft{
		Scope: scope, Type: "lesson", Title: "Verify INDEX_VALIDATION", Content: "Check indexes using the module tests.",
		Activate: true, Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "verification:index-test"}},
	}, &lesson)
	q := retrieval.LessonContextQuery{
		ProjectID: d.ProjectID, Query: "INDEX_VALIDATION", DirectoryID: d.ID, RunnerID: input.RunnerID, ProviderID: input.ProviderID,
	}
	var recalled retrieval.LessonContext
	call(t, s.admin, http.MethodPost, "/v1/lessons/context", q, &recalled)
	if len(recalled.Items) != 1 || recalled.Items[0].ID != lesson.ID {
		t.Fatalf("enabled directory lesson recall: %+v", recalled)
	}
	wrongRunner := q
	wrongRunner.RunnerID = "runner-b"
	status(t, s.admin.Do(t.Context(), http.MethodPost, "/v1/lessons/context", wrongRunner, nil), 404)

	event := engine.EventInput{
		Scope: scope, Key: "directory-event", DirectoryID: d.ID,
		Kind: "correction", Title: "Index checks", Summary: "Always run the module tests before creating a release.",
		Reference: "session:session-a", TurnID: "turn-a", ItemID: "item-a",
	}
	ingest := func(in engine.EventInput, want int) engine.Event {
		t.Helper()
		payload, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.server.URL+"/v1/events", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+adminKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AiveMemory-Runner", input.RunnerID)
		req.Header.Set("X-AiveMemory-Provider", input.ProviderID)
		req.Header.Set("X-AiveMemory-Session", "session-a")
		res, err := s.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("event status = %d, want %d", res.StatusCode, want)
		}
		var saved engine.Event
		if want == 202 {
			if err := json.NewDecoder(res.Body).Decode(&saved); err != nil {
				t.Fatal(err)
			}
		}
		return saved
	}
	legacy := event
	legacy.DirectoryID = ""
	preUpgrade := ingest(legacy, 202)
	if saved := ingest(event, 202); saved.ID != preUpgrade.ID || saved.ID == "" {
		t.Fatalf("upgrade replay should return the same event: %+v", saved)
	}
	mismatch := event
	mismatch.Scope.ProjectID = "project-b"
	ingest(mismatch, 404)

	enabled := false
	call(t, s.admin, http.MethodPatch, directories+"/"+d.ID, memory.DirectoryPreference{Enabled: &enabled}, &d)
	if d.Enabled {
		t.Fatalf("directory remains enabled: %+v", d)
	}
	ingest(event, 404)
	status(t, s.admin.Do(t.Context(), http.MethodPost, "/v1/lessons/context", q, nil), 404)
	call(t, s.admin, http.MethodPost, directories+"/discover", input, &d)
	if d.Enabled {
		t.Fatalf("discovery re-enabled the disabled directory: %+v", d)
	}
	enabled = true
	call(t, s.admin, http.MethodPatch, directories+"/"+d.ID, memory.DirectoryPreference{Enabled: &enabled}, &d)
	call(t, s.admin, http.MethodPost, "/v1/lessons/context", q, &recalled)
	if len(recalled.Items) != 1 || recalled.Items[0].ID != lesson.ID {
		t.Fatalf("re-enabled directory did not restore recall: %+v", recalled)
	}
}
