package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

var admin = memory.Principal{ID: "owner", UserID: "u", Admin: true}

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory path #1.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, path
}

func project(t *testing.T, s *Store, p memory.Principal, id string) memory.Project {
	t.Helper()
	result, err := s.CreateProject(t.Context(), p, memory.Project{ID: id, Name: "Project " + id})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func projectScope(p memory.Principal, id string) memory.Scope {
	return memory.Scope{Kind: "project", UserID: p.UserID, ProjectID: id}
}

func draft(scope memory.Scope, content string) memory.Draft {
	return memory.Draft{Scope: scope, Type: "lesson", Title: "Engineering observation", Content: content,
		Evidence: []memory.Evidence{{Kind: "observed_result", Reference: "verification:initial"}}, Activate: true}
}

func create(t *testing.T, s *Store, p memory.Principal, d memory.Draft) memory.Memory {
	t.Helper()
	items, err := s.Create(t.Context(), p, d)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func testAgent(project string) memory.Principal {
	return memory.Principal{ID: "agent", UserID: "u", Projects: []string{project}, RunnerID: "r1", ProviderID: "codex", SessionID: "s1",
		Capabilities: []string{"memory:read", "memory:write", "memory:feedback", "projects:read"}}
}

func TestSearchIsolationAndApplicability(t *testing.T) {
	s, _ := openTest(t)
	p1 := project(t, s, admin, "p1")
	p2 := project(t, s, admin, "p2")
	other := memory.Principal{ID: "owner2", UserID: "u2", Admin: true}
	p3 := project(t, s, other, "p3")
	p := testAgent(p1.ID)
	term := "跨平台 编译失败 ERR_LINK_1477 路径 apps/build.go"
	d := draft(projectScope(admin, p1.ID), term)
	d.Applicability = map[string]string{"sdk": "v2"}
	target := create(t, s, admin, d)
	create(t, s, admin, draft(projectScope(admin, p2.ID), term))
	create(t, s, other, draft(projectScope(other, p3.ID), term))
	create(t, s, admin, draft(memory.Scope{Kind: "runner", RunnerID: "r2"}, term))
	create(t, s, admin, draft(memory.Scope{Kind: "agent", RunnerID: "r1", ProviderID: "other"}, term))
	create(t, s, admin, draft(memory.Scope{Kind: "session", RunnerID: "r1", ProviderID: "codex", SessionID: "s2"}, term))
	expired := draft(projectScope(admin, p1.ID), term+" expired")
	until := time.Now().Add(-time.Hour)
	expired.ValidUntil = &until
	create(t, s, admin, expired)
	candidate := draft(projectScope(admin, p1.ID), term+" candidate")
	candidate.Activate = false
	create(t, s, p, candidate)
	filter := memory.Filter{Scope: memory.Scope{ProjectID: p1.ID}, Applicability: d.Applicability}
	t.Run("FTS mixed language", func(t *testing.T) {
		results, err := s.Lexical(t.Context(), p, `编译失败 ERR_LINK_1477 hello"world ) OR *`, filter)
		requireSingle(t, results, err, target.ID)
	})
	t.Run("single Han character", func(t *testing.T) {
		results, err := s.Lexical(t.Context(), p, "编", filter)
		requireSingle(t, results, err, target.ID)
	})
	t.Run("exact identifiers", func(t *testing.T) {
		results, err := s.Exact(t.Context(), p, "apps/build.go ERR_LINK_1477", filter)
		requireSingle(t, results, err, target.ID)
	})
	t.Run("hard applicability filter", func(t *testing.T) {
		results, err := s.Exact(t.Context(), p, "ERR_LINK_1477", memory.Filter{})
		if err != nil || len(results) != 0 {
			t.Fatalf("unmatched applicability returned %v, %v", results, err)
		}
	})
	t.Run("explicit unauthorized project rejected", func(t *testing.T) {
		_, err := s.Lexical(t.Context(), p, "编译失败", memory.Filter{Scope: memory.Scope{ProjectID: p2.ID}})
		if !errors.Is(err, memory.ErrForbidden) {
			t.Fatalf("expected forbidden, got %v", err)
		}
		if _, err := s.Get(t.Context(), other, target.ID); !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("expected hidden ID, got %v", err)
		}
	})
	t.Run("binding checks ownership and runner", func(t *testing.T) {
		_, err := s.PutBinding(t.Context(), admin, memory.Binding{ProjectID: p3.ID, RunnerID: "r1", CWD: "src", Confirmed: true})
		if !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("expected hidden project, got %v", err)
		}
		_, err = s.PutBinding(t.Context(), admin, memory.Binding{ProjectID: p1.ID, RunnerID: "r1", ProviderID: "codex", CWD: "src", Confirmed: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Bindings(t.Context(), p, "r1", "codex", "src", 10, 0)
		if err != nil || len(got) != 1 || got[0].ProjectID != p1.ID {
			t.Fatalf("binding: %+v %v", got, err)
		}
		_, err = s.Bindings(t.Context(), p, "r2", "", "", 10, 0)
		if !errors.Is(err, memory.ErrForbidden) {
			t.Fatalf("unexpected runner lookup %v", err)
		}
	})
}

func requireSingle(t *testing.T, results []memory.Memory, err error, id string) {
	t.Helper()
	if err != nil || len(results) != 1 || results[0].ID != id {
		t.Fatalf("expected %s, got %+v, %v", id, results, err)
	}
}

func TestVersionIdempotencyAndLifecycle(t *testing.T) {
	s, _ := openTest(t)
	project(t, s, admin, "p")
	p := testAgent("p")
	first := draft(projectScope(admin, "p"), "Verify compiler map ERR_LINK_4519")
	first.Activate = false
	first.TopicKey = "linker"
	first.IdempotencyKey = "save-1"
	candidate := create(t, s, p, first)
	const concurrent = 12
	var wg sync.WaitGroup
	output := make(chan error, concurrent)
	for range concurrent {
		wg.Go(func() {
			result, err := s.Create(t.Context(), p, first)
			if err == nil && result.ID != candidate.ID {
				err = fmt.Errorf("duplicate changed ID: %s", result.ID)
			}
			output <- err
		})
	}
	wg.Wait()
	close(output)
	for err := range output {
		if err != nil {
			t.Fatal(err)
		}
	}
	visible, err := s.Lexical(t.Context(), p, "ERR_LINK_4519", memory.Filter{})
	if err != nil || len(visible) != 0 {
		t.Fatalf("candidate leaked: %v %v", visible, err)
	}
	active, err := s.Review(t.Context(), admin, candidate.ID, memory.Review{Version: 1, Decision: "approve", Reason: "reviewed engineering evidence"})
	if err != nil || active.Status != memory.Active || active.Version != 2 || len(active.Evidence) != 2 {
		t.Fatalf("review: %+v %v", active, err)
	}

	t.Run("optimistic concurrency", func(t *testing.T) {
		output := make(chan error, concurrent)
		for range concurrent {
			wg.Go(func() {
				title := "Updated verified process"
				_, err := s.Update(t.Context(), admin, active.ID, memory.Update{Version: active.Version, Title: &title, Reason: "clarify applicability"})
				output <- err
			})
		}
		wg.Wait()
		close(output)
		var success int
		for err := range output {
			if err == nil {
				success++
			} else if !errors.Is(err, memory.ErrConflict) {
				t.Fatal(err)
			}
		}
		if success != 1 {
			t.Fatalf("expected one CAS success, got %d", success)
		}
	})

	t.Run("independent feedback and evidence dedup", func(t *testing.T) {
		f := memory.Feedback{MemoryID: active.ID, Outcome: "success", IdempotencyKey: "test-a", Evidence: memory.Evidence{Kind: "test_result", Reference: "report:1"}}
		if _, err := s.Feedback(t.Context(), p, f); !errors.Is(err, memory.ErrForbidden) {
			t.Fatalf("unverified agent feedback: %v", err)
		}
		reinforced, err := s.Feedback(t.Context(), admin, f)
		if err != nil || reinforced.SuccessCount != 1 || math.Abs(reinforced.Confidence-2.0/3) > 1e-8 {
			t.Fatalf("reinforcement: %+v %v", reinforced, err)
		}
		f.IdempotencyKey = "different request same evidence"
		again, err := s.Feedback(t.Context(), admin, f)
		if err != nil || again.Version != reinforced.Version || again.SuccessCount != 1 {
			t.Fatalf("duplicate feedback: %+v %v", again, err)
		}
		f.Outcome = "failure"
		f.Evidence.Reference = "report:2"
		f.Applicability = map[string]string{"os": "linux"}
		bounded, err := s.Feedback(t.Context(), admin, f)
		if err != nil || bounded.Status != memory.Active {
			t.Fatalf("narrow counterexample invalidated broad memory: %+v %v", bounded, err)
		}
	})

	current, err := s.Get(t.Context(), admin, active.ID)
	if err != nil {
		t.Fatal(err)
	}
	replacement := first
	replacement.Content = "New verified linker advice ERR_LINK_4519"
	replacement.IdempotencyKey = "save-2"
	proposed := create(t, s, p, replacement)
	if len(proposed.Relations) != 1 || proposed.Relations[0].Kind != "conflict" {
		t.Fatalf("missing topic conflict: %+v", proposed.Relations)
	}
	replaced, err := s.Review(t.Context(), admin, proposed.ID, memory.Review{Version: proposed.Version, Decision: "replace", Reason: "supersede confirmed topic", TargetID: current.ID, TargetVersion: current.Version})
	if err != nil || replaced.Status != memory.Active {
		t.Fatalf("replacement: %+v %v", replaced, err)
	}
	old, err := s.Get(t.Context(), p, current.ID)
	if err != nil || old.Status != memory.Superseded {
		t.Fatalf("old topic history: %+v %v", old, err)
	}
	revisions, err := s.Revisions(t.Context(), p, current.ID, 50, 0)
	if err != nil || len(revisions) != int(old.Version) {
		t.Fatalf("revision count %d for version %d: %v", len(revisions), old.Version, err)
	}
	archived, err := s.Review(t.Context(), admin, replaced.ID, memory.Review{Version: replaced.Version, Decision: "archive", Reason: "user archived"})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.Review(t.Context(), admin, archived.ID, memory.Review{Version: archived.Version, Decision: "restore", Reason: "user re-validated"})
	if err != nil || restored.Status != memory.Active {
		t.Fatalf("restore: %+v %v", restored, err)
	}
}

func TestEmbeddingSwitchAndPurge(t *testing.T) {
	s, _ := openTest(t)
	project(t, s, admin, "p")
	project(t, s, admin, "other")
	contextual := draft(projectScope(admin, "p"), "Camera diagnostic ERR_CAM_5543")
	m := create(t, s, admin, contextual)
	other := create(t, s, admin, draft(projectScope(admin, "other"), "Camera diagnostic ERR_CAM_5543"))
	insert := func(m memory.Memory, name string, vec []float32) {
		t.Helper()
		if err := s.PutEmbedding(t.Context(), m.ID, m.Version, name, vec); err != nil {
			t.Fatal(err)
		}
	}
	insert(m, "original", []float32{3, 4})
	if err := s.ActivateUserEmbedding(t.Context(), admin, "original"); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("activated an incomplete index: %v", err)
	}
	insert(other, "original", []float32{3, 4})
	if err := s.ActivateUserEmbedding(t.Context(), admin, "original"); err != nil {
		t.Fatal(err)
	}
	var ids []string
	consume := func(id string, ver int64, v []float32) error {
		if len(v) != 2 || math.Abs(float64(v[0]-0.6)) > 1e-6 || ver != m.Version {
			return fmt.Errorf("invalid normalized vector %v revision %d", v, ver)
		}
		ids = append(ids, id)
		return nil
	}
	p := testAgent("p")
	filter := memory.Filter{Scope: memory.Scope{ProjectID: "p"}}
	if err := s.ScanEmbeddings(t.Context(), p, filter, "original", 2, 10, consume); err != nil || len(ids) != 1 || ids[0] != m.ID {
		t.Fatalf("scope vector results %v %v", ids, err)
	}
	insert(m, "new", []float32{1, 2, 3})
	insert(other, "new", []float32{3, 4, 5})
	if err := s.ActivateUserEmbedding(t.Context(), admin, "new"); err != nil {
		t.Fatal(err)
	}
	got, err := s.UserEmbedding(t.Context(), p)
	if err != nil || got != "new" {
		t.Fatalf("active fingerprint %q %v", got, err)
	}
	ids = nil
	if err := s.ScanEmbeddings(t.Context(), p, filter, "original", 2, 10, consume); err != nil || len(ids) != 0 {
		t.Fatalf("old fingerprint results %v %v", ids, err)
	}
	newContent := "Camera diagnostic ERR_CAM_REPLACED"
	revised, err := s.Update(t.Context(), admin, m.ID, memory.Update{Version: m.Version, Content: &newContent, Reason: "fix diagnostic identifier"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutEmbedding(t.Context(), m.ID, m.Version, "new", []float32{1, 2, 3}); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("obsolete embedding write: %v", err)
	}
	ids = nil
	if err := s.ScanEmbeddings(t.Context(), p, filter, "new", 3, 10, consume); err != nil || len(ids) != 0 {
		t.Fatalf("obsolete vector leak %v %v", ids, err)
	}
	r, err := s.Exact(t.Context(), p, "ERR_CAM_5543", filter)
	if err != nil || len(r) != 0 {
		t.Fatalf("obsolete identifier leak: %v %v", r, err)
	}
	r, err = s.Lexical(t.Context(), p, "ERR_CAM_5543", filter)
	if err != nil || len(r) != 0 {
		t.Fatalf("obsolete FTS identifier leak: %v %v", r, err)
	}
	derived := draft(projectScope(admin, "p"), "Derived camera diagnostics ERR_CAM_REPLACED")
	derived.Relations = []memory.Relation{{TargetID: m.ID, TargetVersion: revised.Version, Kind: "derived_from"}}
	child := create(t, s, admin, derived)
	if err := s.Delete(t.Context(), admin, revised.ID, revised.Version); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{m.ID, child.ID} {
		if _, err := s.Get(t.Context(), admin, id); !errors.Is(err, memory.ErrNotFound) {
			t.Fatalf("purge retained %s: %v", id, err)
		}
	}
	if err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestoreAndPurgedMetadata(t *testing.T) {
	s, path := openTest(t)
	m := create(t, s, admin, draft(memory.Scope{Kind: "user"}, "Build verification abc-7128"))
	snapshotPath := filepath.Join(filepath.Dir(path), "snapshot.db")
	info, err := s.BackupForUser(t.Context(), admin, snapshotPath)
	if err != nil || info.Size == 0 || len(info.SHA256) != 64 || info.SchemaVersion < 2 {
		t.Fatalf("snapshot %+v %v", info, err)
	}
	target := filepath.Join(filepath.Dir(path), "restored.db")
	if err := Restore(t.Context(), snapshotPath, target); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), snapshotPath, target); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("overwrote restored destination: %v", err)
	}
	restored, err := Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got, err := restored.Get(t.Context(), admin, m.ID)
	if err != nil || got.Content != m.Content {
		t.Fatalf("restore query: %+v %v", got, err)
	}
	if err := os.WriteFile(snapshotPath, make([]byte, info.Size), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(t.Context(), snapshotPath, target+"-corrupted"); err == nil {
		t.Fatal("corrupted snapshot was restored")
	}
	other := memory.Principal{ID: "owner2", UserID: "u2", Admin: true}
	create(t, s, other, draft(memory.Scope{Kind: "user"}, "Second user's verified notes"))
	if _, err := s.BackupForUser(t.Context(), admin, snapshotPath+"-multiple-owners"); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("multi-owner DB snapshot exposed to owner: %v", err)
	}
}

func TestBackupExistingPreservesPreUpgradeSchema(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	source := filepath.Join(dir, "memory.db")
	destination := filepath.Join(dir, "snapshot.db")
	if snapshot, err := BackupExisting(ctx, source, destination, 5000); err != nil || snapshot != nil {
		t.Fatalf("missing database: %+v %v", snapshot, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup touched absent source: %v", err)
	}
	db, err := sql.Open("sqlite", dsn(source, "rwc", 5000, false))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migration, err := migrations.ReadFile("migrations/001_core.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"PRAGMA journal_mode=WAL",
		string(migration),
		fmt.Sprintf("PRAGMA application_id=%d", applicationID),
		"PRAGMA user_version=1",
		"CREATE TABLE installer_fixture (value TEXT)",
		"INSERT INTO installer_fixture VALUES ('committed in WAL')",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := BackupExisting(ctx, source, destination, 5000)
	if err != nil || snapshot == nil || snapshot.SchemaVersion != 1 || snapshot.Size == 0 {
		t.Fatalf("snapshot: %+v %v", snapshot, err)
	}
	if _, err := os.Stat(destination + ".sha256.json"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{source, destination} {
		if schema, err := checkFile(ctx, path); err != nil || schema != 1 {
			t.Fatalf("%s schema: %d %v", path, schema, err)
		}
	}
	copied, err := sql.Open("sqlite", dsn(destination, "ro", 5000, true))
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	var value string
	if err := copied.QueryRowContext(ctx, "SELECT value FROM installer_fixture").Scan(&value); err != nil || value != "committed in WAL" {
		t.Fatalf("snapshot omitted WAL changes: %q %v", value, err)
	}
}

func TestBatchRollbackAndSecretProtection(t *testing.T) {
	s, _ := openTest(t)
	valid := draft(memory.Scope{Kind: "user"}, "Cross-platform deployment check ERR_DEP_1956")
	invalid := draft(memory.Scope{Kind: "user"}, "Authorization: Bearer "+"synthetic-bearer-test-67890")
	if _, err := s.CreateBatch(t.Context(), admin, []memory.Draft{valid, invalid}); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("secret rejected incorrectly: %v", err)
	}
	results, err := s.List(t.Context(), admin, memory.Filter{})
	if err != nil || len(results) != 0 {
		t.Fatalf("failed batch partially persisted: %+v %v", results, err)
	}
	if _, err := s.Reader().ExecContext(t.Context(), "DELETE FROM memories"); err == nil {
		t.Fatal("read pool accepted a write")
	}
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "PRAGMA user_version=9999")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(context.Background()); err == nil {
		t.Fatal("unsupported database schema not detected")
	}
}

func TestCrossProjectPromotionRequiresReviewAndPurgesCopies(t *testing.T) {
	s, _ := openTest(t)
	project(t, s, admin, "p1")
	project(t, s, admin, "p2")
	d := draft(projectScope(admin, "p1"), "Validated migration for SDK_MIGRATION_818")
	source := create(t, s, admin, d)
	d.Scope = projectScope(admin, "p2")
	unrelated := create(t, s, admin, d)
	p := testAgent("p1")
	p.Capabilities = append(p.Capabilities, "memory:review")
	dest := projectScope(admin, "p2")
	r := memory.Review{Version: source.Version, Decision: "promote", Reason: "owner reviewed sharing", TargetScope: &dest}
	if _, err := s.Review(t.Context(), p, source.ID, r); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("unprivileged promotion accepted: %v", err)
	}
	if _, err := s.Get(t.Context(), testAgent("p2"), source.ID); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("source access leaked: %v", err)
	}
	copy, err := s.Review(t.Context(), admin, source.ID, r)
	if err != nil || copy.ID == unrelated.ID || copy.Scope != dest || copy.Status != memory.Active {
		t.Fatalf("promotion: %+v %v", copy, err)
	}
	retry, err := s.Review(t.Context(), admin, source.ID, r)
	if err != nil || retry.ID != copy.ID {
		t.Fatalf("promotion retry: %+v %v", retry, err)
	}
	visible, err := s.Get(t.Context(), testAgent("p2"), copy.ID)
	if err != nil || len(visible.Relations) != 0 || len(visible.Evidence) != 1 || visible.Evidence[0].Reference == source.Evidence[0].Reference {
		t.Fatalf("promotion exposed source project provenance: %+v %v", visible, err)
	}
	if err := s.Delete(t.Context(), admin, source.ID, source.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(t.Context(), admin, copy.ID); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("promotion copy survived source purge: %v", err)
	}
	if _, err := s.Get(t.Context(), admin, unrelated.ID); err != nil {
		t.Fatalf("purge removed an independent memory: %v", err)
	}
}
