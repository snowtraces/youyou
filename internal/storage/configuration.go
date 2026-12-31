package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/snowtraces/youyou/pkg/types"
)

const modelColumns = `id, name, provider, base_url, model, api_key_ref, is_default, supports_tools,
	temperature, max_tokens, created_at, updated_at`

func scanModel(scanner interface{ Scan(...any) error }) (*types.ModelConfig, error) {
	var m types.ModelConfig
	var apiKeyRef sql.NullString
	var isDefault, supportsTools int
	err := scanner.Scan(&m.ID, &m.Name, &m.Provider, &m.BaseURL, &m.Model, &apiKeyRef, &isDefault, &supportsTools,
		&m.Temperature, &m.MaxTokens, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	m.APIKeyRef = nullString(apiKeyRef)
	m.IsDefault = intToBool(isDefault)
	m.SupportsTools = intToBool(supportsTools)
	m.HasAPIKey = m.APIKeyRef != ""
	return &m, nil
}

func (s *Store) CreateModelConfig(m *types.ModelConfig) error {
	if m == nil || m.ID == "" || m.Name == "" || m.BaseURL == "" || m.Model == "" {
		return errors.New("model id, name, base_url and model are required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if m.IsDefault {
		if _, err := tx.Exec(`UPDATE model_configs SET is_default=0`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO model_configs (`+modelColumns+`) VALUES (`+placeholders(12)+`)`,
		m.ID, m.Name, m.Provider, m.BaseURL, m.Model, nullable(m.APIKeyRef), boolToInt(m.IsDefault),
		boolToInt(m.SupportsTools), m.Temperature, m.MaxTokens, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create model config: %w", err)
	}
	return tx.Commit()
}

func (s *Store) UpdateModelConfig(m *types.ModelConfig) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if m.IsDefault {
		if _, err := tx.Exec(`UPDATE model_configs SET is_default=0 WHERE id<>?`, m.ID); err != nil {
			return err
		}
	}
	result, err := tx.Exec(`UPDATE model_configs SET name=?, provider=?, base_url=?, model=?, api_key_ref=?,
		is_default=?, supports_tools=?, temperature=?, max_tokens=?, updated_at=? WHERE id=?`,
		m.Name, m.Provider, m.BaseURL, m.Model, nullable(m.APIKeyRef), boolToInt(m.IsDefault),
		boolToInt(m.SupportsTools), m.Temperature, m.MaxTokens, m.UpdatedAt, m.ID)
	if err != nil {
		return fmt.Errorf("update model config: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) ListModelConfigs() ([]types.ModelConfig, error) {
	rows, err := s.db.Query(`SELECT ` + modelColumns + ` FROM model_configs ORDER BY is_default DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.ModelConfig, 0)
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *Store) GetModelConfig(id string) (*types.ModelConfig, error) {
	m, err := scanModel(s.db.QueryRow(`SELECT `+modelColumns+` FROM model_configs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) GetDefaultModel() (*types.ModelConfig, error) {
	m, err := scanModel(s.db.QueryRow(`SELECT ` + modelColumns + ` FROM model_configs ORDER BY is_default DESC, created_at ASC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) DeleteModelConfig(id string) error {
	result, err := s.db.Exec(`DELETE FROM model_configs WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("delete model config: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetSetting(key string, target any) (bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value_json FROM settings WHERE key=?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get setting: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), target); err != nil {
		return true, fmt.Errorf("decode setting: %w", err)
	}
	return true, nil
}

func (s *Store) SetSetting(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key, value_json, updated_at) VALUES (?,?,?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		key, string(raw), types.NowMS())
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	return nil
}

func (s *Store) GetToolConfig(name string) (*types.ToolConfig, error) {
	var c types.ToolConfig
	var enabled int
	var raw string
	err := s.db.QueryRow(`SELECT name, enabled, config_json FROM tool_configs WHERE name=?`, name).Scan(&c.Name, &enabled, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Enabled = intToBool(enabled)
	if err := json.Unmarshal([]byte(raw), &c.Config); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) ListToolConfigs() ([]types.ToolConfig, error) {
	rows, err := s.db.Query(`SELECT name, enabled, config_json FROM tool_configs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.ToolConfig, 0)
	for rows.Next() {
		var c types.ToolConfig
		var enabled int
		var raw string
		if err := rows.Scan(&c.Name, &enabled, &raw); err != nil {
			return nil, err
		}
		c.Enabled = intToBool(enabled)
		_ = json.Unmarshal([]byte(raw), &c.Config)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpsertToolConfig(c *types.ToolConfig) error {
	if c == nil || c.Name == "" {
		return errors.New("tool config name is required")
	}
	raw, err := json.Marshal(c.Config)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO tool_configs(name, enabled, config_json, updated_at) VALUES (?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET enabled=excluded.enabled, config_json=excluded.config_json, updated_at=excluded.updated_at`,
		c.Name, boolToInt(c.Enabled), string(raw), types.NowMS())
	if err != nil {
		return fmt.Errorf("upsert tool config: %w", err)
	}
	return nil
}

func (s *Store) CreateNotification(n *types.Notification) error {
	if n == nil || n.ID == "" {
		return errors.New("notification id is required")
	}
	_, err := s.db.Exec(`INSERT INTO notifications(id, title, body, kind, task_id, is_read, created_at)
		VALUES (?,?,?,?,?,?,?)`, n.ID, n.Title, n.Body, n.Kind, nullable(n.TaskID), boolToInt(n.Read), n.CreatedAt)
	if err != nil {
		return fmt.Errorf("create notification: %w", err)
	}
	return nil
}

func (s *Store) ListNotifications(limit int) ([]types.Notification, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, title, body, kind, task_id, is_read, created_at
		FROM notifications ORDER BY created_at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.Notification, 0)
	for rows.Next() {
		var n types.Notification
		var taskID sql.NullString
		var read int
		if err := rows.Scan(&n.ID, &n.Title, &n.Body, &n.Kind, &taskID, &read, &n.CreatedAt); err != nil {
			return nil, err
		}
		n.TaskID = nullString(taskID)
		n.Read = intToBool(read)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) MarkNotificationRead(id string) error {
	result, err := s.db.Exec(`UPDATE notifications SET is_read=1 WHERE id=?`, id)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateAgentSession(a *types.AgentSession) error {
	if a == nil || a.ID == "" || a.TaskID == "" || a.Adapter == "" {
		return errors.New("agent session id, task and adapter are required")
	}
	raw, err := encodeJSON(a.Metadata)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO agent_sessions(id, task_id, adapter, external_id, status, working_dir, metadata_json,
		started_at, updated_at, completed_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.TaskID, a.Adapter, nullable(a.ExternalID), a.Status, nullable(a.WorkingDir), raw,
		a.StartedAt, a.UpdatedAt, nullableInt(a.CompletedAt))
	if err != nil {
		return fmt.Errorf("create agent session: %w", err)
	}
	return nil
}

func scanAgentSession(scanner interface{ Scan(...any) error }) (*types.AgentSession, error) {
	var a types.AgentSession
	var externalID, workingDir sql.NullString
	var metadata sql.NullString
	var completedAt sql.NullInt64
	err := scanner.Scan(&a.ID, &a.TaskID, &a.Adapter, &externalID, &a.Status, &workingDir, &metadata,
		&a.StartedAt, &a.UpdatedAt, &completedAt)
	if err != nil {
		return nil, err
	}
	a.ExternalID = nullString(externalID)
	a.WorkingDir = nullString(workingDir)
	a.CompletedAt = nullInt(completedAt)
	if err := decodeJSON(metadata, &a.Metadata); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) UpdateAgentSession(a *types.AgentSession) error {
	raw, err := encodeJSON(a.Metadata)
	if err != nil {
		return err
	}
	result, err := s.db.Exec(`UPDATE agent_sessions SET external_id=?, status=?, working_dir=?, metadata_json=?,
		updated_at=?, completed_at=? WHERE id=?`, nullable(a.ExternalID), a.Status, nullable(a.WorkingDir), raw,
		a.UpdatedAt, nullableInt(a.CompletedAt), a.ID)
	if err != nil {
		return fmt.Errorf("update agent session: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListAgentSessionsByTask(taskID string) ([]types.AgentSession, error) {
	rows, err := s.db.Query(`SELECT id, task_id, adapter, external_id, status, working_dir, metadata_json,
		started_at, updated_at, completed_at FROM agent_sessions WHERE task_id=? ORDER BY started_at ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.AgentSession, 0)
	for rows.Next() {
		a, err := scanAgentSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) ListAgentSessionsByStatus(status string) ([]types.AgentSession, error) {
	rows, err := s.db.Query(`SELECT id, task_id, adapter, external_id, status, working_dir, metadata_json,
		started_at, updated_at, completed_at FROM agent_sessions WHERE status=? ORDER BY started_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.AgentSession, 0)
	for rows.Next() {
		a, err := scanAgentSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) UpsertDevice(d *types.Device) error {
	if d == nil || d.ID == "" || d.DeviceName == "" {
		return errors.New("device id and name are required")
	}
	_, err := s.db.Exec(`INSERT INTO devices(id, device_name, platform, device_type, status, last_seen_at, created_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET device_name=excluded.device_name,
		platform=excluded.platform, device_type=excluded.device_type, status=excluded.status, last_seen_at=excluded.last_seen_at`,
		d.ID, d.DeviceName, d.Platform, d.DeviceType, d.Status, nullableInt(d.LastSeenAt), d.CreatedAt)
	if err != nil {
		return fmt.Errorf("upsert device: %w", err)
	}
	return nil
}

func (s *Store) ListDevices() ([]types.Device, error) {
	rows, err := s.db.Query(`SELECT id, device_name, platform, device_type, status, last_seen_at, created_at FROM devices ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]types.Device, 0)
	for rows.Next() {
		var d types.Device
		var lastSeen sql.NullInt64
		if err := rows.Scan(&d.ID, &d.DeviceName, &d.Platform, &d.DeviceType, &d.Status, &lastSeen, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.LastSeenAt = nullInt(lastSeen)
		out = append(out, d)
	}
	return out, rows.Err()
}
