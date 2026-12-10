#!/bin/sh
set -eu

# Record provenance before sql-migrate creates its schema and migration table.
# Status, dry runs, down migrations, and custom migration configs stay read-only here.
if [ "${1:-}" = up ]; then
    prepare=true
    option=
    for arg in "$@"; do
        if [ -n "$option" ]; then
            arg="$option=$arg"
            option=
        fi
        case "$arg" in
            -config|--config) option=-config ;;
            -env|--env) option=-env ;;
            -config=./dbconfig.yaml|-config=dbconfig.yaml|-config=/migrations/dbconfig.yaml|--config=./dbconfig.yaml|--config=dbconfig.yaml|--config=/migrations/dbconfig.yaml|-env=default|--env=default) ;;
            -dryrun*|--dryrun*|-config=*|--config=*|-env=*|--env=*) prepare=false ;;
        esac
    done
    if [ -n "$option" ]; then prepare=false; fi
    if [ "$prepare" = true ]; then
        PGHOST="${POSTGRESQL_HOST:-}" PGPORT="${POSTGRESQL_PORT:-}" \
        PGDATABASE="${POSTGRESQL_DATABASE:-}" PGUSER="${POSTGRESQL_USERNAME:-}" \
        PGPASSWORD="${POSTGRESQL_PASSWORD:-}" PGSSLMODE="${POSTGRESQL_SSL_MODE:-disable}" \
        PGSSLROOTCERT="${POSTGRESQL_SSL_ROOT_CERT:-}" psql -X -w -q -v ON_ERROR_STOP=1 <<'SQL'
DO $prepare$
BEGIN
    PERFORM pg_advisory_xact_lock(726236561403667217);
    IF to_regnamespace('authara') IS NULL
       AND to_regclass('public.authara_schema_version') IS NULL
       AND to_regclass('public.authara_schema_migrations') IS NULL THEN
        CREATE TABLE IF NOT EXISTS public.authara_fresh_installation (
            singleton boolean PRIMARY KEY CHECK (singleton)
        );
        INSERT INTO public.authara_fresh_installation VALUES (true) ON CONFLICT DO NOTHING;
    END IF;
END;
$prepare$;
SQL
    fi
fi
exec sql-migrate "$@"
