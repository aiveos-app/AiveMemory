package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

const modelRequestRows = ` FROM automatic_model_requests r JOIN ingest_events e ON e.id=r.event_id
	LEFT JOIN jobs j ON j.event_id=e.id AND j.type='extract' AND j.job_key=e.id`

const unqueuedModelRequest = `(j.id IS NULL AND e.status='recorded')`
const retryableModelRequest = `(j.status='failed' AND j.error IN ('execution_failed','deadline_exceeded','lease_expired','service_unavailable'))`

func modelRecoveryDelay(attempt int) time.Duration {
	delay := (1 << min(max(attempt-maxAttempts, 0), 4)) * 2 * time.Minute
	return min(delay, 30*time.Minute)
}

type LearningHealth struct {
	Pending         int        `json:"pending"`
	Retrying        int        `json:"retrying"`
	Failed          int        `json:"failed"`
	LastCompletedAt *time.Time `json:"last_completed_at,omitempty"`
	LastAttemptAt   *time.Time `json:"last_attempt_at,omitempty"`
}

func (s *Service) LearningHealth(ctx context.Context, p memory.Principal) (LearningHealth, error) {
	var out LearningHealth
	if !p.Admin {
		return out, memory.ErrForbidden
	}
	var completed, attempted sql.NullInt64
	err := s.Store.Reader().QueryRowContext(ctx, `SELECT
		count(CASE WHEN e.payload<>'' AND e.expires_at>?1 AND (`+unqueuedModelRequest+` OR (j.status IN ('queued','running') AND j.attempt<=1)) THEN 1 END),
		count(CASE WHEN e.payload<>'' AND e.expires_at>?1 AND (`+retryableModelRequest+` OR j.status='retry' OR (j.status='running' AND j.attempt>1)) THEN 1 END),
		count(CASE WHEN e.payload<>'' AND (j.status='failed' AND NOT `+retryableModelRequest+` OR (j.id IS NULL AND e.status='failed')) THEN 1 END),
		max(CASE WHEN j.status='succeeded' THEN j.updated_at END),max(NULLIF(r.last_attempt_at,0))`+modelRequestRows+
		` WHERE e.owner_id=?2`, store.Now().UnixMilli(), p.UserID).Scan(&out.Pending, &out.Retrying, &out.Failed, &completed, &attempted)
	if completed.Valid {
		value := time.UnixMilli(completed.Int64).UTC()
		out.LastCompletedAt = &value
	}
	if attempted.Valid {
		value := time.UnixMilli(attempted.Int64).UTC()
		out.LastAttemptAt = &value
	}
	return out, err
}

func (s *Service) recoverModelLearningLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.recoverModelLearning(ctx); err != nil {
			s.report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) recoverModelLearning(ctx context.Context) error {
	if !s.LearningEnabled || s.Model == nil {
		return nil
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		available, err := s.availableJobSlots(ctx, tx)
		if err != nil || available <= 0 {
			return err
		}
		now := store.Now().UnixMilli()
		rows, err := tx.QueryContext(ctx, `SELECT e.id,e.payload,r.principal,r.directory_id,COALESCE(j.id,'')`+
			modelRequestRows+` WHERE e.payload<>'' AND e.expires_at>? AND (`+unqueuedModelRequest+
			` OR (`+retryableModelRequest+` AND j.next_run_at<=?))
			ORDER BY max(e.created_at,coalesce(j.next_run_at,0)),e.id LIMIT ?`, now, now, min(available, 16))
		if err != nil {
			return err
		}
		type request struct{ eventID, payload, actor, directoryID, jobID string }
		var requests []request
		for rows.Next() {
			var item request
			if err := rows.Scan(&item.eventID, &item.payload, &item.actor, &item.directoryID, &item.jobID); err != nil {
				_ = rows.Close()
				return err
			}
			requests = append(requests, item)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, item := range requests {
			var turn EventInput
			var actor memory.Principal
			if err := json.Unmarshal([]byte(item.payload), &turn); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(item.actor), &actor); err != nil {
				return err
			}
			if err := s.authorizeModelTurn(ctx, tx, actor, turn, item.directoryID); err != nil {
				if !errors.Is(err, memory.ErrForbidden) && !errors.Is(err, memory.ErrNotFound) {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status='canceled',error='forbidden',updated_at=? WHERE id=?`, now, item.jobID); err != nil {
					return err
				}
				if err := setEventStatus(ctx, tx, item.eventID, "canceled"); err != nil {
					return err
				}
				continue
			}
			if item.jobID == "" {
				if _, err := s.enqueueTx(ctx, tx, actor, JobInput{Scope: turn.Scope, Type: "extract", Key: item.eventID}, item.eventID); err != nil {
					return err
				}
			} else if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status='retry',next_run_at=?,updated_at=? WHERE id=?`, now, now, item.jobID); err != nil {
				return err
			}
			if err := setEventStatus(ctx, tx, item.eventID, "queued"); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) authorizeModelTurn(ctx context.Context, tx *sql.Tx, actor memory.Principal, turn EventInput, directoryID string) error {
	if !actor.Can("events:write") || !actor.Allows(turn.Scope) ||
		s.AuthorizeLearning != nil && !actor.ProjectOnly && !s.AuthorizeLearning(actor, turn) {
		return memory.ErrForbidden
	}
	if directoryID != "" {
		return store.CheckDirectory(ctx, tx, actor, directoryID, actor.RunnerID, turn.ProviderID, turn.Scope.ProjectID)
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE user_id=? AND id=? AND status='active')`,
		actor.UserID, turn.Scope.ProjectID).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return memory.ErrForbidden
	}
	if actor.ProjectOnly {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_credentials c,json_each(c.capabilities) cap
			WHERE c.id=? AND c.user_id=? AND c.project_id=? AND cap.value='events:write')`,
			actor.ID, actor.UserID, turn.Scope.ProjectID).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return memory.ErrForbidden
		}
	}
	return nil
}

func (s *Service) checkTurnLearning(ctx context.Context, job Job) error {
	tx, err := s.Store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return s.checkTurnLearningTx(ctx, tx, job)
}

func (s *Service) checkTurnLearningTx(ctx context.Context, tx *sql.Tx, job Job) error {
	if !s.LearningEnabled || s.Model == nil {
		return memory.ErrUnavailable
	}
	var payload, directoryID string
	err := tx.QueryRowContext(ctx, `SELECT e.payload,coalesce(r.directory_id,'') FROM ingest_events e
		LEFT JOIN automatic_model_requests r ON r.event_id=e.id
		WHERE e.id=? AND e.owner_id=? AND e.payload<>'' AND e.expires_at>? AND e.status NOT IN ('canceled','expired')
		AND EXISTS(SELECT 1 FROM jobs WHERE id=? AND status='running' AND lease_token=?)`,
		job.eventID, job.actor.UserID, store.Now().UnixMilli(), job.ID, job.lease).Scan(&payload, &directoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.ErrNotFound
	}
	if err != nil {
		return err
	}
	var turn EventInput
	if err := json.Unmarshal([]byte(payload), &turn); err != nil {
		return err
	}
	if turn.Scope != job.Scope {
		return memory.ErrForbidden
	}
	return s.authorizeModelTurn(ctx, tx, job.actor, turn, directoryID)
}
