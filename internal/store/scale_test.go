package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
)

const scaleRows = 1_000_000

// TestStorageScale uses temporary databases. Enable it with AIVEMEM_SCALE_BENCH=1.
func TestStorageScale(t *testing.T) {
	if os.Getenv("AIVEMEM_SCALE_BENCH") != "1" {
		t.Skip("set AIVEMEM_SCALE_BENCH=1 to generate and measure the scale corpus")
	}
	s, path := openTest(t)
	p := project(t, s, admin, "scale-project")
	filter := memory.Filter{Scope: memory.Scope{ProjectID: p.ID}, Limit: 12}
	var previous int
	for _, rows := range []int{100_000, scaleRows} {
		now := time.Now()
		for first := previous + 1; first <= rows; first += 10_000 {
			if err := seedScale(t.Context(), s, p.ID, first, min(first+9_999, rows)); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("fts rows=%d cumulative_shape=%s seed_increment=%s", rows, "parallelism=1 top_k=12 1024 groups", time.Since(now))
		previous = rows
		query := func(index int) {
			group := (index * 137) % 1024
			text := fmt.Sprintf("SDK_G%04d", group)
			result, err := s.Lexical(t.Context(), admin, text, filter)
			if err != nil || len(result) != filter.Limit {
				t.Fatalf("FTS query %s results=%d err=%v", text, len(result), err)
			}
		}
		reportDurations(t, fmt.Sprintf("fts_%d", rows), 40, query)
		if rows == scaleRows {
			backupPath := filepath.Join(filepath.Dir(path), "scale.backup")
			now := time.Now()
			info, err := s.Backup(t.Context(), backupPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("backup rows=%d elapsed=%s bytes=%d sha256=%s", rows, time.Since(now), info.Size, info.SHA256)
			now = time.Now()
			restorePath := filepath.Join(filepath.Dir(path), "scale.restore")
			if err := Restore(t.Context(), backupPath, restorePath); err != nil {
				t.Fatal(err)
			}
			t.Logf("restore rows=%d elapsed=%s", rows, time.Since(now))
		}
	}

	previous = 0
	const fingerprint = "scale-fp32-512"
	for _, rows := range []int{10_000, 100_000, scaleRows} {
		now := time.Now()
		for first := previous + 1; first <= rows; first += 10_000 {
			if err := seedVectors(t.Context(), s, first, min(first+9_999, rows), fingerprint); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("vector rows=%d dimension=512 seed_increment=%s", rows, time.Since(now))
		previous = rows

		// This explicit activation lets the benchmark vary the number of vectors while
		// keeping a fixed-sized backing text corpus. Real reindex completion checks all rows.
		if err := s.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT OR IGNORE INTO embedding_indexes(name,fingerprint,updated_at) VALUES(?,?,?)`, admin.UserID, fingerprint, timestamp(Now()))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		reportDurations(t, fmt.Sprintf("vector_%d", rows), 12, func(index int) {
			var count int
			best := float32(-2)
			query := scaleVector(index)
			consume := func(_ string, _ int64, vector []float32) error {
				var dot float32
				for i, v := range vector {
					dot += query[i] * v
				}
				best = max(best, dot)
				count++
				return nil
			}
			err := s.ScanEmbeddings(t.Context(), admin, filter, fingerprint, len(query), rows, consume)
			if err != nil || count != rows || best < 0 || math.IsNaN(float64(best)) {
				t.Fatalf("vector scan rows=%d best=%f error=%v", count, best, err)
			}
		})
	}
	if _, err := s.db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("final bytes=%d platform=%s/%s go=%s logical_cores=%d", file.Size(), runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU())
}

func seedScale(ctx context.Context, s *Store, projectID string, first, last int) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		ts := timestamp(Now())
		if _, err := tx.ExecContext(ctx, `WITH RECURSIVE sequence(n) AS (VALUES(?) UNION ALL SELECT n+1 FROM sequence WHERE n < ?)
			INSERT INTO memories(rowid,id,scope_kind,user_id,project_id,topic_key,type,title,summary,content,tags,applicability,
			status,confidence,importance,version,created_at,updated_at,content_hash)
			SELECT n,printf('memory-%08d',n),'project',?,?,'','lesson',printf('Build SDK_G%04d',n%1024),
				'工程审查和测试根据已确认的平台文档执行',
				printf('Sample trial %d recorded build output for SDK_G%04d and a confirmed verification result.',n,n%1024),
				'["build"]','{}','active',0.66,0.5,1,?,?,printf('%064x',n) FROM sequence`, first, last, admin.UserID, projectID, ts, ts); err != nil {
			return err
		}
		queries := []string{
			`INSERT INTO memory_fts(rowid,memory_id,title,summary,tags,content,identifiers,unicode_terms)
				SELECT rowid,id,title,summary,'build',content,printf('SDK_G%04d',rowid%1024),'han工程 han审查 han测试'
				FROM memories WHERE rowid BETWEEN ? AND ?`,
			`INSERT INTO memory_identifiers(memory_id,term) SELECT id,printf('sdk_g%04d',rowid%1024) FROM memories WHERE rowid BETWEEN ? AND ?`,
			`INSERT INTO memory_revisions(memory_id,version,snapshot,reason,author,created_at)
				SELECT id,1,json_object('id',id,'version',1,'title',title,'content',content),'benchmark seed','benchmark',created_at
				FROM memories WHERE rowid BETWEEN ? AND ?`,
			`INSERT INTO memory_evidence(id,memory_id,digest,payload)
				SELECT id || '-evidence',id,content_hash,json_object('kind','test_result','reference',printf('report:%d',rowid))
				FROM memories WHERE rowid BETWEEN ? AND ?`,
		}
		for _, query := range queries {
			if _, err := tx.ExecContext(ctx, query, first, last); err != nil {
				return err
			}
		}
		return nil
	})
}

func scaleVector(index int) []float32 {
	vector := make([]float32, 512)
	var norm float32
	for i := range vector {
		value := float32((i*7349+index*1103)%101 - 50)
		vector[i] = value
		norm += value * value
	}
	for i := range vector {
		vector[i] /= float32(math.Sqrt(float64(norm)))
	}
	return vector
}

func seedVectors(ctx context.Context, s *Store, first, last int, fingerprint string) error {
	return s.Write(ctx, func(tx *sql.Tx) error {
		for group := range 8 {
			blob, err := packVector(scaleVector(group))
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO memory_embeddings(memory_id,revision,fingerprint,dimension,vector,normalization)
				SELECT id,version,?,512,?,'l2-fp32-le' FROM memories WHERE rowid BETWEEN ? AND ? AND rowid%8=?`,
				fingerprint, blob, first, last, group)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func reportDurations(t *testing.T, name string, samples int, run func(int)) {
	t.Helper()
	run(0)
	durations := make([]time.Duration, 0, samples)
	for i := 1; i <= samples; i++ {
		start := time.Now()
		run(i)
		durations = append(durations, time.Since(start))
	}
	slices.Sort(durations)
	quantile := func(percent int) time.Duration {
		return durations[(samples*percent+99)/100-1]
	}
	t.Logf("%s samples=%d p50=%s p95=%s p99=%s", name, samples, quantile(50), quantile(95), quantile(99))
}
