package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/snowtraces/youyou/pkg/types"
)

func (s *Store) CreateConversation(c *types.Conversation) error {
	if c == nil || strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Title) == "" {
		return errors.New("conversation id and title are required")
	}
	selected := !c.WorkspaceIsDefault && strings.TrimSpace(c.Workspace) != ""
	_, err := s.db.Exec(`INSERT INTO conversations(id, title, pinned, workspace, workspace_selected, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		c.ID, c.Title, boolToInt(c.Pinned), c.Workspace, boolToInt(selected), c.CreatedAt, c.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert conversation: %w", err)
	}
	return nil
}

func (s *Store) GetConversation(id string) (*types.Conversation, error) {
	var c types.Conversation
	var pinned, workspaceSelected int
	err := s.db.QueryRow(`SELECT c.id, c.title, c.pinned, c.workspace, c.workspace_selected, c.created_at, c.updated_at,
		COALESCE((SELECT content FROM messages m WHERE m.conversation_id=c.id ORDER BY created_at DESC, rowid DESC LIMIT 1),''),
		(SELECT COUNT(*) FROM messages m WHERE m.conversation_id=c.id)
		FROM conversations c WHERE c.id=?`, id).Scan(&c.ID, &c.Title, &pinned, &c.Workspace, &workspaceSelected, &c.CreatedAt, &c.UpdatedAt, &c.LastMessage, &c.MessageCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	c.Pinned = intToBool(pinned)
	c.WorkspaceIsDefault = !intToBool(workspaceSelected)
	return &c, nil
}

func (s *Store) ListConversations(limit int) ([]types.Conversation, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT c.id, c.title, c.pinned, c.workspace, c.workspace_selected, c.created_at, c.updated_at,
		COALESCE((SELECT content FROM messages m WHERE m.conversation_id=c.id ORDER BY created_at DESC, rowid DESC LIMIT 1),''),
		(SELECT COUNT(*) FROM messages m WHERE m.conversation_id=c.id)
		FROM conversations c ORDER BY c.pinned DESC, c.updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()
	out := make([]types.Conversation, 0)
	for rows.Next() {
		var c types.Conversation
		var pinned, workspaceSelected int
		if err := rows.Scan(&c.ID, &c.Title, &pinned, &c.Workspace, &workspaceSelected, &c.CreatedAt, &c.UpdatedAt, &c.LastMessage, &c.MessageCount); err != nil {
			return nil, err
		}
		c.Pinned = intToBool(pinned)
		c.WorkspaceIsDefault = !intToBool(workspaceSelected)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpdateConversation(c *types.Conversation) error {
	result, err := s.db.Exec(`UPDATE conversations SET title=?, pinned=?, updated_at=? WHERE id=?`,
		c.Title, boolToInt(c.Pinned), c.UpdatedAt, c.ID)
	if err != nil {
		return fmt.Errorf("update conversation: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetConversationWorkspace persists the effective folder and whether it was
// explicitly selected. Updating the binding does not touch chat recency or any
// task; existing tasks keep their own workspace snapshots.
func (s *Store) SetConversationWorkspace(id, workspace string, selected bool) error {
	result, err := s.db.Exec(`UPDATE conversations SET workspace=?, workspace_selected=? WHERE id=?`,
		workspace, boolToInt(selected), id)
	if err != nil {
		return fmt.Errorf("set conversation workspace: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteConversation(id string) error {
	result, err := s.db.Exec(`DELETE FROM conversations WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete conversation: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateMessage(m *types.Message) error {
	if m == nil || m.ConversationID == "" || m.Role == "" {
		return errors.New("message conversation and role are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO messages(id, conversation_id, role, content, task_id, created_at) VALUES (?,?,?,?,?,?)`,
		m.ID, m.ConversationID, m.Role, m.Content, nullable(m.TaskID), m.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert message: %w", err)
	}
	if _, err := tx.Exec(`UPDATE conversations SET updated_at=? WHERE id=?`, m.CreatedAt, m.ConversationID); err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	return tx.Commit()
}

func (s *Store) GetMessage(id string) (*types.Message, error) {
	var m types.Message
	var taskID sql.NullString
	err := s.db.QueryRow(`SELECT id, conversation_id, role, content, task_id, created_at FROM messages WHERE id=?`, id).
		Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &taskID, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.TaskID = nullString(taskID)
	return &m, nil
}

func (s *Store) ListMessages(conversationID string, limit int) ([]types.Message, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.Query(`SELECT id, conversation_id, role, content, task_id, created_at
		FROM messages WHERE conversation_id=? ORDER BY created_at ASC, rowid ASC LIMIT ?`, conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()
	out := make([]types.Message, 0)
	for rows.Next() {
		var m types.Message
		var taskID sql.NullString
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &taskID, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.TaskID = nullString(taskID)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListRecentMessages returns up to limit of the most recent messages in a
// conversation, ordered chronologically (oldest first).
func (s *Store) ListRecentMessages(conversationID string, limit int) ([]types.Message, error) {
	if limit <= 0 {
		limit = 40
	}
	rows, err := s.db.Query(`SELECT id, conversation_id, role, content, task_id, created_at
		FROM messages WHERE conversation_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`, conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent messages: %w", err)
	}
	defer rows.Close()
	out := make([]types.Message, 0)
	for rows.Next() {
		var m types.Message
		var taskID sql.NullString
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &taskID, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.TaskID = nullString(taskID)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (s *Store) AttachMessageToTask(messageID, taskID string) error {
	result, err := s.db.Exec(`UPDATE messages SET task_id=? WHERE id=?`, nullable(taskID), messageID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SearchMessages uses FTS5 trigram search for queries of at least three
// characters and falls back to substring matching for short queries.
func (s *Store) SearchMessages(query string, limit int) ([]types.Message, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []types.Message{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var rows *sql.Rows
	var err error
	if utf8.RuneCountInString(query) >= 3 {
		ftsQuery := `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
		rows, err = s.db.Query(`SELECT m.id, m.conversation_id, m.role, m.content, COALESCE(m.task_id,''), m.created_at
			FROM messages_fts JOIN messages m ON m.rowid=messages_fts.rowid
			WHERE messages_fts MATCH ? ORDER BY bm25(messages_fts) LIMIT ?`, ftsQuery, limit)
	}
	if utf8.RuneCountInString(query) < 3 || err != nil {
		rows, err = s.db.Query(`SELECT id, conversation_id, role, content, COALESCE(task_id,''), created_at
			FROM messages WHERE content LIKE ? ESCAPE '\' ORDER BY created_at DESC LIMIT ?`, "%"+escapeLike(query)+"%", limit)
	}
	if err != nil {
		return nil, fmt.Errorf("search messages: %w", err)
	}
	defer rows.Close()
	out := make([]types.Message, 0)
	for rows.Next() {
		var m types.Message
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &m.TaskID, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
