-- V1.5: workspaces are bound per conversation and snapshotted per task.
-- Empty legacy values are backfilled lazily by the application at startup.
ALTER TABLE conversations ADD COLUMN workspace TEXT NOT NULL DEFAULT '';
ALTER TABLE conversations ADD COLUMN workspace_selected INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN workspace TEXT NOT NULL DEFAULT '';
