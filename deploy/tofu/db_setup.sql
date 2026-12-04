-- Run by the db-setup Job as the instance's postgres user, on every change
-- to this file or to a password. Safe to run again.
\set ON_ERROR_STOP on

-- postgres creates the roles, and so may SET ROLE to them; CREATE SCHEMA
-- ... AUTHORIZATION and CREATE DATABASE ... OWNER need that.
SET createrole_self_grant = 'set, inherit';

-- One login role per service and one for Keycloak. They are not members of
-- cloudsqlsuperuser and cannot create roles or databases.
%{ for role in roles ~}
SELECT 'CREATE ROLE ${role} LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${role}') \gexec
\getenv password_${role} PASSWORD_${upper(role)}
ALTER ROLE ${role} WITH LOGIN NOCREATEDB NOCREATEROLE PASSWORD :'password_${role}';
%{ endfor ~}

SELECT 'CREATE DATABASE calculator' WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'calculator') \gexec
SELECT 'CREATE DATABASE keycloak OWNER keycloak' WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'keycloak') \gexec

REVOKE ALL ON DATABASE calculator FROM PUBLIC;
-- keycloak owns its database and may connect as owner.
REVOKE ALL ON DATABASE keycloak FROM PUBLIC;

\connect calculator
-- Each service owns its schema and has no right on the database beyond
-- connecting, so it cannot create another schema (ADR 0004). Nothing goes in
-- public; since PostgreSQL 15 nobody but the owner may create there.
%{ for service in services ~}
GRANT CONNECT ON DATABASE calculator TO ${service};
CREATE SCHEMA IF NOT EXISTS ${service} AUTHORIZATION ${service};
%{ endfor ~}
