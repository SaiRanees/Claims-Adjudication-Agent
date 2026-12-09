-- Creates claims_dashboard, the role Grafana reads the reporting views as (ADR 0027). It is
-- safe to run again, and runs as the Postgres superuser:
--   * on an empty volume and in CI, included by db/init/01-roles.sql;
--   * on a volume that already exists, by `go run ./cmd/dev up` and `dev migrate`.
-- Postgres runs only the files directly in /docker-entrypoint-initdb.d, so not this one itself.
--
-- It can connect, and migration 000009 grants it the reporting schema and its views: no table.
-- The password comes from CLAIMS_DASHBOARD_PASSWORD, read with psql's \getenv, so it is never
-- on a command line.

\set ON_ERROR_STOP on

\getenv dashboard_password CLAIMS_DASHBOARD_PASSWORD

\if :{?dashboard_password}
\else
    DO $$ BEGIN RAISE EXCEPTION 'CLAIMS_DASHBOARD_PASSWORD is not set'; END $$;
\endif

SELECT :'dashboard_password' = '' AS dashboard_password_empty
\gset
\if :dashboard_password_empty
    DO $$ BEGIN RAISE EXCEPTION 'CLAIMS_DASHBOARD_PASSWORD is empty'; END $$;
\endif

SELECT 'CREATE ROLE claims_dashboard' WHERE NOT EXISTS (
    SELECT FROM pg_roles WHERE rolname = 'claims_dashboard')
\gexec

-- Set every time, so a password changed in .env takes effect.
ALTER ROLE claims_dashboard LOGIN CONNECTION LIMIT 10 PASSWORD :'dashboard_password';

-- Guard rails on top of the grants, which are what keep it to the views.
ALTER ROLE claims_dashboard SET default_transaction_read_only = on;
ALTER ROLE claims_dashboard SET statement_timeout = '10s';
ALTER ROLE claims_dashboard SET idle_in_transaction_session_timeout = '30s';

GRANT CONNECT ON DATABASE claims TO claims_dashboard;
