CREATE TABLE projects (
    id TEXT PRIMARY KEY, user_id TEXT NOT NULL, name TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('active','archived')), created_at TEXT NOT NULL,
    UNIQUE(user_id,id)
);
CREATE TABLE project_bindings (
    id TEXT PRIMARY KEY, project_id TEXT NOT NULL, user_id TEXT NOT NULL, runner_id TEXT NOT NULL,
    provider_id TEXT NOT NULL, cwd TEXT NOT NULL, confirmed INTEGER NOT NULL CHECK(confirmed IN (0,1)),
    FOREIGN KEY(user_id,project_id) REFERENCES projects(user_id,id) ON DELETE CASCADE,
    UNIQUE(user_id,runner_id,provider_id,cwd)
);
CREATE TABLE memories (
    id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL CHECK (scope_kind IN ('user','project','runner','agent','session')),
    user_id TEXT NOT NULL, project_id TEXT, runner_id TEXT NOT NULL DEFAULT '',
    provider_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', topic_key TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL CHECK(type IN ('episodic','semantic','preference','decision','lesson','procedural','reflection')),
    title TEXT NOT NULL, summary TEXT NOT NULL, content TEXT NOT NULL, tags TEXT NOT NULL, applicability TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('candidate','active','stale','superseded','archived','rejected')),
    confidence REAL NOT NULL CHECK(confidence BETWEEN 0 AND 1), importance REAL NOT NULL CHECK(importance BETWEEN 0 AND 1),
    version INTEGER NOT NULL CHECK(version > 0), created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
    valid_from TEXT, valid_until TEXT, last_used_at TEXT, recall_count INTEGER NOT NULL DEFAULT 0,
    success_count INTEGER NOT NULL DEFAULT 0, failure_count INTEGER NOT NULL DEFAULT 0, content_hash TEXT NOT NULL,
    FOREIGN KEY (user_id,project_id) REFERENCES projects(user_id,id)
);
CREATE INDEX memories_scope ON memories(user_id, project_id, scope_kind, status, updated_at DESC, id);
CREATE INDEX memories_identity ON memories(user_id, runner_id, provider_id, session_id, status);
CREATE INDEX memories_content ON memories(user_id, project_id, scope_kind, runner_id, provider_id, session_id, type, content_hash);
CREATE UNIQUE INDEX memories_current_topic ON memories(user_id, COALESCE(project_id,''), scope_kind, runner_id, provider_id, session_id, topic_key)
    WHERE topic_key <> '' AND status = 'active';
CREATE TABLE memory_revisions (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version INTEGER NOT NULL, snapshot TEXT NOT NULL, reason TEXT NOT NULL, author TEXT NOT NULL,
    created_at TEXT NOT NULL, PRIMARY KEY(memory_id,version)
);
CREATE TABLE memory_evidence (
    id TEXT PRIMARY KEY, memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    digest TEXT NOT NULL, payload TEXT NOT NULL, UNIQUE(memory_id,digest)
);
CREATE TABLE memory_feedback (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    evidence_id TEXT NOT NULL REFERENCES memory_evidence(id) ON DELETE CASCADE,
    event_key TEXT NOT NULL, event_digest TEXT NOT NULL, outcome TEXT NOT NULL,
    PRIMARY KEY(memory_id,evidence_id), UNIQUE(memory_id,event_key)
);
CREATE TABLE memory_relations (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    target_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('duplicate','conflict','supersedes','derived_from')),
    PRIMARY KEY(memory_id,target_id,kind), CHECK(memory_id <> target_id)
);
CREATE INDEX memory_relations_target ON memory_relations(target_id,kind);
CREATE TABLE memory_writes (
    actor TEXT NOT NULL, user_id TEXT NOT NULL, idempotency_key TEXT NOT NULL,
    digest TEXT NOT NULL, memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    PRIMARY KEY(user_id,actor,idempotency_key)
);
CREATE TABLE memory_embeddings (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL, fingerprint TEXT NOT NULL, dimension INTEGER NOT NULL CHECK(dimension > 0),
    vector BLOB NOT NULL CHECK(length(vector)=dimension*4), normalization TEXT NOT NULL,
    PRIMARY KEY(memory_id,revision,fingerprint)
);
CREATE INDEX memory_embeddings_fingerprint ON memory_embeddings(fingerprint,memory_id,revision);
CREATE TABLE embedding_indexes (
    name TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE VIRTUAL TABLE memory_fts USING fts5(
    memory_id UNINDEXED,title,summary,tags,content,identifiers,unicode_terms,
    tokenize='unicode61 remove_diacritics 2'
);
INSERT INTO memory_fts(memory_fts,rank) VALUES('secure-delete',1);
CREATE TABLE memory_identifiers (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    term TEXT NOT NULL, PRIMARY KEY(memory_id,term)
);
CREATE INDEX memory_identifiers_term ON memory_identifiers(term,memory_id);
CREATE TABLE audit_events (
    id INTEGER PRIMARY KEY, user_id TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL,
    object_id TEXT NOT NULL, result TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX audit_by_user ON audit_events(user_id,id DESC);

