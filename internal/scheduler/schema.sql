CREATE TABLE IF NOT EXISTS scheduler_agents (
 agent text PRIMARY KEY REFERENCES gov_agents,
 slots integer NOT NULL DEFAULT 1,
 network_limit integer NOT NULL DEFAULT 3,
 model_limit integer NOT NULL DEFAULT 3,
 network_delay integer NOT NULL DEFAULT 5,
 model_delay integer NOT NULL DEFAULT 30,
 lease_seconds integer NOT NULL DEFAULT 60
);

CREATE TABLE IF NOT EXISTS scheduler_plans (
 created_order bigint GENERATED ALWAYS AS IDENTITY,
 agent text REFERENCES scheduler_agents, plan text, task text NOT NULL,
 resource text NOT NULL, priority integer NOT NULL,
 trigger_kind text NOT NULL, next_at timestamptz, period_seconds integer NOT NULL,
 cancelled boolean NOT NULL DEFAULT false,
 PRIMARY KEY(agent,plan)
);

CREATE TABLE IF NOT EXISTS scheduler_batches (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 agent text, plan text, occurrence text NOT NULL,
 scheduled timestamptz NOT NULL, available timestamptz NOT NULL,
 state text NOT NULL DEFAULT 'queued', attempt integer NOT NULL DEFAULT 0,
 expires timestamptz, network_count integer NOT NULL DEFAULT 0,
 model_count integer NOT NULL DEFAULT 0, progress text NOT NULL DEFAULT '',
 operation_ref text NOT NULL DEFAULT '', evidence text NOT NULL DEFAULT '',
 FOREIGN KEY(agent,plan) REFERENCES scheduler_plans,
 UNIQUE(agent,plan,occurrence)
);
ALTER TABLE scheduler_batches
 ADD COLUMN IF NOT EXISTS container_id text,
 ADD COLUMN IF NOT EXISTS container_started timestamptz;
CREATE INDEX IF NOT EXISTS scheduler_pending ON scheduler_batches(agent,state,available);

CREATE TABLE IF NOT EXISTS scheduler_host (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 capacity integer NOT NULL DEFAULT 10 CHECK(capacity>0)
);
INSERT INTO scheduler_host DEFAULT VALUES ON CONFLICT DO NOTHING;

ALTER TABLE scheduler_plans ADD COLUMN IF NOT EXISTS time_target jsonb;

-- Keep the source key for deduplication and the collaboration registry.
ALTER TABLE scheduler_batches
 ADD COLUMN IF NOT EXISTS executor text REFERENCES scheduler_agents,
 ADD COLUMN IF NOT EXISTS execution_transfer uuid;
