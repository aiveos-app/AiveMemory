package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
)

var identifierPattern = regexp.MustCompile(`[a-zA-Z0-9_]+(?:[.\\/@:+-][a-zA-Z0-9_]+)*`)
var lexicalPattern = regexp.MustCompile(`[\pL\pN\pM_]+(?:[.\\/@:+-][\pL\pN\pM_]+)*`)

func identifiers(text string, limit int) []string {
	set := make(map[string]struct{})
	var terms []string
	for _, candidate := range identifierPattern.FindAllString(text, -1) {
		if len(candidate) > 200 || !strings.ContainsAny(candidate, `0123456789_.\/:+-@`) {
			continue
		}
		term := strings.ToLower(candidate)
		if _, ok := set[term]; ok {
			continue
		}
		set[term] = struct{}{}
		terms = append(terms, term)
		if len(terms) >= limit {
			break
		}
	}
	return terms
}

func hanTerms(text string, query bool, limit int) []string {
	var terms []string
	seen := make(map[string]struct{})
	emit := func(term string) {
		if _, ok := seen[term]; ok {
			return
		}
		seen[term] = struct{}{}
		terms = append(terms, term)
	}
	for _, chunk := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) {
		runes := []rune(chunk)
		for i := range runes {
			if !query || len(runes) == 1 {
				emit("han" + string(runes[i:i+1]))
			}
			for n := 2; n <= 3 && i+n <= len(runes); n++ {
				emit("han" + string(runes[i:i+n]))
			}
			if len(terms) >= limit {
				return terms[:limit]
			}
		}
	}
	return terms
}

func indexMemory(ctx context.Context, tx *sql.Tx, m memory.Memory) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_fts WHERE rowid=(SELECT rowid FROM memories WHERE id=?)`, m.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_identifiers WHERE memory_id=?`, m.ID); err != nil {
		return err
	}
	tags := strings.Join(m.Tags, " ")
	indexText := strings.Join([]string{m.Title, m.Summary, tags, m.TopicKey, m.Content}, " ")
	tech := identifiers(indexText, 512)
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_fts(rowid,memory_id,title,summary,tags,content,identifiers,unicode_terms)
		SELECT rowid,id,?,?,?,?,?,? FROM memories WHERE id=?`, m.Title, m.Summary, tags, m.Content,
		strings.Join(tech, " "), strings.Join(hanTerms(indexText, false, 8192), " "), m.ID); err != nil {
		return err
	}
	if len(tech) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_identifiers(memory_id,term) SELECT ?,value FROM json_each(?)`, m.ID, serialized(tech))
	return err
}

func lexicalExpression(query string) string {
	var tokens []string
	latinAndOther := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Han, r) {
			return ' '
		}
		return r
	}, query)
	// Keep punctuated identifiers in the same FTS phrase. Splitting SDK_G123 into
	// alternatives would make every document mentioning SDK enter the BM25 heap.
	for _, term := range lexicalPattern.FindAllString(latinAndOther, 24) {
		if len(term) <= 200 && strings.Trim(term, "_") != "" {
			tokens = append(tokens, `"`+term+`"`)
		}
	}
	for _, term := range hanTerms(query, true, 32) {
		tokens = append(tokens, `unicode_terms:"`+term+`"`)
	}
	return strings.Join(tokens, " OR ")
}

func searchInput(query string) error {
	if len(query) > 4096 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) {
		return fmt.Errorf("%w: invalid search query", memory.ErrInvalid)
	}
	return nil
}

func (s *Store) Lexical(ctx context.Context, p memory.Principal, query string, f memory.Filter) ([]memory.Memory, error) {
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	if err := searchInput(query); err != nil {
		return nil, err
	}
	where, args, err := scopedSQL(p, f, true)
	if err != nil {
		return nil, err
	}
	expression := lexicalExpression(query)
	if expression == "" {
		return []memory.Memory{}, nil
	}
	limit, offset := page(f.Limit, f.Offset)
	args = append(append([]any{expression}, args...), limit, offset)
	// CROSS JOIN places MATCH first; otherwise SQLite can drive an FTS lookup
	// once per row in the entire project based on the scope index.
	return s.selectMemories(ctx, p, `SELECT `+columns+` FROM memory_fts CROSS JOIN memories m ON m.rowid=memory_fts.rowid
		WHERE memory_fts MATCH ? AND `+where+` ORDER BY bm25(memory_fts,0,8,4,3,1,4,2),m.id LIMIT ? OFFSET ?`, args...)
}

func (s *Store) Exact(ctx context.Context, p memory.Principal, query string, f memory.Filter) ([]memory.Memory, error) {
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	if err := searchInput(query); err != nil {
		return nil, err
	}
	where, args, err := scopedSQL(p, f, true)
	if err != nil {
		return nil, err
	}
	terms := identifiers(query, 32)
	if len(terms) == 0 {
		return []memory.Memory{}, nil
	}
	limit, offset := page(f.Limit, f.Offset)
	args = append(append([]any{serialized(terms)}, args...), limit, offset)
	return s.selectMemories(ctx, p, `SELECT `+columns+` FROM (
		SELECT memory_id,count(*) AS hits FROM memory_identifiers WHERE term IN (SELECT value FROM json_each(?)) GROUP BY memory_id
	) x JOIN memories m ON m.id=x.memory_id WHERE `+where+` ORDER BY x.hits DESC,m.id LIMIT ? OFFSET ?`, args...)
}

func (s *Store) MarkRecalled(ctx context.Context, p memory.Principal, ids []string) error {
	if !p.Can("memory:read") {
		return memory.ErrForbidden
	}
	if len(ids) > 100 {
		return fmt.Errorf("%w: too many recall IDs", memory.ErrInvalid)
	}
	if len(ids) == 0 {
		return nil
	}
	where, args, err := scopedSQL(p, memory.Filter{}, false)
	if err != nil {
		return err
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE memories AS m SET last_used_at=?,recall_count=recall_count+1 WHERE id IN (SELECT value FROM json_each(?)) AND status='active' AND `+where,
			append([]any{timestamp(Now()), serialized(ids)}, args...)...)
		return err
	})
}
