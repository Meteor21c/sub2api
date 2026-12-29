-- Store bounded preview thumbnails/URLs for image-generation turns; NULL
-- means no output images were produced (including turns recorded before this
-- migration).
ALTER TABLE availability_turns
    ADD COLUMN IF NOT EXISTS output_images JSONB;
