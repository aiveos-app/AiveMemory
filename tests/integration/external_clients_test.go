package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/pkg/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStandalonePartnerClientsShareOnlyApprovedProjectMemory(t *testing.T) {
	s := open(t, nil)
	issue := func(project, name string, capabilities ...string) (string, string, *client.Client) {
		t.Helper()
		var credential struct {
			ID    string `json:"id"`
			Token string `json:"token"`
		}
		call(t, s.admin, http.MethodPost, "/v1/credentials", map[string]any{
			"project_id": project, "name": name, "capabilities": capabilities,
		}, &credential)
		partner, err := client.New(s.server.URL, credential.Token)
		if err != nil || credential.ID == "" || credential.Token == "" {
			t.Fatalf("invalid credential response: %v", err)
		}
		return credential.ID, credential.Token, partner
	}
	_, _, writer := issue("project-a", "claude-adapter", "memory:read", "memory:write")
	readerID, readerToken, reader := issue("project-a", "external-workflow", "memory:read", "memory:feedback", "memory:verify")
	_, _, outsider := issue("project-b", "separate-workflow", "memory:read")
	scope := memory.Scope{Kind: "project", ProjectID: "project-a"}
	var unrelated memory.Memory
	call(t, s.admin, http.MethodPost, "/v1/memories", memory.Draft{
		Scope: memory.Scope{Kind: "user"}, Type: "preference", Title: "Private deployment fingerprint",
		Content:  "Private deployment fingerprint used in personal projects.",
		Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "test:private-setting"}},
		Activate: true,
	}, &unrelated)
	var candidate memory.Memory
	call(t, writer, http.MethodPost, "/v1/memories", memory.Draft{
		Scope: scope, Type: "lesson", Title: "Verify deployment fingerprint",
		Content:  "Before release, compare the deployment fingerprint to the signed build manifest.",
		Evidence: []memory.Evidence{{Kind: "observation", Reference: "claude-code://session/synthetic/prompt/step-1"}},
	}, &candidate)
	var search retrieval.Result
	query := retrieval.Query{Query: "deployment fingerprint"}
	call(t, reader, http.MethodPost, "/v1/search", query, &search)
	if candidate.Status != memory.Candidate || len(search.Hits) != 0 {
		t.Fatalf("candidate or user preference exposed before approval: %+v", search)
	}
	status(t, reader.Do(t.Context(), http.MethodGet, "/v1/memories/"+unrelated.ID, nil, nil), 404)
	status(t, reader.Do(t.Context(), http.MethodPost, "/v1/search", retrieval.Query{Query: query.Query, Scope: memory.Scope{Kind: "user"}}, nil), 404)
	status(t, writer.Do(t.Context(), http.MethodPost, "/v1/memories/"+candidate.ID+"/review",
		memory.Review{Version: candidate.Version, Decision: "approve", Reason: "Unprivileged review"}, nil), 404)
	call(t, s.admin, http.MethodPost, "/v1/memories/"+candidate.ID+"/review",
		memory.Review{Version: candidate.Version, Decision: "approve", Reason: "Checked release instructions"}, &candidate)

	var built retrieval.Context
	query.Scope = scope
	call(t, reader, http.MethodPost, "/v1/context", query, &built)
	if !built.ReferenceOnly || len(built.Lessons) != 1 || built.Lessons[0].ID != candidate.ID || len(built.Preferences) != 0 {
		t.Fatalf("invalid shared context: %+v", built)
	}
	status(t, outsider.Do(t.Context(), http.MethodPost, "/v1/context", query, nil), 404)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "standalone-partner", Version: "1"}, nil).Connect(
		t.Context(), &mcp.StreamableClientTransport{
			Endpoint: s.server.URL + "/mcp", HTTPClient: &http.Client{Transport: authRoundTripper{readerToken}},
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	params := &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": query.Query}}
	result, err := session.CallTool(t.Context(), params)
	if err != nil || result.IsError {
		t.Fatalf("MCP recall failed: %v", err)
	}
	payload, err := json.Marshal(result.StructuredContent)
	if err != nil || json.Unmarshal(payload, &search) != nil || len(search.Hits) != 1 || search.Hits[0].ID != candidate.ID {
		t.Fatalf("MCP returned unexpected memory: %s", payload)
	}
	call(t, reader, http.MethodPost, "/v1/feedback", memory.Feedback{
		MemoryID: candidate.ID, Version: candidate.Version, Outcome: "success",
		Evidence: memory.Evidence{Kind: "user_confirmation", Reference: "workflow://verification/manifest"},
	}, &candidate)
	if candidate.SuccessCount != 1 {
		t.Fatal("Independent feedback was not recorded")
	}
	if python := os.Getenv("AIVEMEM_LANGGRAPH_PYTHON"); python != "" {
		tokenFile := filepath.Join(t.TempDir(), "partner.token")
		if err := os.WriteFile(tokenFile, []byte(readerToken), 0600); err != nil {
			t.Fatal(err)
		}
		example := filepath.Join("..", "..", "examples", "langgraph", "main.py")
		command := exec.CommandContext(t.Context(), python, example, "--url", s.server.URL,
			"--project", scope.ProjectID, "--token-file", tokenFile, "--query", query.Query,
			"--verified-reference", "langgraph://verification/independent-check")
		raw, err := command.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Fatalf("LangGraph example: %v\n%s", err, exit.Stderr)
			}
			t.Fatal(err)
		}
		var result struct {
			References       []retrieval.Hit `json:"references"`
			FeedbackRecorded bool            `json:"feedback_recorded"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || !result.FeedbackRecorded ||
			len(result.References) != 1 || result.References[0].ID != candidate.ID {
			t.Fatalf("LangGraph did not recall and verify approved memory: %s (%v)", raw, err)
		}
	}
	call(t, s.admin, http.MethodDelete, "/v1/credentials/"+readerID, nil, nil)
	status(t, reader.Do(t.Context(), http.MethodPost, "/v1/search", query, nil), 401)
	if result, err := session.CallTool(t.Context(), params); err == nil && !result.IsError {
		t.Fatal("An existing MCP client continued using a revoked credential")
	}
}
