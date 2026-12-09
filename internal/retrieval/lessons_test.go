package retrieval

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

func TestProjectLessonsMatchesApplicableReusableKnowledgeAndKeepsOwnerBoundary(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	owner := memory.Principal{ID: "owner", UserID: "owner-a", Admin: true}
	otherOwner := memory.Principal{ID: "owner", UserID: "owner-b", Admin: true}
	p := memory.Principal{ID: "project-token", UserID: owner.UserID, ProjectOnly: true, Projects: []string{"target"},
		Capabilities: []string{"memory:read"}}
	project := memory.Scope{Kind: "project", ProjectID: "target"}
	user := memory.Scope{Kind: "user"}
	if _, err := db.CreateProject(ctx, owner, memory.Project{ID: "target", Name: "Target"}); err != nil {
		t.Fatal(err)
	}
	seed := func(principal memory.Principal, scope memory.Scope, kind, title, topic string, applicability map[string]string) memory.Memory {
		t.Helper()
		m, err := db.Create(ctx, principal, memory.Draft{
			Scope: scope, Type: kind, TopicKey: topic, Title: title, Summary: title, Content: title, Activate: true,
			Applicability: applicability, Evidence: []memory.Evidence{{Kind: "observed_result", Reference: "verification:lesson"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	conditions := map[string]string{"language": "go"}
	local := seed(owner, project, "lesson", "Use the project cache for compilation", "cache", nil)
	seed(owner, user, "lesson", "Use a default cache for compilation", "cache", conditions)
	reusable := seed(owner, user, "lesson", "Use a stable suffix in compilation logs", "logs", conditions)
	seed(owner, user, "lesson", "Use an unscoped compilation log", "unscoped", nil)
	seed(otherOwner, user, "lesson", "Use another owner's compilation setup", "foreign", conditions)
	pref := seed(owner, user, "preference", "Reply in Chinese", "language", nil)
	getIDs := func(p memory.Principal, labels map[string]string) []string {
		t.Helper()
		service := Service{Store: db, TopK: 10, CandidateLimit: 30, RRFK: 60, Timeout: time.Second}
		out, err := service.ProjectLessons(ctx, p, LessonContextQuery{ProjectID: "target", Query: "compilation cache logs", Applicability: labels})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range out.Items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	if got := getIDs(owner, conditions); !slices.Equal(got, []string{local.ID, pref.ID, reusable.ID}) {
		t.Fatalf("unexpected applicable references: %v", got)
	}
	if got := getIDs(owner, map[string]string{"language": "typescript"}); !slices.Equal(got, []string{local.ID, pref.ID}) {
		t.Fatalf("mismatched applicability returned shared lessons: %v", got)
	}
	if got := getIDs(p, conditions); !slices.Equal(got, []string{local.ID}) {
		t.Fatalf("project-only principal received personal or shared knowledge: %v", got)
	}
	service := Service{Store: db}
	if _, err := service.ProjectLessons(ctx, p, LessonContextQuery{ProjectID: "foreign", Query: "compilation"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("foreign project lookup returned %v", err)
	}
}
