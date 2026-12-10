package engine

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

func recordModelTurn(t *testing.T, s *Service, p memory.Principal, scope memory.Scope, directoryID, session string) Event {
	t.Helper()
	in := EventInput{Scope: scope, DirectoryID: directoryID, ProviderID: "codex", SessionID: session,
		TurnID: "turn", ItemID: "prompt", Kind: "user_prompt", Title: "User prompt",
		Summary: "Keep generated files outside the source tree.", Reference: "test:prompt"}
	if _, err := s.Ingest(t.Context(), p, in); err != nil {
		t.Fatal(err)
	}
	in.ItemID, in.Kind, in.Summary = "status", "turn_status", "Turn completed."
	turn, err := s.Ingest(t.Context(), p, in)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func TestModelLearningRecoversAfterQueueFullAndServiceRestart(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	s.QueueLimit = 1
	s.Model = modelFunc(func(context.Context, string, any, any) error {
		t.Fatal("recovery should not call the model while work is queued")
		return nil
	})
	if _, err := s.Enqueue(ctx, admin, JobInput{Type: "mark_stale", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	event := recordModelTurn(t, s, admin, scope, "", "pending-session")
	if event.Status != "recorded" || event.JobID != "" {
		t.Fatalf("deferred event = %+v", event)
	}
	if err := s.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if job, err := s.claim(ctx, true); err != nil || job.ID != "" {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
	job, err := s.claim(ctx, false)
	if err != nil || job.ID == "" {
		t.Fatalf("maintenance job = %+v, err = %v", job, err)
	}
	if err := s.finish(ctx, job, nil, nil); err != nil {
		t.Fatal(err)
	}

	calls := 0
	restarted := &Service{Store: s.Store, QueueLimit: 1, LearningEnabled: true,
		Model: modelFunc(func(context.Context, string, any, any) error {
			calls++
			return nil
		})}
	if err := restarted.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	job, err = restarted.claim(ctx, true)
	if err != nil || job.eventID != event.ID {
		t.Fatalf("recovered job = %+v, err = %v", job, err)
	}
	restarted.runJob(ctx, job)
	if err := restarted.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := restarted.claim(ctx, true); err != nil || duplicate.ID != "" {
		t.Fatalf("duplicate job = %+v, err = %v", duplicate, err)
	}
	health, err := restarted.LearningHealth(ctx, admin)
	if err != nil || health.Pending != 0 || health.LastCompletedAt == nil || health.LastAttemptAt == nil || calls != 1 {
		t.Fatalf("learning health = %+v, model calls = %d, err = %v", health, calls, err)
	}
}

func TestModelLearningRecoversAfterModelUnavailable(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	event := recordModelTurn(t, s, admin, scope, "", "session")
	health, err := s.LearningHealth(ctx, admin)
	if err != nil || health.Pending != 1 {
		t.Fatalf("learning health before model configured = %+v, err = %v", health, err)
	}
	s.Model = modelFunc(func(context.Context, string, any, any) error { return memory.ErrUnavailable })
	if err := s.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := s.claim(ctx, true)
	if err != nil || job.eventID != event.ID {
		t.Fatalf("first job = %+v, err = %v", job, err)
	}
	s.runJob(ctx, job)
	health, err = s.LearningHealth(ctx, admin)
	if err != nil || health.Retrying != 1 || health.LastCompletedAt != nil {
		t.Fatalf("learning health while model unavailable = %+v, err = %v", health, err)
	}
	if err := s.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if premature, err := s.claim(ctx, true); err != nil || premature.ID != "" {
		t.Fatalf("recovery did not honor backoff: %+v, err = %v", premature, err)
	}
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE jobs SET next_run_at=0 WHERE id=?", job.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.Model = modelFunc(func(context.Context, string, any, any) error { return nil })
	if err := s.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	retry, err := s.claim(ctx, true)
	if err != nil || retry.ID != job.ID || retry.Attempt != 2 {
		t.Fatalf("recovered job = %+v, err = %v", retry, err)
	}
	s.runJob(ctx, retry)
	health, err = s.LearningHealth(ctx, admin)
	if err != nil || health.Retrying != 0 || health.LastCompletedAt == nil {
		t.Fatalf("learning health after recovery = %+v, err = %v", health, err)
	}
}

func TestModelLearningRechecksDirectoryBeforeCommit(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	admin.RunnerID = "runner"
	directory, err := s.Store.DiscoverDirectory(ctx, admin, memory.DirectoryDiscovery{RunnerID: admin.RunnerID, ProviderID: "codex", CWD: "C:/project"})
	if err != nil {
		t.Fatal(err)
	}
	scope.ProjectID = directory.ProjectID
	s.Model = modelFunc(func(_ context.Context, _ string, input any, out any) error {
		enabled := false
		if _, err := s.Store.SetDirectoryPreference(ctx, admin, directory.ID, memory.DirectoryPreference{Enabled: &enabled}); err != nil {
			return err
		}
		sources := input.([]modelSource)
		out.(*proposalEnvelope).Proposals = []proposal{{Type: "lesson", Operation: "new", Title: "Generated files",
			TopicKey: "generated output", Summary: "Store generated files outside the source tree.", EvidenceRefs: []string{sources[0].ID}}}
		return nil
	})
	event := recordModelTurn(t, s, admin, scope, directory.ID, "session")
	job, err := s.claim(ctx, true)
	if err != nil || job.ID != event.JobID {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
	if _, err := s.dispatch(ctx, job); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("learning after directory revocation = %v", err)
	}
	if records, err := s.Store.List(ctx, admin, memory.Filter{Scope: scope}); err != nil || len(records) != 0 {
		t.Fatalf("revoked learning wrote records %+v, err = %v", records, err)
	}
}

func TestModelRecoveryDropsRevokedCredential(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	hash := [32]byte{1}
	credential, err := s.Store.IssueCredential(ctx, admin, store.ProjectCredential{ProjectID: scope.ProjectID,
		Name: "Capture", Capabilities: []string{"events:write"}}, hash)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.Store.CredentialPrincipal(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	event := recordModelTurn(t, s, actor, scope, "", "session")
	if err := s.Store.RevokeCredential(ctx, admin, credential.ID); err != nil {
		t.Fatal(err)
	}
	s.Model = modelFunc(func(context.Context, string, any, any) error {
		t.Fatal("revoked credential sent observations to the model")
		return nil
	})
	if err := s.recoverModelLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if job, err := s.claim(ctx, true); err != nil || job.ID != "" {
		t.Fatalf("job for revoked credential = %+v, err = %v", job, err)
	}
	var status string
	if err := s.Store.Reader().QueryRowContext(ctx, "SELECT status FROM ingest_events WHERE id=?", event.ID).Scan(&status); err != nil || status != "canceled" {
		t.Fatalf("revoked event status = %q, err = %v", status, err)
	}
}
