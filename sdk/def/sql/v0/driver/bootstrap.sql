-- SPDX-License-Identifier: Apache-2.0
--
-- The bootstrap of the site database's roles (ADR-064 decision 23; ADR-045
-- decision 23).  The deployment's database init runs this file once, as a
-- superuser, on the site database, with the setting
-- aiops.bootstrap_role_prefix:
--
--   PGOPTIONS='-c aiops.bootstrap_role_prefix=sitea_' \
--     psql -v ON_ERROR_STOP=1 -d aiops -f bootstrap.sql
--
-- It is one statement, so it does everything or nothing, and it holds no
-- command of psql, so any client can run it.  Without ON_ERROR_STOP psql exits
-- 0 when the statement fails.
--
-- The role prefix is fixed per site database, matches [a-z][a-z0-9]*_ and is
-- at most 15 bytes.  Every role of the database is prefix + kind + '_' + name,
-- where the kind is p (plugin), m (maintenance), w (writer) or s (bootstrap
-- principal) and the whole identifier is at most 61 bytes (decision 23).
--
-- The file creates the six bootstrap principals, revokes CONNECT and
-- TEMPORARY on the site database from PUBLIC, grants CONNECT to the four
-- logins, and grants the migration owner CREATE on the database.  It adds no
-- schema, table, function or policy grant (the durable leader creates the
-- namespaces, roles and grants of the plugins; S4a adds the platform role's
-- grants).  It sets no password: that, or another way for the four logins to
-- authenticate, is the deployment's.

DO $bootstrap$
DECLARE
  p               text := current_setting('aiops.bootstrap_role_prefix', true);
  db              text := current_database();
  migration_owner text;
  migration_login text;
  role_admin      text;
  platform_role   text;
  platform_login  text;
  runtime_login   text;
BEGIN
  IF p IS NULL OR octet_length(p) < 2 OR octet_length(p) > 15 OR p !~ '^[a-z][a-z0-9]*_$' THEN
    RAISE EXCEPTION 'the setting aiops.bootstrap_role_prefix must match [a-z][a-z0-9]*_ and be at most 15 bytes';
  END IF;

  migration_owner := p || 's_migration_owner';
  migration_login := p || 's_migration_login';
  role_admin      := p || 's_role_admin';
  platform_role   := p || 's_platform_role';
  platform_login  := p || 's_platform_login';
  runtime_login   := p || 's_runtime_login';

  IF octet_length(migration_owner) > 61 OR octet_length(migration_login) > 61 OR
     octet_length(role_admin) > 61 OR octet_length(platform_role) > 61 OR
     octet_length(platform_login) > 61 OR octet_length(runtime_login) > 61 THEN
    RAISE EXCEPTION 'a bootstrap role name exceeds 61 bytes';
  END IF;

  -- The migration owner, no login: owns every plugin schema, River's tables and
  -- the outbox namespace created under it; no CREATEROLE, no BYPASSRLS.
  EXECUTE format('CREATE ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', migration_owner);

  -- The migration login: connects only through sql-platform, for migration
  -- transactions after SET LOCAL ROLE to the migration owner; no CREATEROLE,
  -- no superuser, no BYPASSRLS; SET-only, NOINHERIT membership in the owner
  -- and nothing else.
  EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', migration_login);

  -- The role-admin login: CREATEROLE for the durable leader's own generated
  -- role transactions only; no superuser, no BYPASSRLS, no membership in the
  -- migration owner or the platform role.  createrole_self_grant stays empty so
  -- creating a role gives it only the ADMIN membership PostgreSQL 16 grants,
  -- with INHERIT and SET false.
  EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB CREATEROLE NOREPLICATION NOBYPASSRLS', role_admin);
  EXECUTE format('ALTER ROLE %I SET createrole_self_grant = ''''', role_admin);

  -- The platform role, no login: no BYPASSRLS, and at S3 no grant and no
  -- policy admits it.
  EXECUTE format('CREATE ROLE %I NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', platform_role);

  -- The platform login: connects only through sql-platform; SET-only,
  -- NOINHERIT membership in the platform role (the durable leader later grants
  -- the same membership in each bound consumer's role); nothing else.
  EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', platform_login);

  -- The runtime login: connects through sql-postgres; owns nothing, has no
  -- CREATEROLE, no superuser and no BYPASSRLS; the durable leader later grants
  -- SET-only, NOINHERIT membership in the per-plugin roles, the maintenance
  -- roles and the jobs provider's role.  It is never a member of the migration
  -- owner or the platform role.
  EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', runtime_login);

  -- SET-only, NOINHERIT memberships: the migration login in the migration
  -- owner; the platform login in the platform role.  ADMIN is false.
  EXECUTE format('GRANT %I TO %I WITH INHERIT FALSE, SET TRUE, ADMIN FALSE', migration_owner, migration_login);
  EXECUTE format('GRANT %I TO %I WITH INHERIT FALSE, SET TRUE, ADMIN FALSE', platform_role, platform_login);

  -- The migration owner holds CREATE on the site database.
  EXECUTE format('GRANT CREATE ON DATABASE %I TO %I', db, migration_owner);

  -- PUBLIC keeps neither CONNECT nor TEMPORARY on the site database; the four
  -- logins alone hold CONNECT.
  EXECUTE format('REVOKE CONNECT, TEMPORARY ON DATABASE %I FROM PUBLIC', db);
  EXECUTE format('GRANT CONNECT ON DATABASE %I TO %I, %I, %I, %I', db,
                 migration_login, role_admin, platform_login, runtime_login);
END
$bootstrap$;
