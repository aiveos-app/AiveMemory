package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func TestCanonicalDirectory(t *testing.T) {
	cases := map[string]string{
		"/repo//a/../demo/":           "/repo/demo",
		"/repo/DEMO":                  "/repo/DEMO",
		"C:/Repo/../Demo/":            "c:\\demo",
		"C:/":                         "c:\\",
		"\\\\HOST\\Share\\..\\Demo\\": "\\\\host\\share\\demo",
		"\\\\HOST\\Share\\":           "\\\\host\\share",
		"C:relative":                  "",
		"../project":                  "",
		"\\\\?\\C:\\path":             "",
		"/repo/tab\tname":             "",
	}
	for input, expected := range cases {
		if got := CanonicalDirectory(input); got != expected {
			t.Errorf("CanonicalDirectory(%q) = %q, want %q", input, got, expected)
		}
	}
}

func TestDiscoverDirectoryWithConcurrentProviders(t *testing.T) {
	s, _ := openTest(t)
	ctx := t.Context()
	const n = 20
	type discovery struct {
		d   memory.Directory
		err error
	}
	results := make(chan discovery, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := s.DiscoverDirectory(ctx, admin, memory.DirectoryDiscovery{
				RunnerID: "runner", ProviderID: fmt.Sprintf("agent%d", i%3), CWD: "C:/work/../projects/Example",
			})
			results <- discovery{d, err}
		}()
	}
	wg.Wait()
	close(results)
	items, err := s.Directories(ctx, admin, "runner", 100, 0)
	if err != nil || len(items) != 1 || len(items[0].Providers) != 3 || !items[0].Enabled {
		t.Fatalf("directory list after concurrent discovery: %+v, %v", items, err)
	}
	d := items[0]
	for result := range results {
		if result.err != nil || result.d.ID != d.ID || result.d.ProjectID != d.ProjectID || result.d.CWD != "c:\\projects\\example" {
			t.Errorf("concurrent result = %+v, %v; expected %+v", result.d, result.err, d)
		}
	}
	projects, err := s.Projects(ctx, admin, 100, 0)
	if err != nil || len(projects) != 1 {
		t.Fatalf("concurrent discovery has duplicate projects: %+v, %v", projects, err)
	}

	enabled := false
	if _, err := s.SetDirectoryPreference(ctx, admin, d.ID, memory.DirectoryPreference{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	in := memory.DirectoryDiscovery{RunnerID: "runner", ProviderID: "another-agent", CWD: "c:\\projects\\EXAMPLE"}
	disabled, err := s.DiscoverDirectory(ctx, admin, in)
	if err != nil || disabled.ID != d.ID || disabled.Enabled {
		t.Fatalf("discovery reopened a disabled directory: %+v, %v", disabled, err)
	}
	if err := s.CheckDirectory(ctx, admin, d.ID, in.RunnerID, in.ProviderID, d.ProjectID); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("disabled directory use: %v", err)
	}

	other := memory.Principal{ID: "other", UserID: "other", Admin: true}
	enabled = true
	if _, err := s.SetDirectoryPreference(ctx, other, d.ID, memory.DirectoryPreference{Enabled: &enabled}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("cross-owner update: %v", err)
	}
	otherDir, err := s.DiscoverDirectory(ctx, other, in)
	if err != nil || otherDir.ID == d.ID || otherDir.ProjectID == d.ProjectID || !otherDir.Enabled {
		t.Fatalf("owner isolation: %+v, %v", otherDir, err)
	}
	in.RunnerID = "second-runner"
	otherRunner, err := s.DiscoverDirectory(ctx, admin, in)
	if err != nil || otherRunner.ID == d.ID || otherRunner.ProjectID == d.ProjectID || !otherRunner.Enabled {
		t.Fatalf("runner isolation: %+v, %v", otherRunner, err)
	}
	agent := testAgent(d.ProjectID)
	if _, err := s.DiscoverDirectory(ctx, agent, in); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("agent can register an administrative directory: %v", err)
	}
}

func TestDirectoryMigrationRetainsLegacyProjects(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dsn(dbPath, "rwc", 5000, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", applicationID)); err != nil {
		t.Fatal(err)
	}
	for number, migration := range []string{"migrations/001_core.sql", "migrations/002_engine.sql"} {
		body, err := migrations.ReadFile(migration)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(body)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", number+1)); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"project-a", "project-b"} {
		if _, err := db.ExecContext(ctx, "INSERT INTO projects(id,user_id,name,status,created_at) VALUES(?,?,'Legacy project','active',?)", id, admin.UserID, timestamp(Now())); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct{ id, project, provider, cwd string }{
		{"a", "project-a", "codex", "C:\\Work\\Project"},
		{"b", "project-b", "claude", "c:/work/project/"},
		{"c", "project-a", "codex", "/independent"},
	} {
		if _, err := db.ExecContext(ctx, "INSERT INTO project_bindings(id,project_id,user_id,runner_id,provider_id,cwd,confirmed) VALUES(?,?,?,'runner',?,?,1)",
			row.id, row.project, admin.UserID, row.provider, row.cwd); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dirs, err := s.Directories(ctx, admin, "runner", 100, 0)
	if err != nil || len(dirs) != 2 {
		t.Fatalf("migrated directories: %+v, %v", dirs, err)
	}
	if dirs[1].CWD != "c:\\work\\project" || len(dirs[1].Providers) != 2 || dirs[1].ProjectID != "" {
		t.Fatalf("conflicting legacy entries should share only the directory switch: %+v", dirs[1])
	}

	resolve := func(provider, cwd string) memory.Directory {
		t.Helper()
		d, err := s.DiscoverDirectory(ctx, admin, memory.DirectoryDiscovery{RunnerID: "runner", ProviderID: provider, CWD: cwd})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := resolve("claude", "C:\\Work\\Project"); d.ProjectID != "project-b" || d.ID != dirs[1].ID {
		t.Fatalf("Claude lost its explicit legacy project: %+v", d)
	}
	if d := resolve("codex", "c:/work/project"); d.ProjectID != "project-a" {
		t.Fatalf("Codex lost its explicit legacy project: %+v", d)
	}
	if d := resolve("opencode", "c:/work/project"); d.ProjectID == "" || d.ProjectID == "project-a" || d.ProjectID == "project-b" {
		t.Fatalf("unassigned Agent saw conflicting legacy projects: %+v", d)
	}
	if d := resolve("claude", "/independent"); d.ProjectID != "project-a" {
		t.Fatalf("unassigned Agent did not reuse sole existing project: %+v", d)
	}
}
