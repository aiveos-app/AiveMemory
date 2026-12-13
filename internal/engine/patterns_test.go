package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
)

func TestStatementPatterns(t *testing.T) {
	for _, text := range []string{"以后用中文回复吗？", "以后可以用中文回复吗。", "这次请用中文回复。", "本项目默认临时使用 npm。", "> Always run tests.", "我偏好 [redacted]", "以后请用中文回复…", "本项目默认用 npm？", "Always use this for now.", "请修复问题。"} {
		if claims := statementClaims(text); len(claims) != 0 {
			t.Errorf("%q produced %+v", text, claims)
		}
	}
	got := statementClaims("Can you help? Always reply in English. In this repo, use npm. 本项目默认使用 pnpm。")
	if len(got) != 2 || got[0].Basis != "personal" || !strings.Contains(got[1].Summary, "pnpm") {
		t.Fatalf("mixed statements: %+v", got)
	}
	if got := statementClaims(strings.Repeat("每次提交前运行测试。", 10)); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestMultiStatementLearningAndHabitPromotion(t *testing.T) {
	ctx, s, p, scope := setup(t)
	send := func(session, item, text string) Event {
		t.Helper()
		in := EventInput{Scope: scope, ProviderID: "codex", SessionID: session, TurnID: "turn", ItemID: item, Kind: "user_prompt", Title: "Prompt", Reference: "prompt:" + item, Summary: text}
		e, err := s.Ingest(ctx, p, in)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	check := func(scope memory.Scope, status string, score float64, count int64) {
		t.Helper()
		items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Status: status})
		if err != nil || len(items) != 1 || items[0].Confidence != score || items[0].SuccessCount != count {
			t.Fatalf("%s: %+v %v", status, items, err)
		}
	}
	first := send("a", "one", "如何安装？以后都用中文回复。本项目统一使用 pnpm。\n每次提交前运行测试。")
	user := memory.Scope{Kind: "user", UserID: p.UserID}
	check(user, memory.Active, .9, 1)
	check(scope, memory.Active, .85, 1)
	check(scope, memory.Candidate, .4, 1)
	send("a", "two", "提交前运行测试。")
	check(scope, memory.Candidate, .4, 1)
	send("b", "one", "以后提交前运行测试。")
	check(scope, memory.Candidate, .55, 2)
	last := send("c", "one", "请每次提交前运行测试。")
	if err := s.DeleteObservation(ctx, p, first.ID); err != nil {
		t.Fatal(err)
	}
	check(scope, memory.Active, .7, 3)
	if err := s.DeleteObservation(ctx, p, last.ID); err != nil {
		t.Fatal(err)
	}
	check(scope, memory.Stale, .55, 2)
	if items, err := s.Store.List(ctx, p, memory.Filter{Scope: user}); err != nil || len(items) != 0 {
		t.Fatalf("source survived: %+v %v", items, err)
	}
}

func TestObservedEditWorkflow(t *testing.T) {
	ctx, s, p, scope := setup(t)
	labels := map[string]string{"language": "python"}
	send := func(session string, code int, exact bool, env map[string]string, turn string) Event {
		t.Helper()
		in := EventInput{Scope: scope, ProviderID: "codex", SessionID: session, TurnID: "edit", ItemID: "files", Kind: "tool_activity", Title: "Files", Reference: "edit:" + session, Summary: "File changes (2 files) was completed."}
		edit, err := s.Ingest(ctx, p, in)
		if err != nil {
			t.Fatal(err)
		}
		in.Kind, in.ItemID, in.TurnID, in.Environment, in.ExitCode = "test_result", "tests", turn, env, &code
		in.Summary = fmt.Sprintf("pytest returned exit code %d", code)
		if exact {
			in.ExactTestCommand = "pytest"
		}
		if _, err := s.Ingest(ctx, p, in); err != nil {
			t.Fatal(err)
		}
		return edit
	}
	check := func(status string, score float64) memory.Memory {
		t.Helper()
		items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "procedural"})
		if err != nil || len(items) != 1 || items[0].Status != status || items[0].Confidence != score {
			t.Fatalf("workflow %+v %v", items, err)
		}
		return items[0]
	}
	send("a", 0, true, labels, "edit")
	check(memory.Candidate, .4)
	items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "lesson"})
	if err != nil || len(items) != 1 || items[0].Status != memory.Candidate || items[0].Confidence != .5 {
		t.Fatalf("first test: %+v %v", items, err)
	}
	send("missing", 0, true, nil, "edit")
	send("partial", 0, false, labels, "edit")
	send("other", 0, true, labels, "other")
	check(memory.Candidate, .4)
	send("b", 0, true, labels, "edit")
	check(memory.Candidate, .55)
	edit := send("c", 0, true, labels, "edit")
	active := check(memory.Active, .7)
	if len(active.Evidence) != 6 {
		t.Fatalf("expected three edit/test pairs: %+v", active.Evidence)
	}
	search := retrieval.Service{Store: s.Store, Timeout: 150 * time.Millisecond, CandidateLimit: 40, RRFK: 60}
	q := retrieval.LessonContextQuery{ProjectID: scope.ProjectID, Query: "pytest", Applicability: labels}
	out, err := search.ProjectLessons(ctx, p, q)
	if err != nil || len(out.Items) != 1 || out.Items[0].ID != active.ID {
		t.Fatalf("duplicate or missing procedure: %+v %v", out, err)
	}
	q.Applicability = map[string]string{"language": "go"}
	if out, err := search.ProjectLessons(ctx, p, q); err != nil || len(out.Items) != 0 {
		t.Fatalf("wrong environment: %+v %v", out, err)
	}
	failed := send("d", 1, true, labels, "edit")
	check(memory.Stale, .5)
	if err := s.DeleteObservation(ctx, p, failed.ID); err != nil {
		t.Fatal(err)
	}
	check(memory.Active, .7)
	if err := s.DeleteObservation(ctx, p, edit.ID); err != nil {
		t.Fatal(err)
	}
	check(memory.Stale, .55)
}
