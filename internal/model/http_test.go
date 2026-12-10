package model

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/aiveos-app/aivememory/internal/config"
)

func TestChatAdaptsToGPTParameters(t *testing.T) {
	t.Setenv("AIVEMEM_LLM_API_KEY", "")
	const key = "test-model-key"
	keyFile := filepath.Join(t.TempDir(), "model.key")
	if err := config.WritePrivateFile(keyFile, []byte(key+"\n")); err != nil {
		t.Fatal(err)
	}

	requests := make(chan map[string]json.RawMessage, 6)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("chat completion did not use the configured URL and key file")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- fields
		w.Header().Set("Content-Type", "application/json")
		if _, ok := fields["max_tokens"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"unsupported_parameter","param":"max_tokens"}}`)
			return
		}
		if _, ok := fields["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"unsupported_value","param":"temperature"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`)
	}))
	defer server.Close()

	endpoint := config.Defaults().LLM
	endpoint.Enabled, endpoint.BaseURL, endpoint.Model, endpoint.APIKeyFile = true, server.URL+"/v1", "my-model", keyFile
	client, err := New(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := client.Probe(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(requests) != 4 {
		t.Fatalf("got %d requests, want two rejected requests and two successful requests", len(requests))
	}
	if request := <-requests; string(request["max_tokens"]) != "3000" || string(request["temperature"]) != "0" {
		t.Fatal("initial request did not use the existing compatibility defaults")
	}
	if request := <-requests; string(request["max_completion_tokens"]) != "3000" || string(request["temperature"]) != "0" {
		t.Fatal("max_tokens rejection did not lead to max_completion_tokens")
	}
	for range 2 {
		request := <-requests
		if string(request["max_completion_tokens"]) != "3000" || request["max_tokens"] != nil || request["temperature"] != nil {
			t.Fatal("requests did not reuse the compatible parameters")
		}
	}
}
