package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
)

func drainObserver(t *testing.T, s *Service, p memory.Principal) {
	t.Helper()
	for range 30 {
		ok, err := s.observeNext(t.Context(), p.UserID)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return
		}
	}
	t.Fatal("observer did not drain")
}

func TestObserverRecoveryHandoffReplayAndSkills(t *testing.T) {
	ctx, s, p, scope := setup(t)
	var last Event
	for i := 0; i < 3; i++ {
		for j, pair := range [][2]string{{"user_prompt", "解决 pytest 失败"}, {"test_result", "pytest returned exit code 1"}, {"tool_activity", "Shell command (rg) was completed."}, {"tool_activity", "File changes (2 files) was completed."}, {"test_result", "pytest returned exit code 0"}, {"assistant_reply", "修改了测试配置。"}, {"turn_status", "Turn completed."}} {
			in := EventInput{Scope: scope, ProviderID: "codex", SessionID: fmt.Sprint("s", i), TurnID: "t", ItemID: fmt.Sprint("i", j), Kind: pair[0], Summary: pair[1], Title: "event", Reference: "local"}
			if j <= 1 && i == 1 {
				in.TurnID = "earlier"
			}
			if in.Kind == "test_result" {
				code := 0
				if j == 1 {
					code = 1
				}
				in.ExitCode = &code
				in.ExactTestCommand = "pytest"
				in.Environment = map[string]string{"language": "python"}
			}
			ev, err := s.Ingest(ctx, p, in)
			if err != nil {
				t.Fatal(err)
			}
			if j == 3 {
				last = ev
			}
		}
	}
	project := LearningProject{scope.ProjectID}
	before, err := s.LearningReport(ctx, p, project)
	if err != nil || before.Pending != 21 || before.Sessions != 3 {
		t.Fatalf("before: %+v %v", before, err)
	}
	drainObserver(t, s, p)
	read := func(prefix string) memory.Memory {
		t.Helper()
		items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range items {
			if strings.HasPrefix(m.TopicKey, prefix) {
				return m
			}
		}
		t.Fatalf("missing %s: %+v", prefix, items)
		return memory.Memory{}
	}
	recovery := read("auto:recovery:")
	if recovery.Status != memory.Active || recovery.SuccessCount != 3 || read("auto:sequence:").Confidence != .7 {
		t.Fatal(recovery)
	}
	if _, err := s.Replay(ctx, p, project); err != nil {
		t.Fatal(err)
	}
	drainObserver(t, s, p)
	if item := read("auto:recovery:"); item.Version != recovery.Version || item.SuccessCount != 3 {
		t.Fatalf("inflated replay %+v", item)
	}
	search := retrieval.Service{Store: s.Store, Timeout: 150 * time.Millisecond, CandidateLimit: 40, RRFK: 60}
	out, err := search.ProjectLessons(ctx, p, retrieval.LessonContextQuery{ProjectID: scope.ProjectID, Query: "继续上次任务"})
	if err != nil || len(out.Items) == 0 || !strings.Contains(out.Items[0].Summary, "退出码 0") {
		t.Fatalf("handoff: %+v %v", out, err)
	}
	out, err = search.ProjectLessons(ctx, p, retrieval.LessonContextQuery{ProjectID: scope.ProjectID, Query: "测试失败怎么办", Applicability: map[string]string{"language": "python"}})
	if err != nil || len(out.Items) == 0 || out.Items[0].ID != recovery.ID {
		t.Fatalf("trigger %+v %v", out, err)
	}
	n, err := s.scheduleRecurringSkills(ctx, Job{Scope: scope, actor: p}, 10)
	if err != nil || n != 1 {
		t.Fatalf("skills %d %v", n, err)
	}
	job, err := s.claim(ctx, true)
	if err != nil || job.Type != "propose_skill" {
		t.Fatalf("job %+v %v", job, err)
	}
	if _, err := s.dispatch(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObservation(ctx, p, last.ID); err != nil {
		t.Fatal(err)
	}
	if m := read("auto:recovery:"); m.Status != memory.Stale || m.SuccessCount != 2 {
		t.Fatal(m)
	}
	s.MaintenancePrincipal = p
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE ingest_events SET expires_at=0")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.scheduleMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	remaining, err := s.Store.List(ctx, p, memory.Filter{Scope: scope, Type: "episodic"})
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expired handoff %+v %v", remaining, err)
	}
	if m := read("auto:recovery:"); m.SuccessCount != 2 {
		t.Fatal(m)
	}
}

func TestCorrectionAndPortablePractices(t *testing.T) {
	ctx, s, p, scope := setup(t)
	for i, text := range []string{"本项目统一使用 npm。", "不对，这个项目用 pnpm，不要再用 npm。"} {
		_, err := s.Ingest(ctx, p, EventInput{Scope: scope, ProviderID: "codex", SessionID: fmt.Sprint("s", i), TurnID: "t", ItemID: "prompt", Kind: "user_prompt", Title: "prompt", Summary: text, Reference: "local"})
		if err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope})
	if err != nil || len(items) != 1 || !strings.Contains(items[0].Summary, "pnpm") || items[0].SuccessCount != 1 {
		t.Fatalf("%+v %v", items, err)
	}
	bundle, err := s.ExportPractices(ctx, p, ExportSelection{scope.ProjectID, []string{items[0].ID}})
	if err != nil || bundle.Items[0].Trigger != "dependencies" {
		t.Fatal(bundle, err)
	}
	other, err := s.Store.CreateProject(ctx, p, memory.Project{ID: "other", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	bundle.ProjectID = other.ID
	imported, err := s.ImportPractices(ctx, p, bundle)
	if err != nil || len(imported) != 1 || imported[0].Status != memory.Candidate {
		t.Fatal(imported, err)
	}
	again, err := s.ImportPractices(ctx, p, bundle)
	if err != nil || again[0].ID != imported[0].ID {
		t.Fatal(again, err)
	}
	p.Admin = false
	if _, err := s.ImportPractices(ctx, p, bundle); !errors.Is(err, memory.ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := s.Replay(ctx, p, LearningProject{scope.ProjectID}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatal(err)
	}
}

func TestObserverAuthorizationAndAging(t *testing.T) {
	ctx, s, p, scope := setup(t)
	s.AuthorizeLearning = func(memory.Principal, EventInput) bool { return false }
	for j, pair := range [][2]string{{"user_prompt", "每次提交前跑测试。"}, {"assistant_reply", "完成检查。"}, {"turn_status", "Turn completed."}} {
		_, err := s.Ingest(ctx, p, EventInput{Scope: scope, ProviderID: "codex", SessionID: "s", TurnID: "turn", ItemID: fmt.Sprint("i", j), Kind: pair[0], Title: "prompt", Summary: pair[1], Reference: "local"})
		if err != nil {
			t.Fatal(err)
		}
	}
	drainObserver(t, s, p)
	items, err := s.Store.List(ctx, p, memory.Filter{Scope: scope})
	if err != nil || len(items) != 1 || items[0].Confidence != .4 {
		t.Fatal(items, err)
	}
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE ingest_events SET occurred_at=?", time.Now().Add(-45*24*time.Hour).UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ageLearning(ctx, Job{Scope: scope, actor: p}, 10); err != nil {
		t.Fatal(err)
	}
	m, err := s.Store.Get(ctx, p, items[0].ID)
	if err != nil || m.Confidence != .3 {
		t.Fatal(m, err)
	}
}

func TestPromotionReportAndProjectOverride(t *testing.T) {
	ctx, s, p, scope := setup(t)
	for _, id := range []string{"second", "third"} {
		if _, err := s.Store.CreateProject(ctx, p, memory.Project{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(project, manager string) {
		t.Helper()
		_, err := s.Ingest(ctx, p, EventInput{Scope: memory.Scope{Kind: "project", ProjectID: project}, ProviderID: "codex", SessionID: project, TurnID: "turn", ItemID: "prompt", Kind: "user_prompt", Title: "User prompt", Summary: "本项目统一使用 " + manager + "。", Reference: "local"})
		if err != nil {
			t.Fatal(err)
		}
	}
	send(scope.ProjectID, "pnpm")
	send("second", "pnpm")
	report, err := s.LearningReport(ctx, p, LearningProject{scope.ProjectID})
	if err != nil || len(report.Promotions) != 1 || len(report.Recent) != 1 {
		t.Fatalf("promotion %+v %v", report, err)
	}
	m, err := s.Store.Review(ctx, p, report.Promotions[0], memory.Review{Decision: "promote", Version: report.Recent[0].Version, Reason: "Both projects use this manager", TargetScope: &memory.Scope{Kind: "user"}})
	if err != nil {
		t.Fatal(err)
	}
	search := retrieval.Service{Store: s.Store, Timeout: 150 * time.Millisecond, CandidateLimit: 40, RRFK: 60}
	q := retrieval.LessonContextQuery{ProjectID: "third", Query: "安装依赖 pnpm"}
	out, err := search.ProjectLessons(ctx, p, q)
	if err != nil || len(out.Items) != 1 || out.Items[0].ID != m.ID {
		t.Fatalf("shared %+v %v", out, err)
	}
	send("third", "yarn")
	out, err = search.ProjectLessons(ctx, p, q)
	if err != nil || len(out.Items) != 1 || !strings.Contains(out.Items[0].Summary, "yarn") {
		t.Fatalf("override %+v %v", out, err)
	}
}
