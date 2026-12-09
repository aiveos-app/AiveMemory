CREATE INDEX ingest_events_visible_by_owner ON ingest_events(owner_id, created_at DESC, id DESC) WHERE payload <> '';

CREATE TABLE observation_learning_evidence (
    event_id TEXT NOT NULL REFERENCES ingest_events(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    session_key TEXT NOT NULL,
    outcome INTEGER NOT NULL CHECK(outcome IN (0,1)),
    claim TEXT NOT NULL,
    PRIMARY KEY(event_id,topic)
) STRICT;
CREATE INDEX observation_learning_topic ON observation_learning_evidence(owner_id, topic, project_id, session_key);

CREATE TABLE observation_learning_sources (
    event_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    source_id TEXT NOT NULL REFERENCES ingest_events(id) ON DELETE CASCADE,
    PRIMARY KEY(event_id,topic,source_id),
    FOREIGN KEY(event_id,topic) REFERENCES observation_learning_evidence(event_id,topic) ON DELETE CASCADE
) STRICT;
CREATE INDEX observation_learning_source ON observation_learning_sources(source_id);

CREATE TABLE automatic_model_turns (
    event_id TEXT PRIMARY KEY REFERENCES ingest_events(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE automatic_memories (
    owner_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    memory_id TEXT REFERENCES memories(id) ON DELETE SET NULL,
    PRIMARY KEY(owner_id,project_id,topic)
) STRICT;
