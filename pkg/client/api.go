package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Profile returns the identity, authorized projects, and capabilities of the
// credential used by this client.
func (c *Client) Profile(ctx context.Context) (Profile, error) {
	return request[Profile](ctx, c, http.MethodGet, "/v1/profile", nil)
}

func (c *Client) ListProjects(ctx context.Context, page Page) ([]Project, error) {
	return list[Project](ctx, c, "/v1/projects", page.params())
}

func (c *Client) CreateProject(ctx context.Context, input ProjectInput) (Project, error) {
	return request[Project](ctx, c, http.MethodPost, "/v1/projects", input)
}

func (c *Client) ListCredentials(ctx context.Context, page Page) ([]Credential, error) {
	return list[Credential](ctx, c, "/v1/credentials", page.params())
}

func (c *Client) IssueCredential(ctx context.Context, input CredentialInput) (IssuedCredential, error) {
	return request[IssuedCredential](ctx, c, http.MethodPost, "/v1/credentials", input)
}

func (c *Client) RevokeCredential(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, "/v1/credentials/"+url.PathEscape(id), nil, nil)
}

// ListMemories returns summary records. Use GetMemory for content and evidence.
func (c *Client) ListMemories(ctx context.Context, filter MemoryFilter) ([]Memory, error) {
	params := filter.Page.params()
	for key, value := range map[string]string{
		"kind": filter.Scope.Kind, "user_id": filter.Scope.UserID, "project_id": filter.Scope.ProjectID,
		"runner_id": filter.Scope.RunnerID, "provider_id": filter.Scope.ProviderID, "session_id": filter.Scope.SessionID,
		"type": filter.Type, "status": filter.Status,
	} {
		if value != "" {
			params.Set(key, value)
		}
	}
	return list[Memory](ctx, c, "/v1/memories", params)
}

func (c *Client) GetMemory(ctx context.Context, id string) (Memory, error) {
	return request[Memory](ctx, c, http.MethodGet, "/v1/memories/"+url.PathEscape(id), nil)
}

func (c *Client) SubmitDraft(ctx context.Context, draft Draft) (Memory, error) {
	return request[Memory](ctx, c, http.MethodPost, "/v1/memories", draft)
}

func (c *Client) Review(ctx context.Context, id string, input ReviewInput) (Memory, error) {
	return request[Memory](ctx, c, http.MethodPost, "/v1/memories/"+url.PathEscape(id)+"/review", input)
}

func (c *Client) Search(ctx context.Context, query SearchQuery) (SearchResult, error) {
	return request[SearchResult](ctx, c, http.MethodPost, "/v1/search", query)
}

// Context returns a budgeted set of memory references for the calling agent.
func (c *Client) Context(ctx context.Context, query ContextQuery) (ContextResult, error) {
	return request[ContextResult](ctx, c, http.MethodPost, "/v1/context", query)
}

func (c *Client) ProjectLessons(ctx context.Context, query LessonQuery) (LessonResult, error) {
	return request[LessonResult](ctx, c, http.MethodPost, "/v1/lessons/context", query)
}

func (c *Client) Feedback(ctx context.Context, input FeedbackInput) (Memory, error) {
	return request[Memory](ctx, c, http.MethodPost, "/v1/feedback", input)
}

func (c *Client) IngestEvent(ctx context.Context, input EventInput) (EventResult, error) {
	return request[EventResult](ctx, c, http.MethodPost, "/v1/events", input)
}

func (p Page) params() url.Values {
	params := make(url.Values)
	if p.Limit != 0 {
		params.Set("limit", strconv.Itoa(p.Limit))
	}
	if p.Offset != 0 {
		params.Set("offset", strconv.Itoa(p.Offset))
	}
	return params
}

func list[T any](ctx context.Context, c *Client, path string, params url.Values) ([]T, error) {
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	out, err := request[struct {
		Items []T `json:"items"`
	}](ctx, c, http.MethodGet, path, nil)
	return out.Items, err
}

func request[T any](ctx context.Context, c *Client, method, path string, input any) (T, error) {
	var out T
	err := c.Do(ctx, method, path, input, &out)
	return out, err
}
