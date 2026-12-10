package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
)

const columns = `m.id,m.scope_kind,m.user_id,COALESCE(m.project_id,''),m.runner_id,m.provider_id,m.session_id,m.topic_key,
 m.type,m.title,m.summary,m.content,m.tags,m.applicability,m.status,m.confidence,m.importance,m.version,
 m.created_at,m.updated_at,m.valid_from,m.valid_until,m.last_used_at,m.recall_count,m.success_count,m.failure_count`

type scanner interface{ Scan(...any) error }

func scanMemory(row scanner) (memory.Memory, error) {
	var m memory.Memory
	var tags, applicability, created, updated string
	var from, until, used sql.NullString
	err := row.Scan(&m.ID, &m.Scope.Kind, &m.Scope.UserID, &m.Scope.ProjectID, &m.Scope.RunnerID, &m.Scope.ProviderID, &m.Scope.SessionID, &m.TopicKey,
		&m.Type, &m.Title, &m.Summary, &m.Content, &tags, &applicability, &m.Status, &m.Confidence, &m.Importance, &m.Version,
		&created, &updated, &from, &until, &used, &m.RecallCount, &m.SuccessCount, &m.FailureCount)
	if errors.Is(err, sql.ErrNoRows) {
		return memory.Memory{}, memory.ErrNotFound
	}
	if err != nil {
		return memory.Memory{}, err
	}
	if err := json.Unmarshal([]byte(tags), &m.Tags); err != nil {
		return memory.Memory{}, err
	}
	if err := json.Unmarshal([]byte(applicability), &m.Applicability); err != nil {
		return memory.Memory{}, err
	}
	m.CreatedAt, err = parseTime(created)
	if err != nil {
		return memory.Memory{}, err
	}
	m.UpdatedAt, err = parseTime(updated)
	if err != nil {
		return memory.Memory{}, err
	}
	for _, field := range []struct {
		source sql.NullString
		target **time.Time
	}{{from, &m.ValidFrom}, {until, &m.ValidUntil}, {used, &m.LastUsedAt}} {
		if field.source.Valid {
			value, err := parseTime(field.source.String)
			if err != nil {
				return memory.Memory{}, err
			}
			*field.target = &value
		}
	}
	return m, nil
}

func scopedSQL(p memory.Principal, f memory.Filter, active bool) (string, []any, error) {
	if p.ID == "" || p.UserID == "" {
		return "", nil, memory.ErrForbidden
	}
	if f.Scope.UserID != "" && f.Scope.UserID != p.UserID {
		return "", nil, memory.ErrForbidden
	}
	fs := f.Scope
	fs.UserID = p.UserID
	if p.ProjectOnly {
		resolved, err := p.Resolve(fs)
		if err != nil {
			return "", nil, err
		}
		fs = resolved
	} else if !p.Allows(fs) {
		return "", nil, memory.ErrForbidden
	}
	if f.Status != "" && !memory.ValidStatus(f.Status) || f.Type != "" && !memory.ValidType(f.Type) {
		return "", nil, fmt.Errorf("%w: unknown memory filter", memory.ErrInvalid)
	}
	if fs.Kind != "" && !slices.Contains([]string{"user", "project", "runner", "agent", "session"}, fs.Kind) {
		return "", nil, fmt.Errorf("%w: unknown scope kind", memory.ErrInvalid)
	}
	if err := validApplicability(f.Applicability); err != nil {
		return "", nil, err
	}
	where := `m.user_id=?`
	args := []any{p.UserID}
	add := func(clause string, values ...any) {
		where += " AND " + clause
		args = append(args, values...)
	}
	if !p.Admin {
		add(`(m.project_id IS NULL OR m.project_id IN (SELECT value FROM json_each(?)))`, serialized(p.Projects))
		add(`m.runner_id IN ('',?) AND m.provider_id IN ('',?) AND m.session_id IN ('',?)`, p.RunnerID, p.ProviderID, p.SessionID)
	}
	if fs.Kind != "" {
		add(`m.scope_kind=?`, fs.Kind)
	}
	if fs.ProjectID != "" {
		if active && fs.Kind == "" {
			add(`(m.project_id IS NULL OR m.project_id=?)`, fs.ProjectID)
		} else {
			add(`m.project_id=?`, fs.ProjectID)
		}
	} else if active {
		// A search has one project context. Omission is safe for a single authorized project.
		if len(p.Projects) == 1 {
			add(`(m.project_id IS NULL OR m.project_id=?)`, p.Projects[0])
		} else {
			add(`m.project_id IS NULL`)
		}
	}
	if fs.RunnerID != "" {
		if active && fs.Kind == "" {
			add(`m.runner_id IN ('',?)`, fs.RunnerID)
		} else {
			add(`m.runner_id=?`, fs.RunnerID)
		}
	} else if active && p.Admin {
		add(`m.runner_id IN ('',?)`, p.RunnerID)
	}
	if fs.ProviderID != "" {
		if active && fs.Kind == "" {
			add(`m.provider_id IN ('',?)`, fs.ProviderID)
		} else {
			add(`m.provider_id=?`, fs.ProviderID)
		}
	} else if active && p.Admin {
		add(`m.provider_id IN ('',?)`, p.ProviderID)
	}
	if fs.SessionID != "" {
		if active && fs.Kind == "" {
			add(`m.session_id IN ('',?)`, fs.SessionID)
		} else {
			add(`m.session_id=?`, fs.SessionID)
		}
	} else if active && p.Admin {
		add(`m.session_id IN ('',?)`, p.SessionID)
	}
	if f.Type != "" {
		add(`m.type=?`, f.Type)
	}
	if active {
		now := timestamp(Now())
		add(`m.status='active' AND (m.valid_from IS NULL OR m.valid_from<=?) AND (m.valid_until IS NULL OR m.valid_until>?)`, now, now)
	}
	if f.Status != "" {
		add(`m.status=?`, f.Status)
	}
	if active || len(f.Applicability) > 0 {
		add(`NOT EXISTS (SELECT 1 FROM json_each(m.applicability) a WHERE a.key IS NOT NULL AND NOT EXISTS (SELECT 1 FROM json_each(?) b WHERE b.key=a.key AND b.value=a.value))`, serialized(f.Applicability))
	}
	return where, args, nil
}

type rowsQueryer interface {
	rowQueryer
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func get(ctx context.Context, q rowQueryer, p memory.Principal, id string) (memory.Memory, error) {
	where, args, err := scopedSQL(p, memory.Filter{}, false)
	if err != nil {
		return memory.Memory{}, err
	}
	return scanMemory(q.QueryRowContext(ctx, `SELECT `+columns+` FROM memories m WHERE m.id=? AND `+where, append([]any{id}, args...)...))
}

func (s *Store) Get(ctx context.Context, p memory.Principal, id string) (memory.Memory, error) {
	if !p.Can("memory:read") {
		return memory.Memory{}, memory.ErrForbidden
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return memory.Memory{}, err
	}
	defer tx.Rollback()
	m, err := get(ctx, tx, p, id)
	if err != nil {
		return memory.Memory{}, err
	}
	if err := hydrateMemory(ctx, tx, p, &m); err != nil {
		return memory.Memory{}, err
	}
	return m, tx.Commit()
}

func hydrateMemory(ctx context.Context, q rowsQueryer, p memory.Principal, m *memory.Memory) error {
	rows, err := q.QueryContext(ctx, `SELECT payload FROM memory_evidence WHERE memory_id=? ORDER BY id`, m.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var evidence memory.Evidence
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &evidence); err != nil {
			return err
		}
		m.Evidence = append(m.Evidence, evidence)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	where, args, err := scopedSQL(p, memory.Filter{}, false)
	if err != nil {
		return err
	}
	rows, err = q.QueryContext(ctx, `SELECT r.target_id,r.kind FROM memory_relations r JOIN memories m ON m.id=r.target_id WHERE r.memory_id=? AND `+where+` ORDER BY r.kind,r.target_id LIMIT 100`, append([]any{m.ID}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		item := memory.Relation{MemoryID: m.ID}
		if err := rows.Scan(&item.TargetID, &item.Kind); err != nil {
			return err
		}
		m.Relations = append(m.Relations, item)
	}
	return rows.Err()
}

func (s *Store) List(ctx context.Context, p memory.Principal, f memory.Filter) ([]memory.Memory, error) {
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	where, args, err := scopedSQL(p, f, false)
	if err != nil {
		return nil, err
	}
	limit, offset := page(f.Limit, f.Offset)
	return s.selectMemories(ctx, p, `SELECT `+columns+` FROM memories m WHERE `+where+` ORDER BY m.updated_at DESC,m.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

func (s *Store) ListWithTotal(ctx context.Context, p memory.Principal, f memory.Filter) ([]memory.Memory, int, error) {
	if !p.Can("memory:read") {
		return nil, 0, memory.ErrForbidden
	}
	where, args, err := scopedSQL(p, f, false)
	if err != nil {
		return nil, 0, err
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memories m WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, offset := page(f.Limit, f.Offset)
	items, err := selectMemories(ctx, tx, p, `SELECT `+columns+` FROM memories m WHERE `+where+
		` ORDER BY m.updated_at DESC,m.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	return items, total, err
}

func (s *Store) selectMemories(ctx context.Context, p memory.Principal, query string, args ...any) ([]memory.Memory, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return selectMemories(ctx, tx, p, query, args...)
}

func selectMemories(ctx context.Context, tx *sql.Tx, p memory.Principal, query string, args ...any) ([]memory.Memory, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]memory.Memory, 0)
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for index := range result {
		if err := hydrateMemory(ctx, tx, p, &result[index]); err != nil {
			return nil, err
		}
	}
	return result, tx.Commit()
}

func validApplicability(values map[string]string) error {
	if len(values) > 24 {
		return fmt.Errorf("%w: too many applicability labels", memory.ErrInvalid)
	}
	for k, v := range values {
		if !memory.ValidID(k) || !validText(v, 256, true) {
			return fmt.Errorf("%w: invalid applicability label", memory.ErrInvalid)
		}
	}
	return nil
}

func validText(value string, maxBytes int, required bool) bool {
	return len(value) <= maxBytes && (!required || strings.TrimSpace(value) != "") && utf8.ValidString(value) && !strings.ContainsRune(value, 0) && !memory.ContainsSecret(value)
}

func validateMemory(m memory.Memory) error {
	if !memory.ValidType(m.Type) || !memory.ValidStatus(m.Status) ||
		!validText(m.Title, 320, true) || !validText(m.Summary, 4096, false) ||
		!validText(m.Content, 32768, true) || !validText(m.TopicKey, 200, false) || len(m.Tags) > 32 ||
		math.IsNaN(m.Importance) || m.Importance < 0 || m.Importance > 1 ||
		m.ValidFrom != nil && m.ValidUntil != nil && !m.ValidFrom.Before(*m.ValidUntil) {
		return fmt.Errorf("%w: invalid memory type, content, labels, importance or validity", memory.ErrInvalid)
	}
	for _, tag := range m.Tags {
		if !validText(tag, 96, true) {
			return fmt.Errorf("%w: invalid tag", memory.ErrInvalid)
		}
	}
	return validApplicability(m.Applicability)
}

func normalizeEvidence(p memory.Principal, e memory.Evidence) (memory.Evidence, error) {
	if !memory.ValidID(e.Kind) || !validText(e.Reference, 512, false) || !validText(e.Summary, 2048, false) || e.Reference == "" && e.Summary == "" {
		return memory.Evidence{}, fmt.Errorf("%w: evidence requires a kind and source reference or summary", memory.ErrInvalid)
	}
	for _, pair := range []struct {
		actual  *string
		trusted string
	}{{&e.RunnerID, p.RunnerID}, {&e.ProviderID, p.ProviderID}, {&e.SessionID, p.SessionID}} {
		if (*pair.actual != "" && !memory.ValidID(*pair.actual)) || !p.Admin && *pair.actual != "" && *pair.actual != pair.trusted {
			return memory.Evidence{}, memory.ErrForbidden
		}
		if *pair.actual == "" {
			*pair.actual = pair.trusted
		}
	}
	for _, id := range []string{e.TurnID, e.ItemID} {
		if id != "" && !memory.ValidID(id) {
			return memory.Evidence{}, fmt.Errorf("%w: invalid evidence identity", memory.ErrInvalid)
		}
	}
	e.Trust = "reported"
	if p.Admin || p.Can("memory:verify") {
		if slices.Contains([]string{"user_confirmation", "test_result", "observed_result"}, e.Kind) && e.Reference != "" {
			e.Trust = "verified"
		}
	}
	e.ID = ""
	e.MemoryID = ""
	source := e.Reference
	if source == "" {
		source = strings.Join(strings.Fields(e.Summary), " ")
	}
	e.Digest = digest(serialized([]string{e.RunnerID, e.ProviderID, e.SessionID, e.TurnID, e.ItemID, e.Kind, source}))
	if e.ObservedAt.IsZero() {
		e.ObservedAt = Now()
	} else {
		e.ObservedAt = e.ObservedAt.UTC()
	}
	return e, nil
}

func addEvidence(ctx context.Context, tx *sql.Tx, memoryID string, e memory.Evidence) (memory.Evidence, error) {
	e.MemoryID = memoryID
	e.ID = NewID()
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_evidence(id,memory_id,digest,payload) VALUES(?,?,?,?) ON CONFLICT(memory_id,digest) DO NOTHING`, e.ID, memoryID, e.Digest, serialized(e))
	if err != nil {
		return memory.Evidence{}, err
	}
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM memory_evidence WHERE memory_id=? AND digest=?`, memoryID, e.Digest).Scan(&stored); err != nil {
		return memory.Evidence{}, err
	}
	if err := json.Unmarshal([]byte(stored), &e); err != nil {
		return memory.Evidence{}, err
	}
	return e, nil
}

func snapshot(ctx context.Context, tx *sql.Tx, p memory.Principal, m memory.Memory, reason string) error {
	m.Evidence = nil
	m.Relations = nil
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_revisions(memory_id,version,snapshot,reason,author,created_at) VALUES(?,?,?,?,?,?)`, m.ID, m.Version, serialized(m), reason, p.ID, timestamp(m.UpdatedAt))
	return err
}

func normalizedContent(content string) string {
	return strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n"))
}

func (s *Store) Create(ctx context.Context, p memory.Principal, d memory.Draft) (memory.Memory, error) {
	items, err := s.CreateBatch(ctx, p, []memory.Draft{d})
	if err != nil {
		return memory.Memory{}, err
	}
	return items[0], nil
}

// CreateBatch commits the entire set of model proposals or rolls it back.
func (s *Store) CreateBatch(ctx context.Context, p memory.Principal, drafts []memory.Draft) ([]memory.Memory, error) {
	if len(drafts) < 1 || len(drafts) > 24 {
		return nil, fmt.Errorf("%w: invalid batch size", memory.ErrInvalid)
	}
	result := make([]memory.Memory, 0, len(drafts))
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		for _, draft := range drafts {
			item, err := createMemory(ctx, tx, p, draft, "create", true)
			if err != nil {
				return err
			}
			result = append(result, item)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

func createMemory(ctx context.Context, tx *sql.Tx, p memory.Principal, d memory.Draft, reason string, deduplicate bool) (memory.Memory, error) {
	if !p.Can("memory:write") || d.Activate && !p.Can("memory:review") {
		return memory.Memory{}, memory.ErrForbidden
	}
	scope, err := p.Resolve(d.Scope)
	if err != nil {
		return memory.Memory{}, err
	}
	d.Scope = scope
	now := Now()
	m := memory.Memory{
		ID: NewID(), Scope: scope, TopicKey: strings.TrimSpace(d.TopicKey), Type: d.Type,
		Title: strings.TrimSpace(d.Title), Summary: strings.TrimSpace(d.Summary), Content: strings.TrimSpace(d.Content),
		Tags: d.Tags, Applicability: d.Applicability, Status: memory.Candidate, Confidence: 0.5, Importance: d.Importance,
		Version: 1, CreatedAt: now, UpdatedAt: now, ValidFrom: d.ValidFrom, ValidUntil: d.ValidUntil,
	}
	if d.Activate {
		m.Status = memory.Active
	}
	if m.Summary == "" {
		m.Summary = preview(m.Content, 480)
	}
	if err := validateMemory(m); err != nil {
		return memory.Memory{}, err
	}
	if !validText(d.IdempotencyKey, 256, false) || len(d.Evidence) > 24 || len(d.Relations) > 24 {
		return memory.Memory{}, fmt.Errorf("%w: memory write exceeds limits", memory.ErrInvalid)
	}
	evidence := make([]memory.Evidence, 0, len(d.Evidence))
	for _, item := range d.Evidence {
		normalized, err := normalizeEvidence(p, item)
		if err != nil {
			return memory.Memory{}, err
		}
		evidence = append(evidence, normalized)
	}
	if d.Activate && len(evidence) == 0 {
		return memory.Memory{}, fmt.Errorf("%w: activation requires evidence", memory.ErrInvalid)
	}
	inputHash := digest(serialized(d))
	contentHash := digest(normalizedContent(m.Content))
	err = func() error {
		if err := projectUsable(ctx, tx, scope.UserID, scope.ProjectID); err != nil {
			return err
		}
		if d.IdempotencyKey != "" {
			var hash, id string
			err := tx.QueryRowContext(ctx, `SELECT digest,memory_id FROM memory_writes WHERE user_id=? AND actor=? AND idempotency_key=?`, p.UserID, p.ID, d.IdempotencyKey).Scan(&hash, &id)
			switch {
			case err == nil:
				if hash != inputHash {
					return memory.ErrConflict
				}
				m, err = get(ctx, tx, p, id)
				if err != nil {
					return err
				}
				return hydrateMemory(ctx, tx, p, &m)
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		scopeArgs := []any{scope.UserID, nullableString(scope.ProjectID), scope.Kind, scope.RunnerID, scope.ProviderID, scope.SessionID}
		var duplicateID string
		err := sql.ErrNoRows
		if deduplicate && p.Can("memory:read") && len(d.Relations) == 0 {
			err = tx.QueryRowContext(ctx, `SELECT id FROM memories m WHERE user_id=? AND project_id IS ? AND scope_kind=? AND runner_id=? AND provider_id=? AND session_id=? AND type=? AND content_hash=? AND topic_key=? AND applicability=? AND status=? AND NOT EXISTS (
			    SELECT 1 FROM memory_relations r WHERE r.memory_id=m.id AND r.kind='derived_from'
			) ORDER BY created_at,id LIMIT 1`,
				append(scopeArgs, m.Type, contentHash, m.TopicKey, serialized(m.Applicability), m.Status)...).Scan(&duplicateID)
		}
		if err == nil {
			m, err = get(ctx, tx, p, duplicateID)
			if err != nil {
				return err
			}
			for _, item := range evidence {
				if _, err := addEvidence(ctx, tx, m.ID, item); err != nil {
					return err
				}
			}
			if err := saveWriteKey(ctx, tx, p, d.IdempotencyKey, inputHash, m.ID); err != nil {
				return err
			}
			if err := AuditTx(ctx, tx, p, "memory.deduplicate", m.ID); err != nil {
				return err
			}
			return hydrateMemory(ctx, tx, p, &m)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memories(id,scope_kind,user_id,project_id,runner_id,provider_id,session_id,topic_key,type,title,summary,content,tags,applicability,status,confidence,importance,version,created_at,updated_at,valid_from,valid_until,content_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			m.ID, scope.Kind, scope.UserID, nullableString(scope.ProjectID), scope.RunnerID, scope.ProviderID, scope.SessionID, m.TopicKey, m.Type, m.Title, m.Summary, m.Content,
			serialized(m.Tags), serialized(m.Applicability), m.Status, m.Confidence, m.Importance, m.Version, timestamp(m.CreatedAt), timestamp(m.UpdatedAt), nullableTime(m.ValidFrom), nullableTime(m.ValidUntil), contentHash); err != nil {
			return err
		}
		for _, item := range evidence {
			if _, err := addEvidence(ctx, tx, m.ID, item); err != nil {
				return err
			}
		}
		for _, relation := range d.Relations {
			if err := linkRelation(ctx, tx, p, m, relation); err != nil {
				return err
			}
		}
		if m.TopicKey != "" && m.Status == memory.Candidate {
			var conflictID string
			err := tx.QueryRowContext(ctx, `SELECT id FROM memories WHERE user_id=? AND project_id IS ? AND scope_kind=? AND runner_id=? AND provider_id=? AND session_id=? AND topic_key=? AND status='active'`, append(scopeArgs, m.TopicKey)...).Scan(&conflictID)
			if err == nil {
				if err := linkRelation(ctx, tx, p, m, memory.Relation{TargetID: conflictID, Kind: "conflict"}); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if err := indexMemory(ctx, tx, m); err != nil {
			return err
		}
		if err := snapshot(ctx, tx, p, m, reason); err != nil {
			return err
		}
		if err := saveWriteKey(ctx, tx, p, d.IdempotencyKey, inputHash, m.ID); err != nil {
			return err
		}
		if err := AuditTx(ctx, tx, p, "memory.create", m.ID); err != nil {
			return err
		}
		return hydrateMemory(ctx, tx, p, &m)
	}()
	return m, err
}

func preview(content string, limit int) string {
	content = strings.Join(strings.Fields(content), " ")
	if len(content) <= limit {
		return content
	}
	for limit > 0 && !utf8.RuneStart(content[limit]) {
		limit--
	}
	return content[:limit] + "…"
}

func saveWriteKey(ctx context.Context, tx *sql.Tx, p memory.Principal, key, hash, id string) error {
	if key == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_writes(actor,user_id,idempotency_key,digest,memory_id) VALUES(?,?,?,?,?)`, p.ID, p.UserID, key, hash, id)
	return err
}

func linkRelation(ctx context.Context, tx *sql.Tx, p memory.Principal, m memory.Memory, r memory.Relation) error {
	if !slices.Contains([]string{"duplicate", "conflict", "supersedes", "derived_from"}, r.Kind) || r.TargetID == m.ID {
		return fmt.Errorf("%w: invalid relation", memory.ErrInvalid)
	}
	target, err := get(ctx, tx, p, r.TargetID)
	if err != nil {
		return err
	}
	if target.Scope != m.Scope {
		return memory.ErrForbidden
	}
	if r.TargetVersion > 0 && target.Version != r.TargetVersion {
		return memory.ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_relations(memory_id,target_id,kind) VALUES(?,?,?) ON CONFLICT DO NOTHING`, m.ID, target.ID, r.Kind)
	return err
}

func (s *Store) Revisions(ctx context.Context, p memory.Principal, id string, limit, offset int) ([]memory.Revision, error) {
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	where, args, err := scopedSQL(p, memory.Filter{}, false)
	if err != nil {
		return nil, err
	}
	limit, offset = page(limit, offset)
	rows, err := s.reader.QueryContext(ctx, `SELECT r.version,r.snapshot,r.reason,r.author,r.created_at FROM memory_revisions r JOIN memories m ON m.id=r.memory_id WHERE m.id=? AND `+where+` ORDER BY r.version DESC LIMIT ? OFFSET ?`, append(append([]any{id}, args...), limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]memory.Revision, 0, limit)
	for rows.Next() {
		var revision memory.Revision
		var raw, created string
		if err := rows.Scan(&revision.Version, &raw, &revision.Reason, &revision.Author, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &revision.Snapshot); err != nil {
			return nil, err
		}
		revision.CreatedAt, err = parseTime(created)
		if err != nil {
			return nil, err
		}
		result = append(result, revision)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		if _, err := get(ctx, s.reader, p, id); err != nil {
			return nil, err
		}
	}
	return result, nil
}
