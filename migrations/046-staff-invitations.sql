-- +migrate Up

CREATE TABLE authara.staff_invitations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email text NOT NULL CHECK (email = lower(btrim(email))),
    token_digest bytea NOT NULL UNIQUE CHECK (octet_length(token_digest) = 32),
    invited_by_user_id uuid REFERENCES authara.users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > issued_at),
    revoked_at timestamptz,
    accepted_at timestamptz,
    accepted_user_id uuid REFERENCES authara.users (id) ON DELETE SET NULL,
    email_job_id uuid REFERENCES authara.email_jobs (id) ON DELETE SET NULL,
    CHECK (revoked_at IS NULL OR accepted_at IS NULL),
    CHECK (accepted_user_id IS NULL OR accepted_at IS NOT NULL)
);

CREATE UNIQUE INDEX staff_invitations_open_email
    ON authara.staff_invitations (email) WHERE revoked_at IS NULL AND accepted_at IS NULL;
CREATE INDEX staff_invitations_created_idx ON authara.staff_invitations (created_at DESC, id DESC);

INSERT INTO public.authara_schema_version (version)
VALUES (46)
ON CONFLICT (version) DO NOTHING;

-- +migrate Down

-- This migration cannot be rolled back while staff invitations remain.
ALTER TABLE authara.staff_invitations ADD CONSTRAINT staff_invitations_rollback_check CHECK (false);

DROP TABLE authara.staff_invitations;
DELETE FROM public.authara_schema_version WHERE version = 46;
