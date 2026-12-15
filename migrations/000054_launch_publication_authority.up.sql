-- Publication authority is recorded at launch creation instead of being
-- re-derived from free-form execution feedback. NULL marks legacy rows.
ALTER TABLE task_launches ADD COLUMN IF NOT EXISTS publication_authority TEXT;

-- Legacy rows carry no provenance marker. A typed system envelope or the
-- system-authored read-only verification wrapper is a complete scope contract,
-- so keep that revision as its own authority. Every other legacy revision is
-- runner/coordinator/reviewer copy and must not revoke the task's approved
-- scope, so record an empty authority for it.
UPDATE task_launches
SET publication_authority = CASE
    WHEN revision LIKE 'Scope: read-only repository. Do not push. Do not deploy.%'
      OR revision LIKE '%Cuan verification-only intent v1:%'
      OR revision LIKE '%Cuan live-result inspection v1:%'
      OR revision LIKE '%Cuan native-release intent v1:%'
    THEN revision
    ELSE ''
END
WHERE publication_authority IS NULL;
