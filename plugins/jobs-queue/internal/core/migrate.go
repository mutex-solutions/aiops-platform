// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
)

// lineVersion is the last version of River's migration line at the pinned v0.51.2, and so
// the version of the schema: each version is applied in a transaction of its own.
const lineVersion = 8

// Durable is what the row declares: River's schema, made by River's own migrator, and the
// entries of the token buckets in kv.
func Durable() sd.Spec {
	s := &sd.Schema{Version: lineVersion, Line: "main", Catalog: sql.Catalog{}, Migrator: migrate}
	for v := range lineVersion {
		s.Migrations = append(s.Migrations, sd.Migration{Version: v + 1, Kind: sd.MigrationExpand})
	}
	return sd.Spec{Schema: s, KV: true}
}

// ours follows River's last version. tenant_id and scope are the one stamp of the tenant and
// of the plugin: the database derives them from what every insert of this provider writes
// into the metadata, the runs of a schedule included, which River's leader inserts on a
// connection of its own. River merges the metadata and never replaces it, and a row
// without them is refused. The second index finds the job that holds a unique key, by its
// hash, since an entry of an index has a longest length and a key has none. client_beat has the last sign of life
// of each client. The rights are the fixed grants of ADR-045: the jobs role owns nothing, no
// other role reaches the schema, and no policy is written.
//
// The trigger is CancelTx of a job that runs. It works as the transaction commits, which it has no lock before, and does
// to the job what River's own cancellation does: one that waits by then is final, and one that still runs has the mark
// with which River ends it as cancelled however its attempt ends. It runs as the owner, since the role at a commit is the
// caller's, and so does hold_bucket, since no role of a plugin takes an advisory lock (ADR-064, the reader login).
//
// Its first run in a transaction locks every job that the transaction cancels, by id, so that two that cancel the same jobs
// wait for each other and do not deadlock. It finds them by inserted_by, since a row that is inserted after a savepoint has
// another xmin than that of the transaction. River locks the jobs whose results it stores in an order of its own, so with
// that statement a deadlock stays possible, and CancelTx says so.
const ours = `
ALTER TABLE river_job
	ADD COLUMN tenant_id text NOT NULL GENERATED ALWAYS AS (metadata->>'aiops_tenant') STORED,
	ADD COLUMN scope text NOT NULL GENERATED ALWAYS AS (metadata->>'aiops_scope') STORED,
	ADD COLUMN inserted_by xid8 NOT NULL DEFAULT pg_current_xact_id();
CREATE TABLE client_beat (client text PRIMARY KEY, at timestamptz NOT NULL);
CREATE FUNCTION cancel_at_commit() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = %[1]s, pg_temp AS $$
BEGIN
	IF current_setting('jobs_queue.cancels', true) IS DISTINCT FROM pg_current_xact_id()::text THEN
		PERFORM 1 FROM river_job WHERE id IN (
			SELECT convert_from(decode(c.args->>'payload', 'base64'), 'UTF8')::bigint FROM river_job c
			WHERE c.state = 'available' AND c.queue = '%[4]s' AND c.kind = '%[3]s' AND c.inserted_by = pg_current_xact_id())
		ORDER BY id FOR UPDATE;
		PERFORM set_config('jobs_queue.cancels', pg_current_xact_id()::text, true);
	END IF;
	UPDATE river_job SET
		state = CASE WHEN state = 'running' THEN state ELSE 'cancelled' END,
		finalized_at = CASE WHEN state = 'running' THEN NULL ELSE clock_timestamp() END,
		metadata = metadata || jsonb_build_object('cancel_attempted_at', clock_timestamp())
	WHERE id = convert_from(decode(NEW.args->>'payload', 'base64'), 'UTF8')::bigint AND finalized_at IS NULL;
	RETURN NULL;
END $$;
CREATE FUNCTION hold_bucket(name text) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS 'SELECT pg_advisory_xact_lock(hashtextextended(name, 0))';
REVOKE EXECUTE ON FUNCTION cancel_at_commit(), hold_bucket(text) FROM PUBLIC;
CREATE CONSTRAINT TRIGGER cancel_at_commit AFTER INSERT ON river_job DEFERRABLE INITIALLY DEFERRED
	FOR EACH ROW WHEN (NEW.kind = '%[3]s') EXECUTE FUNCTION cancel_at_commit();
CREATE INDEX river_job_scope_tenant_idx ON river_job (scope, tenant_id);
CREATE INDEX river_job_unique_key_idx ON river_job (tenant_id, kind, sha256(decode(args->'key'->>'unique', 'base64'))) WHERE finalized_at IS NULL;
GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
GRANT SELECT, INSERT, UPDATE, DELETE ON river_job, river_leader, river_queue, river_notification, client_beat TO %[2]s;
GRANT SELECT ON river_migration TO %[2]s; GRANT EXECUTE ON FUNCTION hold_bucket(text) TO %[2]s;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %[1]s TO %[2]s;`

// migrate is the static migrator of the schema (ADR-064 decision 27): it runs one version
// of River's line in the migration transaction that durable opened for it.
func migrate(ctx context.Context, tx sql.Tx, step sd.MigrationStep) error {
	raw, ok := tx.(interface{ Pgx() pgx.Tx })
	if !ok || raw.Pgx() == nil {
		return errors.New("jobs-queue: the migrator needs a transaction of PostgreSQL")
	}
	m, err := rivermigrate.New(riverpgxv5.New(nil), &rivermigrate.Config{Schema: step.Schema, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	if _, err := m.MigrateTx(ctx, raw.Pgx(), rivermigrate.DirectionUp, &rivermigrate.MigrateOpts{TargetVersion: step.Version}); err != nil {
		return err
	}
	if step.Version < lineVersion {
		return nil
	}
	_, err = raw.Pgx().Exec(ctx, fmt.Sprintf(ours, pgx.Identifier{step.Schema}.Sanitize(), pgx.Identifier{step.Role}.Sanitize(), cancelKind, queueOf(cancelClass, cohort)))
	return err
}
