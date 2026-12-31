ALTER TABLE memories ADD COLUMN topic_key TEXT NOT NULL DEFAULT '';
ALTER TABLE memories ADD COLUMN subject_key TEXT NOT NULL DEFAULT '';

UPDATE memories SET topic_key = CASE memory_type
    WHEN 'user' THEN 'user.other'
    WHEN 'project' THEN 'project.other'
    WHEN 'experience' THEN 'project.experience'
    ELSE ''
END WHERE topic_key = '';

CREATE TABLE memory_nodes (
    id TEXT PRIMARY KEY,
    scope_type TEXT NOT NULL,
    scope_id TEXT NOT NULL DEFAULT '',
    parent_id TEXT,
    layer TEXT NOT NULL,
    topic_key TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active',
    dirty INTEGER NOT NULL DEFAULT 1,
    dirty_at INTEGER NOT NULL DEFAULT 0,
    pinned INTEGER NOT NULL DEFAULT 0,
    summary_attempts INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(scope_type, scope_id, layer, topic_key),
    FOREIGN KEY(parent_id) REFERENCES memory_nodes(id) ON DELETE CASCADE
);
CREATE INDEX idx_memory_nodes_scope ON memory_nodes(scope_type, scope_id, status);
CREATE INDEX idx_memory_nodes_dirty ON memory_nodes(dirty, dirty_at);

CREATE TABLE memory_batches (
    id TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    project_scope TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    after_row_id INTEGER NOT NULL DEFAULT 0,
    through_row_id INTEGER NOT NULL DEFAULT 0,
    not_before INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX idx_memory_batches_due ON memory_batches(status, not_before, created_at);
CREATE INDEX idx_memory_batches_conversation ON memory_batches(conversation_id, through_row_id);

CREATE TABLE memory_candidates (
    id TEXT PRIMARY KEY,
    batch_id TEXT NOT NULL,
    conversation_id TEXT NOT NULL DEFAULT '',
    memory_type TEXT NOT NULL DEFAULT '',
    scope_id TEXT NOT NULL DEFAULT '',
    topic_key TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL DEFAULT '',
    importance INTEGER NOT NULL DEFAULT 0,
    durability TEXT NOT NULL DEFAULT '',
    basis TEXT NOT NULL DEFAULT '',
    confidence TEXT NOT NULL DEFAULT '',
    subject_key TEXT NOT NULL DEFAULT '',
    evidence_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL,
    relation TEXT NOT NULL DEFAULT '',
    target_memory_id TEXT NOT NULL DEFAULT '',
    decision_rule TEXT NOT NULL DEFAULT '',
    decision_reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    FOREIGN KEY(batch_id) REFERENCES memory_batches(id) ON DELETE CASCADE
);
CREATE INDEX idx_memory_candidates_batch ON memory_candidates(batch_id, created_at);
CREATE INDEX idx_memory_candidates_status ON memory_candidates(status, created_at);

CREATE TABLE memory_sources (
    id TEXT PRIMARY KEY,
    memory_id TEXT NOT NULL,
    source_type TEXT NOT NULL DEFAULT '',
    source_id TEXT NOT NULL DEFAULT '',
    quote TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    FOREIGN KEY(memory_id) REFERENCES memories(id) ON DELETE CASCADE
);
CREATE INDEX idx_memory_sources_memory ON memory_sources(memory_id, created_at);

CREATE TABLE memory_revisions (
    id TEXT PRIMARY KEY,
    memory_id TEXT NOT NULL,
    old_title TEXT NOT NULL DEFAULT '',
    old_content TEXT NOT NULL DEFAULT '',
    old_topic_key TEXT NOT NULL DEFAULT '',
    old_subject_key TEXT NOT NULL DEFAULT '',
    old_importance INTEGER NOT NULL DEFAULT 0,
    old_status TEXT NOT NULL DEFAULT '',
    old_valid_until INTEGER NOT NULL DEFAULT 0,
    change_kind TEXT NOT NULL DEFAULT 'update',
    reason TEXT NOT NULL DEFAULT '',
    candidate_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    FOREIGN KEY(memory_id) REFERENCES memories(id) ON DELETE CASCADE
);
CREATE INDEX idx_memory_revisions_memory ON memory_revisions(memory_id, created_at);
