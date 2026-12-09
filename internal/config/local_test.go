package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitializeLocalConfig(t *testing.T) {
	t.Setenv("AIVEMEM_ADMIN_TOKEN", "")
	t.Setenv("AIVEMEM_DATA_DIR", "")
	_ = os.Unsetenv("AIVEMEM_DATA_DIR")
	path := filepath.Join(t.TempDir(), "local", "settings.toml")
	generated, data, err := Initialize(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if generated != path || data != filepath.Join(filepath.Dir(path), "data") {
		t.Fatalf("unexpected configuration or data path: %q, %q", generated, data)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	token, err := c.AdminToken()
	if err != nil || !strings.HasPrefix(token, AdminTokenPrefix) || c.Server.DataDir != data {
		t.Fatal("generated configuration did not resolve its local credential and data path")
	}
	disk, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(disk), token) {
		t.Fatal("configuration should reference the separate private credential file")
	}
	if _, _, err := Initialize(path, ""); err == nil {
		t.Fatal("initialization overwrote existing files")
	}
	preserved, err := c.AdminToken()
	if err != nil || preserved != token {
		t.Fatal("initialization changed the existing credential")
	}
}

func TestWildcardListenUsesLoopbackClientURL(t *testing.T) {
	c := Defaults()
	c.Server.Listen = "0.0.0.0:24811"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := c.URL(); got != "http://127.0.0.1:24811" {
		t.Fatalf("local client URL = %q", got)
	}
	c.Client.URL = "https://memory.example/"
	if got := c.URL(); got != "https://memory.example" {
		t.Fatalf("explicit client URL = %q", got)
	}
}
