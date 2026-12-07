-- Local testing stack: one Postgres, one role, two databases.
--
-- The catalog node and the orchestrator node each own a database, so two
-- independent GORM AutoMigrate runs can never apply to the same schema — the
-- failure this split exists to prevent is one node's migration altering a table
-- the other node is mid-write against.
--
-- Reached by the postgres service name on the compose network:
--   postgres://devops:devops@postgres:5432/devops_catalog
--   postgres://devops:devops@postgres:5432/devops_orchestrator
--
-- This script runs ONLY while developer/data/postgres is empty. Editing it
-- after the first boot changes nothing until `make dev-local-reset`.
--
-- One role for both databases is a lab trade-off: the Postgres setup page
-- (docs/docs/devops/getting-started/postgresql.md) recommends per-node roles
-- with least-privilege grants for real deployments. A local stack optimises for
-- one credential to remember, and the separation that matters for these tests
-- is the database boundary, not the grant boundary.

CREATE DATABASE devops_catalog OWNER devops;
CREATE DATABASE devops_orchestrator OWNER devops;
