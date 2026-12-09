package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func (s *Store) CreateProject(ctx context.Context, p memory.Principal, project memory.Project) (memory.Project, error) {
	if !p.Can("projects:manage") {
		return memory.Project{}, memory.ErrForbidden
	}
	if project.UserID != "" && project.UserID != p.UserID {
		return memory.Project{}, memory.ErrForbidden
	}
	project.UserID = p.UserID
	project.Name = strings.TrimSpace(project.Name)
	if len(project.Name) == 0 || len(project.Name) > 240 {
		return memory.Project{}, fmt.Errorf("%w: invalid project name", memory.ErrInvalid)
	}
	if project.ID == "" {
		project.ID = NewID()
	}
	if !memory.ValidID(project.ID) {
		return memory.Project{}, fmt.Errorf("%w: invalid project id", memory.ErrInvalid)
	}
	project.Status = memory.Active
	project.CreatedAt = Now()
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects(id,user_id,name,status,created_at) VALUES(?,?,?,?,?)`, project.ID, project.UserID, project.Name, project.Status, timestamp(project.CreatedAt)); err != nil {
			return err
		}
		return AuditTx(ctx, tx, p, "project.create", project.ID)
	})
	return project, err
}

func (s *Store) Projects(ctx context.Context, p memory.Principal, limit, offset int) ([]memory.Project, error) {
	if !p.Can("projects:read") {
		return nil, memory.ErrForbidden
	}
	query := `SELECT id,user_id,name,status,created_at FROM projects WHERE user_id=?`
	args := []any{p.UserID}
	if !p.Admin {
		if len(p.Projects) == 0 {
			return []memory.Project{}, nil
		}
		query += ` AND id IN (SELECT value FROM json_each(?))`
		args = append(args, serialized(p.Projects))
	}
	limit, offset = page(limit, offset)
	rows, err := s.reader.QueryContext(ctx, query+` ORDER BY created_at DESC,id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := make([]memory.Project, 0, limit)
	for rows.Next() {
		var project memory.Project
		var created string
		if err := rows.Scan(&project.ID, &project.UserID, &project.Name, &project.Status, &created); err != nil {
			return nil, err
		}
		project.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

func (s *Store) PutBinding(ctx context.Context, p memory.Principal, b memory.Binding) (memory.Binding, error) {
	if !p.Can("projects:manage") || b.UserID != "" && b.UserID != p.UserID {
		return memory.Binding{}, memory.ErrForbidden
	}
	b.UserID = p.UserID
	if !memory.ValidID(b.ProjectID) || !memory.ValidID(b.RunnerID) || b.ProviderID != "" && !memory.ValidID(b.ProviderID) ||
		len(b.CWD) == 0 || len(b.CWD) > 4096 || strings.ContainsRune(b.CWD, 0) {
		return memory.Binding{}, fmt.Errorf("%w: invalid project binding", memory.ErrInvalid)
	}
	if !p.Allows(memory.Scope{Kind: "runner", UserID: b.UserID, ProjectID: b.ProjectID, RunnerID: b.RunnerID, ProviderID: b.ProviderID}) {
		return memory.Binding{}, memory.ErrForbidden
	}
	b.ID = NewID()
	directory := CanonicalDirectory(b.CWD)
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := projectUsable(ctx, tx, b.UserID, b.ProjectID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO project_bindings(id,project_id,user_id,runner_id,provider_id,cwd,confirmed,directory_cwd)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(user_id,runner_id,provider_id,cwd)
			DO UPDATE SET project_id=excluded.project_id,confirmed=excluded.confirmed,directory_cwd=excluded.directory_cwd RETURNING id`,
			b.ID, b.ProjectID, b.UserID, b.RunnerID, b.ProviderID, b.CWD, b.Confirmed, directory).Scan(&b.ID); err != nil {
			return err
		}
		if b.Confirmed && directory != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_directories(id,user_id,runner_id,cwd) VALUES(?,?,?,?)
				ON CONFLICT(user_id,runner_id,cwd) DO NOTHING`, NewID(), b.UserID, b.RunnerID, directory); err != nil {
				return err
			}
		}
		return AuditTx(ctx, tx, p, "project.bind", b.ID)
	})
	return b, err
}

func (s *Store) Bindings(ctx context.Context, p memory.Principal, runnerID, providerID, cwd string, limit, offset int) ([]memory.Binding, error) {
	if !p.Can("projects:read") {
		return nil, memory.ErrForbidden
	}
	where := ` WHERE b.user_id=?`
	args := []any{p.UserID}
	if !p.Admin {
		if p.RunnerID == "" || runnerID != "" && runnerID != p.RunnerID || providerID != "" && p.ProviderID != "" && providerID != p.ProviderID {
			return nil, memory.ErrForbidden
		}
		runnerID = p.RunnerID
		if p.ProviderID != "" {
			where += ` AND b.provider_id IN ('',?)`
			args = append(args, p.ProviderID)
		}
		where += ` AND b.project_id IN (SELECT value FROM json_each(?)) AND b.confirmed=1`
		args = append(args, serialized(p.Projects))
	}
	if runnerID != "" {
		where += ` AND b.runner_id=?`
		args = append(args, runnerID)
	}
	if providerID != "" {
		where += ` AND b.provider_id=?`
		args = append(args, providerID)
	}
	if cwd != "" {
		where += ` AND b.cwd=?`
		args = append(args, cwd)
	}
	limit, offset = page(limit, offset)
	rows, err := s.reader.QueryContext(ctx, `SELECT b.id,b.project_id,b.user_id,b.runner_id,b.provider_id,b.cwd,b.confirmed FROM project_bindings b JOIN projects p ON p.id=b.project_id AND p.status='active'`+where+` ORDER BY b.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]memory.Binding, 0, limit)
	for rows.Next() {
		var binding memory.Binding
		if err := rows.Scan(&binding.ID, &binding.ProjectID, &binding.UserID, &binding.RunnerID, &binding.ProviderID, &binding.CWD, &binding.Confirmed); err != nil {
			return nil, err
		}
		result = append(result, binding)
	}
	return result, rows.Err()
}

type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func projectUsable(ctx context.Context, q rowQueryer, userID, projectID string) error {
	if projectID == "" {
		return nil
	}
	var found int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE id=? AND user_id=? AND status='active'`, projectID, userID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.ErrNotFound
	}
	return err
}
