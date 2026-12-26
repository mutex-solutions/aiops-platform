-- Version 1 of audit_chain, the namespace of the audit definition (ADR-066 decision 18): the
-- tables. It runs as the migration owner in the schema, and the applier then forces row-level
-- security on both.

-- One row for each event, which nothing changes. The chain of the platform has the tenant
-- 'platform'. The digest is that of the detail, a JSON object of strings.
CREATE TABLE audit_event (
  tenant_id text        NOT NULL,
  seq       bigint      NOT NULL,
  at        timestamptz NOT NULL,
  plugin    text        NOT NULL,
  row_id    text        NOT NULL,
  actor     text        NOT NULL,
  action    text        NOT NULL,
  object    text        NOT NULL,
  detail    text        NOT NULL,
  digest    bytea       NOT NULL CHECK (octet_length(digest) = 32),
  PRIMARY KEY (tenant_id, seq)
);
CREATE INDEX audit_event_seals ON audit_event (tenant_id, seq) WHERE action = 'chain.sealed';

-- The one row of a chain that changes: the seq of its next event, and the hash of the chain
-- after the event sealed_seq. An append holds the row until its transaction ended, so seq order
-- is commit order in a chain, and what a statement reads below next_seq stays as it is.
CREATE TABLE audit_chain_head (
  tenant_id  text   PRIMARY KEY,
  next_seq   bigint NOT NULL DEFAULT 1,
  sealed_seq bigint NOT NULL DEFAULT 0,
  hash       bytea  NOT NULL DEFAULT decode(repeat('00', 32), 'hex') CHECK (octet_length(hash) = 32),
  sealed_at  timestamptz
);

-- guard keeps every event as it is, whichever role asks, but for a tenant that tenant_purge is
-- at: the setting is anybody's to make, so the role has to be that of the function too.
CREATE FUNCTION guard() RETURNS trigger LANGUAGE plpgsql SET search_path = audit_chain, pg_temp AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF current_setting('aiops.audit_purge', true) = OLD.tenant_id
        AND current_user = (SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE oid = 'audit_chain.tenant_purge(text)'::regprocedure) THEN
      RETURN OLD;
    END IF;
  END IF;
  RAISE EXCEPTION 'audit: % on audit_event: an event is never changed', TG_OP USING ERRCODE = 'insufficient_privilege';
END $$;
CREATE TRIGGER audit_event_stays BEFORE UPDATE OR DELETE ON audit_event FOR EACH ROW EXECUTE FUNCTION guard();
CREATE TRIGGER audit_event_whole BEFORE TRUNCATE ON audit_event FOR EACH STATEMENT EXECUTE FUNCTION guard();
-- Also in a session that is replicating, which fires no other trigger.
ALTER TABLE audit_event ENABLE ALWAYS TRIGGER audit_event_stays;
ALTER TABLE audit_event ENABLE ALWAYS TRIGGER audit_event_whole;
