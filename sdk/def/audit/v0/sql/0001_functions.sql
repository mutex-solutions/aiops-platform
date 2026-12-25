-- Version 1 of audit_chain: the functions. They run as the writer role of the namespace, which
-- owns them and which the tenant policy binds like any role. All but tenant_purge take the chain
-- from the tenant of the transaction, never from an argument.

-- append writes one event behind the last one of the chain. It returns its seq, and that of
-- the last event that is sealed, which stays while the transaction runs.
CREATE OR REPLACE FUNCTION audit_chain.append(p_plugin text, p_row text, p_actor text, p_action text, p_object text,
  p_detail text, p_digest bytea, p_at timestamptz, OUT o_seq bigint, OUT o_sealed bigint)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = audit_chain, pg_temp AS $$
DECLARE
  t text := coalesce(current_setting('aiops.tenant', true), '');
BEGIN
  IF t = '' THEN
    RAISE EXCEPTION 'audit: an append without a tenant (rule 4)' USING ERRCODE = 'insufficient_privilege';
  END IF;
  IF p_action = 'chain.sealed' THEN
    RAISE EXCEPTION 'audit: only a seal appends chain.sealed' USING ERRCODE = 'insufficient_privilege';
  END IF;
  INSERT INTO audit_chain_head AS h (tenant_id, next_seq) VALUES (t, 2)
    ON CONFLICT (tenant_id) DO UPDATE SET next_seq = h.next_seq + 1
    RETURNING h.next_seq - 1, h.sealed_seq INTO o_seq, o_sealed;
  INSERT INTO audit_event (tenant_id, seq, at, plugin, row_id, actor, action, object, detail, digest)
    VALUES (t, o_seq, p_at, p_plugin, p_row, p_actor, p_action, p_object, p_detail, p_digest);
END $$;

-- hold returns the head of the chain and keeps every append and seal of it out until the
-- transaction ended. A chain with no event has none.
CREATE OR REPLACE FUNCTION audit_chain.hold() RETURNS TABLE (next_seq bigint, sealed_seq bigint, hash bytea)
LANGUAGE sql SECURITY DEFINER SET search_path = audit_chain, pg_temp AS $$
  SELECT h.next_seq, h.sealed_seq, h.hash FROM audit_chain_head h FOR UPDATE
$$;

-- seal records that the chain has the hash p_hash after its last event, p_seq, and appends the
-- event that says so.
CREATE OR REPLACE FUNCTION audit_chain.seal(p_seq bigint, p_hash bytea, p_plugin text, p_row text, p_detail text, p_digest bytea, p_at timestamptz)
RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = audit_chain, pg_temp AS $$
DECLARE
  t text;
BEGIN
  UPDATE audit_chain_head h SET next_seq = h.next_seq + 1, sealed_seq = p_seq, hash = p_hash, sealed_at = p_at
    WHERE h.next_seq = p_seq + 1 AND h.sealed_seq < p_seq RETURNING h.tenant_id INTO t; -- one chain: the policy binds the writer
  IF NOT FOUND THEN
    RAISE EXCEPTION 'audit: % is not the last event of the chain, or it is sealed', p_seq USING ERRCODE = 'object_not_in_prerequisite_state';
  END IF;
  INSERT INTO audit_event (tenant_id, seq, at, plugin, row_id, actor, action, object, detail, digest)
    VALUES (t, p_seq + 1, p_at, p_plugin, p_row, '', 'chain.sealed', '', p_detail, p_digest);
END $$;

-- tenant_purge deletes the chain of a tenant, the only way past the trigger, and records that
-- in the chain of the platform with what was sealed. Each string of the detail holds digits
-- alone, so the text is the canonical one of the digest. A transaction of another tenant is
-- refused. The plugin that it names is the one whose schema this is.
CREATE OR REPLACE FUNCTION audit_chain.tenant_purge(p_tenant text) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = audit_chain, pg_temp AS $$
DECLARE
  was      text := coalesce(current_setting('aiops.tenant', true), '');
  n        bigint;
  v_sealed bigint;
  v_hash   bytea;
  d        text;
BEGIN
  IF coalesce(p_tenant, '') IN ('', 'platform') OR was NOT IN ('', 'platform', p_tenant) THEN
    RAISE EXCEPTION 'audit: a purge of the chain of % in a transaction of %', quote_nullable(p_tenant), quote_literal(was) USING ERRCODE = 'insufficient_privilege';
  END IF;
  PERFORM set_config('aiops.tenant', p_tenant, true), set_config('aiops.audit_purge', p_tenant, true);
  DELETE FROM audit_chain_head h WHERE h.tenant_id = p_tenant RETURNING h.sealed_seq, h.hash INTO v_sealed, v_hash; -- waits for the appends that run
  DELETE FROM audit_event e WHERE e.tenant_id = p_tenant;
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM set_config('aiops.audit_purge', '', true), set_config('aiops.tenant', 'platform', true);
  d := format('{"events":"%s","hash":"%s","sealed":"%s"}', n, coalesce(encode(v_hash, 'hex'), ''), coalesce(v_sealed, 0));
  PERFORM append('aiops/audit-chain', '', '', 'chain.purged', p_tenant, d, sha256(convert_to(d, 'UTF8')), clock_timestamp());
  PERFORM set_config('aiops.tenant', was, true);
  RETURN n;
END $$;
