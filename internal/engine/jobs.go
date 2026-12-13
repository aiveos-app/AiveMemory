package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

const (
	maxAttempts = 5
	taskTimeout = 3 * time.Minute
	leaseTime   = taskTimeout + 30*time.Second
)

func digest(v any) string {
	data, _ := json.Marshal(v)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func scopeFor(p memory.Principal, scope memory.Scope) (memory.Scope, error) {
	return p.Resolve(scope)
}

func (s *Service) Enqueue(ctx context.Context, p memory.Principal, in JobInput) (Job, error) {
	scope, err := scopeFor(p, in.Scope)
	if err != nil {
		return Job{}, err
	}
	in.Scope = scope
	switch in.Type {
	case "reflect":
		if !(p.Can("learning:reflect") || p.Can("jobs:write")) {
			return Job{}, memory.ErrForbidden
		}
		if !s.LearningEnabled || s.Model == nil {
			return Job{}, fmt.Errorf("%w: reflection model is disabled", memory.ErrUnavailable)
		}
	case "propose_skill":
		if !p.Can("skills:propose") {
			return Job{}, memory.ErrForbidden
		}
		if !s.SkillGeneration {
			return Job{}, fmt.Errorf("%w: skill candidates are disabled", memory.ErrUnavailable)
		}
	case "consolidate", "mark_stale", "embed", "reindex", "backup":
		if !p.Can("jobs:write") {
			return Job{}, memory.ErrForbidden
		}
	default:
		return Job{}, fmt.Errorf("%w: unknown job type", memory.ErrInvalid)
	}
	var job Job
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		var txErr error
		job, txErr = s.enqueueTx(ctx, tx, p, in, "")
		return txErr
	})
	return job, err
}

func (s *Service) enqueueTx(ctx context.Context, tx *sql.Tx, p memory.Principal, in JobInput, eventID string) (Job, error) {
	if len(in.Key) > 200 || len(in.Params) > 128*1024 {
		return Job{}, fmt.Errorf("%w: job input exceeds limit", memory.ErrInvalid)
	}
	if len(in.Params) == 0 {
		in.Params = json.RawMessage("{}")
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(in.Params, &params); err != nil || params == nil {
		return Job{}, fmt.Errorf("%w: job params must be a JSON object", memory.ErrInvalid)
	}
	normalized, _ := json.Marshal(params)
	in.Params = normalized
	if in.Key == "" {
		in.Key = store.NewID()
	}
	scopeJSON, _ := json.Marshal(in.Scope)
	principalJSON, _ := json.Marshal(p)
	requestDigest := digest(in)
	var existingID, existingDigest string
	err := tx.QueryRowContext(ctx, "SELECT id,request_digest FROM jobs WHERE owner_id=? AND actor_id=? AND type=? AND job_key=?",
		p.UserID, p.ID, in.Type, in.Key).Scan(&existingID, &existingDigest)
	if err == nil {
		if existingDigest != requestDigest {
			return Job{}, fmt.Errorf("%w: job key already used for different parameters", memory.ErrConflict)
		}
		return loadJob(ctx, tx, existingID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Job{}, err
	}

	available, err := s.availableJobSlots(ctx, tx)
	if err != nil {
		return Job{}, err
	}
	if available <= 0 {
		return Job{}, fmt.Errorf("%w: job queue is full", memory.ErrUnavailable)
	}
	now := store.Now().UnixMilli()
	id := store.NewID()
	_, err = tx.ExecContext(ctx, "INSERT INTO jobs(id,owner_id,actor_id,type,scope,principal,job_key,request_digest,event_id,params,status,next_run_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,NULLIF(?,''),?,'queued',?,?,?)",
		id, p.UserID, p.ID, in.Type, string(scopeJSON), string(principalJSON), in.Key, requestDigest, eventID, string(in.Params), now, now, now)
	if err != nil {
		return Job{}, err
	}
	if err := store.AuditTx(ctx, tx, p, "job.enqueue", id); err != nil {
		return Job{}, err
	}
	return loadJob(ctx, tx, id)
}

func (s *Service) availableJobSlots(ctx context.Context, tx *sql.Tx) (int, error) {
	maxQueued := s.QueueLimit
	if maxQueued <= 0 {
		maxQueued = 1000
	}
	var queued int
	err := tx.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE status IN ('queued','retry','running')").Scan(&queued)
	return maxQueued - queued, err
}

type rowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type rowScanner interface {
	Scan(...any) error
}

const jobColumns = "id,type,status,scope,params,result,error,attempt,next_run_at,created_at,updated_at,principal,lease_token,COALESCE(event_id,'')"

func scanJob(row rowScanner) (Job, error) {
	var job Job
	var scopeJSON, principalJSON, params, result string
	var next, created, updated int64
	err := row.Scan(&job.ID, &job.Type, &job.Status, &scopeJSON, &params, &result, &job.Error, &job.Attempt,
		&next, &created, &updated, &principalJSON, &job.lease, &job.eventID)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, memory.ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	if err := json.Unmarshal([]byte(scopeJSON), &job.Scope); err != nil {
		return Job{}, err
	}
	if err := json.Unmarshal([]byte(principalJSON), &job.actor); err != nil {
		return Job{}, err
	}
	job.Params = json.RawMessage(params)
	job.Result = json.RawMessage(result)
	job.NextRunAt = time.UnixMilli(next).UTC()
	job.CreatedAt = time.UnixMilli(created).UTC()
	job.UpdatedAt = time.UnixMilli(updated).UTC()
	return job, nil
}

func loadJob(ctx context.Context, q rowQuery, id string) (Job, error) {
	return scanJob(q.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
}

func jobReader(p memory.Principal) bool {
	return p.Can("jobs:read") || p.Can("learning:reflect") || p.Can("skills:propose") || p.Can("events:write")
}

func visibleJob(p memory.Principal, job Job) bool {
	return p.Allows(job.Scope) && (p.Admin || job.actor.ID == p.ID)
}

func (s *Service) GetJob(ctx context.Context, p memory.Principal, id string) (Job, error) {
	if !jobReader(p) {
		return Job{}, memory.ErrForbidden
	}
	job, err := loadJob(ctx, s.Store.Reader(), id)
	if err != nil {
		return Job{}, err
	}
	if !visibleJob(p, job) {
		return Job{}, memory.ErrNotFound
	}
	return job, nil
}

func page(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 25
	}
	return min(limit, 100), max(offset, 0)
}

func (s *Service) ListJobs(ctx context.Context, p memory.Principal, scope memory.Scope, limit, offset int) ([]Job, error) {
	items, _, err := s.listJobs(ctx, p, scope, limit, offset, false)
	return items, err
}

func (s *Service) ListJobsWithTotal(ctx context.Context, p memory.Principal, scope memory.Scope, limit, offset int) ([]Job, int, error) {
	return s.listJobs(ctx, p, scope, limit, offset, true)
}

func (s *Service) listJobs(ctx context.Context, p memory.Principal, scope memory.Scope, limit, offset int, withTotal bool) ([]Job, int, error) {
	if !jobReader(p) {
		return nil, 0, memory.ErrForbidden
	}
	limit, offset = page(limit, offset)
	query := "SELECT " + jobColumns + " FROM jobs WHERE owner_id=?"
	args := []any{p.UserID}
	if !p.Admin {
		query += " AND actor_id=?"
		args = append(args, p.ID)
	}
	if scope != (memory.Scope{}) {
		if scope.Kind == "" && scope.ProjectID != "" {
			scope.Kind = "project"
		}
		resolved, err := scopeFor(p, scope)
		if err != nil {
			return nil, 0, err
		}
		raw, _ := json.Marshal(resolved)
		query += " AND scope=?"
		args = append(args, string(raw))
	}
	rows, err := s.Store.Reader().QueryContext(ctx, query+" ORDER BY created_at DESC,id DESC", args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]Job, 0, limit)
	var total int
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, 0, err
		}
		if !visibleJob(p, job) {
			continue
		}
		total++
		if total > offset && len(out) < limit {
			out = append(out, job)
		}
		if !withTotal && len(out) == limit {
			break
		}
	}
	return out, total, rows.Err()
}

func (s *Service) CancelJob(ctx context.Context, p memory.Principal, id string) (Job, error) {
	if !jobReader(p) {
		return Job{}, memory.ErrForbidden
	}
	var job Job
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		current, err := loadJob(ctx, tx, id)
		if err != nil {
			return err
		}
		if !visibleJob(p, current) {
			return memory.ErrNotFound
		}
		switch current.Status {
		case "queued", "retry", "running":
			if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='canceled',lease_until=0,lease_token='',error='',updated_at=? WHERE id=?", store.Now().UnixMilli(), id); err != nil {
				return err
			}
			if err := setEventStatus(ctx, tx, current.eventID, "canceled"); err != nil {
				return err
			}
			if err := store.AuditTx(ctx, tx, p, "job.cancel", id); err != nil {
				return err
			}
		case "canceled":
		default:
			return memory.ErrConflict
		}
		job, err = loadJob(ctx, tx, id)
		return err
	})
	return job, err
}

func (s *Service) claim(ctx context.Context, modelWorker bool) (Job, error) {
	var job Job
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		now := store.Now()
		// A crashed worker cannot leave its last attempt running forever.
		if _, err := tx.ExecContext(ctx, "UPDATE ingest_events SET status='failed' WHERE id IN (SELECT event_id FROM jobs WHERE status='running' AND lease_until<=? AND attempt>=?)", now.UnixMilli(), maxAttempts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='failed',error='lease_expired',lease_token='',lease_until=0,updated_at=? WHERE status='running' AND lease_until<=? AND attempt>=?", now.UnixMilli(), now.UnixMilli(), maxAttempts); err != nil {
			return err
		}
		predicate := "type NOT IN ('extract','reflect','propose_skill')"
		if modelWorker {
			predicate = "type IN ('extract','reflect','propose_skill')"
		}
		query := "SELECT " + jobColumns + " FROM jobs WHERE " + predicate +
			" AND ((status IN ('queued','retry') AND next_run_at<=?) OR (status='running' AND lease_until<=?)) ORDER BY next_run_at,created_at,id LIMIT 1"
		current, err := scanJob(tx.QueryRowContext(ctx, query, now.UnixMilli(), now.UnixMilli()))
		if errors.Is(err, memory.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='running',attempt=attempt+1,lease_until=?,lease_token=?,updated_at=? WHERE id=?",
			now.Add(leaseTime).UnixMilli(), store.NewID(), now.UnixMilli(), current.ID); err != nil {
			return err
		}
		if current.eventID != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE automatic_model_requests SET last_attempt_at=? WHERE event_id=?`, now.UnixMilli(), current.eventID); err != nil {
				return err
			}
		}
		job, err = loadJob(ctx, tx, current.ID)
		return err
	})
	return job, err
}

func (s *Service) finish(ctx context.Context, job Job, result any, runErr error) error {
	now := store.Now()
	status, eventStatus, errorCode := "succeeded", "processed", ""
	next := now
	payload := ""
	if runErr == nil {
		encoded, err := json.Marshal(result)
		if err != nil || len(encoded) > 128*1024 {
			runErr = memory.ErrInvalid
		} else {
			payload = string(encoded)
		}
	}
	if runErr != nil {
		status, eventStatus = "failed", "failed"
		switch {
		case errors.Is(runErr, memory.ErrInvalid):
			errorCode = "invalid_input"
		case errors.Is(runErr, memory.ErrForbidden):
			errorCode = "forbidden"
		case errors.Is(runErr, memory.ErrNotFound):
			errorCode = "source_not_found"
		case errors.Is(runErr, memory.ErrConflict):
			errorCode = "source_changed"
		case errors.Is(runErr, memory.ErrUnavailable):
			errorCode, eventStatus = "service_unavailable", "unavailable"
			next = now.Add(modelRecoveryDelay(job.Attempt))
		default:
			errorCode = "execution_failed"
			if errors.Is(runErr, context.DeadlineExceeded) {
				errorCode = "deadline_exceeded"
			}
			if job.Attempt < maxAttempts {
				status, eventStatus = "retry", "queued"
				next = now.Add(time.Duration(1<<job.Attempt) * time.Second)
			} else {
				next = now.Add(modelRecoveryDelay(job.Attempt))
			}
		}
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		changed, err := tx.ExecContext(ctx, "UPDATE jobs SET status=?,result=?,error=?,next_run_at=?,lease_until=0,lease_token='',updated_at=? WHERE id=? AND status='running' AND lease_token=?",
			status, payload, errorCode, next.UnixMilli(), now.UnixMilli(), job.ID, job.lease)
		if err != nil {
			return err
		}
		n, err := changed.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if err := setEventStatus(ctx, tx, job.eventID, eventStatus); err != nil {
			return err
		}
		return store.AuditTx(ctx, tx, job.actor, "job."+status, job.ID)
	})
}

func setEventStatus(ctx context.Context, tx *sql.Tx, id, status string) error {
	if id == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE ingest_events SET status=? WHERE id=?", status, id)
	return err
}

func (s *Service) Run(ctx context.Context) error {
	workerCount := s.Workers
	if workerCount <= 0 {
		workerCount = 2
	}
	workerCount = min(workerCount, 16)
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.worker(ctx, false)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.worker(ctx, true)
	}()
	if s.LearningEnabled && s.MaintenancePrincipal.Admin {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.observerLoop(ctx)
		}()
	}
	if s.MaintenancePrincipal.Can("jobs:write") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.maintenanceLoop(ctx)
		}()
	}
	if s.LearningEnabled && s.Model != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.recoverModelLearningLoop(ctx)
		}()
	}
	wg.Wait()
	return nil
}

func (s *Service) report(err error) {
	if err != nil && !errors.Is(err, context.Canceled) && s.OnError != nil {
		s.OnError(err)
	}
}

func (s *Service) worker(ctx context.Context, modelWorker bool) {
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for ctx.Err() == nil {
		job, err := s.claim(ctx, modelWorker)
		if err != nil {
			s.report(errors.New("job lease claim failed"))
		}
		if job.ID == "" {
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			}
			continue
		}
		s.runJob(ctx, job)
	}
}

func (s *Service) runJob(ctx context.Context, job Job) {
	runCtx, cancel := context.WithTimeout(ctx, taskTimeout)
	defer cancel()
	go func() {
		timer := time.NewTicker(250 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-timer.C:
				var lease string
				err := s.Store.Reader().QueryRowContext(runCtx, "SELECT lease_token FROM jobs WHERE id=?", job.ID).Scan(&lease)
				if err == nil && lease != job.lease {
					cancel()
					return
				}
			}
		}
	}()
	result, runErr := s.dispatch(runCtx, job)
	if ctx.Err() != nil {
		// Return the live lease on a graceful stop. An abrupt stop is recovered by its expiry.
		cleanupCtx, cleanup := context.WithTimeout(context.Background(), 3*time.Second)
		defer cleanup()
		err := s.Store.Write(cleanupCtx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(cleanupCtx, "UPDATE jobs SET status='retry',attempt=attempt-1,lease_until=0,lease_token='',next_run_at=?,updated_at=? WHERE id=? AND lease_token=?",
				store.Now().UnixMilli(), store.Now().UnixMilli(), job.ID, job.lease)
			return err
		})
		if err != nil {
			s.report(errors.New("job lease release failed"))
		}
		return
	}
	if err := s.finish(ctx, job, result, runErr); err != nil {
		s.report(errors.New("job finalization failed"))
	}
}

func (s *Service) dispatch(ctx context.Context, job Job) (any, error) {
	if !job.actor.Allows(job.Scope) {
		return nil, memory.ErrForbidden
	}
	switch job.Type {
	case "extract":
		return s.extract(ctx, job)
	case "reflect":
		return s.reflect(ctx, job)
	case "consolidate", "mark_stale":
		return s.consolidate(ctx, job)
	case "propose_skill":
		var in SkillInput
		if err := decodeStrict(job.Params, &in); err != nil {
			return nil, err
		}
		if len(in.Files) != 0 {
			return nil, memory.ErrInvalid
		}
		if in.Scope.Kind != "" && in.Scope != job.Scope {
			return nil, memory.ErrForbidden
		}
		in.Scope = job.Scope
		version, err := s.proposeSkill(ctx, job.actor, in, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{"skill_id": version.SkillID, "version": version.Version, "digest": version.Digest}, nil
	}
	if run := s.Callbacks[job.Type]; run != nil {
		return run(ctx, job.actor, job)
	}
	return nil, memory.ErrUnavailable
}

func decodeStrict(input []byte, out any) error {
	if !json.Valid(input) {
		return memory.ErrInvalid
	}
	decoder := json.NewDecoder(strings.NewReader(string(input)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return memory.ErrInvalid
	}
	return nil
}
