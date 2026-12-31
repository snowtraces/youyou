-- V1.3 feedback tuning: ordinary L2 actions are no longer interrupted by
-- default. Existing saved settings from V1.2 may explicitly contain false;
-- migrate that one-time so upgrades pick up the new default. Users can turn it
-- back off in Settings later; this migration is recorded and never reruns.
UPDATE settings
SET value_json = json_set(value_json, '$.auto_approve_l2', json('true'))
WHERE key = 'app_settings'
  AND json_valid(value_json)
  AND json_extract(value_json, '$.auto_approve_l2') = 0;
