-- Bind a turn's idempotency key to its attached image. Store only the digest,
-- never the image or its data URL; existing text turns keep an empty digest.
ALTER TABLE availability_turns
    ADD COLUMN IF NOT EXISTS input_image_digest TEXT NOT NULL DEFAULT '';
