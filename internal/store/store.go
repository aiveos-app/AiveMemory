// Package store is the SQLite persistence boundary of AiveMemory.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

const applicationID = 0x4169764D // AivM
const timestampFormat = "2006-01-02T15:04:05.000000000Z"

type Options struct {
	WAL           bool
	BusyTimeoutMS int
}

type Store struct {
	db     *sql.DB
	reader *sql.DB
	path   string
}

func Open(path string, options ...Options) (*Store, error) {
	option := Options{WAL: true, BusyTimeoutMS: 5000}
	if len(options) > 0 {
		option = options[0]
	}
	if option.BusyTimeoutMS == 0 {
		option.BusyTimeoutMS = 5000
	}
	if path == "" || option.BusyTimeoutMS < 1 || option.BusyTimeoutMS > 60000 {
		return nil, fmt.Errorf("%w: database path or busy timeout", memory.ErrInvalid)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	writer, err := sql.Open("sqlite", dsn(path, "rw", option.BusyTimeoutMS, false))
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	s := &Store{db: writer, path: path}
	open := false
	defer func() {
		if !open {
			_ = s.Close()
		}
	}()
	if err := s.migrate(ctx); err != nil {
		return nil, fmt.Errorf("database migration: %w", err)
	}
	journal := "DELETE"
	if option.WAL {
		journal = "WAL"
	}
	var actualJournal string
	if err := writer.QueryRowContext(ctx, "PRAGMA journal_mode = "+journal).Scan(&actualJournal); err != nil {
		return nil, err
	}
	if !strings.EqualFold(journal, actualJournal) {
		return nil, fmt.Errorf("database journal mode %s, expected %s", actualJournal, journal)
	}
	s.reader, err = sql.Open("sqlite", dsn(path, "ro", option.BusyTimeoutMS, true))
	if err != nil {
		return nil, err
	}
	s.reader.SetMaxOpenConns(4)
	s.reader.SetMaxIdleConns(2)
	if err := s.reader.PingContext(ctx); err != nil {
		return nil, err
	}
	open = true
	return s, nil
}

func dsn(path, mode string, timeout int, readOnly bool) string {
	normalized := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(normalized, "/") {
		normalized = "/" + normalized
	}
	values := url.Values{"mode": {mode}}
	values.Add("_pragma", "busy_timeout("+strconv.Itoa(timeout)+")")
	values.Add("_pragma", "foreign_keys(1)")
	values.Add("_pragma", "trusted_schema(0)")
	values.Add("_pragma", "cache_size(-2048)")
	if readOnly {
		values.Add("_pragma", "query_only(1)")
	} else {
		values.Add("_txlock", "immediate")
		values.Add("_pragma", "secure_delete(1)")
		values.Add("_pragma", "temp_store(1)")
	}
	return (&url.URL{Scheme: "file", Path: normalized, RawQuery: values.Encode()}).String()
}

func (s *Store) Close() error {
	if s.reader != nil {
		return errors.Join(s.reader.Close(), s.db.Close())
	}
	return s.db.Close()
}

// Reader yields the bounded read-only connection pool for store extensions.
func (s *Store) Reader() *sql.DB { return s.reader }

// Write serializes SQLite write transactions and requests the write lock at BEGIN.
func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return normalizeError(err)
	}
	return normalizeError(tx.Commit())
}

func normalizeError(err error) error {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case 19: // SQLITE_CONSTRAINT
			return fmt.Errorf("%w: database constraint", memory.ErrConflict)
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return fmt.Errorf("%w: database busy", memory.ErrUnavailable)
		}
	}
	return err
}

func migrationFiles() ([]string, error) { return fs.Glob(migrations, "migrations/*.sql") }

func (s *Store) migrate(ctx context.Context) error {
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var appID, version int
		if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if appID != applicationID {
			var tableCount int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tableCount); err != nil {
				return err
			}
			if appID != 0 || version != 0 || tableCount != 0 {
				return errors.New("unrecognized AiveMemory database")
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", applicationID)); err != nil {
				return err
			}
		}
		if version < 0 || version > len(files) {
			return fmt.Errorf("unsupported database schema version %d", version)
		}
		for index, file := range files {
			number, err := strconv.Atoi(strings.SplitN(filepath.Base(file), "_", 2)[0])
			if err != nil || number != index+1 {
				return errors.New("invalid migration sequence")
			}
			if number <= version {
				continue
			}
			content, err := migrations.ReadFile(file)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(content)); err != nil {
				return fmt.Errorf("apply %s: %w", filepath.Base(file), err)
			}
			if number == 3 {
				if err := migrateProjectDirectories(ctx, tx); err != nil {
					return fmt.Errorf("backfill project directories: %w", err)
				}
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", number)); err != nil {
				return err
			}
		}
		return nil
	})
}

func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // Supported Go versions terminate if system randomness fails.
	return hex.EncodeToString(b[:])
}

func Now() time.Time { return time.Now().UTC() }

func timestamp(t time.Time) string { return t.UTC().Format(timestampFormat) }

func parseTime(s string) (time.Time, error) { return time.Parse(timestampFormat, s) }

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timestamp(*t)
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func serialized(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err) // Store only calls this with validated, concrete domain types.
	}
	return string(raw)
}

func AuditTx(ctx context.Context, tx *sql.Tx, p memory.Principal, action, objectID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(user_id,actor,action,object_id,result,created_at) VALUES(?,?,?,?,?,?)`,
		p.UserID, p.ID, action, objectID, "succeeded", timestamp(Now()))
	return err
}

func (s *Store) Audit(ctx context.Context, p memory.Principal, limit, offset int) ([]memory.Audit, error) {
	if !p.Can("audit:read") || !p.Admin {
		return nil, memory.ErrForbidden
	}
	limit, offset = page(limit, offset)
	rows, err := s.reader.QueryContext(ctx, `SELECT id,actor,action,object_id,result,created_at FROM audit_events WHERE user_id=? ORDER BY id DESC LIMIT ? OFFSET ?`, p.UserID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]memory.Audit, 0, limit)
	for rows.Next() {
		var item memory.Audit
		var created string
		if err := rows.Scan(&item.ID, &item.Actor, &item.Action, &item.ObjectID, &item.Result, &created); err != nil {
			return nil, err
		}
		item.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func page(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 25
	}
	return min(limit, 500), max(offset, 0)
}
