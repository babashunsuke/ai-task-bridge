-- 0002_retention.sql : 保持期間(クリーンアップ)のための記録
--
-- tasks.acknowledged_at は「元システム(Azure DevOps 等)へ結果を反映済み」で
-- あることが確認された日時です。acknowledge_result が成功した時点で記録します。
-- クリーンアップはこの値が入っているタスクだけを対象にするため、
-- 「ADO に未反映の証拠を消してしまう」事故を防げます。
ALTER TABLE tasks ADD COLUMN acknowledged_at TEXT;

-- クリーンアップ対象の抽出用(completed かつ反映済み)
CREATE INDEX IF NOT EXISTS idx_tasks_acknowledged
    ON tasks(status, acknowledged_at)
    WHERE acknowledged_at IS NOT NULL;

-- 成果物の削除状態。'deleted' はファイル実体を削除済みでメタデータのみ残る状態とし、
-- 取得時に 410 相当(Gone)を返せるようにする。
ALTER TABLE task_artifacts ADD COLUMN deleted_at TEXT;
