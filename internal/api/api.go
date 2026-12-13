// Package api exposes the runtime over authenticated HTTP and MCP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type API struct {
	Store     *store.Store
	Engine    *engine.Service
	Retrieval *retrieval.Service
	Auth      *Auth
	Logger    *slog.Logger
	MaxBody   int64
}

type responseList[T any] struct {
	Items []T `json:"items"`
}

func listOf[T any](items []T) responseList[T] {
	if items == nil {
		items = []T{}
	}
	return responseList[T]{items}
}

type responsePage[T any] struct {
	responseList[T]
	Total int `json:"total"`
}

func pageOf[T any](items []T, total int) responsePage[T] {
	return responsePage[T]{responseList: listOf(items), Total: total}
}

func (a *API) Handler() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.Use(func(c *gin.Context) {
		id := store.NewID()
		c.Set("request_id", id)
		c.Header("X-Request-ID", id)
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		defer func() {
			if recover() != nil {
				a.Logger.Error("request panic", "request_id", id)
				fail(c, fmt.Errorf("internal panic"))
			}
		}()
		c.Next()
	})
	router.NoRoute(func(c *gin.Context) { fail(c, memory.ErrNotFound) })
	router.NoMethod(func(c *gin.Context) { writeError(c, 405, "method_not_allowed", "method not allowed") })
	router.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	protected := router.Group("/")
	protected.Use(func(c *gin.Context) {
		p, err := a.Auth.Authenticate(c.Request.Context(), c.GetHeader("Authorization"), a.Store)
		if err != nil {
			fail(c, err)
			return
		}
		if p.ID == "" {
			c.Header("WWW-Authenticate", `Bearer realm="AiveMemory"`)
			writeError(c, 401, "unauthorized", "valid bearer token required")
			return
		}
		c.Set("principal", p)
		if c.Request.ContentLength > a.MaxBody {
			writeError(c, 413, "body_too_large", "request body exceeds limit")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, a.MaxBody)
		c.Next()
	})
	servers := make(map[string]*mcp.Server, len(a.Auth.credentials))
	for _, entry := range a.Auth.credentials {
		if !entry.p.Admin {
			servers[entry.p.ID] = mcpServer(a.mcpTools(agentPrincipal(entry.p)))
		}
	}
	protocol := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p := r.Context().Value(principalKey{}).(memory.Principal)
		if p.ProjectOnly {
			return mcpServer(a.mcpTools(agentPrincipal(p)))
		}
		return servers[p.ID]
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	protected.Match([]string{http.MethodGet, http.MethodPost, http.MethodDelete}, "/mcp", func(c *gin.Context) {
		p := principal(c)
		if p.Admin {
			fail(c, memory.ErrForbidden)
			return
		}
		if !localOrigin(c.GetHeader("Origin")) {
			fail(c, memory.ErrForbidden)
			return
		}
		r := c.Request.WithContext(context.WithValue(c.Request.Context(), principalKey{}, p))
		protocol.ServeHTTP(c.Writer, r)
	})
	v1 := protected.Group("/v1")
	v1.GET("/profile", func(c *gin.Context) { c.JSON(200, principal(c)) })
	v1.GET("/status", a.status)
	v1.POST("/events", a.ingest)
	v1.GET("/observations", a.listObservations)
	v1.POST("/learning/replay", bind(a.Engine.Replay, 202))
	v1.POST("/learning/clusters", bind(a.Engine.Clusters, 200))
	v1.POST("/learning/report", bind(a.Engine.LearningReport, 200))
	v1.POST("/learning/export", bind(a.Engine.ExportPractices, 200))
	v1.POST("/learning/import", bind(a.Engine.ImportPractices, 201))
	v1.DELETE("/observations/:id", func(c *gin.Context) {
		if err := a.Engine.DeleteObservation(c.Request.Context(), principal(c), c.Param("id")); err != nil {
			fail(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	v1.POST("/memories", bind(a.Store.Create, 201))
	v1.GET("/memories", func(c *gin.Context) {
		f, err := filterQuery(c)
		if err != nil {
			fail(c, err)
			return
		}
		items, total, err := a.Store.ListWithTotal(c.Request.Context(), principal(c), f)
		for i := range items {
			items[i].Content = ""
			items[i].Evidence = nil
			items[i].Relations = nil
		}
		send(c, 200, pageOf(items, total), err)
	})
	v1.GET("/memories/:id", func(c *gin.Context) {
		m, e := a.Store.Get(c.Request.Context(), principal(c), c.Param("id"))
		send(c, 200, m, e)
	})
	v1.PATCH("/memories/:id", bindID(a.Store.Update, 200))
	v1.POST("/memories/:id/review", bindID(a.Store.Review, 200))
	v1.DELETE("/memories/:id", func(c *gin.Context) {
		version, err := strconv.ParseInt(c.Query("version"), 10, 64)
		if err != nil || version < 1 {
			fail(c, memory.ErrInvalid)
			return
		}
		if err := a.Store.Delete(c.Request.Context(), principal(c), c.Param("id"), version); err != nil {
			fail(c, err)
			return
		}
		c.Status(204)
	})
	v1.GET("/memories/:id/revisions", func(c *gin.Context) {
		limit, offset, ok := pagination(c, 10, 20)
		if !ok {
			return
		}
		rows, err := a.Store.Revisions(c.Request.Context(), principal(c), c.Param("id"), limit, offset)
		send(c, 200, listOf(rows), err)
	})
	v1.POST("/search", bind(a.Retrieval.Search, 200))
	v1.POST("/context", bind(a.Retrieval.BuildContext, 200))
	v1.POST("/lessons/context", bind(a.Retrieval.ProjectLessons, 200))
	v1.POST("/feedback", bind(a.Store.Feedback, 200))
	v1.POST("/jobs", bind(a.Engine.Enqueue, 202))
	v1.GET("/jobs", func(c *gin.Context) {
		limit, offset, ok := pagination(c, 30, 100)
		if !ok {
			return
		}
		items, total, err := a.Engine.ListJobsWithTotal(c.Request.Context(), principal(c), scopeQuery(c), limit, offset)
		send(c, 200, pageOf(items, total), err)
	})
	v1.GET("/jobs/:id", func(c *gin.Context) {
		job, err := a.Engine.GetJob(c.Request.Context(), principal(c), c.Param("id"))
		send(c, 200, job, err)
	})
	v1.POST("/jobs/:id/cancel", func(c *gin.Context) {
		job, err := a.Engine.CancelJob(c.Request.Context(), principal(c), c.Param("id"))
		send(c, 200, job, err)
	})
	v1.GET("/skills", func(c *gin.Context) {
		f, err := filterQuery(c)
		if err != nil {
			fail(c, err)
			return
		}
		items, total, err := a.Engine.ListSkillsWithTotal(c.Request.Context(), principal(c), f.Scope, f.Limit, f.Offset)
		send(c, 200, pageOf(items, total), err)
	})
	v1.POST("/skills/candidates", bind(a.Engine.ProposeSkill, 201))
	v1.GET("/skills/:id", func(c *gin.Context) {
		skill, err := a.Engine.GetSkill(c.Request.Context(), principal(c), c.Param("id"))
		send(c, 200, skill, err)
	})
	v1.GET("/skills/:id/versions/:version", func(c *gin.Context) {
		version, ok := pathVersion(c)
		if !ok {
			return
		}
		v, err := a.Engine.GetSkillVersion(c.Request.Context(), principal(c), c.Param("id"), version)
		send(c, 200, v, err)
	})
	v1.POST("/skills/:id/versions/:version/evaluation", bindVersion(a.Engine.EvaluateSkill, 200))
	v1.POST("/skills/:id/versions/:version/review", bindVersion(a.Engine.ReviewSkill, 200))
	v1.POST("/skills/:id/capability", bindID(a.Engine.ExportCapability, 200))
	v1.POST("/skills/:id/publish", bindID(a.Engine.PublishSkill, 200))
	v1.POST("/skills/:id/rollback", bindID(a.Engine.RollbackSkill, 200))
	v1.GET("/projects", paged(a.Store.Projects))
	v1.POST("/projects", bind(a.Store.CreateProject, 201))
	v1.GET("/credentials", paged(a.Store.Credentials))
	v1.POST("/credentials", a.issueCredential)
	v1.DELETE("/credentials/:id", a.revokeCredential)
	v1.GET("/project-bindings", func(c *gin.Context) {
		limit, offset, ok := pagination(c, 30, 100)
		if !ok {
			return
		}
		items, err := a.Store.Bindings(c.Request.Context(), principal(c), c.Query("runner_id"), c.Query("provider_id"), c.Query("cwd"), limit, offset)
		send(c, 200, listOf(items), err)
	})
	v1.POST("/project-bindings", bind(a.Store.PutBinding, 201))
	v1.POST("/project-directories/discover", bind(a.Store.DiscoverDirectory, 200))
	v1.GET("/project-directories", func(c *gin.Context) {
		limit, offset, ok := pagination(c, 30, 100)
		if !ok {
			return
		}
		items, err := a.Store.Directories(c.Request.Context(), principal(c), c.Query("runner_id"), limit, offset)
		send(c, 200, listOf(items), err)
	})
	v1.PATCH("/project-directories/:id", bindID(a.Store.SetDirectoryPreference, 200))
	v1.GET("/audit", paged(a.Store.Audit))
	v1.POST("/backup", func(c *gin.Context) {
		p := principal(c)
		if !p.Admin {
			fail(c, memory.ErrForbidden)
			return
		}
		job, err := a.Engine.Enqueue(c.Request.Context(), p, engine.JobInput{Type: "backup", Scope: memory.Scope{Kind: "user"}, Key: c.GetHeader("Idempotency-Key")})
		send(c, 202, job, err)
	})
	return router
}

type principalKey struct{}

func principal(c *gin.Context) memory.Principal { return c.MustGet("principal").(memory.Principal) }

func localOrigin(value string) bool {
	if value == "" {
		return true
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
}

func (a *API) ingest(c *gin.Context) {
	input, ok := decode[engine.EventInput](c)
	if !ok {
		return
	}
	p := principal(c)
	if p.Admin {
		p.RunnerID = c.GetHeader("X-AiveMemory-Runner")
		p.ProviderID = c.GetHeader("X-AiveMemory-Provider")
		p.SessionID = c.GetHeader("X-AiveMemory-Session")
		if !memory.ValidID(p.RunnerID) || !memory.ValidID(p.ProviderID) || !memory.ValidID(p.SessionID) {
			fail(c, memory.ErrForbidden)
			return
		}
	}
	out, err := a.Engine.Ingest(c.Request.Context(), p, input)
	send(c, 202, out, err)
}

func (a *API) listObservations(c *gin.Context) {
	limit, offset, ok := pagination(c, 30, 100)
	if !ok {
		return
	}
	items, total, err := a.Engine.ListObservationsWithTotal(c.Request.Context(), principal(c), engine.ObservationFilter{
		ProjectID: c.Query("project_id"), RunnerID: c.Query("runner_id"), SessionID: c.Query("session_id"),
		Kind: c.Query("kind"), Query: c.Query("query"), Limit: limit, Offset: offset,
	})
	if err != nil {
		fail(c, err)
		return
	}
	out := struct {
		responsePage[engine.Observation]
		HasMore    bool `json:"has_more"`
		NextOffset int  `json:"next_offset,omitempty"`
	}{responsePage: pageOf(items, total)}
	if offset+len(items) < total {
		out.HasMore = true
		out.NextOffset = offset + len(items)
	}
	c.JSON(http.StatusOK, out)
}

func (a *API) status(c *gin.Context) {
	p := principal(c)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if err := a.Store.Reader().PingContext(ctx); err != nil {
		fail(c, memory.ErrUnavailable)
		return
	}
	result := gin.H{
		"status": "ready", "database": "ok", "automatic_capture": true, "observations": true,
		"automatic_learning": a.Engine.LearningEnabled,
	}
	if !p.Admin {
		c.JSON(200, result)
		return
	}
	embedding := "disabled"
	if a.Retrieval.Embedding != nil {
		embedding = "index_not_ready"
		fingerprint, err := a.Store.UserEmbedding(ctx, p)
		if err == nil && fingerprint == a.Retrieval.Embedding.Fingerprint() {
			embedding = "ready"
		}
	}
	llm := "disabled"
	if a.Engine.Model != nil {
		llm = "configured"
	}
	counts := map[string]int{}
	rows, err := a.Store.Reader().QueryContext(ctx, "SELECT status,count(*) FROM jobs WHERE owner_id=? GROUP BY status", p.UserID)
	if err != nil {
		fail(c, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			fail(c, err)
			return
		}
		counts[key] = n
	}
	if err := rows.Err(); err != nil {
		fail(c, err)
		return
	}
	learning, err := a.Engine.LearningHealth(ctx, p)
	if err != nil {
		fail(c, err)
		return
	}
	result["embedding"], result["llm"], result["jobs"] = embedding, llm, counts
	result["learning"] = learning
	result["learning_enabled"] = a.Engine.LearningEnabled
	result["maintenance_enabled"] = a.Engine.MaintenanceInterval > 0
	c.JSON(200, result)
}

func decode[T any](c *gin.Context) (T, bool) {
	var input T
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(c, 413, "body_too_large", "request body exceeds limit")
		} else {
			fail(c, fmt.Errorf("%w: malformed JSON body", memory.ErrInvalid))
		}
		return input, false
	}
	if decoder.Decode(new(any)) != io.EOF {
		fail(c, fmt.Errorf("%w: expected one JSON object", memory.ErrInvalid))
		return input, false
	}
	return input, true
}

func bind[I, O any](fn func(context.Context, memory.Principal, I) (O, error), status int) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := decode[I](c)
		if !ok {
			return
		}
		out, err := fn(c.Request.Context(), principal(c), input)
		send(c, status, out, err)
	}
}

func bindID[I, O any](fn func(context.Context, memory.Principal, string, I) (O, error), status int) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := decode[I](c)
		if !ok {
			return
		}
		out, err := fn(c.Request.Context(), principal(c), c.Param("id"), input)
		send(c, status, out, err)
	}
}

func bindVersion[I, O any](fn func(context.Context, memory.Principal, string, int, I) (O, error), status int) gin.HandlerFunc {
	return func(c *gin.Context) {
		version, ok := pathVersion(c)
		if !ok {
			return
		}
		input, ok := decode[I](c)
		if !ok {
			return
		}
		out, err := fn(c.Request.Context(), principal(c), c.Param("id"), version, input)
		send(c, status, out, err)
	}
}

func pathVersion(c *gin.Context) (int, bool) {
	v, err := strconv.Atoi(c.Param("version"))
	if err != nil || v < 1 {
		fail(c, memory.ErrInvalid)
		return 0, false
	}
	return v, true
}

func paged[T any](lookup func(context.Context, memory.Principal, int, int) ([]T, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit, offset, ok := pagination(c, 30, 100)
		if !ok {
			return
		}
		items, err := lookup(c.Request.Context(), principal(c), limit, offset)
		send(c, 200, listOf(items), err)
	}
}

func pagination(c *gin.Context, fallback, maxLimit int) (limit, offset int, ok bool) {
	var first, second error
	limit, first = strconv.Atoi(c.DefaultQuery("limit", strconv.Itoa(fallback)))
	offset, second = strconv.Atoi(c.DefaultQuery("offset", "0"))
	if first != nil || second != nil || limit < 1 || limit > maxLimit || offset < 0 || offset > 10000000 {
		fail(c, fmt.Errorf("%w: invalid pagination", memory.ErrInvalid))
		return 0, 0, false
	}
	return limit, offset, true
}

func filterQuery(c *gin.Context) (memory.Filter, error) {
	limit, offset, ok := pagination(c, 30, 100)
	if !ok {
		return memory.Filter{}, memory.ErrInvalid
	}
	return memory.Filter{
		Scope: scopeQuery(c),
		Type:  c.Query("type"), Status: c.Query("status"), Limit: limit, Offset: offset,
	}, nil
}

func scopeQuery(c *gin.Context) memory.Scope {
	return memory.Scope{
		Kind: c.Query("kind"), UserID: c.Query("user_id"), ProjectID: c.Query("project_id"),
		RunnerID: c.Query("runner_id"), ProviderID: c.Query("provider_id"), SessionID: c.Query("session_id"),
	}
}

func send(c *gin.Context, status int, output any, err error) {
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(status, output)
}

func errorDetails(err error) (int, string, string) {
	switch {
	case errors.Is(err, memory.ErrInvalid):
		return 400, "invalid_request", err.Error()
	case errors.Is(err, memory.ErrForbidden), errors.Is(err, memory.ErrNotFound):
		return 404, "not_found", "authorized resource not found"
	case errors.Is(err, memory.ErrConflict):
		return 409, "conflict", err.Error()
	case errors.Is(err, memory.ErrUnavailable):
		return 503, "unavailable", err.Error()
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return 504, "timeout", "request timed out"
	default:
		return 500, "internal_error", "internal runtime error"
	}
}

func fail(c *gin.Context, err error) {
	if c.Writer.Written() {
		return
	}
	status, code, message := errorDetails(err)
	writeError(c, status, code, message)
}

func writeError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "request_id": c.GetString("request_id")})
}
