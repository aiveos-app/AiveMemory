package integration

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/runtime"
	"github.com/aiveos-app/aivememory/internal/store"
	"github.com/aiveos-app/aivememory/pkg/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDynamicProjectCredentialLifecycle(t *testing.T) {
	s := open(t, nil)
	const route = "/v1/credentials"
	input := map[string]any{"project_id": "project-a", "name": "External client", "capabilities": []string{"memory:read", "projects:read"}}
	status(t, s.agent.Do(t.Context(), http.MethodPost, route, input, nil), 404)
	var issued struct {
		store.ProjectCredential
		Token string `json:"token"`
	}
	call(t, s.admin, http.MethodPost, route, input, &issued)
	if issued.ID == "" || !strings.HasPrefix(issued.Token, config.ProjectTokenPrefix) {
		t.Fatal("credential issuer returned an invalid credential")
	}
	var listed json.RawMessage
	call(t, s.admin, http.MethodGet, route, nil, &listed)
	if strings.Contains(string(listed), issued.Token) || !strings.Contains(string(listed), issued.ID) {
		t.Fatal("credential list must return metadata only")
	}
	projectClient, err := client.New(s.server.URL, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	var who memory.Principal
	call(t, projectClient, http.MethodGet, "/v1/profile", nil, &who)
	if who.Admin || who.ID != issued.ID || len(who.Projects) != 1 || who.Projects[0] != "project-a" {
		t.Fatalf("credential mapped to the wrong principal: %+v", who)
	}
	status(t, projectClient.Do(t.Context(), http.MethodGet, route, nil, nil), 404)
	status(t, projectClient.Do(t.Context(), http.MethodPost, "/v1/memories", memory.Draft{
		Scope: memory.Scope{Kind: "project", ProjectID: "project-a"}, Type: "lesson", Title: "Read-only", Content: "A read-only credential cannot write.",
	}, nil), 404)

	remote, err := mcp.NewClient(&mcp.Implementation{Name: "dynamic-credential-test", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: s.server.URL + "/mcp", HTTPClient: &http.Client{Transport: authRoundTripper{issued.Token}},
		}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	result, err := remote.CallTool(t.Context(), &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": "release"}})
	if err != nil || result.IsError {
		t.Fatalf("new credential must be recognized over MCP: %v, %+v", err, result)
	}
	reopened, err := runtime.Open(s.r.Config, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Store.Close()
	restarted := httptest.NewServer(reopened.API.Handler())
	defer restarted.Close()
	durableClient, err := client.New(restarted.URL, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	call(t, durableClient, http.MethodGet, "/v1/profile", nil, &who)

	call(t, s.admin, http.MethodDelete, route+"/"+issued.ID, nil, nil)
	status(t, projectClient.Do(t.Context(), http.MethodGet, "/v1/profile", nil, nil), 401)
	status(t, durableClient.Do(t.Context(), http.MethodGet, "/v1/profile", nil, nil), 401)
	if _, err := remote.ListTools(t.Context(), nil); err == nil {
		t.Fatal("an existing MCP client continued to access a revoked credential")
	}
	call(t, s.agent, http.MethodGet, "/v1/profile", nil, &who)
	if who.ID != "writer" {
		t.Fatal("static profile became unavailable")
	}
}
