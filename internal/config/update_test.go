package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateFilePreservesOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	original := `# custom configuration
[server]
listen = "0.0.0.0:24810" # use the LAN
data_dir = "./memory"

[llm]
enabled = false # model toggle
timeout_ms = 70000 # custom timeout

[[auth.profiles]]
id = "automation"
token_env = "AUTOMATION_TOKEN"
projects = ["project-1"]
`
	if err := WritePrivateFile(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	changes := map[string]map[string]any{
		"llm":  {"enabled": true, "timeout_ms": 55000, "model": "my-model", "api_key_file": "llm.key"},
		"jobs": {"workers": 3},
	}
	if err := UpdateFile(path, changes); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"# custom configuration", "enabled = true # model toggle", "timeout_ms = 55000 # custom timeout"} {
		if !strings.Contains(string(content), expected) {
			t.Fatalf("updated configuration lost %q", expected)
		}
	}
	t.Setenv("AIVEMEM_LISTEN", "127.0.0.1:8888")
	file, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if file.Server.Listen != "0.0.0.0:24810" || file.Server.DataDir != "./memory" ||
		len(file.Auth.Profiles) != 1 || file.Auth.Profiles[0].ID != "automation" ||
		file.LLM.Model != "my-model" || file.LLM.APIKeyFile != "llm.key" ||
		file.LLM.TimeoutMS != 55000 || file.Jobs.Workers != 3 {
		t.Fatalf("updated settings differ from expected values")
	}
	effective, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if effective.Server.Listen != "127.0.0.1:8888" || effective.LLM.APIKeyFile != filepath.Join(filepath.Dir(path), "llm.key") {
		t.Fatalf("effective settings did not resolve the model key path and environment")
	}
}

func TestUpdateFileRejectsInvalidSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	original := "[jobs]\nworkers = 2\n"
	if err := WritePrivateFile(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	if err := UpdateFile(path, map[string]map[string]any{"jobs": {"workers": 100}}); err == nil {
		t.Fatal("invalid setting saved")
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != original {
		t.Fatal("validation failure changed the configuration")
	}
}

func TestEndpointAPIKey(t *testing.T) {
	var endpoint Endpoint
	endpoint.APIKeyEnv = "TEST_AIVEMEM_LLM_API_KEY"
	endpoint.APIKeyFile = filepath.Join(t.TempDir(), "llm.key")
	if err := WritePrivateFile(endpoint.APIKeyFile, []byte("short-key\r\n")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(endpoint.APIKeyEnv, "environment-key")
	if key, err := endpoint.APIKey(); err != nil || key != "environment-key" {
		t.Fatal("API key environment precedence failed")
	}
	t.Setenv(endpoint.APIKeyEnv, "")
	if key, err := endpoint.APIKey(); err != nil || key != "short-key" {
		t.Fatal("private model key was not loaded")
	}
}
