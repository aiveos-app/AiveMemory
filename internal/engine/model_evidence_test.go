package engine

import (
	"context"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
)

func learningModel(kind, topic, summary, content string) Model {
	return modelFunc(func(_ context.Context, _ string, input any, output any) error {
		var citations []string
		for _, source := range input.([]modelSource) {
			if source.Kind == "user_prompt" || source.Kind == "test_result" {
				citations = append(citations, source.ID)
			}
		}
		output.(*proposalEnvelope).Proposals = []proposal{{Type: kind, Operation: "new", TopicKey: topic,
			Title: "Python validation workflow", Summary: summary, Content: content, EvidenceRefs: citations}}
		return nil
	})
}

func completeLearningTurn(t *testing.T, service *Service, admin memory.Principal, scope memory.Scope, session, prompt, command string) {
	t.Helper()
	ctx := t.Context()
	zero := 0
	base := EventInput{Scope: scope, ProviderID: "codex", SessionID: session, TurnID: "turn", Reference: "test:" + session,
		Title: "Python validation", Environment: map[string]string{"language": "python"}}
	user := base
	user.ItemID, user.Kind, user.Summary = "message", "user_prompt", prompt
	result := base
	result.ItemID, result.Kind, result.Summary = "test", "test_result", command+" returned exit code 0"
	result.ExactTestCommand, result.ExitCode = command, &zero
	completed := base
	completed.ItemID, completed.Kind, completed.Summary = "complete", "turn_status", "Turn completed."
	for _, input := range []EventInput{user, result, completed} {
		if _, err := service.Ingest(ctx, admin, input); err != nil {
			t.Fatal(err)
		}
	}
	job, err := service.claim(ctx, true)
	if err != nil || job.ID == "" {
		t.Fatalf("claim extraction: %+v, %v", job, err)
	}
	learned, err := service.dispatch(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.finish(ctx, job, learned, nil); err != nil {
		t.Fatal(err)
	}
}

func TestModelDefaultTestCommandConflictStartsNewSupport(t *testing.T) {
	ctx, service, admin, scope := setup(t)
	service.Model = learningModel("lesson", "project-test-command", "Use the validated command for project checks.", "")
	learn := func(session, command string) {
		t.Helper()
		completeLearningTurn(t, service, admin, scope, session, "The default test command is `"+command+"`.", command)
	}
	get := func() memory.Memory {
		t.Helper()
		items, err := service.Store.List(ctx, admin, memory.Filter{Scope: scope, Type: "lesson"})
		var matched []memory.Memory
		for _, item := range items {
			if item.TopicKey != "auto:test:pytest" && item.TopicKey != "auto:test:uv-run-pytest" {
				matched = append(matched, item)
			}
		}
		if err != nil || len(matched) != 1 {
			t.Fatalf("structured model claim: %+v, %v", matched, err)
		}
		return matched[0]
	}
	learn("one", "pytest")
	learn("two", "pytest")
	first := get()
	if first.Status != memory.Active || first.Confidence != .7 {
		t.Fatalf("grounded repeated default not active: %+v", first)
	}
	learn("three", "uv run pytest")
	if current := get(); current.ID != first.ID || current.Status != memory.Stale || current.Confidence != .5 {
		t.Fatalf("contradictory default remained active: %+v", current)
	}
	learn("four", "uv run pytest")
	if current := get(); current.ID != first.ID || current.Status != memory.Active || current.Confidence != .7 || current.Summary == first.Summary {
		t.Fatalf("independently corroborated correction not active: %+v", current)
	}
}

func TestModelProceduralGuidanceRequiresCorroborationAndMatchesEnvironment(t *testing.T) {
	ctx, service, admin, scope := setup(t)
	steps := "1. Regenerate the Python package.\n2. Run pytest to validate the generated package."
	service.Model = learningModel("procedural", "python-package-validation", "Validate regenerated Python packages.", steps)
	prompt := "When regenerating the Python package, regenerate all outputs and then verify them with pytest."
	completeLearningTurn(t, service, admin, scope, "one", prompt, "pytest")
	items, err := service.Store.List(ctx, admin, memory.Filter{Scope: scope, Type: "procedural", Status: memory.Candidate})
	if err != nil || len(items) != 1 || items[0].Confidence != .5 {
		t.Fatalf("first workflow proposal: %+v, %v", items, err)
	}
	completeLearningTurn(t, service, admin, scope, "two", prompt, "pytest")
	items, err = service.Store.List(ctx, admin, memory.Filter{Scope: scope, Type: "procedural", Status: memory.Active})
	if err != nil || len(items) != 1 || items[0].Confidence != .7 {
		t.Fatalf("corroborated workflow: %+v, %v", items, err)
	}
	search := &retrieval.Service{Store: service.Store, Timeout: 150 * time.Millisecond, CandidateLimit: 40, RRFK: 60}
	q := retrieval.LessonContextQuery{ProjectID: scope.ProjectID, Query: "python validation workflow", Applicability: map[string]string{"language": "python"}}
	context, err := search.ProjectLessons(ctx, admin, q)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range context.Items {
		if item.ID == items[0].ID && item.Summary == "1. Regenerate the Python package. 2. Run pytest to validate the generated package." {
			found = true
		}
	}
	if !found {
		t.Fatalf("verified workflow did not enter context intact: %+v", context)
	}
	q.Applicability = map[string]string{"language": "go"}
	context, err = search.ProjectLessons(ctx, admin, q)
	if err != nil || len(context.Items) != 0 {
		t.Fatalf("workflow leaked across applicability: %+v, %v", context, err)
	}
}
