CREATE TABLE ingest_events (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    runner_id TEXT NOT NULL,
    event_key TEXT NOT NULL,
    digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('recorded','queued','processed','failed','unavailable','canceled','expired')),
    payload TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    UNIQUE(owner_id, runner_id, event_key)
) STRICT;
CREATE INDEX ingest_event_retention_idx ON ingest_events(expires_at) WHERE payload <> '';

CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    type TEXT NOT NULL,
    scope TEXT NOT NULL,
    principal TEXT NOT NULL,
    job_key TEXT NOT NULL,
    request_digest TEXT NOT NULL,
    event_id TEXT REFERENCES ingest_events(id),
    params TEXT NOT NULL,
    result TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK(status IN ('queued','running','retry','succeeded','failed','canceled')),
    attempt INTEGER NOT NULL DEFAULT 0,
    next_run_at INTEGER NOT NULL,
    lease_until INTEGER NOT NULL DEFAULT 0,
    lease_token TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(owner_id, actor_id, type, job_key)
) STRICT;
CREATE INDEX jobs_claim_idx ON jobs(status,next_run_at,created_at);
CREATE INDEX jobs_lease_idx ON jobs(lease_until) WHERE status='running';
CREATE INDEX jobs_owner_idx ON jobs(owner_id,actor_id,created_at);

CREATE TABLE skills (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    name TEXT NOT NULL,
    published_version INTEGER,
    next_version INTEGER NOT NULL DEFAULT 1 CHECK(next_version > 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(owner_id,scope,name),
    FOREIGN KEY(id,published_version) REFERENCES skill_versions(skill_id,version)
) STRICT;
CREATE INDEX skills_owner_idx ON skills(owner_id,created_at);
CREATE TABLE skill_versions (
    skill_id TEXT NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('candidate','rejected','approved','published')),
    digest TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    sources TEXT NOT NULL,
    git_ref TEXT NOT NULL,
    created_by TEXT NOT NULL,
    reviewed_by TEXT NOT NULL DEFAULT '',
    review_reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    reviewed_at INTEGER NOT NULL DEFAULT 0,
    base_version INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY(skill_id,version),
    UNIQUE(skill_id,digest)
) STRICT;
CREATE TABLE skill_sources (
    skill_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    memory_version INTEGER NOT NULL,
    PRIMARY KEY(skill_id,version,memory_id),
    FOREIGN KEY(skill_id,version) REFERENCES skill_versions(skill_id,version) ON DELETE CASCADE
) STRICT;
CREATE INDEX skill_sources_memory_idx ON skill_sources(memory_id);
CREATE TABLE skill_evaluations (
    id TEXT PRIMARY KEY,
    skill_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    eval_key TEXT NOT NULL,
    request_digest TEXT NOT NULL,
    evaluator TEXT NOT NULL,
    reference TEXT NOT NULL,
    environment TEXT NOT NULL,
    passed INTEGER NOT NULL CHECK(passed IN (0,1)),
    created_at INTEGER NOT NULL,
    FOREIGN KEY(skill_id,version) REFERENCES skill_versions(skill_id,version) ON DELETE CASCADE,
    UNIQUE(skill_id,version,eval_key)
) STRICT;
CREATE TRIGGER purge_skill_memory_sources BEFORE DELETE ON memories
BEGIN
    UPDATE skills SET published_version=NULL WHERE (id,published_version) IN (
        SELECT skill_id,version FROM skill_sources WHERE memory_id=OLD.id
    );
    DELETE FROM skill_versions WHERE (skill_id,version) IN (
        SELECT skill_id,version FROM skill_sources WHERE memory_id=OLD.id
    );
END;
CREATE TRIGGER purge_ingest_memory_payload BEFORE DELETE ON memories
BEGIN
    UPDATE ingest_events SET payload='', status='expired' WHERE id IN (
        SELECT j.event_id FROM memory_writes w
        JOIN jobs j ON w.actor=j.actor_id AND w.user_id=j.owner_id
            AND substr(w.idempotency_key,1,length(j.id)+7)='model:'||j.id||':'
        WHERE w.memory_id=OLD.id AND j.event_id IS NOT NULL
    );
END;
