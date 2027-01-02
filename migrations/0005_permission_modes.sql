-- Unify permission controls into two clear dimensions:
-- 1. permission_mode: l1 | l2 | l3 | l4 | full (full lifts directory scoping;
--    high-risk commands always require explicit approval).
-- 2. cua_permission_mode: conversation | full (desktop + browser/evaluate).
UPDATE settings
SET value_json = json_set(
  value_json,
  '$.permission_mode',
  CASE WHEN json_extract(value_json, '$.auto_approve_l2') = 0 THEN 'l1' ELSE 'l2' END
)
WHERE key = 'app_settings'
  AND json_valid(value_json)
  AND (json_extract(value_json, '$.permission_mode') IS NULL OR json_extract(value_json, '$.permission_mode') = '');

UPDATE settings
SET value_json = json_set(value_json, '$.cua_permission_mode', 'conversation')
WHERE key = 'app_settings'
  AND json_valid(value_json)
  AND (json_extract(value_json, '$.cua_permission_mode') IS NULL OR json_extract(value_json, '$.cua_permission_mode') = '');
