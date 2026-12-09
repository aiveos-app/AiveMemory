package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/aiveos-app/aivememory/pkg/client"
)

func TestClaudeHookSession(t *testing.T) {
	var mutex sync.Mutex
	var queries []client.LessonQuery
	var drafts []client.Draft
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()
		if req.Header.Get("Authorization") != "Bearer scoped-credential" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch req.URL.Path {
		case "/v1/lessons/context":
			var query client.LessonQuery
			if err := json.NewDecoder(req.Body).Decode(&query); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			queries = append(queries, query)
			_ = json.NewEncoder(w).Encode(client.LessonResult{Items: []client.LessonReference{
				{ID: "lesson-1", Revision: 2, Title: "Release checklist", Summary: "Verify the signed manifest."},
			}})
		case "/v1/memories":
			var draft client.Draft
			if err := json.NewDecoder(req.Body).Decode(&draft); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			drafts = append(drafts, draft)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(client.Memory{ID: "candidate-1", Status: "candidate"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer service.Close()
	connection, err := client.New(service.URL, "scoped-credential")
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hook := Hook{Workspace: workspace, Project: "test-project", Endpoint: service.URL, CacheDir: t.TempDir(), Client: connection}
	send := func(input event) string {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := hook.Run(context.Background(), bytes.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	prompt := event{
		Name: promptEvent, SessionID: "session-1", PromptID: "prompt-1", Directory: workspace, Prompt: "Release checklist",
	}
	first := send(prompt)
	if !strings.Contains(first, "Verify the signed manifest.") || !strings.Contains(first, "lesson-1 v2") {
		t.Fatalf("first prompt output = %q", first)
	}
	if got := send(prompt); got != "" {
		t.Fatalf("replayed prompt output = %q", got)
	}
	stop := prompt
	stop.Name = stopEvent
	stop.Prompt = ""
	if got := send(stop); got != "" {
		t.Fatalf("ordinary stop output = %q", got)
	}
	correction := prompt
	correction.PromptID = "prompt-2"
	correction.Prompt = "更正：发布前验证签名清单。"
	send(correction)
	send(stop) // A delayed Stop from a different prompt cannot claim this correction.
	stop.PromptID = correction.PromptID
	stop.Directory = t.TempDir()
	send(stop) // A different workspace cannot claim it either.
	stop.Directory = workspace
	send(stop)
	send(stop)
	secret := prompt
	secret.PromptID = "prompt-secret"
	secret.Prompt = "Correction: password=secret_dummy_12345678"
	send(secret)
	stop.PromptID = secret.PromptID
	send(stop)
	mutex.Lock()
	defer mutex.Unlock()
	if !reflect.DeepEqual(queries, []client.LessonQuery{{ProjectID: "test-project", Query: "Release checklist"}}) {
		t.Fatalf("queries = %+v", queries)
	}
	if len(drafts) != 1 {
		t.Fatalf("received %d drafts, want 1", len(drafts))
	}
	draft := drafts[0]
	if draft.Scope.ProjectID != "test-project" || draft.IdempotencyKey == "" ||
		draft.Content != "发布前验证签名清单。" || len(draft.Evidence) != 1 ||
		draft.Evidence[0].Reference != "claude-code://session/session-1/prompt/prompt-2" {
		t.Fatalf("draft = %+v", draft)
	}
}

func TestConfigurePreservesOtherHooks(t *testing.T) {
	workspace := t.TempDir()
	dir := filepath.Join(workspace, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "settings.local.json")
	prior := []byte(`{"permissions":{"allow":["Read"]},"hooks":{"UserPromptSubmit":[{"matcher":"", "hooks":[{"type":"command","command":"keep-me","timeout":7}]}],"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"keep-pre-tool"}]}]}}`)
	if err := os.WriteFile(file, prior, 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "dir with spaces", "aivemem.exe")
	args := []string{"--aivemem-managed", "--project", "test-project", "--workspace", workspace}
	for range 2 {
		if path, err := Configure(workspace, executable, args, false); err != nil || path != file {
			t.Fatalf("path = %q, error = %v", path, err)
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions map[string][]string
		Hooks       map[string][]struct{ Hooks []commandHook }
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Hooks[promptEvent]) != 2 || len(settings.Hooks[stopEvent]) != 1 ||
		!reflect.DeepEqual(settings.Hooks[stopEvent][0].Hooks[0].Args, append([]string{"hook", "claude-code"}, args...)) ||
		settings.Hooks[stopEvent][0].Hooks[0].Command != executable {
		t.Fatalf("settings = %s", data)
	}
	if _, err := Configure(workspace, "", nil, true); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var expected, removed map[string]any
	if err := json.Unmarshal(prior, &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &removed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(expected, removed) {
		t.Fatalf("remaining settings = %s", data)
	}
}
