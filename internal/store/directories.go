package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type directoryQueryer interface {
	rowQueryer
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// CanonicalDirectory handles a Runner path lexically because the Runtime may run
// on a different host or operating system and cannot inspect the Runner's disk.
func CanonicalDirectory(cwd string) string {
	if len(cwd) == 0 || len(cwd) > 4096 || !utf8.ValidString(cwd) || strings.ContainsFunc(cwd, unicode.IsControl) {
		return ""
	}
	drive := len(cwd) >= 3 && (cwd[0] >= 'a' && cwd[0] <= 'z' || cwd[0] >= 'A' && cwd[0] <= 'Z') &&
		cwd[1] == ':' && (cwd[2] == '\\' || cwd[2] == '/')
	if drive {
		normalized := path.Clean(strings.ReplaceAll(cwd[2:], "\\", "/"))
		return strings.ToLower(cwd[:2] + strings.ReplaceAll(normalized, "/", "\\"))
	}
	if strings.HasPrefix(cwd, `\\`) {
		parts := strings.SplitN(strings.ReplaceAll(cwd[2:], "\\", "/"), "/", 3)
		if len(parts) < 2 || parts[0] == "" || parts[0] == "?" || parts[0] == "." || parts[0] == ".." ||
			parts[1] == "" || parts[1] == "." || parts[1] == ".." {
			return ""
		}
		root := `\\` + parts[0] + `\` + parts[1]
		if len(parts) == 3 {
			root += strings.ReplaceAll(path.Clean("/"+parts[2]), "/", "\\")
		}
		return strings.ToLower(strings.TrimSuffix(root, `\`))
	}
	if strings.HasPrefix(cwd, "/") {
		return path.Clean(cwd)
	}
	return ""
}

func migrateProjectDirectories(ctx context.Context, tx *sql.Tx) error {
	cursor := ""
	for {
		rows, err := tx.QueryContext(ctx, "SELECT id,cwd FROM project_bindings WHERE id>? ORDER BY id LIMIT 200", cursor)
		if err != nil {
			return err
		}
		type bindingPath struct{ id, cwd string }
		var bindings []bindingPath
		for rows.Next() {
			var b bindingPath
			if err := rows.Scan(&b.id, &b.cwd); err != nil {
				rows.Close()
				return err
			}
			bindings = append(bindings, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(bindings) == 0 {
			break
		}
		for _, b := range bindings {
			if cwd := CanonicalDirectory(b.cwd); cwd != "" {
				if _, err := tx.ExecContext(ctx, "UPDATE project_bindings SET directory_cwd=? WHERE id=?", cwd, b.id); err != nil {
					return err
				}
			}
		}
		cursor = bindings[len(bindings)-1].id
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO project_directories(id,user_id,runner_id,cwd)
		SELECT lower(hex(randomblob(16))), b.user_id, b.runner_id, b.directory_cwd
		FROM project_bindings b JOIN projects p ON p.id=b.project_id AND p.status='active'
		WHERE b.confirmed=1 AND b.directory_cwd<>''
		GROUP BY b.user_id,b.runner_id,b.directory_cwd`)
	return err
}

const directoryFields = "id,runner_id,cwd,COALESCE(default_project_id,''),enabled"

func scanDirectory(row interface{ Scan(...any) error }) (memory.Directory, error) {
	var d memory.Directory
	err := row.Scan(&d.ID, &d.RunnerID, &d.CWD, &d.ProjectID, &d.Enabled)
	if errors.Is(err, sql.ErrNoRows) {
		err = memory.ErrNotFound
	}
	return d, err
}

// Retain distinct project assignments when a directory previously had different
// mappings by provider. An unassigned provider shares only an unambiguous project.
type directoryMappings struct {
	explicit   map[string]string
	providers  map[string]struct{}
	soleLegacy string
}

func readDirectoryMappings(ctx context.Context, q directoryQueryer, userID string, d memory.Directory) (directoryMappings, error) {
	m := directoryMappings{explicit: map[string]string{}, providers: map[string]struct{}{}}
	legacy, err := q.QueryContext(ctx, `SELECT b.provider_id,b.project_id,b.cwd
		FROM project_bindings b JOIN projects p ON p.id=b.project_id AND p.status='active'
		WHERE b.user_id=? AND b.runner_id=? AND b.directory_cwd=? AND b.directory_cwd<>'' AND b.confirmed=1
		ORDER BY (b.cwd=?) ASC,b.id`, userID, d.RunnerID, d.CWD, d.CWD)
	if err != nil {
		return m, err
	}
	var firstProject string
	allSameProject := true
	for legacy.Next() {
		var provider, projectID, cwd string
		if err := legacy.Scan(&provider, &projectID, &cwd); err != nil {
			legacy.Close()
			return m, err
		}
		if firstProject == "" {
			firstProject = projectID
		}
		allSameProject = allSameProject && firstProject == projectID
		if existing, found := m.explicit[provider]; !found || cwd == d.CWD {
			m.explicit[provider] = projectID
		} else if existing != projectID {
			m.explicit[provider] = ""
		}
		if provider != "" {
			m.providers[provider] = struct{}{}
		}
	}
	legacy.Close()
	if err := legacy.Err(); err != nil {
		return m, err
	}
	if allSameProject {
		m.soleLegacy = firstProject
	}

	observed, err := q.QueryContext(ctx, "SELECT provider_id FROM project_directory_providers WHERE directory_id=?", d.ID)
	if err != nil {
		return m, err
	}
	defer observed.Close()
	for observed.Next() {
		var provider string
		if err := observed.Scan(&provider); err != nil {
			return m, err
		}
		m.providers[provider] = struct{}{}
	}
	return m, observed.Err()
}

func (m directoryMappings) projectFor(provider, fallback string) string {
	if projectID := m.explicit[provider]; projectID != "" {
		return projectID
	}
	if projectID := m.explicit[""]; projectID != "" {
		return projectID
	}
	if fallback != "" {
		return fallback
	}
	return m.soleLegacy
}

func (m directoryMappings) describe(d memory.Directory, provider string) memory.Directory {
	base := d.ProjectID
	d.ProjectID = m.projectFor(provider, base)
	d.Providers = make([]memory.DirectoryProvider, 0, len(m.providers))
	for _, id := range slices.Sorted(maps.Keys(m.providers)) {
		if projectID := m.projectFor(id, base); projectID != "" {
			d.Providers = append(d.Providers, memory.DirectoryProvider{ProviderID: id, ProjectID: projectID})
		}
	}
	return d
}

func directoryAdmin(p memory.Principal) bool {
	return p.Admin && p.Can("projects:manage")
}

func (s *Store) DiscoverDirectory(ctx context.Context, p memory.Principal, in memory.DirectoryDiscovery) (memory.Directory, error) {
	if !directoryAdmin(p) {
		return memory.Directory{}, memory.ErrForbidden
	}
	cwd := CanonicalDirectory(in.CWD)
	if cwd == "" || !memory.ValidID(in.RunnerID) || !memory.ValidID(in.ProviderID) {
		return memory.Directory{}, fmt.Errorf("%w: invalid directory", memory.ErrInvalid)
	}
	var out memory.Directory
	err := s.Write(ctx, func(tx *sql.Tx) error {
		d, err := scanDirectory(tx.QueryRowContext(ctx, "SELECT "+directoryFields+" FROM project_directories WHERE user_id=? AND runner_id=? AND cwd=?", p.UserID, in.RunnerID, cwd))
		if errors.Is(err, memory.ErrNotFound) {
			d = memory.Directory{ID: NewID(), RunnerID: in.RunnerID, CWD: cwd, Enabled: true}
			if _, err := tx.ExecContext(ctx, "INSERT INTO project_directories(id,user_id,runner_id,cwd) VALUES(?,?,?,?)",
				d.ID, p.UserID, d.RunnerID, d.CWD); err != nil {
				return err
			}
			if err := AuditTx(ctx, tx, p, "project.directory.discover", d.ID); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}

		mappings, err := readDirectoryMappings(ctx, tx, p.UserID, d)
		if err != nil {
			return err
		}
		if d.Enabled && mappings.projectFor(in.ProviderID, d.ProjectID) == "" {
			d.ProjectID, err = createDirectoryProject(ctx, tx, p, d)
			if err != nil {
				return err
			}
		}
		if _, seen := mappings.providers[in.ProviderID]; !seen {
			if _, err := tx.ExecContext(ctx, "INSERT INTO project_directory_providers(directory_id,provider_id) VALUES(?,?)",
				d.ID, in.ProviderID); err != nil {
				return err
			}
			mappings.providers[in.ProviderID] = struct{}{}
		}
		out = mappings.describe(d, in.ProviderID)
		return nil
	})
	return out, err
}

func createDirectoryProject(ctx context.Context, tx *sql.Tx, p memory.Principal, d memory.Directory) (string, error) {
	name := path.Base(strings.ReplaceAll(d.CWD, "\\", "/"))
	if name == "/" {
		name = d.CWD
	}
	if len(name) > 240 {
		end := 240
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = name[:end]
	}
	projectID := NewID()
	if _, err := tx.ExecContext(ctx, "INSERT INTO projects(id,user_id,name,status,created_at) VALUES(?,?,?,?,?)",
		projectID, p.UserID, name, memory.Active, timestamp(Now())); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE project_directories SET default_project_id=? WHERE id=?", projectID, d.ID); err != nil {
		return "", err
	}
	return projectID, AuditTx(ctx, tx, p, "project.create", projectID)
}

func (s *Store) Directories(ctx context.Context, p memory.Principal, runnerID string, limit, offset int) ([]memory.Directory, error) {
	if !directoryAdmin(p) {
		return nil, memory.ErrForbidden
	}
	if !memory.ValidID(runnerID) {
		return nil, memory.ErrInvalid
	}
	limit, offset = page(limit, offset)
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT "+directoryFields+" FROM project_directories WHERE user_id=? AND runner_id=? ORDER BY cwd LIMIT ? OFFSET ?",
		p.UserID, runnerID, limit, offset)
	if err != nil {
		return nil, err
	}
	items := make([]memory.Directory, 0, limit)
	for rows.Next() {
		item, err := scanDirectory(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, item := range items {
		mappings, err := readDirectoryMappings(ctx, tx, p.UserID, item)
		if err != nil {
			return nil, err
		}
		items[i] = mappings.describe(item, "")
	}
	return items, nil
}

func (s *Store) SetDirectoryPreference(ctx context.Context, p memory.Principal, id string, in memory.DirectoryPreference) (memory.Directory, error) {
	if !directoryAdmin(p) {
		return memory.Directory{}, memory.ErrForbidden
	}
	if !memory.ValidID(id) || in.Enabled == nil {
		return memory.Directory{}, memory.ErrInvalid
	}
	var out memory.Directory
	err := s.Write(ctx, func(tx *sql.Tx) error {
		d, err := scanDirectory(tx.QueryRowContext(ctx, "SELECT "+directoryFields+" FROM project_directories WHERE id=? AND user_id=?", id, p.UserID))
		if err != nil {
			return err
		}
		if d.Enabled != *in.Enabled {
			if _, err := tx.ExecContext(ctx, "UPDATE project_directories SET enabled=? WHERE id=?", *in.Enabled, id); err != nil {
				return err
			}
			d.Enabled = *in.Enabled
			action := "project.directory.disable"
			if d.Enabled {
				action = "project.directory.enable"
			}
			if err := AuditTx(ctx, tx, p, action, id); err != nil {
				return err
			}
		}
		mappings, err := readDirectoryMappings(ctx, tx, p.UserID, d)
		if err != nil {
			return err
		}
		out = mappings.describe(d, "")
		return nil
	})
	return out, err
}

// CheckDirectory verifies the resolved project and directory preference against
// the same transaction as the caller's ingestion, or a read snapshot for recall.
func CheckDirectory(ctx context.Context, tx *sql.Tx, p memory.Principal, directoryID, runnerID, providerID, projectID string) error {
	if !directoryAdmin(p) {
		return memory.ErrForbidden
	}
	if !memory.ValidID(directoryID) || !memory.ValidID(runnerID) || !memory.ValidID(providerID) || !memory.ValidID(projectID) {
		return memory.ErrInvalid
	}
	d, err := scanDirectory(tx.QueryRowContext(ctx, "SELECT "+directoryFields+" FROM project_directories WHERE id=? AND user_id=? AND runner_id=?",
		directoryID, p.UserID, runnerID))
	if errors.Is(err, memory.ErrNotFound) || err == nil && !d.Enabled {
		return memory.ErrForbidden
	}
	if err != nil {
		return err
	}
	mappings, err := readDirectoryMappings(ctx, tx, p.UserID, d)
	if err != nil {
		return err
	}
	_, registered := mappings.providers[providerID]
	if !registered || mappings.projectFor(providerID, d.ProjectID) != projectID {
		return memory.ErrForbidden
	}
	return projectUsable(ctx, tx, p.UserID, projectID)
}

func (s *Store) CheckDirectory(ctx context.Context, p memory.Principal, directoryID, runnerID, providerID, projectID string) error {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return CheckDirectory(ctx, tx, p, directoryID, runnerID, providerID, projectID)
}
