package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/snowtraces/youyou/pkg/types"
)

// ---- Hierarchical memory nodes -------------------------------------------

const memoryNodeColumns = `id, scope_type, scope_id, parent_id, layer, topic_key, title, summary, status,
	dirty, dirty_at, pinned, summary_attempts, created_at, updated_at`

func scanMemoryNode(scanner interface{ Scan(...any) error }) (*types.MemoryNode, error) {
	var n types.MemoryNode
	var parentID sql.NullString
	var dirty, pinned int
	var dirtyAt int64
	err := scanner.Scan(&n.ID, &n.ScopeType, &n.ScopeID, &parentID, &n.Layer, &n.TopicKey, &n.Title, &n.Summary,
		&n.Status, &dirty, &dirtyAt, &pinned, &n.SummaryAttempts, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	n.ParentID = nullString(parentID)
	n.Dirty = intToBool(dirty)
	n.Pinned = intToBool(pinned)
	return &n, nil
}

// GetMemoryNode returns a node by id. dirty_at is intentionally internal and
// not part of the public node shape.
func (s *Store) GetMemoryNode(id string) (*types.MemoryNode, error) {
	node, err := scanMemoryNode(s.db.QueryRow(`SELECT `+memoryNodeColumns+` FROM memory_nodes WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get memory node: %w", err)
	}
	return node, nil
}

func (s *Store) GetMemoryNodeByKey(scopeType, scopeID, layer, topicKey string) (*types.MemoryNode, error) {
	node, err := scanMemoryNode(s.db.QueryRow(`SELECT `+memoryNodeColumns+` FROM memory_nodes
		WHERE scope_type=? AND scope_id=? AND layer=? AND topic_key=?`, scopeType, scopeID, layer, topicKey))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get memory node by key: %w", err)
	}
	return node, nil
}

// EnsureMemoryNode inserts a missing node and returns the existing or inserted
// row. Node ids are opaque; the unique key is scope+layer+topic.
func (s *Store) EnsureMemoryNode(scopeType, scopeID, layer, topicKey, parentID, title string, now int64) (*types.MemoryNode, error) {
	id := types.NewID("mnode")
	_, err := s.db.Exec(`INSERT INTO memory_nodes
		(id, scope_type, scope_id, parent_id, layer, topic_key, title, summary, status, dirty, dirty_at, pinned, summary_attempts, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,'','active',1,?,0,0,?,?)
		ON CONFLICT(scope_type, scope_id, layer, topic_key) DO NOTHING`,
		id, scopeType, scopeID, nullable(parentID), layer, topicKey, title, now, now, now)
	if err != nil {
		return nil, fmt.Errorf("ensure memory node: %w", err)
	}
	return s.GetMemoryNodeByKey(scopeType, scopeID, layer, topicKey)
}

func (s *Store) MarkMemoryNodeDirty(id string, forceUnpin bool, now int64) error {
	var result sql.Result
	var err error
	if forceUnpin {
		// A content change or deletion invalidates the old derived text at once;
		// keeping it only behind the dirty flag would leave it visible in
		// management views and risks leaking deleted content.
		result, err = s.db.Exec(`UPDATE memory_nodes SET dirty=1, dirty_at=?, summary_attempts=0, updated_at=?,
			pinned=0, summary='' WHERE id=?`, now, now, id)
	} else {
		result, err = s.db.Exec(`UPDATE memory_nodes SET dirty=1, dirty_at=?, summary_attempts=0, updated_at=? WHERE id=?`,
			now, now, id)
	}
	if err != nil {
		return fmt.Errorf("mark memory node dirty: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetMemoryNodeConsolidated stores a generated summary. When updateSummary is
// false (pinned user override) the summary text is preserved but dirty is
// cleared so the locked node can still participate in retrieval.
func (s *Store) SetMemoryNodeConsolidated(id string, summary string, updateSummary bool, now int64) error {
	var result sql.Result
	var err error
	if updateSummary {
		result, err = s.db.Exec(`UPDATE memory_nodes SET summary=?, dirty=0, summary_attempts=0, updated_at=? WHERE id=?`, summary, now, id)
	} else {
		result, err = s.db.Exec(`UPDATE memory_nodes SET dirty=0, summary_attempts=0, updated_at=? WHERE id=?`, now, id)
	}
	if err != nil {
		return fmt.Errorf("set memory node summary: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetMemoryNodeSummaryDirect overwrites a node summary without changing its
// dirty flag. RebuildNode uses it to erase stale text immediately before the
// asynchronous rebuild completes.
func (s *Store) SetMemoryNodeSummaryDirect(id, summary string) error {
	result, err := s.db.Exec(`UPDATE memory_nodes SET summary=? WHERE id=?`, summary, id)
	if err != nil {
		return fmt.Errorf("set memory node summary direct: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) FailMemoryNodeSummary(id string, attempts int, now int64) error {
	_, err := s.db.Exec(`UPDATE memory_nodes SET summary_attempts=?, updated_at=? WHERE id=?`, attempts, now, id)
	if err != nil {
		return fmt.Errorf("fail memory node summary: %w", err)
	}
	return nil
}

func (s *Store) SetMemoryNodeState(id, status string, pinned bool, now int64) error {
	result, err := s.db.Exec(`UPDATE memory_nodes SET status=?, pinned=?, updated_at=? WHERE id=?`, status, boolToInt(pinned), now, id)
	if err != nil {
		return fmt.Errorf("set memory node state: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListMemoryNodes returns all nodes for a scope ordered root first and topics
// by their topic key. Empty scopeType means all scopes.
func (s *Store) ListMemoryNodes(scopeType, scopeID string) ([]types.MemoryNode, error) {
	query := `SELECT ` + memoryNodeColumns + ` FROM memory_nodes`
	args := make([]any, 0, 2)
	if scopeType != "" {
		// A non-empty scopeType always means one exact scope. Empty scopeID is
		// meaningful: it is the global project scope (legacy project-memory
		// rows without scope_id) or the user scope.
		query += ` WHERE scope_type=? AND scope_id=?`
		args = append(args, scopeType, scopeID)
	}
	query += ` ORDER BY scope_type ASC, scope_id ASC, CASE layer WHEN 'root' THEN 0 ELSE 1 END, topic_key ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list memory nodes: %w", err)
	}
	defer rows.Close()
	out := make([]types.MemoryNode, 0)
	for rows.Next() {
		node, err := scanMemoryNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *node)
	}
	return out, rows.Err()
}

type MemoryScope struct {
	ScopeType string
	ScopeID   string
}

// ListDirtyMemoryScopes returns scopes whose active root is dirty and eligible
// for a summary call. A dirty topic always marks its root dirty too, so the
// root is the single due signal. Empty summaries (first build or manual
// rebuild) are due immediately; incremental rebuilds wait until
// root.dirty_at <= cutoff.
func (s *Store) ListDirtyMemoryScopes(cutoff int64, limit int) ([]MemoryScope, error) {
	if limit <= 0 {
		limit = 4
	}
	rows, err := s.db.Query(`SELECT r.scope_type, r.scope_id FROM memory_nodes r
		WHERE r.layer='root' AND r.status='active' AND r.dirty=1 AND r.summary_attempts<3
		  AND (r.summary='' OR r.dirty_at<=?)
		ORDER BY r.dirty_at ASC, r.scope_type ASC, r.scope_id ASC LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("list dirty memory scopes: %w", err)
	}
	defer rows.Close()
	out := make([]MemoryScope, 0, limit)
	for rows.Next() {
		var item MemoryScope
		if err := rows.Scan(&item.ScopeType, &item.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListMemoryTreeScopes returns all scopes that have tree nodes or tree-type
// facts.
func (s *Store) ListMemoryTreeScopes() ([]MemoryScope, error) {
	rows, err := s.db.Query(`
		SELECT scope_type, scope_id FROM memory_nodes WHERE scope_type IN ('user','project')
		UNION
		SELECT 'user', '' FROM memories WHERE memory_type='user'
		UNION
		SELECT 'project', COALESCE(scope_id,'') FROM memories WHERE memory_type IN ('project','experience')
		ORDER BY scope_type ASC, scope_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list memory tree scopes: %w", err)
	}
	defer rows.Close()
	var out []MemoryScope
	for rows.Next() {
		var item MemoryScope
		if err := rows.Scan(&item.ScopeType, &item.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListMemoryScopeFacts returns fact leaves that belong to one tree scope.
// For the user scope all user memories are global regardless of any historical
// scope_id. For project scopes both project and experience facts are included.
func (s *Store) ListMemoryScopeFacts(scopeType, scopeID, status string, limit int) ([]types.Memory, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	now := types.NowMS()
	query := `SELECT ` + memoryColumns + ` FROM memories m WHERE `
	args := make([]any, 0, 4)
	switch scopeType {
	case "user":
		query += `m.memory_type='user'`
	case "project":
		query += `m.memory_type IN ('project','experience') AND COALESCE(m.scope_id,'')=?`
		args = append(args, scopeID)
	default:
		return nil, fmt.Errorf("invalid memory scope type %q", scopeType)
	}
	if status != "" {
		query += ` AND m.status=?`
		args = append(args, status)
		if status == "active" {
			query += ` AND (m.valid_until IS NULL OR m.valid_until=0 OR m.valid_until>?)`
			args = append(args, now)
		}
	}
	query += ` ORDER BY m.topic_key ASC, m.importance DESC, m.updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list memory scope facts: %w", err)
	}
	defer rows.Close()
	out := make([]types.Memory, 0)
	for rows.Next() {
		m, err := scanMemory(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// ---- Sources and revisions ------------------------------------------------

type MemorySource struct {
	ID         string
	MemoryID   string
	SourceType string
	SourceID   string
	Quote      string
	CreatedAt  int64
}

func (s *Store) AddMemorySource(src *MemorySource) error {
	if src == nil || src.MemoryID == "" {
		return errors.New("memory source requires memory id")
	}
	if src.ID == "" {
		src.ID = types.NewID("msrc")
	}
	if src.CreatedAt == 0 {
		src.CreatedAt = types.NowMS()
	}
	_, err := s.db.Exec(`INSERT INTO memory_sources(id, memory_id, source_type, source_id, quote, created_at)
		VALUES (?,?,?,?,?,?)`, src.ID, src.MemoryID, src.SourceType, src.SourceID, src.Quote, src.CreatedAt)
	if err != nil {
		return fmt.Errorf("add memory source: %w", err)
	}
	return nil
}

func (s *Store) ListMemorySources(memoryID string) ([]MemorySource, error) {
	rows, err := s.db.Query(`SELECT id, memory_id, source_type, source_id, quote, created_at
		FROM memory_sources WHERE memory_id=? ORDER BY created_at ASC, rowid ASC`, memoryID)
	if err != nil {
		return nil, fmt.Errorf("list memory sources: %w", err)
	}
	defer rows.Close()
	out := make([]MemorySource, 0)
	for rows.Next() {
		var src MemorySource
		if err := rows.Scan(&src.ID, &src.MemoryID, &src.SourceType, &src.SourceID, &src.Quote, &src.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

type MemoryRevision struct {
	ID            string
	MemoryID      string
	OldTitle      string
	OldContent    string
	OldTopicKey   string
	OldSubjectKey string
	OldImportance int
	OldStatus     string
	OldValidUntil int64
	ChangeKind    string
	Reason        string
	CandidateID   string
	CreatedAt     int64
}

func (s *Store) AddMemoryRevision(rev *MemoryRevision) error {
	if rev == nil || rev.MemoryID == "" {
		return errors.New("memory revision requires memory id")
	}
	if rev.ID == "" {
		rev.ID = types.NewID("mrev")
	}
	if rev.CreatedAt == 0 {
		rev.CreatedAt = types.NowMS()
	}
	if rev.ChangeKind == "" {
		rev.ChangeKind = "update"
	}
	_, err := s.db.Exec(`INSERT INTO memory_revisions
		(id, memory_id, old_title, old_content, old_topic_key, old_subject_key, old_importance, old_status,
		 old_valid_until, change_kind, reason, candidate_id, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rev.ID, rev.MemoryID, rev.OldTitle, rev.OldContent, rev.OldTopicKey, rev.OldSubjectKey,
		rev.OldImportance, rev.OldStatus, rev.OldValidUntil, rev.ChangeKind, rev.Reason, rev.CandidateID, rev.CreatedAt)
	if err != nil {
		return fmt.Errorf("add memory revision: %w", err)
	}
	return nil
}

func (s *Store) ListMemoryRevisions(memoryID string) ([]MemoryRevision, error) {
	rows, err := s.db.Query(`SELECT id, memory_id, old_title, old_content, old_topic_key, old_subject_key,
		old_importance, old_status, old_valid_until, change_kind, reason, candidate_id, created_at
		FROM memory_revisions WHERE memory_id=? ORDER BY created_at DESC, rowid DESC`, memoryID)
	if err != nil {
		return nil, fmt.Errorf("list memory revisions: %w", err)
	}
	defer rows.Close()
	out := make([]MemoryRevision, 0)
	for rows.Next() {
		var rev MemoryRevision
		if err := rows.Scan(&rev.ID, &rev.MemoryID, &rev.OldTitle, &rev.OldContent, &rev.OldTopicKey,
			&rev.OldSubjectKey, &rev.OldImportance, &rev.OldStatus, &rev.OldValidUntil, &rev.ChangeKind,
			&rev.Reason, &rev.CandidateID, &rev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

// ---- Decision audit log ---------------------------------------------------

type MemoryCandidate struct {
	ID             string
	BatchID        string
	ConversationID string
	MemoryType     string
	ScopeID        string
	TopicKey       string
	Title          string
	Content        string
	Importance     int
	Durability     string
	Basis          string
	Confidence     string
	SubjectKey     string
	EvidenceJSON   string
	Status         string
	Relation       string
	TargetMemoryID string
	DecisionRule   string
	DecisionReason string
	CreatedAt      int64
}

func (s *Store) AddMemoryCandidate(c *MemoryCandidate) error {
	if c == nil || c.ID == "" || c.BatchID == "" || c.Status == "" {
		return errors.New("memory candidate requires id, batch and status")
	}
	if c.CreatedAt == 0 {
		c.CreatedAt = types.NowMS()
	}
	if strings.TrimSpace(c.EvidenceJSON) == "" {
		c.EvidenceJSON = "[]"
	}
	_, err := s.db.Exec(`INSERT INTO memory_candidates
		(id, batch_id, conversation_id, memory_type, scope_id, topic_key, title, content, importance,
		 durability, basis, confidence, subject_key, evidence_json, status, relation, target_memory_id,
		 decision_rule, decision_reason, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.BatchID, c.ConversationID, c.MemoryType, c.ScopeID, c.TopicKey, c.Title, c.Content,
		c.Importance, c.Durability, c.Basis, c.Confidence, c.SubjectKey, c.EvidenceJSON, c.Status,
		c.Relation, c.TargetMemoryID, c.DecisionRule, c.DecisionReason, c.CreatedAt)
	if err != nil {
		return fmt.Errorf("add memory candidate: %w", err)
	}
	return nil
}

func (s *Store) ListMemoryCandidatesByBatch(batchID string) ([]MemoryCandidate, error) {
	rows, err := s.db.Query(`SELECT id, batch_id, conversation_id, memory_type, scope_id, topic_key, title,
		content, importance, durability, basis, confidence, subject_key, evidence_json, status, relation,
		target_memory_id, decision_rule, decision_reason, created_at
		FROM memory_candidates WHERE batch_id=? ORDER BY created_at ASC, rowid ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("list memory candidates: %w", err)
	}
	defer rows.Close()
	out := make([]MemoryCandidate, 0)
	for rows.Next() {
		var c MemoryCandidate
		if err := rows.Scan(&c.ID, &c.BatchID, &c.ConversationID, &c.MemoryType, &c.ScopeID, &c.TopicKey,
			&c.Title, &c.Content, &c.Importance, &c.Durability, &c.Basis, &c.Confidence, &c.SubjectKey,
			&c.EvidenceJSON, &c.Status, &c.Relation, &c.TargetMemoryID, &c.DecisionRule, &c.DecisionReason,
			&c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ListMemoryCandidates(limit int) ([]MemoryCandidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, batch_id, conversation_id, memory_type, scope_id, topic_key, title,
		content, importance, durability, basis, confidence, subject_key, evidence_json, status, relation,
		target_memory_id, decision_rule, decision_reason, created_at
		FROM memory_candidates ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list memory candidates: %w", err)
	}
	defer rows.Close()
	out := make([]MemoryCandidate, 0)
	for rows.Next() {
		var c MemoryCandidate
		if err := rows.Scan(&c.ID, &c.BatchID, &c.ConversationID, &c.MemoryType, &c.ScopeID, &c.TopicKey,
			&c.Title, &c.Content, &c.Importance, &c.Durability, &c.Basis, &c.Confidence, &c.SubjectKey,
			&c.EvidenceJSON, &c.Status, &c.Relation, &c.TargetMemoryID, &c.DecisionRule, &c.DecisionReason,
			&c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- Extraction batches ---------------------------------------------------

type MemoryBatch struct {
	ID             string
	ConversationID string
	ProjectScope   string
	Status         string
	AfterRowID     int64
	ThroughRowID   int64
	NotBefore      int64
	Attempts       int
	Error          string
	CreatedAt      int64
	UpdatedAt      int64
}

type MessageRow struct {
	RowID int64
	types.Message
}

const memoryBatchColumns = `id, conversation_id, project_scope, status, after_row_id, through_row_id,
	not_before, attempts, error, created_at, updated_at`

func scanMemoryBatch(scanner interface{ Scan(...any) error }) (*MemoryBatch, error) {
	var b MemoryBatch
	err := scanner.Scan(&b.ID, &b.ConversationID, &b.ProjectScope, &b.Status, &b.AfterRowID, &b.ThroughRowID,
		&b.NotBefore, &b.Attempts, &b.Error, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// EnqueueMemoryBatch records a pending extraction window for a conversation.
// Multiple terminal tasks in the same idle window coalesce into one pending
// batch; a new window during processing starts a new batch after the earlier
// watermark.
func (s *Store) EnqueueMemoryBatch(conversationID, projectScope string, idleMS, now int64) (*MemoryBatch, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil, errors.New("memory batch requires conversation id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var latestRowID, latestCreatedAt, latestUserAt int64
	err = tx.QueryRow(`SELECT rowid, created_at FROM messages WHERE conversation_id=? ORDER BY rowid DESC LIMIT 1`, conversationID).
		Scan(&latestRowID, &latestCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("latest message for memory batch: %w", err)
	}
	err = tx.QueryRow(`SELECT COALESCE(MAX(created_at),0) FROM messages WHERE conversation_id=? AND role='user'`, conversationID).Scan(&latestUserAt)
	if err != nil {
		return nil, fmt.Errorf("latest user message for memory batch: %w", err)
	}
	if latestUserAt == 0 {
		return nil, ErrNotFound
	}
	notBefore := latestUserAt + idleMS
	if notBefore < now {
		notBefore = now
	}
	var pending MemoryBatch
	err = tx.QueryRow(`SELECT `+memoryBatchColumns+` FROM memory_batches
		WHERE conversation_id=? AND status='pending' ORDER BY created_at DESC, rowid DESC LIMIT 1`, conversationID).
		Scan(&pending.ID, &pending.ConversationID, &pending.ProjectScope, &pending.Status, &pending.AfterRowID,
			&pending.ThroughRowID, &pending.NotBefore, &pending.Attempts, &pending.Error, &pending.CreatedAt, &pending.UpdatedAt)
	if err == nil {
		if latestRowID > pending.ThroughRowID {
			pending.ThroughRowID = latestRowID
			pending.Attempts = 0
			pending.Error = ""
		}
		if notBefore > pending.NotBefore {
			pending.NotBefore = notBefore
		}
		if strings.TrimSpace(projectScope) != "" {
			pending.ProjectScope = strings.TrimSpace(projectScope)
		}
		pending.UpdatedAt = now
		if _, err := tx.Exec(`UPDATE memory_batches SET through_row_id=?, project_scope=?, not_before=?, attempts=?,
			error=?, updated_at=? WHERE id=?`,
			pending.ThroughRowID, pending.ProjectScope, pending.NotBefore, pending.Attempts, pending.Error, now, pending.ID); err != nil {
			return nil, fmt.Errorf("coalesce memory batch: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return &pending, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("find pending memory batch: %w", err)
	}
	var afterRowID int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(through_row_id),0) FROM memory_batches WHERE conversation_id=?`, conversationID).Scan(&afterRowID); err != nil {
		return nil, fmt.Errorf("memory batch watermark: %w", err)
	}
	batch := &MemoryBatch{
		ID: types.NewID("mbatch"), ConversationID: conversationID, ProjectScope: strings.TrimSpace(projectScope),
		Status: "pending", AfterRowID: afterRowID, ThroughRowID: latestRowID, NotBefore: notBefore,
		CreatedAt: now, UpdatedAt: now,
	}
	_, err = tx.Exec(`INSERT INTO memory_batches
		(id, conversation_id, project_scope, status, after_row_id, through_row_id, not_before, attempts, error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		batch.ID, batch.ConversationID, batch.ProjectScope, batch.Status, batch.AfterRowID, batch.ThroughRowID,
		batch.NotBefore, batch.Attempts, batch.Error, batch.CreatedAt, batch.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert memory batch: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return batch, nil
}

func (s *Store) GetMemoryBatch(id string) (*MemoryBatch, error) {
	batch, err := scanMemoryBatch(s.db.QueryRow(`SELECT `+memoryBatchColumns+` FROM memory_batches WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get memory batch: %w", err)
	}
	return batch, nil
}

// ClaimMemoryBatch atomically takes the oldest due pending batch in a
// conversation that has no active task.
func (s *Store) ClaimMemoryBatch(now int64) (*MemoryBatch, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	err = tx.QueryRow(`SELECT b.id FROM memory_batches b
		WHERE b.status='pending' AND b.not_before<=? AND b.attempts<3
		  AND NOT EXISTS (
			SELECT 1 FROM tasks t WHERE t.conversation_id=b.conversation_id
			  AND t.status IN ('PENDING','PLANNING','RUNNING','WAITING_APPROVAL','WAITING_INPUT','PAUSED','RETRYING')
		  )
		ORDER BY b.created_at ASC, b.rowid ASC LIMIT 1`, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select due memory batch: %w", err)
	}
	if _, err := tx.Exec(`UPDATE memory_batches SET status='processing', updated_at=? WHERE id=? AND status='pending'`, now, id); err != nil {
		return nil, fmt.Errorf("claim memory batch: %w", err)
	}
	batch, err := scanMemoryBatch(tx.QueryRow(`SELECT `+memoryBatchColumns+` FROM memory_batches WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return batch, nil
}

func (s *Store) ResetProcessingMemoryBatches(now int64) error {
	_, err := s.db.Exec(`UPDATE memory_batches SET status='pending', updated_at=? WHERE status='processing'`, now)
	if err != nil {
		return fmt.Errorf("reset processing memory batches: %w", err)
	}
	return nil
}

func (s *Store) AdvanceMemoryBatch(batchID string, afterRowID, now int64) error {
	_, err := s.db.Exec(`UPDATE memory_batches SET after_row_id=?, attempts=0, error='', updated_at=? WHERE id=?`, afterRowID, now, batchID)
	if err != nil {
		return fmt.Errorf("advance memory batch: %w", err)
	}
	return nil
}

func (s *Store) FinishMemoryBatch(batchID string, now int64) error {
	_, err := s.db.Exec(`UPDATE memory_batches SET status='done', error='', updated_at=? WHERE id=?`, now, batchID)
	if err != nil {
		return fmt.Errorf("finish memory batch: %w", err)
	}
	return nil
}

func (s *Store) FailMemoryBatch(batchID, message string, attempts int, retryAt, now int64) error {
	status := "pending"
	if attempts >= 3 {
		status = "failed"
	}
	_, err := s.db.Exec(`UPDATE memory_batches SET status=?, error=?, attempts=?, not_before=?, updated_at=? WHERE id=?`,
		status, message, attempts, retryAt, now, batchID)
	if err != nil {
		return fmt.Errorf("fail memory batch: %w", err)
	}
	return nil
}

// ListMessagesForMemoryBatch returns messages strictly after afterRowID and at
// most throughRowID in insertion order.
func (s *Store) ListMessagesForMemoryBatch(conversationID string, afterRowID, throughRowID int64) ([]MessageRow, error) {
	rows, err := s.db.Query(`SELECT rowid, id, conversation_id, role, content, task_id, created_at
		FROM messages WHERE conversation_id=? AND rowid>? AND rowid<=? ORDER BY rowid ASC`,
		conversationID, afterRowID, throughRowID)
	if err != nil {
		return nil, fmt.Errorf("list messages for memory batch: %w", err)
	}
	defer rows.Close()
	out := make([]MessageRow, 0)
	for rows.Next() {
		var row MessageRow
		var taskID sql.NullString
		if err := rows.Scan(&row.RowID, &row.ID, &row.ConversationID, &row.Role, &row.Content, &taskID, &row.CreatedAt); err != nil {
			return nil, err
		}
		row.TaskID = nullString(taskID)
		out = append(out, row)
	}
	return out, rows.Err()
}
