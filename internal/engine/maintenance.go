package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

const databaseTime = "2006-01-02T15:04:05.000000000Z"

const scopePredicate = "user_id=? AND scope_kind=? AND COALESCE(project_id,'')=? AND runner_id=? AND provider_id=? AND session_id=?"

func scopeParams(scope memory.Scope) []any {
	return []any{scope.UserID, scope.Kind, scope.ProjectID, scope.RunnerID, scope.ProviderID, scope.SessionID}
}

func (s *Service) maxMaintenance() int {
	if s.MaxMemories <= 0 {
		return 200
	}
	return min(s.MaxMemories, 1000)
}

func (s *Service) maintenanceLoop(ctx context.Context) {
	interval := 10 * time.Minute
	if s.MaintenanceInterval > 0 {
		interval = min(interval, s.MaintenanceInterval)
	}
	timer := time.NewTicker(interval)
	defer timer.Stop()
	for {
		if err := s.scheduleMaintenance(ctx); err != nil {
			s.report(errors.New("periodic maintenance scheduling failed"))
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *Service) scheduleMaintenance(ctx context.Context) error {
	p := s.MaintenancePrincipal
	if !p.Can("jobs:write") {
		return nil
	}
	now := store.Now()
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		// Handoffs contain short excerpts. Drop them with their source turn,
		// while retaining the independent evidence for durable practices.
		if err := expireHandoffs(ctx, tx, p, now); err != nil {
			return err
		}
		cleared, err := tx.ExecContext(ctx, "UPDATE ingest_events SET payload='',status=CASE WHEN status='recorded' THEN 'expired' ELSE status END WHERE owner_id=? AND expires_at<=? AND payload<>'' AND id NOT IN (SELECT event_id FROM jobs WHERE event_id IS NOT NULL AND status IN ('queued','retry','running'))",
			p.UserID, now.UnixMilli())
		if err != nil {
			return err
		}
		count, err := cleared.RowsAffected()
		if err == nil && count > 0 {
			return store.AuditTx(ctx, tx, p, "event.expire_payloads", "retention")
		}
		return err
	}); err != nil {
		return err
	}
	if s.MaintenanceInterval <= 0 {
		return nil
	}
	period := now.Truncate(s.MaintenanceInterval).Format(time.RFC3339Nano)
	rows, err := s.Store.Reader().QueryContext(ctx, "SELECT DISTINCT scope_kind,user_id,COALESCE(project_id,''),runner_id,provider_id,session_id FROM memories WHERE user_id=? AND status IN ('active','candidate','stale','superseded') ORDER BY 1,2,3,4,5,6", p.UserID)
	if err != nil {
		return err
	}
	var scopes []memory.Scope
	for rows.Next() {
		var scope memory.Scope
		if err := rows.Scan(&scope.Kind, &scope.UserID, &scope.ProjectID, &scope.RunnerID, &scope.ProviderID, &scope.SessionID); err != nil {
			rows.Close()
			return err
		}
		if p.Allows(scope) {
			scopes = append(scopes, scope)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, scope := range scopes {
		_, err := s.Enqueue(ctx, p, JobInput{Type: "consolidate", Scope: scope, Key: "maint:" + period + ":" + digest(scope)})
		if err != nil {
			return err
		}
		if s.LearningEnabled && s.Model != nil {
			_, err := s.Enqueue(ctx, p, JobInput{Type: "reflect", Scope: scope, Key: "reflection:" + period + ":" + digest(scope)})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

type maintenanceItem struct {
	ID      string
	Version int64
	Status  string
}

func (s *Service) consolidate(ctx context.Context, job Job) (any, error) {
	var input struct {
		Limit int `json:"limit,omitempty"`
	}
	if err := decodeStrict(job.Params, &input); err != nil {
		return nil, err
	}
	if !job.actor.Can("jobs:write") || !job.actor.Can("memory:review") {
		return nil, memory.ErrForbidden
	}
	if input.Limit <= 0 {
		input.Limit = s.maxMaintenance()
	}
	input.Limit = min(input.Limit, s.maxMaintenance())
	if s.LearningEnabled && job.actor.Admin && job.Type == "consolidate" {
		if err := s.ageLearning(ctx, job, input.Limit); err != nil {
			return nil, err
		}
	}
	params := scopeParams(job.Scope)
	now := store.Now()
	query := "SELECT id,version,status FROM memories WHERE " + scopePredicate +
		" AND status='active' AND valid_until<=? ORDER BY valid_until,id LIMIT ?"
	filter := append(append([]any{}, params...), now.Format(databaseTime), input.Limit)
	staleItems, err := s.maintenanceItems(ctx, query, filter...)
	if err != nil {
		return nil, err
	}
	result := map[string]int{"stale": 0, "archived": 0, "duplicates": 0, "conflicts": 0, "skill_jobs": 0}
	for _, item := range staleItems {
		_, err := s.Store.Review(ctx, job.actor, item.ID, memory.Review{Version: item.Version, Decision: "stale", Reason: "Recorded validity window expired."})
		if err == nil {
			result["stale"]++
		} else if !errors.Is(err, memory.ErrConflict) && !errors.Is(err, memory.ErrNotFound) {
			return nil, err
		}
	}
	if job.Type == "mark_stale" {
		return result, nil
	}
	remaining := input.Limit - len(staleItems)
	if remaining == 0 {
		return result, nil
	}

	query = "SELECT id,version,status FROM memories WHERE " + scopePredicate +
		" AND status IN ('stale','superseded') AND updated_at<=? ORDER BY updated_at,id LIMIT ?"
	filter = append(append([]any{}, params...), now.Add(-30*24*time.Hour).Format(databaseTime), remaining)
	archiveItems, err := s.maintenanceItems(ctx, query, filter...)
	if err != nil {
		return nil, err
	}
	for _, item := range archiveItems {
		_, err := s.Store.Review(ctx, job.actor, item.ID, memory.Review{Version: item.Version, Decision: "archive", Reason: "Preserve the history of stale or superseded knowledge."})
		if err == nil {
			result["archived"]++
		} else if !errors.Is(err, memory.ErrConflict) && !errors.Is(err, memory.ErrNotFound) {
			return nil, err
		}
	}
	remaining -= len(archiveItems)
	if remaining == 0 {
		return result, nil
	}
	if err := s.linkTopicCandidates(ctx, job, remaining, result); err != nil {
		return nil, err
	}
	if s.SkillGeneration && job.actor.Can("skills:propose") {
		count, err := s.scheduleRecurringSkills(ctx, job, min(remaining, 10))
		if err != nil {
			return nil, err
		}
		result["skill_jobs"] = count
	}
	return result, nil
}

func (s *Service) maintenanceItems(ctx context.Context, query string, params ...any) ([]maintenanceItem, error) {
	rows, err := s.Store.Reader().QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []maintenanceItem
	for rows.Next() {
		var item maintenanceItem
		if err := rows.Scan(&item.ID, &item.Version, &item.Status); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) linkTopicCandidates(ctx context.Context, job Job, limit int, result map[string]int) error {
	// Scope the current and candidate rows identically before comparing their topics or content.
	const queryTemplate = "WITH scoped AS (SELECT id,version,status,type,topic_key,content_hash,applicability FROM memories WHERE %s AND status IN ('active','candidate')) " +
		"SELECT c.id,c.version,a.id,a.version,CASE WHEN c.content_hash=a.content_hash THEN 'duplicate' ELSE 'conflict' END FROM scoped c JOIN scoped a " +
		" ON c.id<>a.id AND c.type=a.type AND c.applicability=a.applicability AND (c.content_hash=a.content_hash OR (c.topic_key<>'' AND c.topic_key=a.topic_key))" +
		" WHERE c.status='candidate' AND a.status='active' AND NOT EXISTS (SELECT 1 FROM memory_relations r WHERE r.memory_id=c.id AND r.target_id=a.id AND r.kind IN ('duplicate','conflict')) ORDER BY c.id,a.id LIMIT ?"
	rows, err := s.Store.Reader().QueryContext(ctx, fmt.Sprintf(queryTemplate, scopePredicate), append(scopeParams(job.Scope), limit)...)
	if err != nil {
		return err
	}
	type pair struct {
		candidate, active, kind string
		version, activeVersion  int64
	}
	var pairs []pair
	for rows.Next() {
		var item pair
		if err := rows.Scan(&item.candidate, &item.version, &item.active, &item.activeVersion, &item.kind); err != nil {
			rows.Close()
			return err
		}
		pairs = append(pairs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, item := range pairs {
		update := memory.Update{Version: item.version, Reason: "Compare candidate with currently verified knowledge.",
			Relations: []memory.Relation{{Kind: item.kind, TargetID: item.active, TargetVersion: item.activeVersion}}}
		if item.kind == "duplicate" {
			update.Reason = "Same normalized content and applicability as reviewed memory."
		}
		_, err := s.Store.Update(ctx, job.actor, item.candidate, update)
		if err == nil {
			if item.kind == "duplicate" {
				result["duplicates"]++
			} else {
				result["conflicts"]++
			}
		} else if !errors.Is(err, memory.ErrNotFound) && !errors.Is(err, memory.ErrConflict) {
			return err
		}
	}
	return nil
}

func (s *Service) scheduleRecurringSkills(ctx context.Context, job Job, limit int) (int, error) {
	// Group recurring lessons by the explicitly chosen topic prefix. Different versions of one fact alone are insufficient.
	const query = "SELECT m.id,m.version,m.topic_key,m.title,m.applicability FROM memories m WHERE " + scopePredicate +
		" AND status='active' AND type IN ('lesson','procedural') AND topic_key<>'' AND (valid_from IS NULL OR valid_from<=?) AND (valid_until IS NULL OR valid_until>?)" +
		" AND EXISTS (SELECT 1 FROM memory_evidence e WHERE e.memory_id=m.id AND json_extract(e.payload,'$.trust')='verified') ORDER BY m.updated_at DESC,m.id LIMIT ?"
	now := store.Now().Format(databaseTime)
	rows, err := s.Store.Reader().QueryContext(ctx, query, append(scopeParams(job.Scope), now, now, min(200, s.maxMaintenance()))...)
	if err != nil {
		return 0, err
	}
	type group struct {
		id, topic, title, labels string
		version                  int64
	}
	groups := make(map[string][]group)
	for rows.Next() {
		var item group
		if err := rows.Scan(&item.id, &item.version, &item.topic, &item.title, &item.labels); err != nil {
			rows.Close()
			return 0, err
		}
		prefix, _, _ := strings.Cut(item.topic, "/")
		if strings.HasPrefix(item.topic, "auto:") {
			switch {
			case strings.HasPrefix(item.topic, "auto:trace:"):
				prefix = "routine-" + digest(item.topic)[:12]
			case strings.HasPrefix(item.topic, "auto:workflow:edit:"):
				prefix = "verify-" + strings.TrimPrefix(item.topic, "auto:workflow:edit:")
			case strings.HasPrefix(item.topic, "auto:test:"):
				prefix = "verify-" + strings.TrimPrefix(item.topic, "auto:test:")
			default:
				continue
			}
			prefix += "-" + digest(item.labels)[:8]
		}
		if prefix == "" || prefix == item.topic {
			continue
		}
		groups[prefix] = append(groups[prefix], item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	count := 0
	for topic, items := range groups {
		if len(items) < 2 && !strings.HasPrefix(items[0].topic, "auto:trace:") || count >= limit {
			continue
		}
		name := topicSlug(topic)
		if !nameValid(name) || !descriptionValid(items[0].title) {
			continue
		}
		input := SkillInput{Name: name, Description: items[0].title}
		var sources []SkillSource
		for _, item := range items[:min(len(items), 6)] {
			input.MemoryIDs = append(input.MemoryIDs, item.id)
			sources = append(sources, SkillSource{MemoryID: item.id, Version: item.version})
		}
		data, _ := json.Marshal(input)
		_, err := s.Enqueue(ctx, job.actor, JobInput{Type: "propose_skill", Scope: job.Scope,
			Key: "skills:" + digest(job.Scope)[:16] + ":" + digest(sources), Params: data})
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func (s *Service) ageLearning(ctx context.Context, job Job, limit int) error {
	if job.Scope.Kind != "project" && job.Scope.Kind != "user" {
		return nil
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		now := store.Now()
		rows, err := tx.QueryContext(ctx, `SELECT a.topic FROM automatic_memories a JOIN memories m ON m.id=a.memory_id
		WHERE a.owner_id=? AND a.project_id=? AND a.manual_override=0 AND m.status IN ('candidate','active')
		AND a.checked_at<? AND a.topic NOT LIKE 'auto:preference:%' AND a.topic NOT LIKE 'auto:project:%'
		ORDER BY a.checked_at,a.topic LIMIT ?`, job.Scope.UserID, job.Scope.ProjectID, now.Add(-24*time.Hour).UnixMilli(), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		var topics []string
		for rows.Next() {
			var topic string
			if err := rows.Scan(&topic); err != nil {
				return err
			}
			topics = append(topics, topic)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, topic := range topics {
			if err := store.RefreshAutomaticMemory(ctx, tx, job.actor, job.Scope, topic); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE automatic_memories SET checked_at=? WHERE owner_id=? AND project_id=? AND topic=?", now.UnixMilli(), job.Scope.UserID, job.Scope.ProjectID, topic); err != nil {
				return err
			}
		}
		return nil
	})
}

func expireHandoffs(ctx context.Context, tx *sql.Tx, p memory.Principal, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `DELETE FROM observation_learning_evidence WHERE owner_id=? AND topic LIKE 'auto:handoff:%'
	 AND event_id IN (SELECT id FROM ingest_events WHERE owner_id=? AND expires_at<=?)
	 RETURNING project_id,topic`, p.UserID, p.UserID, now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := map[[2]string]bool{}
	for rows.Next() {
		var key [2]string
		if err := rows.Scan(&key[0], &key[1]); err != nil {
			return err
		}
		keys[key] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for key := range keys {
		if err := store.RefreshAutomaticMemory(ctx, tx, p, memory.Scope{Kind: "project", UserID: p.UserID, ProjectID: key[0]}, key[1]); err != nil {
			return err
		}
	}
	return nil
}
