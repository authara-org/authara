-- +migrate Up

CREATE TABLE authara.installation_setup (
    singleton boolean PRIMARY KEY CHECK (singleton),
    state text NOT NULL CHECK (state IN ('fresh', 'claimable', 'sealed')),
    sealed_at timestamptz,
    CHECK ((state = 'sealed') = (sealed_at IS NOT NULL))
);

LOCK TABLE authara.users IN SHARE ROW EXCLUSIVE MODE;

-- +migrate StatementBegin
DO $setup$
DECLARE
    fresh boolean := false;
BEGIN
    IF to_regclass('public.authara_fresh_installation') IS NOT NULL THEN
        SELECT EXISTS (SELECT FROM public.authara_fresh_installation WHERE singleton)
        INTO fresh;
        DROP TABLE public.authara_fresh_installation;
    END IF;

    IF fresh AND NOT EXISTS (SELECT FROM authara.users) THEN
        INSERT INTO authara.installation_setup (singleton, state) VALUES (true, 'fresh');
    ELSE
        INSERT INTO authara.installation_setup (singleton, state, sealed_at)
        VALUES (true, 'sealed', now());
    END IF;
END;
$setup$;
-- +migrate StatementEnd

-- +migrate StatementBegin
CREATE FUNCTION authara.seal_on_first_user() RETURNS trigger
LANGUAGE plpgsql AS $setup$
DECLARE
    current_state text;
BEGIN
    SELECT state INTO current_state FROM authara.installation_setup WHERE singleton;
    IF current_state = 'sealed' THEN
        RETURN NEW;
    END IF;

    SELECT state INTO STRICT current_state
    FROM authara.installation_setup WHERE singleton FOR UPDATE;

    IF current_state = 'claimable' THEN
        RAISE EXCEPTION 'installation setup is required before provisioning'
        USING ERRCODE = '23514', CONSTRAINT = 'authara_setup_required';
    END IF;
    IF current_state = 'fresh' THEN
        UPDATE authara.installation_setup
        SET state = 'sealed', sealed_at = now() WHERE singleton;
    END IF;
    RETURN NEW;
END;
$setup$;
-- +migrate StatementEnd

CREATE TRIGGER authara_seal_on_first_user
BEFORE INSERT ON authara.users
FOR EACH ROW EXECUTE FUNCTION authara.seal_on_first_user();

INSERT INTO public.authara_schema_version (version)
VALUES (45)
ON CONFLICT (version) DO NOTHING;

-- +migrate Down

DROP TRIGGER authara_seal_on_first_user ON authara.users;
DROP FUNCTION authara.seal_on_first_user();
DROP TABLE authara.installation_setup;

DELETE FROM public.authara_schema_version WHERE version = 45;
