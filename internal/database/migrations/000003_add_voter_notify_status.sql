-- 000003_add_voter_notify_status.sql
ALTER TABLE voters ADD COLUMN IF NOT EXISTS notify_status VARCHAR(20) NOT NULL DEFAULT 'pending';
ALTER TABLE voters ADD COLUMN IF NOT EXISTS notified_at TIMESTAMP WITH TIME ZONE;
CREATE INDEX IF NOT EXISTS idx_voters_notify_status ON voters(notify_status);
