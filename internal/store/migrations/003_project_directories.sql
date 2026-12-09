ALTER TABLE project_bindings ADD COLUMN directory_cwd TEXT NOT NULL DEFAULT '';
CREATE INDEX project_bindings_directory ON project_bindings(user_id,runner_id,directory_cwd)
    WHERE confirmed=1 AND directory_cwd<>'';

CREATE TABLE project_directories (
    id TEXT PRIMARY KEY, user_id TEXT NOT NULL, runner_id TEXT NOT NULL, cwd TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0,1)), default_project_id TEXT,
    FOREIGN KEY(user_id,default_project_id) REFERENCES projects(user_id,id),
    UNIQUE(user_id,runner_id,cwd)
);

CREATE TABLE project_directory_providers (
    directory_id TEXT NOT NULL REFERENCES project_directories(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL,
    PRIMARY KEY(directory_id,provider_id)
);
