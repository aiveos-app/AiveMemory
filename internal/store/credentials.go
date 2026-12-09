package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type ProjectCredential struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	Name         string    `json:"name"`
	Capabilities []string  `json:"capabilities"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Store) IssueCredential(ctx context.Context, p memory.Principal, record ProjectCredential, hash [32]byte) (ProjectCredential, error) {
	if !p.Admin {
		return ProjectCredential{}, memory.ErrForbidden
	}
	record.ID, record.CreatedAt = NewID(), Now()
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := projectUsable(ctx, tx, p.UserID, record.ProjectID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_credentials(id,user_id,project_id,name,capabilities,token_hash,created_at)
			VALUES(?,?,?,?,?,?,?)`, record.ID, p.UserID, record.ProjectID, record.Name, serialized(record.Capabilities), hash[:], timestamp(record.CreatedAt)); err != nil {
			return err
		}
		return AuditTx(ctx, tx, p, "credential.issue", record.ID)
	})
	return record, err
}

func (s *Store) Credentials(ctx context.Context, p memory.Principal, limit, offset int) ([]ProjectCredential, error) {
	if !p.Admin {
		return nil, memory.ErrForbidden
	}
	limit, offset = page(limit, offset)
	rows, err := s.reader.QueryContext(ctx, `SELECT id,project_id,name,capabilities,created_at FROM project_credentials
		WHERE user_id=? ORDER BY created_at DESC,id LIMIT ? OFFSET ?`, p.UserID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ProjectCredential, 0, limit)
	for rows.Next() {
		var record ProjectCredential
		var capabilities, created string
		if err := rows.Scan(&record.ID, &record.ProjectID, &record.Name, &capabilities, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(capabilities), &record.Capabilities); err != nil {
			return nil, err
		}
		record.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, err
		}
		items = append(items, record)
	}
	return items, rows.Err()
}

func (s *Store) RevokeCredential(ctx context.Context, p memory.Principal, id string) error {
	if !p.Admin {
		return memory.ErrForbidden
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM project_credentials WHERE id=? AND user_id=?`, id, p.UserID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return memory.ErrNotFound
		}
		return AuditTx(ctx, tx, p, "credential.revoke", id)
	})
}

func (s *Store) CredentialPrincipal(ctx context.Context, hash [32]byte) (memory.Principal, error) {
	p := memory.Principal{ProjectOnly: true}
	var projectID, capabilities string
	err := s.reader.QueryRowContext(ctx, `SELECT c.id,c.user_id,c.project_id,c.capabilities
		FROM project_credentials c JOIN projects j ON j.id=c.project_id AND j.user_id=c.user_id AND j.status='active'
		WHERE c.token_hash=?`, hash[:]).Scan(&p.ID, &p.UserID, &projectID, &capabilities)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.Principal{}, memory.ErrNotFound
	}
	if err != nil {
		return memory.Principal{}, err
	}
	if err := json.Unmarshal([]byte(capabilities), &p.Capabilities); err != nil {
		return memory.Principal{}, err
	}
	p.Projects = []string{projectID}
	p.RunnerID = p.ID
	return p, nil
}
