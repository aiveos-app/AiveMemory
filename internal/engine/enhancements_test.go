package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type testIndex struct{}

func (testIndex) Fingerprint() string { return "similarity" }
func (testIndex) Dimension() int      { return 2 }

func TestSemanticAndLocalClusters(t *testing.T) {
	ctx, s, p, scope := setup(t)
	s.Embedder = testIndex{}
	for i, title := range []string{"Check generated files before release", "Inspect build artifacts before shipping", "Never inspect build artifacts before shipping"} {
		m := addVerified(t, ctx, s, p, scope, title, fmt.Sprint("test-", i))
		if err := s.Store.PutEmbedding(ctx, m.ID, m.Version, "similarity", []float32{1, .01}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.ActivateUserEmbedding(ctx, p, "similarity"); err != nil {
		t.Fatal(err)
	}
	groups, err := s.Clusters(ctx, p, LearningProject{scope.ProjectID})
	if err != nil || len(groups) != 1 || groups[0].Method != "embedding" || len(groups[0].Members) != 2 {
		t.Fatalf("%+v %v", groups, err)
	}
	items := []memory.Memory{{ID: "a", Summary: "检查构建产物是否完整"}, {ID: "b", Summary: "检查构建产物是否完整。"}}
	if got := clusterItems(items, nil); len(got) != 1 || got[0].Method != "bigrams" {
		t.Fatal(got)
	}
}

func TestGenericTraceAndRevocation(t *testing.T) {
	ctx, s, p, scope := setup(t)
	var source string
	for i := 0; i < 3; i++ {
		for j, op := range []Operation{{"files", "manifest", "done"}, {"mcp", "custom.1234567890123456", "done"}, {"shell", "npm.run.build", "done"}, {}} {
			ev := EventInput{Scope: scope, ProviderID: "codex", SessionID: fmt.Sprint("s", i), TurnID: "t", ItemID: fmt.Sprint("item", j), Title: "Tool", Kind: "tool_activity", Summary: "Tool call was completed.", Operation: &op, Reference: "local"}
			if op.Tool == "" {
				ev.Operation = nil
				ev.Kind = "turn_status"
				ev.Summary = "Turn completed."
			}
			event, err := s.Ingest(ctx, p, ev)
			if err != nil {
				t.Fatal(err)
			}
			if i == 2 && j == 1 {
				source = event.ID
			}
		}
	}
	drainObserver(t, s, p)
	items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "procedural", Status: memory.Active})
	if err != nil || len(items) == 0 {
		t.Fatal(err, items)
	}
	seen := false
	for _, m := range items {
		if strings.Contains(m.Content, "files.manifest") && strings.Contains(m.Content, "npm.run.build") && m.SuccessCount == 3 {
			seen = true
		}
	}
	if !seen {
		t.Fatal(items)
	}
	if n, err := s.scheduleRecurringSkills(ctx, Job{Scope: scope, actor: p}, 10); err != nil || n != 1 {
		t.Fatalf("unexpected trace groups %d %v", n, err)
	}
	job, err := s.claim(ctx, true)
	if err != nil || job.Type != "propose_skill" {
		t.Fatal(job, err)
	}
	if _, err := s.dispatch(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObservation(ctx, p, source); err != nil {
		t.Fatal(err)
	}
	items, err = s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "procedural", Status: memory.Active})
	if err != nil || len(items) != 0 {
		t.Fatal(err, items)
	}
}

func TestRollingSessionBrief(t *testing.T) {
	ctx, s, p, scope := setup(t)
	calls := 0
	s.Model = modelFunc(func(_ context.Context, _ string, input, output any) error {
		sources := input.([]modelSource)
		calls++
		if calls == 2 && (sources[len(sources)-1].Kind != "previous_handoff" || !strings.Contains(sources[len(sources)-1].Summary, "first decision")) {
			t.Fatalf("prior context: %+v", sources)
		}
		output.(*proposalEnvelope).Handoff = &sessionBrief{Goal: "recover builds", Decisions: "first decision", Next: fmt.Sprint("step ", calls), Evidence: []string{sources[0].ID}}
		return nil
	})
	var first string
	for i := 0; i < 2; i++ {
		in := EventInput{Scope: scope, ProviderID: "codex", SessionID: "session", TurnID: fmt.Sprint("turn", i), ItemID: "user", Title: "prompt", Kind: "user_prompt", Summary: "Check the build", Reference: "local"}
		event, err := s.Ingest(ctx, p, in)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = event.ID
		}
		in.Kind, in.ItemID, in.Summary = "turn_status", "status", "Turn completed."
		if _, err := s.Ingest(ctx, p, in); err != nil {
			t.Fatal(err)
		}
		job, err := s.claim(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.dispatch(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.finish(ctx, job, result, nil); err != nil {
			t.Fatal(err)
		}
	}
	drainObserver(t, s, p)
	items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "episodic"})
	if err != nil || len(items) != 1 || !strings.Contains(items[0].Content, "step 2") {
		t.Fatal(items, err)
	}
	if err := s.DeleteObservation(ctx, p, first); err != nil {
		t.Fatal(err)
	}
	items, err = s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "episodic"})
	if err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}
