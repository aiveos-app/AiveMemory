CREATE TABLE automatic_model_requests (
    event_id TEXT PRIMARY KEY REFERENCES ingest_events(id) ON DELETE CASCADE,
    principal TEXT NOT NULL,
    directory_id TEXT NOT NULL,
    last_attempt_at INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX jobs_extract_event ON jobs(event_id) WHERE type='extract';

-- Existing queued turn jobs already carry their authenticated principal. The
-- original directory is available for new requests only.
INSERT INTO automatic_model_requests(event_id,principal,directory_id,last_attempt_at)
SELECT e.id,j.principal,'',CASE WHEN j.attempt>0 THEN j.updated_at ELSE 0 END
FROM ingest_events e JOIN jobs j ON j.event_id=e.id AND j.type='extract' AND j.job_key=e.id
WHERE e.payload<>'' AND json_extract(e.payload,'$.kind')='turn_status'
  AND json_extract(e.payload,'$.summary')='Turn completed.';
