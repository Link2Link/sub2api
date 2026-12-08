-- Historical rows have no outbound snapshot. Leave them NULL.
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS platform_note TEXT;
