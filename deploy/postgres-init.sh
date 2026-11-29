#!/bin/sh
# Database per service: each service gets its own database and login role.
# Runs once, on the first start of an empty volume (docker-entrypoint-initdb.d).
set -eu
: "${AUTH_DB_PASSWORD:?}" "${NOTES_DB_PASSWORD:?}"
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres \
  -v auth_pw="$AUTH_DB_PASSWORD" -v notes_pw="$NOTES_DB_PASSWORD" <<'SQL'
CREATE ROLE auth_svc LOGIN PASSWORD :'auth_pw';
CREATE ROLE notes_svc LOGIN PASSWORD :'notes_pw';
CREATE DATABASE auth OWNER auth_svc;
CREATE DATABASE notes OWNER notes_svc;
REVOKE ALL ON DATABASE auth FROM PUBLIC;
REVOKE ALL ON DATABASE notes FROM PUBLIC;
SQL
