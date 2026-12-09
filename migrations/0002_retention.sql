-- 0002_retention.sql : bookkeeping for retention/cleanup
--
-- tasks.acknowledged_at records when the result was confirmed as published to
-- the source system (Azure DevOps, ...). It is set when acknowledge_result succeeds.
-- Cleanup only targets tasks that have this value, so evidence that was never
-- published is never deleted.
ALTER TABLE tasks ADD COLUMN acknowledged_at TEXT;

-- index for selecting cleanup targets (completed and acknowledged)
CREATE INDEX IF NOT EXISTS idx_tasks_acknowledged
    ON tasks(status, acknowledged_at)
    WHERE acknowledged_at IS NOT NULL;

-- Deletion state of an artifact. A non-NULL value means the file is gone and only
-- metadata remains, so retrieval can report it as gone.
ALTER TABLE task_artifacts ADD COLUMN deleted_at TEXT;
