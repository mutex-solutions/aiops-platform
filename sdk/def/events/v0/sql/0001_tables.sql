-- Version 1 of events_outbox, the outbox namespace of the events definition (ADR-064
-- decision 12): the tables. It runs as the migration owner in the schema, and the applier
-- then forces row-level security on every table but the platform table.

-- The counter of a tenant. emit holds its row until the writing transaction ended, so seq
-- order is commit order within a tenant (03-c3-kernel.md section 10, A10).
CREATE TABLE tenant_seq (
  tenant_id text   PRIMARY KEY,
  last      bigint NOT NULL
);

CREATE TABLE outbox (
  tenant_id  text        NOT NULL,
  seq        bigint      NOT NULL,
  event_id   uuid        NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  scope      text        NOT NULL, -- of the plugin that emitted the event
  topic      text        NOT NULL,
  payload    bytea       NOT NULL,
  emitted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (tenant_id, seq)
);
CREATE INDEX outbox_topic ON outbox (tenant_id, topic, seq);

-- The scopes that subscribe to a topic, live or not, whichever tenants have events of it. A
-- platform table: it holds no row of a tenant.
CREATE TABLE subscriber (
  scope text NOT NULL,
  topic text NOT NULL,
  PRIMARY KEY (scope, topic)
);

-- One row per tenant, subscriber's scope and topic.
CREATE TABLE subscription (
  id            uuid   PRIMARY KEY DEFAULT gen_random_uuid(),
  tenant_id     text   NOT NULL,
  scope         text   NOT NULL,
  topic         text   NOT NULL,
  acked_through bigint NOT NULL DEFAULT 0, -- every event of the topic up to here is acknowledged
  UNIQUE (tenant_id, scope, topic)
);

-- The acknowledgements of one subscription above its acked_through.
CREATE TABLE ack (
  subscription_id uuid   NOT NULL REFERENCES subscription (id) ON DELETE CASCADE,
  tenant_id       text   NOT NULL,
  seq             bigint NOT NULL,
  PRIMARY KEY (subscription_id, seq),
  FOREIGN KEY (tenant_id, seq) REFERENCES outbox (tenant_id, seq) ON DELETE CASCADE
);
CREATE INDEX ack_event ON ack (tenant_id, seq);
