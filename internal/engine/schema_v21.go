package engine

const schemaV21 = `
ALTER TABLE events ADD COLUMN queue_position INTEGER;
-- Repair records already migrated by the first implementation of v20. Both
-- states stay out of the automatic writers, with the original error restored.
UPDATE events SET
  sync_status=CASE
    WHEN sync_status='writing' OR sync_error='historical_write_unverified:writing' OR sync_error GLOB 'historical_write_unverified:writing:*'
    THEN 'readback_required' ELSE 'recheck_required' END,
  sync_error=CASE
    WHEN sync_status IN ('pending','writing') THEN sync_error
    WHEN sync_error GLOB 'historical_write_unverified:writing:*' THEN substr(sync_error,length('historical_write_unverified:writing:')+1)
    WHEN sync_error GLOB 'historical_write_unverified:pending:*' THEN substr(sync_error,length('historical_write_unverified:pending:')+1)
    ELSE '' END
WHERE sync_status IN ('pending','writing') OR sync_status='stale' AND (
  sync_error IN ('historical_write_unverified:pending','historical_write_unverified:writing') OR
  sync_error GLOB 'historical_write_unverified:pending:*' OR sync_error GLOB 'historical_write_unverified:writing:*'
);
PRAGMA user_version=21;`
