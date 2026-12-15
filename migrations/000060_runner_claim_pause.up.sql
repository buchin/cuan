ALTER TABLE runners ADD COLUMN IF NOT EXISTS claims_paused boolean NOT NULL DEFAULT false;
