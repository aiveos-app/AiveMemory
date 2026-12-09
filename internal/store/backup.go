package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

type BackupInfo struct {
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size_bytes"`
	SchemaVersion int    `json:"schema_version"`
}

func (s *Store) Check(ctx context.Context) error {
	_, err := checkDB(ctx, s.reader)
	return err
}

func checkDB(ctx context.Context, db *sql.DB) (int, error) {
	var appID, version int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return 0, err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	files, err := migrationFiles()
	if err != nil {
		return 0, err
	}
	if appID != applicationID || version < 1 || version > len(files) {
		return 0, errors.New("unrecognized AiveMemory database schema")
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&integrity); err != nil {
		return 0, err
	}
	if integrity != "ok" {
		return 0, errors.New("database integrity check failed")
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	if rows.Next() {
		return 0, errors.New("database foreign key check failed")
	}
	return version, rows.Err()
}

func checkFile(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", dsn(path, "ro", 5000, true))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return checkDB(ctx, db)
}

// Backup creates a compact SQLite snapshot, cryptographically checksummed next to the snapshot.
func (s *Store) Backup(ctx context.Context, path string) (BackupInfo, error) {
	return s.backup(ctx, path, nil)
}

// BackupExisting takes a pre-upgrade snapshot without applying migrations to
// the source. A nil snapshot and nil error mean no database existed.
func BackupExisting(ctx context.Context, source, destination string, timeoutMS int) (*BackupInfo, error) {
	if destination == "" {
		return nil, fmt.Errorf("%w: backup destination required", memory.ErrInvalid)
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: database path must name a regular file", memory.ErrInvalid)
	}
	// VACUUM INTO needs to write its destination. SQLite's ro mode keeps
	// the source read-only without applying query_only to the destination.
	db, err := sql.Open("sqlite", dsn(source, "ro", timeoutMS, false))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	snapshot, err := (&Store{db: db, path: source}).Backup(ctx, destination)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// BackupForUser permits the server's administrator to snapshot only a database
// exclusively owned by their principal. The local CLI can snapshot the entire database.
func (s *Store) BackupForUser(ctx context.Context, p memory.Principal, path string) (BackupInfo, error) {
	if !p.Admin || !p.Can("backup:write") {
		return BackupInfo{}, memory.ErrForbidden
	}
	return s.backup(ctx, path, &p)
}

func (s *Store) backup(ctx context.Context, path string, p *memory.Principal) (BackupInfo, error) {
	if path == "" {
		return BackupInfo{}, fmt.Errorf("%w: backup destination required", memory.ErrInvalid)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return BackupInfo{}, err
	}
	if strings.EqualFold(path, s.path) {
		return BackupInfo{}, fmt.Errorf("%w: backup destination is the active database", memory.ErrInvalid)
	}
	if p != nil {
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				return BackupInfo{}, fmt.Errorf("%w: backup destination is invalid", memory.ErrConflict)
			}
			// A job lease can expire after the snapshot was committed. Recover
			// that verified artifact instead of making another snapshot.
			return resumeBackup(ctx, path, p.UserID)
		} else if !errors.Is(err, os.ErrNotExist) {
			return BackupInfo{}, err
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".aivemem-snapshot-")
	if err != nil {
		return BackupInfo{}, err
	}
	defer os.Remove(temp.Name())
	if err := temp.Close(); err != nil {
		return BackupInfo{}, err
	}
	// VACUUM INTO reads one transactional snapshot and takes pending WAL commits into account.
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", temp.Name()); err != nil {
		return BackupInfo{}, err
	}
	if p != nil {
		if err := checkBackupOwner(ctx, temp.Name(), p.UserID); err != nil {
			return BackupInfo{}, err
		}
	}
	version, err := checkFile(ctx, temp.Name())
	if err != nil {
		return BackupInfo{}, err
	}
	bytes, hash, err := fileDigest(temp.Name())
	if err != nil {
		return BackupInfo{}, err
	}
	info := BackupInfo{Path: path, Size: bytes, SHA256: hash, SchemaVersion: version}
	if err := syncFile(temp.Name()); err != nil {
		return BackupInfo{}, err
	}
	if err := os.Link(temp.Name(), path); err != nil {
		return BackupInfo{}, err
	}
	if err := writeManifest(path, info); err != nil {
		return BackupInfo{}, errors.Join(err, os.Remove(path))
	}
	return info, nil
}

func resumeBackup(ctx context.Context, path, userID string) (BackupInfo, error) {
	if err := checkBackupOwner(ctx, path, userID); err != nil {
		return BackupInfo{}, err
	}
	version, err := checkFile(ctx, path)
	if err != nil {
		return BackupInfo{}, err
	}
	size, hash, err := fileDigest(path)
	if err != nil {
		return BackupInfo{}, err
	}
	info := BackupInfo{Path: path, Size: size, SHA256: hash, SchemaVersion: version}
	manifest, err := os.Open(path + ".sha256.json")
	if errors.Is(err, os.ErrNotExist) {
		return info, writeManifest(path, info)
	}
	if err != nil {
		return BackupInfo{}, err
	}
	defer manifest.Close()
	var expected BackupInfo
	if err := json.NewDecoder(io.LimitReader(manifest, 8192)).Decode(&expected); err != nil {
		return BackupInfo{}, err
	}
	if expected.Size != size || expected.SHA256 != hash || expected.SchemaVersion != version || expected.Path != filepath.Base(path) {
		return BackupInfo{}, fmt.Errorf("%w: existing backup manifest does not match snapshot", memory.ErrConflict)
	}
	return info, nil
}

func checkBackupOwner(ctx context.Context, path, userID string) error {
	db, err := sql.Open("sqlite", dsn(path, "ro", 5000, true))
	if err != nil {
		return err
	}
	defer db.Close()
	// Every owner-bearing table, including independent jobs and retained audit events,
	// participates in the backup access check.
	tables := []string{"projects", "memories", "audit_events", "embedding_indexes", "ingest_events", "jobs", "skills"}
	var hasDirectories bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='project_directories')").Scan(&hasDirectories); err != nil {
		return err
	}
	if hasDirectories {
		tables = append(tables, "project_directories")
	}
	for _, table := range tables {
		column := "user_id"
		switch table {
		case "embedding_indexes":
			column = "name"
		case "ingest_events", "jobs", "skills":
			column = "owner_id"
		}
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE "+column+"<>?)", userID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return memory.ErrForbidden
		}
	}
	return nil
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

func fileDigest(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	h := sha256.New()
	size, err := io.Copy(h, file)
	return size, hex.EncodeToString(h.Sum(nil)), err
}

func writeManifest(path string, info BackupInfo) error {
	manifest, err := os.CreateTemp(filepath.Dir(path), ".aivemem-manifest-")
	if err != nil {
		return err
	}
	defer os.Remove(manifest.Name())
	info.Path = filepath.Base(path)
	if err := json.NewEncoder(manifest).Encode(info); err != nil {
		_ = manifest.Close()
		return err
	}
	if err := errors.Join(manifest.Sync(), manifest.Close()); err != nil {
		return err
	}
	return os.Link(manifest.Name(), path+".sha256.json")
}

// Restore verifies the manifest, SQLite structure and content before publishing a new DB.
// Existing destinations are refused so an active or recoverable database cannot be overwritten.
func Restore(ctx context.Context, source, target string) error {
	if source == "" || target == "" {
		return fmt.Errorf("%w: restore source and target required", memory.ErrInvalid)
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	manifest, err := os.Open(source + ".sha256.json")
	if err != nil {
		return err
	}
	var info BackupInfo
	err = json.NewDecoder(io.LimitReader(manifest, 8192)).Decode(&info)
	if err := errors.Join(err, manifest.Close()); err != nil {
		return err
	}
	if info.Size < 100 || len(info.SHA256) != 64 {
		return errors.New("invalid backup manifest")
	}
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(target + suffix); err == nil {
			return fmt.Errorf("%w: restore destination already exists", memory.ErrConflict)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(target), ".aivemem-restore-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	h := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(temp, h), &contextReader{ctx: ctx, r: io.LimitReader(src, info.Size)})
	var extra [1]byte
	extraBytes, extraErr := src.Read(extra[:])
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		copyErr = errors.Join(copyErr, extraErr)
	}
	if err := errors.Join(copyErr, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	if size != info.Size || extraBytes != 0 || hex.EncodeToString(h.Sum(nil)) != info.SHA256 {
		return errors.New("backup content hash mismatch")
	}
	version, err := checkFile(ctx, temp.Name())
	if err != nil {
		return err
	}
	if version != info.SchemaVersion {
		return errors.New("backup schema version mismatch")
	}
	return os.Link(temp.Name(), target)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
