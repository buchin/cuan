-- Additive: encrypted customer access credentials attached to CRM contacts.
CREATE TABLE contact_credentials (
 id UUID PRIMARY KEY,
 contact_id UUID NOT NULL REFERENCES crm_contacts(id) ON DELETE CASCADE,
 label TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 120),
 host TEXT NOT NULL DEFAULT '' CHECK (length(host) <= 255),
 username TEXT NOT NULL DEFAULT '' CHECK (length(username) <= 255),
 secret_ciphertext TEXT NOT NULL,
 notes TEXT NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
 recorded_by TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 deleted_at TIMESTAMPTZ
);
CREATE INDEX contact_credentials_contact_date ON contact_credentials(contact_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
