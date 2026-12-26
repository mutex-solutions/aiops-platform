// SPDX-License-Identifier: Apache-2.0

// Package residue reads what a scope has left in the stores of a site, and takes the digest
// of all that belongs to the others (ADR-064 decision 33). It asks PostgreSQL and the object
// store themselves and never the process under test. The cases on the test distribution and
// the exit of S3 share it.
package residue

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// Probe is how a test reaches the stores of one site.
type Probe struct {
	// Column runs a query as a superuser of the database of the site and returns its one
	// column, which is text.
	Column func(ctx context.Context, query string) ([]string, error)
	// Objects returns the SHA-256 of every object of the bucket of the site, by key.
	Objects func(ctx context.Context) (map[string]string, error)
	Prefix  string // of the roles of the site
}

// The kinds of what a scope holds, as Left and Present name them.
const (
	Schema          = "schema"
	Row             = "row" // of the tables of its schema
	Role            = "role"
	Grant           = "grant" // a privilege or a membership, of a role of the scope
	Entry           = "kv entry"
	Object          = "object"
	Job             = "job"
	Secret          = "secret"
	Subscription    = "subscription"
	Acknowledgement = "acknowledgement"
)

// Kinds are the kinds that a plugin with a namespace of every kind holds.
func Kinds() []string {
	return []string{Acknowledgement, Grant, Job, Entry, Object, Role, Row, Schema, Secret, Subscription}
}

// The tables of River that a digest leaves out, as it does the beats of the clients beside
// them: the leader and the queues rewrite them with no purge. Any other table of River but
// river_job is refused, so a version that adds one is seen.
const riverKeeps = `'river_leader', 'river_queue', 'river_notification', 'river_migration'`

// systemSchemas are those of PostgreSQL itself.
const systemSchemas = `(nspname ^@ 'pg_' OR nspname = 'information_schema')`

// held is one thing that a scope holds. sum is the hash of its contents, "" for one that is
// no more than its name.
type held struct{ kind, name, sum string }

// place is a scope of a tenant with the names that durable derives from it. A scope that is
// the id of a pack has the names too, and nothing under them.
type place struct{ scope, tenant, schema, plugin, maintenance string }

func (p Probe) place(scope, tenant string) (place, error) {
	schema, err := driver.DerivedName(scope)
	if err != nil {
		return place{}, err
	}
	plugin, err := driver.PluginRole(p.Prefix, scope)
	if err != nil {
		return place{}, err
	}
	maintenance, err := driver.MaintenanceRole(p.Prefix, scope)
	return place{scope, tenant, schema, plugin, maintenance}, err
}

// fill writes the names of the place into a query as literals.
func (at place) fill(query string) string {
	var pairs []string
	for name, v := range map[string]string{"$scope": at.scope, "$tenant": at.tenant, "$schema": at.schema, "$plugin": at.plugin, "$maintenance": at.maintenance} {
		pairs = append(pairs, name, literal(v))
	}
	return strings.NewReplacer(pairs...).Replace(query)
}

func literal(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// ident quotes the name of a table that a query returned.
func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// queries say what a scope holds of each kind but the rows of its schema and its objects:
// lines "<name>", or "<name>\t<hash>" for what has contents. The hash of a secret also covers
// the data key that it is sealed under, without which it is lost, and that of a job what no
// run of it changes, with the time at which it is due when that is an hour away: jobs-queue
// moves the time of a job that it withholds by far less.
//
// A job belongs to the scope by its kind or by its stamp, and any job names it when its
// arguments do: jobs-queue keeps the payload and the keys in them in base64, and an id that
// goes on after that of the scope is another one. An entry is of the scope, or the token bucket that jobs-queue has for one of its job kinds. An event that
// the scope emitted is not its own (ADR-042 decision 7).
var queries = []struct{ kind, query string }{
	{Schema, `SELECT nspname::text FROM pg_namespace WHERE nspname = $schema`},
	{Role, `SELECT rolname::text FROM pg_roles WHERE rolname IN ($plugin, $maintenance)`},
	{Grant, `SELECT r.rolname || ' on ' || pg_describe_object(d.classid, d.objid, d.objsubid)
		FROM pg_shdepend d JOIN pg_roles r ON r.oid = d.refobjid JOIN pg_database b ON b.oid = d.dbid AND b.datname = current_database()
		WHERE d.refclassid = 'pg_authid'::regclass AND r.rolname IN ($plugin, $maintenance)
		UNION ALL SELECT m.member::regrole || ' in ' || m.roleid::regrole FROM pg_auth_members m
		WHERE m.roleid IN (SELECT oid FROM pg_roles WHERE rolname IN ($plugin, $maintenance)) OR m.member IN (SELECT oid FROM pg_roles WHERE rolname IN ($plugin, $maintenance))`},
	{Entry, `SELECT scope || ' ' || key || E'\t' || md5(concat_ws('|', value, expires_at)) FROM kv_postgres.entries WHERE tenant_id = $tenant AND (scope = $scope OR key ^@ ('bucket/' || $schema || '.'))`},
	{Secret, `SELECT name || E'\t' || md5(concat_ws('|', dek_id, ciphertext, (SELECT wrapped FROM secrets.tenant_dek k WHERE k.tenant_id = s.tenant_id AND k.dek_id = s.dek_id)))
		FROM secrets.secret s WHERE tenant_id = $tenant AND scope = $scope`},
	{Job, `SELECT kind || ' ' || state || ' ' || id || E'\t' || md5(concat_ws('|', args, queue, priority, max_attempts,
			CASE WHEN state = 'scheduled' AND scheduled_at > now() + interval '1 hour' THEN scheduled_at END)) FROM jobs_queue.river_job
		WHERE tenant_id = $tenant AND (scope = $scope OR kind ^@ ($schema || '.') OR concat_ws(' ', args::text, encode(decode(args->>'payload', 'base64'), 'escape'),
			encode(decode(args->'key'->>'unique', 'base64'), 'escape'), encode(decode(args->'key'->>'schedule', 'base64'), 'escape')) ~ ('(^|[^a-z0-9/-])' || $scope || '($|[^a-z0-9-])'))`},
	{Subscription, `SELECT topic FROM events_outbox.subscriber WHERE scope = $scope
		UNION SELECT topic FROM events_outbox.subscription WHERE scope = $scope AND tenant_id = $tenant`},
	{Acknowledgement, `SELECT topic || ' through ' || acked_through FROM events_outbox.subscription WHERE scope = $scope AND tenant_id = $tenant AND acked_through > 0
		UNION ALL SELECT s.topic || ' ' || a.seq FROM events_outbox.ack a JOIN events_outbox.subscription s ON s.id = a.subscription_id
		WHERE s.scope = $scope AND s.tenant_id = $tenant`},
}

func (p Probe) holds(ctx context.Context, scope, tenant string) ([]held, error) {
	at, err := p.place(scope, tenant)
	if err != nil {
		return nil, err
	}
	var out []held
	for _, q := range queries {
		names, err := p.Column(ctx, at.fill(q.query))
		if err != nil {
			return nil, fmt.Errorf("%s of %s: %w", q.kind, scope, err)
		}
		for _, n := range names {
			name, sum, _ := strings.Cut(n, "\t")
			out = append(out, held{q.kind, name, sum})
		}
	}
	tables, err := p.Column(ctx, at.fill(`SELECT tablename::text FROM pg_tables WHERE schemaname = $schema AND tablename <> `+literal(driver.VersionTable)))
	for _, t := range tables {
		if err != nil {
			break
		}
		var all []string
		if all, err = p.Column(ctx, `SELECT count(*) || E'\t' || md5(string_agg(t::text, E'\n' ORDER BY t::text)) FROM `+ident(at.schema)+`.`+ident(t)+` t HAVING count(*) > 0`); err == nil && len(all) == 1 {
			n, sum, _ := strings.Cut(all[0], "\t")
			out = append(out, held{Row, n + " in " + t, sum})
		}
	}
	if err != nil {
		return nil, err
	}
	objects, err := p.Objects(ctx)
	for k, sum := range objects {
		if strings.HasPrefix(k, "aiops/"+tenant+"/"+scope+"/") {
			out = append(out, held{Object, k, sum})
		}
	}
	return out, err
}

// Left returns what remains of a scope for a tenant, "<kind> <name>" each and sorted. It is
// empty when there is no residue.
func (p Probe) Left(ctx context.Context, scope, tenant string) ([]string, error) {
	all, err := p.holds(ctx, scope, tenant)
	var out []string
	for _, h := range all {
		out = append(out, h.kind+" "+h.name)
	}
	slices.Sort(out)
	return out, err
}

// Present returns the kinds of what a scope holds for a tenant, sorted.
func (p Probe) Present(ctx context.Context, scope, tenant string) ([]string, error) {
	all, err := p.holds(ctx, scope, tenant)
	var out []string
	for _, h := range all {
		out = append(out, h.kind)
	}
	slices.Sort(out)
	return slices.Compact(out), err
}

// Kept returns what a disable or a removal of the scope has to leave as it is: all that Left
// names, by the name, with the hash of its contents. A job has the state in which it ended, or
// "waits": with its handler gone it goes on moving between the states before the end, and never
// reaches one. Kept leaves out what the two may change, the roles that a login may take, and the
// token buckets of jobs-queue, which expire. Changed compares two.
func (p Probe) Kept(ctx context.Context, scope, tenant string) (map[string]string, error) {
	all, err := p.holds(ctx, scope, tenant)
	out := map[string]string{}
	for _, h := range all {
		switch f := strings.Fields(h.name); {
		case h.kind == Job:
			state := f[1]
			if !slices.Contains([]string{"cancelled", "completed", "discarded"}, state) {
				state = "waits"
			}
			h.name = f[0] + " " + f[2] + " " + state
		case h.kind == Grant && f[1] == "in", h.kind == Entry && f[0] != scope:
			continue
		}
		out[h.kind+" "+h.name] = h.sum
	}
	return out, err
}

// State returns the state in which the registry of durable holds each namespace of a scope,
// by its kind.
func (p Probe) State(ctx context.Context, scope string) (map[string]string, error) {
	at := place{scope: scope}
	lines, err := p.Column(ctx, at.fill(`SELECT 'schema ' || state FROM durable.durable_schema WHERE plugin_id = $scope
		UNION ALL SELECT kind || ' ' || state FROM durable.durable_namespace WHERE scope = $scope`))
	out := map[string]string{}
	for _, l := range lines {
		kind, state, _ := strings.Cut(l, " ")
		if had, ok := out[kind]; ok && had != state { // of two tenants, or two prefixes
			state = had + ", " + state
		}
		out[kind] = state
	}
	return out, err
}

// digests are the queries of Digest: each gives lines "<item>\t<hash>", less those of the
// schema $schema, of the roles $plugin and $maintenance and of the scope $scope. The roles of
// a server are those of every site on it, so a site has those under its prefix.
var digests = []string{
	`SELECT 'schema ' || nspname || E'\t' || md5(concat_ws('|', nspowner::regrole, nspacl)) FROM pg_namespace WHERE NOT ` + systemSchemas + ` AND nspname <> $schema`,
	`SELECT 'relation ' || nspname || '.' || relname || E'\t' || md5(concat_ws('|', relkind, relowner::regrole, relacl, relrowsecurity, relforcerowsecurity,
			(SELECT string_agg(concat_ws(' ', attname, format_type(atttypid, atttypmod), attnotnull, attacl), ',' ORDER BY attnum) FROM pg_attribute WHERE attrelid = c.oid AND attnum > 0 AND NOT attisdropped),
			(SELECT string_agg(conname || ' ' || pg_get_constraintdef(oid), ',' ORDER BY conname) FROM pg_constraint WHERE conrelid = c.oid),
			(SELECT string_agg(adnum || ' ' || pg_get_expr(adbin, adrelid), ',' ORDER BY adnum) FROM pg_attrdef WHERE adrelid = c.oid),
			(SELECT string_agg(tgenabled::text || ' ' || pg_get_triggerdef(oid), ',' ORDER BY tgname) FROM pg_trigger WHERE tgrelid = c.oid AND NOT tgisinternal)))
		FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace WHERE NOT ` + systemSchemas + ` AND nspname <> $schema AND relkind <> 't'`,
	`SELECT 'function ' || nspname || '.' || proname || '(' || pg_get_function_identity_arguments(p.oid) || ')' || E'\t' || md5(concat_ws('|', proowner::regrole, proacl, prosecdef, proconfig, prosrc))
		FROM pg_proc p JOIN pg_namespace n ON n.oid = pronamespace WHERE NOT ` + systemSchemas + ` AND nspname <> $schema`,
	`SELECT 'policy ' || schemaname || '.' || tablename || ' ' || policyname || E'\t' || md5(p::text) FROM pg_policies p WHERE schemaname <> $schema`,
	`SELECT 'role ' || rolname || E'\t' || md5(concat_ws('|', rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolcanlogin, rolreplication, rolbypassrls, rolconnlimit, rolconfig))
		FROM pg_roles WHERE rolname ^@ $prefix AND rolname NOT IN ($plugin, $maintenance)`,
	`SELECT 'member ' || m.rolname || ' of ' || g.rolname || ' by ' || grantor::regrole || E'\t' || md5(concat_ws('|', admin_option, inherit_option, set_option))
		FROM pg_auth_members JOIN pg_roles m ON m.oid = member JOIN pg_roles g ON g.oid = roleid
		WHERE m.rolname ^@ $prefix AND g.rolname NOT IN ($plugin, $maintenance) AND m.rolname NOT IN ($plugin, $maintenance)`,
}

// owners is, for each table whose rows a digest takes, the expression by which its rows are
// grouped: the scope that a row belongs to (its column scope, its column plugin_id, and for
// an acknowledgement that of its subscription), the scope and id of a job, the tenant and
// name of a lease of limiter, ” for a table of one plugin. No scope owns an event, so those
// of the outbox are apart, by the scope that emitted them, the purged one among them. It
// leaves out what changes with no purge: the tables of River above and the beats.
const owners = `SELECT format('%I.%I', nspname, relname) || E'\t' || CASE
		WHEN nspname = 'events_outbox' AND relname = 'outbox' THEN '''emitted by '' || t.scope'
		WHEN nspname = 'events_outbox' AND relname = 'ack' THEN '(SELECT scope FROM events_outbox.subscription s WHERE s.id = t.subscription_id)'
		WHEN nspname = 'jobs_queue' AND relname = 'river_job' THEN 't.scope || '' '' || t.id::text'
		WHEN nspname = 'limiter' AND relname = 'tenant_lease' THEN 't.tenant_id || ''/'' || t.name'
		WHEN nspname = 'limiter' AND relname = 'lease_holder' THEN 't.tenant_id || ''/'' || t.name || ''/'' || t.id'
		WHEN EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = c.oid AND attname = 'scope' AND NOT attisdropped) THEN 't.scope'
		WHEN EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = c.oid AND attname = 'plugin_id' AND NOT attisdropped) THEN 't.plugin_id'
		ELSE '''''' END
	FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace
	WHERE NOT ` + systemSchemas + ` AND nspname <> $schema AND relkind IN ('r', 'p')
		AND relname NOT IN (` + riverKeeps + `, 'client_beat')
	ORDER BY 1`

// Digest returns a hash of each thing that the scopes of the site but except own, and of what
// they share: every schema with its owner and rights, every table with its constraints,
// defaults and triggers, every function and policy, the rows of each scope in each table, a
// job by its id in what the clock does not move and the whole jobs of a scope under clock,
// every role with its memberships, and every object. Two digests are equal when nothing of
// any other scope changed between them. Of the events it has those emitted after since, a
// time of PostgreSQL: the sweep of the provider deletes one that is five minutes old.
func (p Probe) Digest(ctx context.Context, except, since string) (map[string]string, error) {
	at, err := p.place(except, "")
	if err != nil {
		return nil, err
	}
	fill := func(q string) string { return strings.ReplaceAll(at.fill(q), "$prefix", literal(p.Prefix)) }
	unknown, err := p.Column(ctx, `SELECT nspname || '.' || relname FROM pg_class JOIN pg_namespace n ON n.oid = relnamespace
		WHERE relkind IN ('r', 'p') AND relname ^@ 'river_' AND relname NOT IN ('river_job', `+riverKeeps+`)`)
	if err != nil {
		return nil, err
	}
	if len(unknown) != 0 {
		return nil, fmt.Errorf("the digest does not know the tables %q of River: say whether a purge may change them", unknown)
	}
	tables, err := p.Column(ctx, fill(owners))
	if err != nil {
		return nil, err
	}
	all := slices.Clone(digests)
	jobs := false
	for _, l := range tables {
		table, owner, _ := strings.Cut(l, "\t")
		of := table + ` t`
		if table == "events_outbox.outbox" {
			of += ` WHERE emitted_at > ` + literal(since)
		}
		row := "t::text"
		if table == "jobs_queue.river_job" {
			jobs = true
			of += ` WHERE t.scope IS DISTINCT FROM $scope` // the group has the id too
			row = `concat_ws('|', t.tenant_id, t.scope, t.kind, t.args::text, t.queue, t.priority::text, t.max_attempts::text)`
		}
		all = append(all, `SELECT rtrim('rows `+strings.ReplaceAll(table, "'", "''")+` ' || coalesce(o, '')) || E'\t' || md5(string_agg(r, E'\n' ORDER BY r))
			FROM (SELECT `+owner+` AS o, `+row+` AS r FROM `+of+`) x WHERE o IS DISTINCT FROM $scope GROUP BY o`)
	}
	if jobs {
		all = append(all, `SELECT 'rows jobs_queue.river_job ' || t.scope || ' clock' || E'\t' || md5(string_agg(t::text, E'\n' ORDER BY t::text))
			FROM jobs_queue.river_job t WHERE t.scope IS DISTINCT FROM $scope GROUP BY t.scope`)
	}
	out := map[string]string{}
	for _, q := range all {
		lines, err := p.Column(ctx, fill(q))
		if err != nil {
			return nil, err
		}
		for _, l := range lines {
			item, hash, ok := strings.Cut(l, "\t")
			if _, twice := out[item]; !ok || twice {
				return nil, fmt.Errorf("the digest has %q twice, or without a hash", item)
			}
			out[item] = hash
		}
	}
	objects, err := p.Objects(ctx)
	for k, sum := range objects {
		// aiops/<tenant>/<owner>/<name>/<key>
		if part := strings.SplitN(k, "/", 5); len(part) != 5 || part[2]+"/"+part[3] != except {
			out["object "+k] = sum
		}
	}
	if err == nil && len(out) == 0 {
		err = errors.New("the digest is empty: the probe reads no site")
	}
	return out, err
}

// Changed returns the items in which two digests differ, sorted.
func Changed(before, after map[string]string) []string {
	var out []string
	for item, hash := range before {
		if got, ok := after[item]; !ok {
			out = append(out, "gone: "+item)
		} else if got != hash {
			out = append(out, "changed: "+item)
		}
	}
	for item := range after {
		if _, ok := before[item]; !ok {
			out = append(out, "new: "+item)
		}
	}
	slices.Sort(out)
	return out
}

// Disturbed returns the items of Changed that a purge has to answer for. Its record on the
// chain of the platform is its own, as is the lease of its approval in limiter, the row of
// tenant_lease named after the ticket; a clock moves the whole rows of the scopes that have
// work on it and starts new jobs there. Nothing that is gone is explained, nor any other row
// of limiter, nor a changed job in what the clock does not move.
func Disturbed(changed []string) []string {
	return slices.DeleteFunc(slices.Clone(changed), func(item string) bool {
		action, rest, _ := strings.Cut(item, ": ")
		if action == "gone" {
			return false
		}
		if lease, ok := strings.CutPrefix(rest, "rows limiter.tenant_lease "); ok {
			_, name, _ := strings.Cut(lease, "/")
			return strings.HasPrefix(name, "plugin-manager/approval/")
		}
		if action == "changed" && strings.HasPrefix(rest, "rows audit_chain.audit_") {
			return true
		}
		job, ok := strings.CutPrefix(rest, "rows jobs_queue.river_job ")
		scope, of, _ := strings.Cut(job, " ")
		return ok && (of == "clock" || action == "new") && slices.Contains(periodic, scope)
	})
}

// periodic are the scopes whose jobs a clock starts and moves with no purge.
var periodic = []string{"aiops/audit-chain", "aiops/auth-keys", "aiops/fleet-sweeper", "aiops/paging"}
