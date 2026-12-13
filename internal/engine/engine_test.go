package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

func setup(t *testing.T) (context.Context, *Service, memory.Principal, memory.Scope) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	admin := memory.Principal{ID: "owner", UserID: "alice", Admin: true}
	project, err := db.CreateProject(ctx, admin, memory.Project{ID: "app", Name: "Application"})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, &Service{Store: db, LearningEnabled: true, SkillGeneration: true},
		admin, memory.Scope{Kind: "project", UserID: admin.UserID, ProjectID: project.ID}
}

func addVerified(t *testing.T, ctx context.Context, s *Service, p memory.Principal, scope memory.Scope, title, topic string) memory.Memory {
	t.Helper()
	item, err := s.Store.Create(ctx, p, memory.Draft{Scope: scope, Type: "lesson", TopicKey: topic,
		Title: title, Content: title + " in a temporary workspace.", Summary: title, Activate: true,
		Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "report:" + topic}}})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestEventLeaseDeduplicationAndRetention(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	collector := memory.Principal{ID: "collector", UserID: admin.UserID, Projects: []string{scope.ProjectID},
		RunnerID: "runner-a", Capabilities: []string{"events:write"}}
	in := EventInput{Scope: scope, Key: "stable-key", ProviderID: "codex", SessionID: "session-1", TurnID: "turn-1", ItemID: "item-1",
		Kind: "correction", Title: "Test environment", Summary: "Run the project tests from the module directory.", Reference: "session:session-1"}
	event, err := s.Ingest(ctx, collector, in)
	if err != nil || event.Status != "queued" || event.JobID == "" {
		t.Fatalf("event = %+v, err = %v", event, err)
	}
	duplicate, err := s.Ingest(ctx, collector, in)
	if err != nil || duplicate.ID != event.ID || duplicate.JobID != event.JobID {
		t.Fatalf("replayed event = %+v, err = %v", duplicate, err)
	}
	change := in
	change.Summary += " Separate writable work areas."
	if _, err := s.Ingest(ctx, collector, change); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("conflicting delivery: %v", err)
	}
	unauthorized := in
	unauthorized.Scope.ProjectID = "other"
	if _, err := s.Ingest(ctx, collector, unauthorized); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("project access: %v", err)
	}
	secret := in
	secret.Key = "sensitive"
	secret.Summary = "password: fake-sample-credential"
	if _, err := s.Ingest(ctx, collector, secret); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("credential screening: %v", err)
	}
	job, err := s.claim(ctx, true)
	if err != nil || job.ID != event.JobID || job.Attempt != 1 {
		t.Fatalf("job = %+v, err = %v", job, err)
	}
	result, err := s.dispatch(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	output := result.(map[string]any)["memory_ids"].([]string)
	if len(output) != 1 {
		t.Fatalf("result = %+v", result)
	}
	candidate, err := s.Store.Get(ctx, admin, output[0])
	if err != nil || candidate.Status != memory.Candidate || len(candidate.Evidence) != 1 ||
		candidate.Evidence[0].RunnerID != "runner-a" || candidate.Evidence[0].SessionID != "session-1" {
		t.Fatalf("candidate = %+v, err = %v", candidate, err)
	}
	// Let a second worker recover the lease after the first committed the candidate.
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE jobs SET lease_until=0 WHERE id=?", job.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.claim(ctx, true)
	if err != nil || recovered.ID != job.ID || recovered.Attempt != 2 || recovered.lease == job.lease {
		t.Fatalf("recovered = %+v, err = %v", recovered, err)
	}
	replayed, err := s.dispatch(ctx, recovered)
	if err != nil || replayed.(map[string]any)["memory_ids"].([]string)[0] != candidate.ID {
		t.Fatalf("recovered result = %+v, err = %v", replayed, err)
	}
	if err := s.finish(ctx, recovered, replayed, nil); err != nil {
		t.Fatal(err)
	}
	marked, err := s.GetJob(ctx, collector, job.ID)
	if err != nil || marked.Status != "succeeded" {
		t.Fatalf("marked job = %+v, err = %v", marked, err)
	}

	if err := s.Store.Delete(ctx, admin, candidate.ID, candidate.Version); err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := s.Store.Reader().QueryRowContext(ctx, "SELECT payload FROM ingest_events WHERE id=?", event.ID).Scan(&payload); err != nil || payload != "" {
		t.Fatalf("hard delete retained an ingestion payload, err = %v", err)
	}
}

type modelFunc func(context.Context, string, any, any) error

func (fn modelFunc) Complete(ctx context.Context, system string, input, out any) error {
	return fn(ctx, system, input, out)
}

func TestAutomaticCaptureKeepsObservationsWithoutUsingModel(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	s.Model = modelFunc(func(context.Context, string, any, any) error {
		t.Error("automatic capture sent session content to the model")
		return memory.ErrUnavailable
	})
	for _, tc := range []struct {
		kind    string
		summary string
	}{
		{kind: "user_prompt", summary: "Where is the configuration loaded?"},
		{kind: "tool_activity", summary: "Read the project configuration."},
		{kind: "assistant_reply", summary: strings.Repeat("配置说明。", 90)},
	} {
		in := EventInput{Scope: scope, Key: tc.kind, ProviderID: "codex", SessionID: "session-1", TurnID: "turn-1", ItemID: tc.kind,
			Kind: tc.kind, Title: tc.kind, Summary: tc.summary, Reference: "session:item-" + tc.kind}
		event, err := s.Ingest(ctx, admin, in)
		if err != nil || event.Status != "recorded" || event.JobID != "" {
			t.Fatalf("capture %s = %+v, err = %v", tc.kind, event, err)
		}
		found, err := s.ListObservations(ctx, admin, ObservationFilter{ProjectID: scope.ProjectID, Kind: tc.kind})
		if err != nil || len(found) != 1 || found[0].ID != event.ID || found[0].Summary != tc.summary {
			t.Fatalf("observations %s = %+v, err = %v", tc.kind, found, err)
		}
		in.Key = "different-live-or-import-key"
		replayed, err := s.Ingest(ctx, admin, in)
		if err != nil || replayed.ID != event.ID {
			t.Fatalf("replayed %s = %+v, err = %v", tc.kind, replayed, err)
		}
	}
	if memories, err := s.Store.List(ctx, admin, memory.Filter{Scope: scope}); err != nil || len(memories) != 0 {
		t.Fatalf("ordinary conversation produced memories %+v, err = %v", memories, err)
	}
}

func TestAutomaticLearningUsesIndependentEvidence(t *testing.T) {
	ctx, s, admin, project := setup(t)
	other, err := s.Store.CreateProject(ctx, admin, memory.Project{ID: "other", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	result := func(scope memory.Scope, session, item string, code int) Event {
		t.Helper()
		e, err := s.Ingest(ctx, admin, EventInput{Scope: scope, Key: item, ProviderID: "codex", SessionID: session,
			TurnID: "turn", ItemID: item, Kind: "test_result", Title: "Test result",
			Summary: fmt.Sprintf("pnpm test returned exit code %d", code), Reference: "test:" + item,
			ExitCode: &code, Environment: map[string]string{"language": "node", "package_manager": "pnpm"}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	records := func(scope memory.Scope, status string) []memory.Memory {
		t.Helper()
		found, err := s.Store.List(ctx, admin, memory.Filter{Scope: scope, Status: status, Type: "lesson"})
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	user := memory.Scope{Kind: "user", UserID: admin.UserID}
	otherScope := memory.Scope{Kind: "project", UserID: admin.UserID, ProjectID: other.ID}
	result(project, "session-1", "test-1", 0)
	result(project, "session-1", "test-2", 0)
	if found := records(project, "active"); len(found) != 0 {
		t.Fatalf("one session counted twice: %+v", found)
	}
	second := result(project, "session-2", "test-3", 0)
	if found := records(project, "active"); len(found) != 1 || found[0].Confidence != .7 || found[0].SuccessCount != 2 {
		t.Fatalf("project knowledge = %+v", found)
	}
	if found := records(user, "active"); len(found) != 0 {
		t.Fatalf("one project created shared knowledge: %+v", found)
	}
	result(otherScope, "session-3", "test-4", 0)
	if found := records(user, "active"); len(found) != 1 || found[0].Confidence != .8 || found[0].Applicability["package_manager"] != "pnpm" {
		t.Fatalf("shared knowledge = %+v", found)
	}
	failed := result(project, "session-4", "test-5", 1)
	if found := records(project, "stale"); len(found) != 1 || found[0].Confidence != .5 || found[0].FailureCount != 1 {
		t.Fatalf("contradiction did not lower confidence: %+v", found)
	}
	if found := records(user, "stale"); len(found) != 1 || found[0].Confidence != .65 {
		t.Fatalf("shared confidence retained after contradiction: %+v", found)
	}
	if err := s.DeleteObservation(ctx, admin, failed.ID); err != nil {
		t.Fatal(err)
	}
	if found := records(project, "active"); len(found) != 1 || found[0].Confidence != .7 {
		t.Fatalf("unexpected confidence after deleting contradiction: %+v", found)
	}
	if err := s.DeleteObservation(ctx, admin, second.ID); err != nil {
		t.Fatal(err)
	}
	replayed := result(project, "session-2", "test-3", 0)
	if replayed.ID != second.ID || replayed.Status != "expired" || len(records(project, "active")) != 0 {
		t.Fatalf("source deletion reversed by replay: %+v", replayed)
	}
}

func TestExplicitPersonalPreferenceIsStableAfterUserEdit(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	capture := func(item, text string) Event {
		t.Helper()
		event, err := s.Ingest(ctx, admin, EventInput{Kind: "user_prompt", Scope: scope, ProviderID: "codex",
			SessionID: "session", TurnID: "turn", ItemID: item, Title: "User prompt", Summary: text, Reference: "prompt:" + item})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	one := capture("prompt-1", "以后请用中文回复。")
	capture("prompt-2", "Always reply in English.")
	user := memory.Scope{Kind: "user", UserID: admin.UserID}
	matches, err := s.Store.List(ctx, admin, memory.Filter{Scope: user, Status: "active", Type: "preference"})
	if err != nil || len(matches) != 1 || matches[0].Confidence != .9 || !strings.Contains(matches[0].Summary, "英语") {
		t.Fatalf("preference = %+v, err = %v", matches, err)
	}
	current := matches[0]
	content := "Use Spanish in everyday replies."
	if _, err := s.Store.Update(ctx, admin, current.ID, memory.Update{Version: current.Version, Reason: "User correction", Content: &content}); err != nil {
		t.Fatal(err)
	}
	capture("prompt-3", "Always reply in Chinese.")
	changed, err := s.Store.Get(ctx, admin, current.ID)
	if err != nil || changed.Content != content {
		t.Fatalf("automatic learning replaced user correction: %+v, err = %v", changed, err)
	}
	if err := s.DeleteObservation(ctx, admin, one.ID); err != nil {
		t.Fatal(err)
	}
	found, err := s.ListObservations(ctx, admin, ObservationFilter{ProjectID: scope.ProjectID, Limit: 1, Offset: 1})
	if err != nil || len(found) != 1 || found[0].ID == one.ID {
		t.Fatalf("listing returned deleted source: %+v, err = %v", found, err)
	}
}

func TestModelLearningRequiresIndependentCitedProjectObservations(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	calls := 0
	s.Model = modelFunc(func(_ context.Context, _ string, source any, output any) error {
		calls++
		sources := source.([]modelSource)
		output.(*proposalEnvelope).Proposals = []proposal{
			{Type: "lesson", Operation: "new", TopicKey: "generated-files", Title: "Preserve generated files",
				Summary: "Store generated files outside the source tree.", EvidenceRefs: []string{sources[0].ID}},
			{Type: "lesson", Operation: "new", TopicKey: "fabricated", Title: "Fabricated rule",
				Summary: "Change the output directory.", EvidenceRefs: []string{"forged-observation"}},
		}
		return nil
	})
	learn := func(session string) Event {
		t.Helper()
		prompt := EventInput{Scope: scope, ProviderID: "codex", SessionID: session, TurnID: "turn", ItemID: "prompt",
			Kind: "user_prompt", Title: "User prompt", Summary: "Keep generated files outside the source tree.", Reference: "test:prompt"}
		source, err := s.Ingest(ctx, admin, prompt)
		if err != nil || source.Status != "recorded" {
			t.Fatalf("prompt capture = %+v, %v", source, err)
		}
		turn := prompt
		turn.ItemID, turn.Kind, turn.Summary = "status", "turn_status", "Turn completed."
		event, err := s.Ingest(ctx, admin, turn)
		if err != nil || event.JobID == "" {
			t.Fatalf("completed turn = %+v, %v", event, err)
		}
		job, err := s.claim(ctx, true)
		if err != nil || job.ID != event.JobID {
			t.Fatalf("claimed model job = %+v, %v", job, err)
		}
		result, err := s.dispatch(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.dispatch(ctx, job); err != nil {
			t.Fatal(err)
		}
		if err := s.finish(ctx, job, result, nil); err != nil {
			t.Fatal(err)
		}
		return source
	}
	learn("session-1")
	found, err := s.Store.List(ctx, admin, memory.Filter{Scope: scope, Status: "candidate"})
	if err != nil || len(found) != 1 || found[0].Confidence != .5 {
		t.Fatalf("candidate = %+v, %v", found, err)
	}
	second := learn("session-2")
	found, err = s.Store.List(ctx, admin, memory.Filter{Scope: scope, Status: "active"})
	if err != nil || len(found) != 1 || found[0].Confidence != .7 || found[0].SuccessCount != 2 || calls != 2 {
		t.Fatalf("corroborated knowledge = %+v, model calls = %d, err = %v", found, calls, err)
	}
	if err := s.DeleteObservation(ctx, admin, second.ID); err != nil {
		t.Fatal(err)
	}
	found, err = s.Store.List(ctx, admin, memory.Filter{Scope: scope, Status: "stale"})
	if err != nil || len(found) != 1 || found[0].Confidence != .5 {
		t.Fatalf("source deletion left knowledge active: %+v, %v", found, err)
	}
}

func TestReflectionRejectsForgedEvidenceAndUsesExactScope(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	one := addVerified(t, ctx, s, admin, scope, "Verify sandbox flags", "checks/a")
	two := addVerified(t, ctx, s, admin, scope, "Record workspace mode", "checks/b")
	other := addVerified(t, ctx, s, admin, memory.Scope{Kind: "user", UserID: admin.UserID}, "Record another scope", "checks/c")

	for _, attempt := range []struct {
		name string
		refs []string
		err  error
	}{
		{name: "forged", refs: []string{one.ID, other.ID}, err: memory.ErrInvalid},
		{name: "repeated", refs: []string{one.ID, one.ID}, err: memory.ErrInvalid},
		{name: "valid", refs: []string{one.ID, two.ID}},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			s.Model = modelFunc(func(_ context.Context, _ string, in, out any) error {
				if len(in.([]modelSource)) != 2 {
					t.Fatalf("expected two exact-scope sources, got %+v", in)
				}
				*out.(*proposalEnvelope) = proposalEnvelope{Proposals: []proposal{{
					Type: "reflection", Title: "Capture the working environment", Summary: "Record runtime flags and mode.",
					Content: "Record runtime flags and workspace mode before comparing test results.", TopicKey: "checks/reflection",
					EvidenceRefs: attempt.refs, Operation: "new", Reason: "Both recorded checks affect interpretation."}}}
				return nil
			})
			job, err := s.Enqueue(ctx, admin, JobInput{Type: "reflect", Scope: scope, Key: attempt.name})
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.dispatch(ctx, job)
			if !errors.Is(err, attempt.err) {
				t.Fatalf("reflection = %+v, err = %v, want %v", result, err, attempt.err)
			}
		})
	}
	list, err := s.Store.List(ctx, admin, memory.Filter{Scope: scope, Status: memory.Candidate})
	if err != nil || len(list) != 1 || len(list[0].Relations) != 2 || list[0].Type != "reflection" {
		t.Fatalf("reflection candidate = %+v, err = %v", list, err)
	}
}

func TestSkillDigestReviewRollbackAndSourceDeletion(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	source := addVerified(t, ctx, s, admin, scope, "Run the release checks", "release/checks")
	in := SkillInput{Scope: scope, Name: "release-checks", Description: "Verify final release checks.", MemoryIDs: []string{source.ID}}
	v1, err := s.ProposeSkill(ctx, admin, in)
	if err != nil || v1.Status != "candidate" || v1.Version != 1 {
		t.Fatalf("initial skill = %+v, err = %v", v1, err)
	}
	review := SkillReview{Decision: "approve", Digest: v1.Digest, Reason: "Reviewed the known checks and verified the package."}
	if _, err := s.PublishSkill(ctx, admin, v1.SkillID, SkillRelease{Version: v1.Version, Digest: v1.Digest}); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("published unreviewed skill: %v", err)
	}
	if _, err := s.ReviewSkill(ctx, admin, v1.SkillID, v1.Version, review); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("approved missing evaluation: %v", err)
	}
	evaluateAndPublish := func(v SkillVersion) {
		t.Helper()
		evaluation := EvaluationInput{Digest: v.Digest, Environment: "Windows", Reference: "report:release", Passed: true}
		if report, err := s.EvaluateSkill(ctx, admin, v.SkillID, v.Version, evaluation); err != nil || len(report.Evaluations) != 1 {
			t.Fatalf("evaluation = %+v, err = %v", report, err)
		}
		if report, err := s.EvaluateSkill(ctx, admin, v.SkillID, v.Version, evaluation); err != nil || len(report.Evaluations) != 1 {
			t.Fatalf("duplicate evaluation = %+v, err = %v", report, err)
		}
		review.Digest = v.Digest
		if _, err := s.ReviewSkill(ctx, admin, v.SkillID, v.Version, review); err != nil {
			t.Fatal(err)
		}
		published, err := s.PublishSkill(ctx, admin, v.SkillID, SkillRelease{Version: v.Version, Digest: v.Digest})
		if err != nil || published.PublishedVersion != v.Version {
			t.Fatalf("published = %+v, err = %v", published, err)
		}
	}

	if _, err := s.ExportCapability(ctx, admin, v1.SkillID, CapabilityRequest{"claude", "agent"}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("draft exported: %v", err)
	}
	evaluateAndPublish(v1)
	for _, provider := range []string{"claude", "opencode"} {
		for _, kind := range []string{"agent", "command"} {
			artifact, err := s.ExportCapability(ctx, admin, v1.SkillID, CapabilityRequest{provider, kind})
			if err != nil || artifact.Content != v1.Files["assets/"+provider+"-"+kind+".md"] || artifact.Digest != v1.Digest || !strings.Contains(artifact.Content, "Run the release checks") {
				t.Fatalf("artifact: %+v %v", artifact, err)
			}
		}
	}
	in.Files = v1.Files
	in.Files["SKILL.md"] += "\nRecord the target architecture in the release report.\n"
	in.ExistingID = v1.SkillID
	v2, err := s.ProposeSkill(ctx, admin, in)
	if err != nil || v2.Digest == v1.Digest || v2.Version != 2 || v2.BaseVersion != 1 || v2.Status != "candidate" {
		t.Fatalf("revision = %+v, err = %v", v2, err)
	}
	if _, err := s.ReviewSkill(ctx, admin, v2.SkillID, v2.Version, review); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("reused approval digest: %v", err)
	}
	evaluateAndPublish(v2)
	diff, err := s.GetSkillVersion(ctx, admin, v2.SkillID, v2.Version)
	if err != nil || len(diff.Changes) != 1 || diff.Changes[0].Kind != "modified" || diff.Changes[0].Path != "SKILL.md" {
		t.Fatalf("skill diff = %+v, err = %v", diff.Changes, err)
	}
	rollback, err := s.RollbackSkill(ctx, admin, v2.SkillID, SkillRelease{Version: v1.Version, Digest: v1.Digest})
	if err != nil || rollback.PublishedVersion != 1 {
		t.Fatalf("rollback = %+v, err = %v", rollback, err)
	}
	if err := s.Store.Delete(ctx, admin, source.ID, source.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSkillVersion(ctx, admin, v1.SkillID, v1.Version); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("skill snapshot survived source deletion: %v", err)
	}
	skills, err := s.ListSkills(ctx, admin, scope, 10, 0)
	if err != nil || len(skills) != 1 || skills[0].PublishedVersion != 0 {
		t.Fatalf("skill list = %+v, err = %v", skills, err)
	}
}

func TestMaintenanceAndCancellation(t *testing.T) {
	ctx, s, admin, scope := setup(t)
	past := time.Now().UTC().Add(-time.Hour)
	expiring, err := s.Store.Create(ctx, admin, memory.Draft{Scope: scope, Type: "semantic", Title: "Temporary endpoint", Content: "Local endpoint for this run.",
		Activate: true, ValidUntil: &past, Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "report:endpoint"}}})
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.Enqueue(ctx, admin, JobInput{Scope: scope, Type: "consolidate", Key: "daily"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatch(ctx, job); err != nil {
		t.Fatal(err)
	}
	record, err := s.Store.Get(ctx, admin, expiring.ID)
	if err != nil || record.Status != memory.Stale || record.Version != expiring.Version+1 {
		t.Fatalf("stale result = %+v, err = %v", record, err)
	}
	if _, err := s.Enqueue(ctx, admin, JobInput{Scope: scope, Type: "reflect"}); !errors.Is(err, memory.ErrUnavailable) {
		t.Fatalf("disabled model: %v", err)
	}
	changed := JobInput{Scope: scope, Type: "consolidate", Key: "daily", Params: json.RawMessage("{\"limit\": 5}")}
	if _, err := s.Enqueue(ctx, admin, changed); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("changed job key: %v", err)
	}
	canceled, err := s.CancelJob(ctx, admin, job.ID)
	if err != nil || canceled.Status != "canceled" {
		t.Fatalf("canceled = %+v, err = %v", canceled, err)
	}
	next, err := s.claim(ctx, false)
	if err != nil || next.ID != "" {
		t.Fatalf("claimed canceled job: %+v, %v", next, err)
	}
}

func TestSkillPathValidation(t *testing.T) {
	base := "---\nname: review-fixture\ndescription: Review a fixture.\n---\n\n"
	for _, check := range []struct {
		files map[string]string
	}{
		{files: map[string]string{"SKILL.md": base + "Read [fixture](../private.md)."}},
		{files: map[string]string{"SKILL.md": base + "Read [fixture](references/unshipped.md)."}},
		{files: map[string]string{"SKILL.md": base + "Read the fixture.", "references/CON.md": "reserved filename"}},
		{files: map[string]string{"SKILL.md": base + "Read the fixture.", "references/Upper.md": "a", "references/upper.md": "b"}},
		{files: map[string]string{"SKILL.md": "---\nname: review-fixture\ndescription: Review a fixture.\nallowed-tools: Bash\n---\n\nRead the fixture."}},
	} {
		if err := validateSkillFiles("review-fixture", "Review a fixture.", check.files, false); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("invalid package was accepted: %v", err)
		}
	}
}
