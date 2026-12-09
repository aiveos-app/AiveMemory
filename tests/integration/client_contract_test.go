package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aiveos-app/aivememory/pkg/client"
	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

func TestPublicClientContract(t *testing.T) {
	ctx := t.Context()
	s := open(t, nil)
	schemas := publicSchemas(t)
	project := sdkOK(t, s.admin.CreateProject, client.ProjectInput{ID: "contract-project", Name: "Contract project"})
	schemas.validate(t, "Project", project)
	writer := sdkOK(t, s.admin.IssueCredential, client.CredentialInput{
		ProjectID: project.ID, Name: "Writer", Capabilities: []string{"memory:write", "events:write"},
	})
	schemas.validate(t, "IssuedCredential", writer)
	consumer := sdkOK(t, s.admin.IssueCredential, client.CredentialInput{
		ProjectID: project.ID, Name: "Consumer", Capabilities: []string{"memory:read", "projects:read"},
	})
	verifier := sdkOK(t, s.admin.IssueCredential, client.CredentialInput{
		ProjectID: project.ID, Name: "Verifier", Capabilities: []string{"memory:feedback", "memory:verify"},
	})
	credentials := sdkOK(t, s.admin.ListCredentials, client.Page{Limit: 2})
	if len(credentials) != 2 {
		t.Fatalf("expected first page of two credentials, got %d", len(credentials))
	}
	for _, item := range credentials {
		schemas.validate(t, "Credential", item)
	}
	otherPage := sdkOK(t, s.admin.ListCredentials, client.Page{Limit: 2, Offset: 2})
	if len(otherPage) != 1 || slices.ContainsFunc(credentials, func(c client.Credential) bool {
		return c.ID == otherPage[0].ID
	}) {
		t.Fatal("credential pages should be disjoint")
	}
	_, err := s.admin.IssueCredential(ctx, client.CredentialInput{
		ProjectID: project.ID, Name: "Empty", Capabilities: []string{},
	})
	status(t, err, http.StatusBadRequest)

	connect := func(credential client.IssuedCredential) *client.Client {
		t.Helper()
		c, err := client.New(s.server.URL, credential.Token)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	producer, reader := connect(writer), connect(consumer)
	profile, err := reader.Profile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	schemas.validate(t, "Profile", profile)
	if profile.Admin || !profile.ProjectOnly || !slices.Equal(profile.Projects, []string{project.ID}) {
		t.Fatalf("incorrect reader profile: %+v", profile)
	}
	projects := sdkOK(t, reader.ListProjects, client.Page{})
	if len(projects) != 1 || projects[0].ID != project.ID {
		t.Fatalf("incorrect accessible projects: %+v", projects)
	}

	scope := client.Scope{Kind: "project", ProjectID: project.ID}
	draft := client.Draft{
		Scope: scope, Type: "lesson", Title: "Validate the dependency lock file",
		Content:        "Check the tracked dependency lock file before reproducing a build.",
		Evidence:       []client.Evidence{{Kind: "observation", Reference: "example:build-note/01"}},
		IdempotencyKey: "contract-build-note",
	}
	schemas.validate(t, "Draft", draft)
	candidate := sdkOK(t, producer.SubmitDraft, draft)
	schemas.validate(t, "Memory", candidate)
	replay := sdkOK(t, producer.SubmitDraft, draft)
	if candidate.Status != "candidate" || replay.ID != candidate.ID {
		t.Fatalf("incorrect candidate replay: %s, %s", candidate.Status, replay.ID)
	}
	query := client.SearchQuery{Scope: scope, Query: "dependency lock file", Limit: 1}
	if before := sdkOK(t, reader.Search, query); len(before.Hits) != 0 {
		t.Fatal("candidate leaked into retrieval before review")
	}
	reviewed, err := s.admin.Review(ctx, candidate.ID, client.ReviewInput{
		Version: candidate.Version, Decision: "approve", Reason: "Reviewed the tracked build notes",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reviewed.Status != "active" || reviewed.Version <= candidate.Version {
		t.Fatalf("incorrect approved memory: %+v", reviewed)
	}
	result := sdkOK(t, reader.Search, query)
	schemas.validate(t, "SearchResult", result)
	if len(result.Hits) != 1 || result.Hits[0].ID != candidate.ID || !slices.ContainsFunc(result.Hits[0].Evidence, func(e client.Citation) bool {
		return e.Reference == draft.Evidence[0].Reference
	}) {
		t.Fatalf("incorrect search hits: %+v", result)
	}
	budgeted := sdkOK(t, reader.Context, client.ContextQuery{Scope: scope, Query: query.Query})
	schemas.validate(t, "ContextResult", budgeted)
	if !budgeted.ReferenceOnly || len(budgeted.Lessons) != 1 || budgeted.Lessons[0].ID != candidate.ID {
		t.Fatalf("incorrect context: %+v", budgeted)
	}
	lessons := sdkOK(t, reader.ProjectLessons, client.LessonQuery{ProjectID: project.ID, Query: query.Query})
	if len(lessons.Items) != 1 || lessons.Items[0].ID != candidate.ID {
		t.Fatalf("incorrect project lessons: %+v", lessons)
	}
	schemas.validate(t, "LessonReference", lessons.Items[0])
	filtered := sdkOK(t, reader.ListMemories, client.MemoryFilter{Page: client.Page{Limit: 1}, Scope: scope, Status: "active"})
	if len(filtered) != 1 || filtered[0].Content != "" {
		t.Fatalf("incorrect memory summaries: %+v", filtered)
	}
	detail := sdkOK(t, reader.GetMemory, candidate.ID)
	if detail.Content != draft.Content || !slices.ContainsFunc(detail.Evidence, func(e client.Evidence) bool {
		return e.Reference == draft.Evidence[0].Reference
	}) {
		t.Fatalf("incorrect memory detail: %+v", detail)
	}
	_, err = s.other.GetMemory(ctx, candidate.ID)
	status(t, err, http.StatusNotFound)
	_, err = reader.Search(ctx, client.SearchQuery{Scope: client.Scope{Kind: "user"}, Query: query.Query})
	status(t, err, http.StatusNotFound)

	feedback := sdkOK(t, connect(verifier).Feedback, client.FeedbackInput{
		MemoryID: candidate.ID, Version: reviewed.Version, Outcome: "success",
		Evidence: client.Evidence{Kind: "test_result", Reference: "example:build-check/02"},
	})
	if feedback.SuccessCount != 1 {
		t.Fatalf("incorrect verified feedback: %+v", feedback)
	}
	eventInput := client.EventInput{
		Scope: scope, Key: "contract-source-event", ProviderID: "external", SessionID: "session-1",
		TurnID: "turn-1", ItemID: "item-1", Kind: "correction", Title: draft.Title, Summary: draft.Content,
		Reference: "example:source-session/01",
	}
	schemas.validate(t, "EventInput", eventInput)
	event := sdkOK(t, producer.IngestEvent, eventInput)
	schemas.validate(t, "Event", event)
	if repeated := sdkOK(t, producer.IngestEvent, eventInput); repeated.ID != event.ID {
		t.Fatal("event replay created a new ID")
	}
	if err := s.admin.RevokeCredential(ctx, consumer.ID); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Profile(ctx)
	status(t, err, http.StatusUnauthorized)
}

func sdkOK[I, O any](t *testing.T, call func(context.Context, I) (O, error), in I) O {
	t.Helper()
	out, err := call(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type schemaSet map[string]*jsonschema.Resolved

func publicSchemas(t *testing.T) schemaSet {
	t.Helper()
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		OpenAPI    string `yaml:"openapi"`
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(document.OpenAPI, "3.1.") {
		t.Fatalf("expected OpenAPI 3.1, found %q", document.OpenAPI)
	}
	// Resolve component references in the JSON Schema namespace while
	// validating HTTP request and response data with the same definition.
	definitions, err := json.Marshal(document.Components.Schemas)
	if err != nil {
		t.Fatal(err)
	}
	var defs map[string]*jsonschema.Schema
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(definitions), "#/components/schemas/", "#/$defs/")), &defs); err != nil {
		t.Fatal(err)
	}
	schemas := make(schemaSet, len(defs))
	for name := range defs {
		schema := jsonschema.Schema{Defs: defs, Ref: "#/$defs/" + name}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("invalid schema %s: %v", name, err)
		}
		schemas[name] = resolved
	}
	return schemas
}

func (s schemaSet) validate(t *testing.T, name string, value any) {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var wire any
	if err := json.Unmarshal(payload, &wire); err != nil {
		t.Fatal(err)
	}
	schema := s[name]
	if schema == nil {
		t.Fatalf("unknown OpenAPI schema %s", name)
	}
	if err := schema.Validate(wire); err != nil {
		t.Fatalf("HTTP payload failed %s schema validation: %v", name, err)
	}
}
