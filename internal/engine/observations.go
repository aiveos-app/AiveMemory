package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

type ObservationFilter struct {
	ProjectID string
	RunnerID  string
	SessionID string
	Kind      string
	Query     string
	Limit     int
	Offset    int
}

type Observation struct {
	ID         string     `json:"id"`
	ProjectID  string     `json:"project_id,omitempty"`
	RunnerID   string     `json:"runner_id,omitempty"`
	ProviderID string     `json:"provider_id"`
	SessionID  string     `json:"session_id"`
	TurnID     string     `json:"turn_id"`
	ItemID     string     `json:"item_id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Summary    string     `json:"summary"`
	Reference  string     `json:"reference"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	OccurredAt *time.Time `json:"occurred_at,omitempty"`
}

func (s *Service) ListObservations(ctx context.Context, p memory.Principal, f ObservationFilter) ([]Observation, error) {
	items, _, err := s.listObservations(ctx, p, f, false)
	return items, err
}

func (s *Service) ListObservationsWithTotal(ctx context.Context, p memory.Principal, f ObservationFilter) ([]Observation, int, error) {
	return s.listObservations(ctx, p, f, true)
}

func (s *Service) listObservations(ctx context.Context, p memory.Principal, f ObservationFilter, withTotal bool) ([]Observation, int, error) {
	if !p.Can("memory:read") {
		return nil, 0, memory.ErrForbidden
	}
	for _, id := range []string{f.ProjectID, f.RunnerID, f.SessionID, f.Kind} {
		if id != "" && !memory.ValidID(id) {
			return nil, 0, memory.ErrInvalid
		}
	}
	if f.Limit < 0 || f.Limit > 101 || f.Offset < 0 || !safeText(f.Query, 1024) {
		return nil, 0, memory.ErrInvalid
	}
	if f.Limit == 0 {
		f.Limit = 50
	}
	if f.ProjectID != "" || !p.Admin {
		scope, err := p.Resolve(memory.Scope{Kind: "project", ProjectID: f.ProjectID})
		if err != nil {
			return nil, 0, err
		}
		f.ProjectID = scope.ProjectID
	}
	// Scrubbed events preserve their identity for idempotency and never appear in the timeline.
	const eventPayload = "CASE WHEN payload<>'' THEN payload ELSE '{}' END"
	statement := " FROM ingest_events WHERE owner_id=? AND payload<>''"
	args := []any{p.UserID}
	for _, filter := range []struct{ column, value string }{
		{"json_extract(" + eventPayload + ",'$.scope.project_id')", f.ProjectID},
		{"runner_id", f.RunnerID},
		{"json_extract(" + eventPayload + ",'$.session_id')", f.SessionID},
		{"json_extract(" + eventPayload + ",'$.kind')", f.Kind},
	} {
		if filter.value != "" {
			statement += " AND " + filter.column + "=?"
			args = append(args, filter.value)
		}
	}
	if f.Query = strings.TrimSpace(f.Query); f.Query != "" {
		statement += " AND instr(lower(json_extract(" + eventPayload + ",'$.title') || ' ' || json_extract(" + eventPayload + ",'$.summary')),lower(?))>0"
		args = append(args, f.Query)
	}
	tx, err := s.Store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int
	if withTotal {
		if err := tx.QueryRowContext(ctx, "SELECT count(*)"+statement, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,runner_id,payload,created_at"+statement+
		" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Observation{}
	for rows.Next() {
		var item Observation
		var payload string
		var created int64
		if err := rows.Scan(&item.ID, &item.RunnerID, &payload, &created); err != nil {
			return nil, 0, err
		}
		var event EventInput
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return nil, 0, err
		}
		item.ProjectID, item.ProviderID = event.Scope.ProjectID, event.ProviderID
		item.SessionID, item.TurnID, item.ItemID = event.SessionID, event.TurnID, event.ItemID
		item.Kind, item.Title, item.Summary = event.Kind, event.Title, event.Summary
		item.Reference, item.ExitCode = event.Reference, event.ExitCode
		item.CreatedAt = time.UnixMilli(created).UTC()
		item.OccurredAt = event.OccurredAt
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (s *Service) DeleteObservation(ctx context.Context, p memory.Principal, id string) error {
	if !p.Admin || !p.Can("memory:write") {
		return memory.ErrForbidden
	}
	if !memory.ValidID(id) {
		return memory.ErrInvalid
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		var payload string
		err := tx.QueryRowContext(ctx, "SELECT payload FROM ingest_events WHERE id=? AND owner_id=?", id, p.UserID).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) || err == nil && payload == "" {
			return memory.ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := deleteObservationLearning(ctx, tx, p, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE ingest_events SET payload='',status='expired' WHERE id=? AND owner_id=?", id, p.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE jobs SET status='canceled',error='',params='{}',lease_until=0,lease_token='',updated_at=? WHERE event_id=? AND owner_id=? AND status IN ('queued','retry','running')", store.Now().UnixMilli(), id, p.UserID); err != nil {
			return fmt.Errorf("cancel observation processing: %w", err)
		}
		return store.AuditTx(ctx, tx, p, "observation.delete", id)
	})
}
