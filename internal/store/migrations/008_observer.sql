-- Only events collected with learning enabled enter the observer.
CREATE TABLE observer_events (
    event_id TEXT PRIMARY KEY REFERENCES ingest_events(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    session_key TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    actor TEXT NOT NULL,
    directory_id TEXT NOT NULL,
    pending INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE INDEX observer_pending ON observer_events(owner_id,pending,project_id,session_key,turn_id);
CREATE INDEX observer_session ON observer_events(owner_id,project_id,session_key,turn_id);
CREATE TRIGGER observer_scrub AFTER UPDATE OF payload ON ingest_events WHEN NEW.payload=''
BEGIN
    DELETE FROM observer_events WHERE event_id=NEW.id;
END;
ALTER TABLE automatic_memories ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX automatic_age ON automatic_memories(owner_id,project_id,checked_at);
