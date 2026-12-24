-- Version 1 of events_outbox: the functions. It runs as the writer role of the namespace,
-- which owns them and which the tenant policy binds like any role. The write functions are
-- SECURITY DEFINER, and all but register take the tenant from the transaction's setting,
-- never from an argument. The others run with the rights and the policy of the maintenance role that
-- calls them.

CREATE OR REPLACE FUNCTION events_outbox.emit(p_scope text, p_topic text, p_payload bytea, OUT o_id uuid, OUT o_seq bigint)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = events_outbox, pg_temp AS $$
DECLARE
  t text := coalesce(current_setting('aiops.tenant', true), '');
BEGIN
  IF t = '' THEN
    RAISE EXCEPTION 'events: emit without a tenant (rule 4)' USING ERRCODE = 'insufficient_privilege';
  END IF;
  INSERT INTO tenant_seq AS s (tenant_id, last) VALUES (t, 1)
    ON CONFLICT (tenant_id) DO UPDATE SET last = s.last + 1
    RETURNING s.last INTO o_seq;
  INSERT INTO outbox (tenant_id, seq, scope, topic, payload) VALUES (t, o_seq, p_scope, p_topic, p_payload)
    RETURNING event_id INTO o_id;
  PERFORM pg_notify('aiops_events_outbox', json_build_object('tenant_id', t, 'event_id', o_id)::text);
END $$;

-- register records that a scope subscribes to a topic. A provider calls it before Subscribe
-- returns, with no tenant: from then on the outbox keeps for the scope the events of the
-- topic in every tenant, also in one that has none yet, until a purge. The relay calls it
-- again for its live subscribers in each pass, since a purge that another process ran did
-- not know them, and under a lease on each: one that left may be purged by then.
CREATE OR REPLACE FUNCTION events_outbox.register(p_scope text, p_topic text) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = events_outbox, pg_temp AS $$
  INSERT INTO subscriber (scope, topic) VALUES (p_scope, p_topic) ON CONFLICT DO NOTHING
$$;

-- subscribe returns the subscription of a scope to a topic, which it makes when absent and
-- the scope is registered. A new one starts at the oldest event that the outbox still holds.
-- NULL says that a purge came between missing and this call: the relay passes over it.
CREATE OR REPLACE FUNCTION events_outbox.subscribe(p_scope text, p_topic text) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = events_outbox, pg_temp AS $$
DECLARE
  t text := coalesce(current_setting('aiops.tenant', true), '');
  r uuid;
BEGIN
  IF t = '' THEN
    RAISE EXCEPTION 'events: subscribe without a tenant' USING ERRCODE = 'insufficient_privilege';
  END IF;
  -- The lock orders it with a purge, which deletes the row before it looks for subscriptions.
  PERFORM 1 FROM subscriber WHERE scope = p_scope AND topic = p_topic FOR KEY SHARE;
  IF FOUND THEN
    INSERT INTO subscription (tenant_id, scope, topic) VALUES (t, p_scope, p_topic) ON CONFLICT DO NOTHING;
  END IF;
  SELECT id INTO r FROM subscription WHERE tenant_id = t AND scope = p_scope AND topic = p_topic;
  RETURN r;
END $$;

-- ack records that a subscription handled one event of its topic. It returns false for an
-- event that it already acknowledged, and for a subscription or an event that is not one
-- of the transaction's tenant.
CREATE OR REPLACE FUNCTION events_outbox.ack(p_subscription uuid, p_seq bigint) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = events_outbox, pg_temp AS $$
DECLARE
  s    subscription;
  head bigint;
BEGIN
  SELECT * INTO s FROM subscription WHERE id = p_subscription FOR UPDATE; -- one tenant's: the policy binds the writer
  IF NOT FOUND OR p_seq <= s.acked_through THEN
    RETURN FALSE;
  END IF;
  BEGIN
    INSERT INTO ack (subscription_id, tenant_id, seq)
      SELECT s.id, o.tenant_id, o.seq FROM outbox o
      WHERE o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq = p_seq
      ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
      RETURN FALSE;
    END IF;
  EXCEPTION WHEN foreign_key_violation THEN
    RETURN FALSE; -- a sweep took the event meanwhile, so this subscription had acknowledged it
  END;
  -- seq order is commit order within a tenant, so no event appears below the head later.
  -- With min() the planner reads every event that waits.
  SELECT o.seq INTO head FROM outbox o
    WHERE o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
      AND NOT EXISTS (SELECT 1 FROM ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
    ORDER BY o.seq LIMIT 1;
  UPDATE subscription
    SET acked_through = coalesce(head - 1, (SELECT max(a.seq) FROM ack a WHERE a.subscription_id = s.id))
    WHERE id = s.id;
  DELETE FROM ack a USING subscription n
    WHERE n.id = s.id AND a.subscription_id = s.id AND a.seq <= n.acked_through;
  RETURN TRUE;
END $$;

-- purge drops the subscriptions of a scope in the transaction's tenant with their
-- acknowledgements, which go by the cascade. The scope stays registered for the topics of
-- p_live, those that it has a live subscriber for: a purge for one tenant takes nothing from
-- it in another. For any other topic it is no subscriber after it: it waits on in the
-- tenants where it still has a subscription, and in no other. The events that the scope
-- emitted stay: they are for other subscribers.
CREATE OR REPLACE FUNCTION events_outbox.purge(p_scope text, p_live text[]) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = events_outbox, pg_temp AS $$
DECLARE
  n bigint;
BEGIN
  IF coalesce(current_setting('aiops.tenant', true), '') = '' THEN
    RAISE EXCEPTION 'events: purge without a tenant' USING ERRCODE = 'insufficient_privilege';
  END IF;
  DELETE FROM subscriber WHERE scope = p_scope AND topic <> ALL (coalesce(p_live, '{}'));
  DELETE FROM subscription WHERE scope = p_scope; -- one tenant's: the policy binds the writer
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n;
END $$;

-- missing returns the subscriptions to make: one of each subscriber in each tenant that has
-- an event of its topic. It asks for one event of each pair and reads no others, since the
-- relay calls it in each pass. Before the tables have statistics the planner takes them for so
-- large that it would compile the query, which lasts longer than the query itself. With
-- statistics that name few topics it takes each topic for a common one and looks for the one
-- event from the start of the table, so a topic with none reads the whole of it. drained
-- calls it, and needs no setting of its own.
CREATE OR REPLACE FUNCTION events_outbox.missing()
RETURNS TABLE (tenant_id text, scope text, topic text)
LANGUAGE sql STABLE SET search_path = events_outbox, pg_temp SET jit = off SET enable_seqscan = off AS $$
  SELECT q.tenant_id, l.scope, l.topic
  FROM subscriber l CROSS JOIN tenant_seq q CROSS JOIN LATERAL (
    SELECT 1 FROM outbox o WHERE o.tenant_id = q.tenant_id AND o.topic = l.topic LIMIT 1) h
  WHERE NOT EXISTS (SELECT 1 FROM subscription s
    WHERE s.tenant_id = q.tenant_id AND s.scope = l.scope AND s.topic = l.topic)
$$;

-- due returns the lowest unacknowledged event of each subscription of the live
-- subscribers, given as two arrays of one length, or of every subscription where the arrays
-- are NULL.
CREATE OR REPLACE FUNCTION events_outbox.due(p_scopes text[], p_topics text[])
RETURNS TABLE (tenant_id text, subscription_id uuid, scope text, topic text, seq bigint, event_id uuid)
LANGUAGE sql STABLE SET search_path = events_outbox, pg_temp AS $$
  SELECT s.tenant_id, s.id, s.scope, s.topic, h.seq, h.event_id
  FROM subscription s CROSS JOIN LATERAL (
    SELECT o.seq, o.event_id FROM outbox o
    WHERE o.tenant_id = s.tenant_id AND o.topic = s.topic AND o.seq > s.acked_through
      AND NOT EXISTS (SELECT 1 FROM ack a WHERE a.subscription_id = s.id AND a.seq = o.seq)
    ORDER BY o.seq LIMIT 1) h
  WHERE p_scopes IS NULL OR EXISTS (SELECT 1 FROM unnest(p_scopes, p_topics) AS l(scope, topic)
    WHERE l.scope = s.scope AND l.topic = s.topic)
$$;

-- drained is the Drained() of the definition. It takes no live subscribers: a provider asks
-- it from a disposer too, when they have left.
CREATE OR REPLACE FUNCTION events_outbox.drained() RETURNS boolean
LANGUAGE sql STABLE SET search_path = events_outbox, pg_temp AS $$
  SELECT NOT EXISTS (SELECT 1 FROM due(NULL, NULL)) AND NOT EXISTS (SELECT 1 FROM missing())
$$;

-- sweep deletes the events older than p_keep that no subscription still waits for, and no
-- subscriber that has none in the tenant yet.
CREATE OR REPLACE FUNCTION events_outbox.sweep(p_keep interval) RETURNS bigint
LANGUAGE plpgsql SET search_path = events_outbox, pg_temp AS $$
DECLARE
  n bigint;
BEGIN
  DELETE FROM outbox o WHERE o.emitted_at <= now() - p_keep AND NOT EXISTS (
    SELECT 1 FROM subscription s
    WHERE s.tenant_id = o.tenant_id AND s.topic = o.topic AND o.seq > s.acked_through
      AND NOT EXISTS (SELECT 1 FROM ack a WHERE a.subscription_id = s.id AND a.seq = o.seq))
    AND NOT EXISTS (SELECT 1 FROM subscriber l
      WHERE l.topic = o.topic AND NOT EXISTS (SELECT 1 FROM subscription s
        WHERE s.tenant_id = o.tenant_id AND s.scope = l.scope AND s.topic = l.topic));
  GET DIAGNOSTICS n = ROW_COUNT;
  RETURN n;
END $$;
