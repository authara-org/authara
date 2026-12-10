-- +migrate Up

ALTER TABLE authara.users
    ADD COLUMN account_kind text NOT NULL DEFAULT 'standard',
    ADD CONSTRAINT users_account_kind_check CHECK (account_kind IN ('standard', 'staff'));

INSERT INTO public.authara_schema_version (version)
VALUES (44)
ON CONFLICT (version) DO NOTHING;

-- +migrate Down

-- Refuse rollback while staff accounts depend on the kind boundary.
ALTER TABLE authara.users
    ADD CONSTRAINT users_account_kind_rollback_check CHECK (account_kind = 'standard');

ALTER TABLE authara.users DROP COLUMN account_kind;

DELETE FROM public.authara_schema_version
WHERE version = 44;
