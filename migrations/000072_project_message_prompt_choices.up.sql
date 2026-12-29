ALTER TABLE project_messages
    ADD COLUMN IF NOT EXISTS prompt_choices JSONB;
