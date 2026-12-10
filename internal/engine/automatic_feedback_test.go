package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func TestLateReplayKeepsNewerPreference(t *testing.T) {
	ctx, service, admin, scope := setup(t)
	newer := time.Now().Add(-time.Minute)
	older := newer.Add(-time.Hour)
	for _, item := range []struct {
		id, text string
		when     *time.Time
	}{
		{"live", "Always reply in English.", &newer},
		{"older", "Always reply in Chinese.", &older},
	} {
		_, err := service.Ingest(ctx, admin, EventInput{Scope: scope, ProviderID: "codex", SessionID: item.id,
			TurnID: "turn", ItemID: "message", Kind: "user_prompt", Title: "User prompt",
			Summary: item.text, Reference: "prompt:" + item.id, OccurredAt: item.when})
		if err != nil {
			t.Fatal(err)
		}
	}
	items, err := service.Store.List(ctx, admin, memory.Filter{Scope: memory.Scope{Kind: "user"}, Type: "preference"})
	if err != nil || len(items) != 1 || !strings.Contains(items[0].Summary, "英语") {
		t.Fatalf("older replay overrode live preference: %+v, %v", items, err)
	}
}

func TestAutomaticFeedbackRetainsEvidencePolicy(t *testing.T) {
	ctx, service, admin, scope := setup(t)
	labels := map[string]string{"language": "node", "package_manager": "pnpm"}
	code := 0
	learn := func(session string) {
		t.Helper()
		_, err := service.Ingest(ctx, admin, EventInput{Scope: scope, ProviderID: "codex", SessionID: session, TurnID: "turn",
			ItemID: "test", Kind: "test_result", Title: "Test result", Summary: "pnpm test returned exit code 0",
			Reference: "test:" + session, ExitCode: &code, Environment: labels})
		if err != nil {
			t.Fatal(err)
		}
	}
	learn("one")
	learn("two")
	items, err := service.Store.List(ctx, admin, memory.Filter{Scope: scope, Type: "lesson"})
	if err != nil || len(items) != 1 || items[0].Confidence != .7 {
		t.Fatalf("initial automatic lesson: %+v, %v", items, err)
	}
	item := items[0]
	neutral, err := service.Store.Feedback(ctx, admin, memory.Feedback{MemoryID: item.ID, Version: item.Version,
		Outcome: "inapplicable", Evidence: memory.Evidence{Kind: "user_confirmation", Reference: "unrelated"}})
	if err != nil || neutral.Confidence != .7 || neutral.Version != item.Version || neutral.FailureCount != 0 {
		t.Fatalf("irrelevant feedback modified the lesson: %+v, %v", neutral, err)
	}
	feedback, err := service.Store.Feedback(ctx, admin, memory.Feedback{MemoryID: item.ID, Version: item.Version,
		Outcome: "success", Applicability: labels, Evidence: memory.Evidence{Kind: "test_result", Reference: "independent"}})
	if err != nil || feedback.Confidence != .9 || feedback.SuccessCount != 3 {
		t.Fatalf("feedback used different policy: %+v, %v", feedback, err)
	}
	learn("three")
	after, err := service.Store.Get(ctx, admin, item.ID)
	if err != nil || after.Status != memory.Active || after.Confidence != .95 || after.SuccessCount != 4 {
		t.Fatalf("feedback prevented subsequent learning: %+v, %v", after, err)
	}
	content := "Run unit tests only from the package directory."
	after, err = service.Store.Update(ctx, admin, after.ID, memory.Update{Version: after.Version, Reason: "Maintainer correction", Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Store.Feedback(ctx, admin, memory.Feedback{MemoryID: after.ID, Version: after.Version,
		Outcome: "success", Applicability: labels, Evidence: memory.Evidence{Kind: "test_result", Reference: "edited-practice"}})
	if err != nil {
		t.Fatal(err)
	}
	learn("four")
	after, err = service.Store.Get(ctx, admin, item.ID)
	if err != nil || after.Content != content {
		t.Fatalf("feedback removed the manual edit override: %+v, %v", after, err)
	}
}

func TestRecalledTestRequiresExactGroundedOutcomeAndFollowsDeletion(t *testing.T) {
	ctx, service, admin, scope := setup(t)
	labels := map[string]string{"language": "node", "package_manager": "pnpm"}
	summary := "使用 `pnpm test` 验证项目更改。"
	item, err := service.Store.Create(ctx, admin, memory.Draft{Scope: scope, Type: "lesson", TopicKey: "testing-project",
		Title: "Run project tests", Summary: summary, Content: summary, Applicability: labels, Activate: true,
		Evidence: []memory.Evidence{{Kind: "user_confirmation", Reference: "test-plan"}}})
	if err != nil {
		t.Fatal(err)
	}
	result := func(session, itemID, command, exact string, exit int, occurred *time.Time) Event {
		t.Helper()
		event, err := service.Ingest(ctx, admin, EventInput{Scope: scope, ProviderID: "codex", SessionID: session,
			TurnID: "turn", ItemID: itemID, Kind: "test_result", Title: "Test result", Reference: "test:" + itemID,
			Summary: fmt.Sprintf("%s returned exit code %d", command, exit), ExactTestCommand: exact, ExitCode: &exit, Environment: labels, OccurredAt: occurred})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	receipt := func(session string, version int64, occurred *time.Time) Event {
		t.Helper()
		event, err := service.Ingest(ctx, admin, EventInput{Scope: scope, ProviderID: "codex", SessionID: session,
			TurnID: "turn", ItemID: "lesson-context", Kind: "lesson_recall", Title: "Lesson recalled",
			Summary: "Lesson context provided.", Reference: "recall:" + session,
			LessonReferences: []LessonReference{{MemoryID: item.ID, Version: version}}, OccurredAt: occurred})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	get := func() memory.Memory {
		t.Helper()
		current, err := service.Store.Get(ctx, admin, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}

	receipt("legacy-prefix", item.Version, nil)
	result("legacy-prefix", "test-one", "pnpm test", "", 1, nil)
	if actual := get(); actual.Version != item.Version {
		t.Fatalf("legacy test prefix counted as exact evidence: %+v", actual)
	}

	before := time.Now().Add(-time.Hour)
	after := before.Add(time.Minute)
	result("prior-command", "test-prior", "pnpm test", "pnpm test", 1, &before)
	receipt("prior-command", item.Version, &after)
	if actual := get(); actual.Version != item.Version {
		t.Fatalf("result before context offer counted as feedback: %+v", actual)
	}

	result("exact-pass", "test-two", "pnpm test", "pnpm test", 0, &after)
	recorded := receipt("exact-pass", item.Version, &before)
	receipt("exact-pass", item.Version, &before)
	pass := get()
	if pass.SuccessCount != 1 || pass.Status != memory.Active {
		t.Fatalf("exact test before receipt was not counted once: %+v", pass)
	}
	if err := service.DeleteObservation(ctx, admin, recorded.ID); err != nil {
		t.Fatal(err)
	}
	if actual := get(); actual.SuccessCount != 0 || actual.Confidence != .5 {
		t.Fatalf("removed receipt retained its outcome: %+v", actual)
	}

	receipt("exact-failure", get().Version, &before)
	failed := result("exact-failure", "test-three", "pnpm test", "pnpm test", 1, &after)
	if actual := get(); actual.FailureCount != 1 || actual.Status != memory.Stale {
		t.Fatalf("matching failure did not suspend the recalled lesson: %+v", actual)
	}
	if err := service.DeleteObservation(ctx, admin, failed.ID); err != nil {
		t.Fatal(err)
	}
	if actual := get(); actual.FailureCount != 0 || actual.Status != memory.Active {
		t.Fatalf("removed result retained its outcome: %+v", actual)
	}
}
