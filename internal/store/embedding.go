package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func packVector(vector []float32) ([]byte, error) {
	if len(vector) == 0 || len(vector) > 8192 {
		return nil, fmt.Errorf("%w: invalid embedding dimension", memory.ErrInvalid)
	}
	var norm float64
	for _, value := range vector {
		norm += float64(value) * float64(value)
	}
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil, fmt.Errorf("%w: invalid embedding values", memory.ErrInvalid)
	}
	norm = math.Sqrt(norm)
	blob := make([]byte, 4*len(vector))
	for i, value := range vector {
		binary.LittleEndian.PutUint32(blob[4*i:], math.Float32bits(float32(float64(value)/norm)))
	}
	return blob, nil
}

// PutEmbedding is an internal write from the indexing worker. A superseded revision is rejected.
func (s *Store) PutEmbedding(ctx context.Context, id string, revision int64, fingerprint string, vector []float32) error {
	if !validText(fingerprint, 512, true) {
		return fmt.Errorf("%w: invalid embedding fingerprint", memory.ErrInvalid)
	}
	blob, err := packVector(vector)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT INTO memory_embeddings(memory_id,revision,fingerprint,dimension,vector,normalization)
			SELECT id,version,?,?,?,'l2-fp32-le' FROM memories WHERE id=? AND version=? AND status='active'
			ON CONFLICT(memory_id,revision,fingerprint) DO UPDATE SET dimension=excluded.dimension,vector=excluded.vector,normalization=excluded.normalization`,
			fingerprint, len(vector), blob, id, revision)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count == 0 {
			return memory.ErrConflict
		}
		return nil
	})
}

func (s *Store) UserEmbedding(ctx context.Context, p memory.Principal) (string, error) {
	if !p.Can("memory:read") {
		return "", memory.ErrForbidden
	}
	var fingerprint string
	err := s.reader.QueryRowContext(ctx, `SELECT fingerprint FROM embedding_indexes WHERE name=?`, p.UserID).Scan(&fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return fingerprint, err
}

func (s *Store) MissingEmbeddings(ctx context.Context, p memory.Principal, fingerprint string, limit int) ([]memory.Memory, error) {
	if !p.Admin || !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	if !validText(fingerprint, 512, true) {
		return nil, fmt.Errorf("%w: invalid embedding fingerprint", memory.ErrInvalid)
	}
	limit, _ = page(limit, 0)
	return s.selectMemories(ctx, p, `SELECT `+columns+` FROM memories m WHERE m.user_id=? AND m.status='active'
		AND NOT EXISTS (SELECT 1 FROM memory_embeddings e WHERE e.memory_id=m.id AND e.revision=m.version AND e.fingerprint=?)
		ORDER BY m.updated_at,m.id LIMIT ?`, p.UserID, fingerprint, limit)
}

func (s *Store) ActivateUserEmbedding(ctx context.Context, p memory.Principal, fingerprint string) error {
	if !p.Admin || !p.Can("memory:read") {
		return memory.ErrForbidden
	}
	if !validText(fingerprint, 512, true) {
		return fmt.Errorf("%w: invalid embedding fingerprint", memory.ErrInvalid)
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var missing bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memories m WHERE m.user_id=? AND m.status='active' AND NOT EXISTS
			(SELECT 1 FROM memory_embeddings e WHERE e.memory_id=m.id AND e.revision=m.version AND e.fingerprint=?))`, p.UserID, fingerprint).Scan(&missing); err != nil {
			return err
		}
		if missing {
			return fmt.Errorf("%w: new embedding index is incomplete", memory.ErrConflict)
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO embedding_indexes(name,fingerprint,updated_at) VALUES(?,?,?)
			ON CONFLICT(name) DO UPDATE SET fingerprint=excluded.fingerprint,updated_at=excluded.updated_at WHERE fingerprint<>excluded.fingerprint`,
			p.UserID, fingerprint, timestamp(Now()))
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_embeddings WHERE fingerprint<>? AND memory_id IN (SELECT id FROM memories WHERE user_id=?)`, fingerprint, p.UserID); err != nil {
			return err
		}
		return AuditTx(ctx, tx, p, "embedding.activate", fingerprint)
	})
}

func (s *Store) ScanEmbeddings(ctx context.Context, p memory.Principal, f memory.Filter, fingerprint string, dimension, limit int, consume func(string, int64, []float32) error) error {
	if !p.Can("memory:read") {
		return memory.ErrForbidden
	}
	if dimension < 1 || dimension > 8192 || limit < 1 || limit > 1_000_000 || consume == nil {
		return fmt.Errorf("%w: invalid vector scan limits", memory.ErrInvalid)
	}
	where, args, err := scopedSQL(p, f, true)
	if err != nil {
		return err
	}
	args = append(append([]any{fingerprint, dimension, p.UserID}, args...), limit+1)
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,m.version,e.vector FROM memory_embeddings e CROSS JOIN memories m ON m.id=e.memory_id AND m.version=e.revision
		WHERE e.fingerprint=? AND e.dimension=? AND e.fingerprint=(SELECT fingerprint FROM embedding_indexes WHERE name=?) AND `+where+` LIMIT ?`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	vector := make([]float32, dimension)
	var blob []byte
	var count int
	for rows.Next() {
		count++
		if count > limit {
			return fmt.Errorf("%w: configured vector scan limit exceeded", memory.ErrUnavailable)
		}
		var id string
		var version int64
		if err := rows.Scan(&id, &version, &blob); err != nil {
			return err
		}
		if len(blob) != dimension*4 {
			return errors.New("invalid stored vector size")
		}
		for i := range vector {
			vector[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[4*i:]))
		}
		if err := consume(id, version, vector); err != nil {
			return err
		}
	}
	return rows.Err()
}
