-- NULL means no usage was captured (including turns recorded before this migration).
ALTER TABLE availability_turns
    ADD COLUMN IF NOT EXISTS token_usage JSONB;
