package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/snowtraces/youyou/pkg/types"
)

func (s *Store) CreateMemory(m *types.Memory) error {
	if m == nil || strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Title) == "" || strings.TrimSpace(m.Content) == "" {
		return errors.New("memory id, title and content are required")
	}
	if m.Status == "" {
		m.Status = "active"
	}
	_, err := s.db.Exec(`INSERT INTO memories
		(id, memory_type, scope_id, topic_key, subject_key, title, content, source_type, source_id, importance, status, valid_until, access_count, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, string(m.MemoryType), nullable(m.ScopeID), m.TopicKey, m.SubjectKey, m.Title, m.Content, nullable(m.SourceType), nullable(m.SourceID),
		m.Importance, m.Status, nullableInt(m.ValidUntil), m.AccessCount, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create memory: %w", err)
	}
	return nil
}

func (s *Store) UpdateMemory(m *types.Memory) error {
	result, err := s.db.Exec(`UPDATE memories SET memory_type=?, scope_id=?, topic_key=?, subject_key=?, title=?, content=?, source_type=?,
		source_id=?, importance=?, status=?, valid_until=?, updated_at=? WHERE id=?`,
		string(m.MemoryType), nullable(m.ScopeID), m.TopicKey, m.SubjectKey, m.Title, m.Content, nullable(m.SourceType), nullable(m.SourceID),
		m.Importance, m.Status, nullableInt(m.ValidUntil), m.UpdatedAt, m.ID)
	if err != nil {
		return fmt.Errorf("update memory: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanMemory(scanner interface{ Scan(...any) error }, withScore bool) (*types.Memory, error) {
	var m types.Memory
	var memoryType, status string
	var scopeID, sourceType, sourceID sql.NullString
	var validUntil sql.NullInt64
	var score float64
	targets := []any{&m.ID, &memoryType, &scopeID, &m.TopicKey, &m.SubjectKey, &m.Title, &m.Content, &sourceType, &sourceID,
		&m.Importance, &status, &validUntil, &m.AccessCount, &m.CreatedAt, &m.UpdatedAt}
	if withScore {
		targets = append(targets, &score)
	}
	if err := scanner.Scan(targets...); err != nil {
		return nil, err
	}
	m.MemoryType = types.MemoryType(memoryType)
	m.Status = status
	m.ScopeID = nullString(scopeID)
	m.SourceType = nullString(sourceType)
	m.SourceID = nullString(sourceID)
	m.ValidUntil = nullInt(validUntil)
	if withScore {
		m.Score = -score
		if m.Score < 0 {
			m.Score = -m.Score
		}
	}
	return &m, nil
}

const memoryColumns = `m.id, m.memory_type, m.scope_id, m.topic_key, m.subject_key, m.title, m.content, m.source_type, m.source_id,
	m.importance, m.status, m.valid_until, m.access_count, m.created_at, m.updated_at`

func (s *Store) GetMemory(id string) (*types.Memory, error) {
	m, err := scanMemory(s.db.QueryRow(`SELECT `+memoryColumns+` FROM memories m WHERE m.id=?`, id), false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get memory: %w", err)
	}
	return m, nil
}

func (s *Store) DeleteMemory(id string) error {
	result, err := s.db.Exec(`DELETE FROM memories WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete memory: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListMemories(filter types.MemoryFilter) ([]types.Memory, error) {
	if filter.Limit <= 0 || filter.Limit > 200 {
		filter.Limit = 100
	}
	query := strings.TrimSpace(filter.Query)
	now := types.NowMS()
	filters := make([]string, 0, 5)
	filterArgs := make([]any, 0, 5)
	if filter.MemoryType != "" {
		filters = append(filters, "m.memory_type=?")
		filterArgs = append(filterArgs, string(filter.MemoryType))
	}
	if filter.ScopeID != "" {
		filters = append(filters, "m.scope_id=?")
		filterArgs = append(filterArgs, filter.ScopeID)
	}
	if filter.Status != "" {
		filters = append(filters, "m.status=?")
		filterArgs = append(filterArgs, filter.Status)
	}
	if filter.Status == "active" {
		filters = append(filters, "(m.valid_until IS NULL OR m.valid_until=0 OR m.valid_until>?)")
		filterArgs = append(filterArgs, now)
	}

	var rows *sql.Rows
	var err error
	usedFTS := query != "" && utf8.RuneCountInString(query) >= 3
	ftsScanned := false
	if usedFTS {
		conditions := append([]string{"memories_fts MATCH ?"}, filters...)
		ftsQuery := `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
		args := append([]any{ftsQuery}, filterArgs...)
		args = append(args, filter.Limit)
		rows, err = s.db.Query(`SELECT `+memoryColumns+`, bm25(memories_fts, 5.0, 1.0) AS rank
			FROM memories_fts JOIN memories m ON m.rowid=memories_fts.rowid
			WHERE `+strings.Join(conditions, " AND ")+`
			ORDER BY rank ASC, m.importance DESC, m.updated_at DESC LIMIT ?`, args...)
		if err == nil {
			ftsScanned = true
		}
	}
	if !usedFTS || err != nil {
		conditions := append([]string{}, filters...)
		args := append([]any{}, filterArgs...)
		if query != "" {
			conditions = append(conditions, "(m.title LIKE ? ESCAPE '\\' OR m.content LIKE ? ESCAPE '\\')")
			pattern := "%" + escapeLike(query) + "%"
			args = append(args, pattern, pattern)
		}
		if len(conditions) > 0 {
			querySQL := `SELECT ` + memoryColumns + ` FROM memories m WHERE ` + strings.Join(conditions, " AND ") +
				` ORDER BY m.importance DESC, m.updated_at DESC LIMIT ?`
			args = append(args, filter.Limit)
			rows, err = s.db.Query(querySQL, args...)
		} else {
			args = append(args, filter.Limit)
			rows, err = s.db.Query(`SELECT `+memoryColumns+` FROM memories m ORDER BY m.importance DESC, m.updated_at DESC LIMIT ?`, args...)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("list memories: %w", err)
	}
	defer rows.Close()
	out := make([]types.Memory, 0)
	for rows.Next() {
		m, err := scanMemory(rows, ftsScanned)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *Store) TouchMemories(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, types.NowMS())
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.db.Exec(`UPDATE memories SET access_count=access_count+1, updated_at=updated_at WHERE id IN (`+placeholders(len(ids))+`)`, args[1:]...)
	if err != nil {
		return fmt.Errorf("touch memories: %w", err)
	}
	return nil
}
