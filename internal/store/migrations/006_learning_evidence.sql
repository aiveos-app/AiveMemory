ALTER TABLE ingest_events ADD COLUMN occurred_at INTEGER;
CREATE INDEX ingest_events_by_visible_turn ON ingest_events(
    owner_id, runner_id,
    json_extract(CASE WHEN payload<>'' THEN payload ELSE '{}' END, '$.scope.project_id'),
    json_extract(CASE WHEN payload<>'' THEN payload ELSE '{}' END, '$.provider_id'),
    json_extract(CASE WHEN payload<>'' THEN payload ELSE '{}' END, '$.session_id'),
    json_extract(CASE WHEN payload<>'' THEN payload ELSE '{}' END, '$.turn_id')
) WHERE payload<>'';
ALTER TABLE automatic_memories ADD COLUMN manual_override INTEGER NOT NULL DEFAULT 0 CHECK(manual_override IN (0,1));
ALTER TABLE memory_feedback ADD COLUMN applicability TEXT NOT NULL DEFAULT '{}';
ALTER TABLE memory_feedback ADD COLUMN claim_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE memory_feedback ADD COLUMN result_event_id TEXT REFERENCES ingest_events(id) ON DELETE CASCADE;
ALTER TABLE memory_feedback ADD COLUMN recall_event_id TEXT REFERENCES ingest_events(id) ON DELETE CASCADE;
ALTER TABLE memory_feedback ADD COLUMN applied_version INTEGER;
CREATE INDEX memory_feedback_result_event ON memory_feedback(result_event_id) WHERE result_event_id IS NOT NULL;
CREATE INDEX memory_feedback_recall_event ON memory_feedback(recall_event_id) WHERE recall_event_id IS NOT NULL;

UPDATE automatic_memories SET manual_override=1 WHERE memory_id IN (
    SELECT object_id FROM audit_events
    WHERE action='memory.update' OR action='memory.supersede' OR action LIKE 'memory.review.%'
);
