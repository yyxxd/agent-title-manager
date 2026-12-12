package engine

const schemaV23 = `
ALTER TABLE title_operations ADD COLUMN source_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE title_operations ADD COLUMN source_version TEXT NOT NULL DEFAULT '';
ALTER TABLE title_operations ADD COLUMN source_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE title_operations ADD COLUMN protection_epoch INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN next_attempt_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN write_started INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN write_receipt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE title_operations ADD COLUMN before_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE title_operations ADD COLUMN write_token TEXT NOT NULL DEFAULT '';
UPDATE events SET sync_status=CASE sync_status WHEN 'writing' THEN 'readback_required' ELSE 'recheck_required' END
WHERE sync_status IN ('writing','pending');
-- 旧队列中的模型任务尚无新版来源证据，历史记录仍可查阅。
UPDATE events SET status='interrupted',payload=NULL WHERE status='queued';
UPDATE events SET status='stale' WHERE status='claimed';
PRAGMA user_version=23;`
