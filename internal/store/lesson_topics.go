package store

import (
	"context"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// ActiveKnowledgeTopics returns topics the requested scope currently defines.
func (s *Store) ActiveKnowledgeTopics(ctx context.Context, p memory.Principal, scope memory.Scope, topics []string, applicability map[string]string) (map[string]bool, error) {
	found := make(map[string]bool)
	if len(topics) == 0 {
		return found, nil
	}
	if !p.Can("memory:read") {
		return nil, memory.ErrForbidden
	}
	where, args, err := scopedSQL(p, memory.Filter{Scope: scope, Applicability: applicability}, true)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT m.topic_key FROM memories m WHERE `+where+
		` AND m.type IN ('lesson','preference') AND m.topic_key IN (SELECT value FROM json_each(?))`, append(args, serialized(topics))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var topic string
		if err := rows.Scan(&topic); err != nil {
			return nil, err
		}
		found[topic] = true
	}
	return found, rows.Err()
}
