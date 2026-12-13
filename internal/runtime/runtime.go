// Package runtime wires together local services and hosted transports.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aiveos-app/aivememory/internal/api"
	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/model"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/store"
)

type Runtime struct {
	Config    config.Config
	Store     *store.Store
	Engine    *engine.Service
	Retrieval *retrieval.Service
	API       *api.API
	logger    *slog.Logger
}

func Open(c config.Config, logger *slog.Logger) (*Runtime, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	auth, err := api.NewAuth(c)
	if err != nil {
		return nil, err
	}
	embedding, err := model.New(c.Embedding)
	if err != nil {
		return nil, fmt.Errorf("embedding: %w", err)
	}
	llm, err := model.New(c.LLM)
	if err != nil {
		return nil, fmt.Errorf("llm: %w", err)
	}
	rerank, err := model.New(c.Rerank)
	if err != nil {
		return nil, fmt.Errorf("rerank: %w", err)
	}
	db, err := store.Open(c.DBPath(), store.Options{WAL: c.Database.WAL, BusyTimeoutMS: c.Database.BusyTimeoutMS})
	if err != nil {
		return nil, err
	}
	r := &Runtime{Config: c, Store: db, logger: logger}
	r.Retrieval = &retrieval.Service{
		Store: db, Index: db, TopK: c.Retrieval.TopK, CandidateLimit: c.Retrieval.CandidateLimit,
		RRFK: c.Retrieval.RRFK, ContextBudget: c.Retrieval.ContextTokenBudget, VectorScanLimit: c.Retrieval.VectorScanLimit,
		Timeout: time.Duration(c.Retrieval.QueryTimeoutMS) * time.Millisecond,
	}
	r.Engine = &engine.Service{
		Store: db, Workers: c.Jobs.Workers, QueueLimit: c.Jobs.QueueLimit, MaxInputTokens: c.Learning.MaxInputTokens,
		MaxMemories: c.Maintenance.MaxMemoriesPerRun, LearningEnabled: c.Learning.Enabled, SkillGeneration: c.Skills.CandidateGeneration,
		OnError:              func(error) { logger.Warn("background operation failed") },
		AuthorizeLearning:    auth.AllowsLearning,
		Callbacks:            map[string]engine.Handler{"embed": r.embed, "reindex": r.reindex, "backup": r.backup},
		MaintenancePrincipal: memory.Principal{ID: "maintenance", UserID: c.Auth.UserID, Admin: true},
	}
	if c.Maintenance.Enabled {
		r.Engine.MaintenanceInterval = time.Duration(c.Maintenance.IntervalHours) * time.Hour
	}
	if embedding != nil {
		r.Retrieval.Embedding = embedding
		r.Engine.Embedder = embedding
	}
	if llm != nil {
		r.Engine.Model = llm
	}
	if rerank != nil {
		r.Retrieval.Reranker = rerank
	}
	r.API = &api.API{Store: db, Engine: r.Engine, Retrieval: r.Retrieval, Auth: auth, Logger: logger, MaxBody: c.Server.MaxRequestBytes}
	return r, nil
}

func (r *Runtime) Serve(ctx context.Context) error {
	network := "tcp"
	if host, _, _ := net.SplitHostPort(r.Config.Server.Listen); host == "0.0.0.0" {
		network = "tcp4"
	}
	listener, err := net.Listen(network, r.Config.Server.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := &http.Server{
		Handler: r.API.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 35 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Go(func() { errs <- r.Engine.Run(ctx) })
	if r.Retrieval.Embedding != nil {
		wg.Go(func() { r.scheduleEmbeddings(ctx) })
	}
	wg.Go(func() { errs <- server.Serve(listener) })
	r.logger.Info("AiveMemory listening", "address", listener.Addr().String())
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	if shutdownErr := server.Shutdown(shutdown); shutdownErr != nil {
		_ = server.Close()
	}
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

type embedEntry struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

func (r *Runtime) scheduleEmbeddings(ctx context.Context) {
	timer := time.NewTicker(20 * time.Second)
	defer timer.Stop()
	for {
		r.queueEmbeddings(ctx)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (r *Runtime) queueEmbeddings(ctx context.Context) {
	p := memory.Principal{ID: "embedding-indexer", UserID: r.Config.Auth.UserID, Admin: true}
	model := r.Retrieval.Embedding
	fingerprint, err := r.Store.UserEmbedding(ctx, p)
	if err != nil || fingerprint != model.Fingerprint() {
		return
	}
	rows, err := r.Store.MissingEmbeddings(ctx, p, fingerprint, model.BatchSize())
	if err != nil || len(rows) == 0 {
		return
	}
	entries := make([]embedEntry, len(rows))
	for i, row := range rows {
		entries[i] = embedEntry{row.ID, row.Version}
	}
	params, _ := json.Marshal(entries)
	// Lease retries cover transient errors. A new time slot also lets a failed
	// batch be retried after an extended provider outage.
	key := fmt.Sprintf("%d", time.Now().Unix()/60)
	_, _ = r.Engine.Enqueue(ctx, p, engine.JobInput{Type: "embed", Scope: memory.Scope{Kind: "user"}, Key: key, Params: params})
}

func (r *Runtime) embed(ctx context.Context, p memory.Principal, job engine.Job) (any, error) {
	model := r.Retrieval.Embedding
	if model == nil {
		return nil, fmt.Errorf("%w: embedding disabled", memory.ErrUnavailable)
	}
	var entries []embedEntry
	if err := json.Unmarshal(job.Params, &entries); err != nil || len(entries) == 0 || len(entries) > model.BatchSize() {
		return nil, memory.ErrInvalid
	}
	rows := make([]memory.Memory, 0, len(entries))
	for _, entry := range entries {
		m, err := r.Store.Get(ctx, p, entry.ID)
		if errors.Is(err, memory.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if m.Status == memory.Active && m.Version == entry.Version {
			rows = append(rows, m)
		}
	}
	n, err := r.indexBatch(ctx, rows)
	return map[string]int{"indexed": n}, err
}

func (r *Runtime) indexBatch(ctx context.Context, rows []memory.Memory) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	embedder := r.Retrieval.Embedding
	texts := make([]string, len(rows))
	for i, m := range rows {
		texts[i] = m.Title + "\n" + m.Summary + "\n" + m.Content
	}
	vectors, err := embedder.Embed(ctx, texts, false)
	if err != nil {
		return 0, err
	}
	written := 0
	for i, m := range rows {
		err := r.Store.PutEmbedding(ctx, m.ID, m.Version, embedder.Fingerprint(), vectors[i])
		if errors.Is(err, memory.ErrConflict) || errors.Is(err, memory.ErrNotFound) {
			continue
		}
		if err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

func (r *Runtime) reindex(ctx context.Context, p memory.Principal, _ engine.Job) (any, error) {
	embedder := r.Retrieval.Embedding
	if embedder == nil {
		return nil, fmt.Errorf("%w: embedding disabled", memory.ErrUnavailable)
	}
	fingerprint := embedder.Fingerprint()
	indexed := 0
	for {
		rows, err := r.Store.MissingEmbeddings(ctx, p, fingerprint, embedder.BatchSize())
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			err = r.Store.ActivateUserEmbedding(ctx, p, fingerprint)
			if errors.Is(err, memory.ErrConflict) {
				continue
			}
			return map[string]any{"indexed": indexed, "fingerprint": fingerprint}, err
		}
		n, err := r.indexBatch(ctx, rows)
		if err != nil {
			return nil, err
		}
		indexed += n
	}
}

func (r *Runtime) backup(ctx context.Context, p memory.Principal, job engine.Job) (any, error) {
	if !p.Admin {
		return nil, memory.ErrForbidden
	}
	dir := filepath.Join(r.Config.Server.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "memory-"+job.ID+".db")
	info, err := r.Store.BackupForUser(ctx, p, path)
	if err != nil {
		return nil, err
	}
	info.Path = filepath.Base(info.Path)
	return info, nil
}
