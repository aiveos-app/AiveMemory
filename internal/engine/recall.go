package engine

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/aiveos-app/aivememory/internal/memory"
)

func validateLessonRecall(in EventInput) error {
	if in.Kind != "lesson_recall" {
		if len(in.LessonReferences) != 0 {
			return fmt.Errorf("%w: unexpected lesson references", memory.ErrInvalid)
		}
		return nil
	}
	if in.Scope.Kind != "project" || in.Historical || in.ItemID != "lesson-context" || in.Summary != "Lesson context provided." ||
		len(in.LessonReferences) == 0 || len(in.LessonReferences) > 3 {
		return fmt.Errorf("%w: invalid lesson recall", memory.ErrInvalid)
	}
	seen := make(map[string]bool, len(in.LessonReferences))
	for _, ref := range in.LessonReferences {
		if !memory.ValidID(ref.MemoryID) || ref.Version < 1 || seen[ref.MemoryID] {
			return fmt.Errorf("%w: invalid lesson reference", memory.ErrInvalid)
		}
		seen[ref.MemoryID] = true
	}
	return nil
}

func checkLessonRecall(ctx context.Context, tx *sql.Tx, p memory.Principal, in EventInput) error {
	if in.Kind != "lesson_recall" {
		return nil
	}
	// A receipt identifies references offered to the provider and supplies no independent outcome evidence.
	const query = `SELECT EXISTS(SELECT 1 FROM memories m JOIN memory_revisions r ON r.memory_id=m.id
		WHERE m.id=? AND r.version=? AND m.user_id=? AND (m.type IN ('lesson','procedural','preference') OR (m.type='episodic' AND m.topic_key LIKE 'auto:handoff:%'))
		AND ((m.scope_kind='project' AND m.project_id=?) OR m.scope_kind='user'))`
	for _, ref := range in.LessonReferences {
		var visible bool
		if err := tx.QueryRowContext(ctx, query, ref.MemoryID, ref.Version, p.UserID, in.Scope.ProjectID).Scan(&visible); err != nil {
			return err
		}
		if !visible {
			return memory.ErrForbidden
		}
	}
	return nil
}
