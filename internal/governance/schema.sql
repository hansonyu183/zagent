-- The user ID is also its only personal Agent ID.
CREATE TABLE IF NOT EXISTS gov_agents (
 id text PRIMARY KEY,
 department text NOT NULL,
 owner_id text REFERENCES gov_agents(id),
 enabled boolean NOT NULL DEFAULT false,
 CHECK (owner_id IS NULL OR department <> '')
);
ALTER TABLE gov_agents ADD COLUMN IF NOT EXISTS channel text, ADD COLUMN IF NOT EXISTS subject text;
CREATE UNIQUE INDEX IF NOT EXISTS gov_channel_identity ON gov_agents(channel,subject);
CREATE TABLE IF NOT EXISTS gov_templates (
 name text PRIMARY KEY, rules jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS gov_assignments (
 scope text PRIMARY KEY, template text NOT NULL REFERENCES gov_templates
);
CREATE TABLE IF NOT EXISTS gov_keys (
 id text PRIMARY KEY, provider text NOT NULL, account text NOT NULL,
 sealed bytea, version bigint NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS gov_models (
 agent text PRIMARY KEY REFERENCES gov_agents, key_id text NOT NULL REFERENCES gov_keys,
 model text NOT NULL, rate bigint NOT NULL, alternative text NOT NULL, lower_rate bigint NOT NULL,
 switch_at bigint NOT NULL, switched boolean NOT NULL DEFAULT false
);
CREATE TABLE IF NOT EXISTS gov_limits (
 scope text PRIMARY KEY, limits jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS gov_usage (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), agent text NOT NULL REFERENCES gov_agents,
 department text NOT NULL, started timestamptz NOT NULL DEFAULT now(),
 key_id text NOT NULL, version bigint NOT NULL, model text NOT NULL,
 rate bigint NOT NULL, tokens bigint NOT NULL, active boolean NOT NULL DEFAULT true
);
CREATE INDEX IF NOT EXISTS gov_usage_by_agent ON gov_usage(agent,started);
CREATE TABLE IF NOT EXISTS gov_alerts (
 scope text PRIMARY KEY, reason text NOT NULL, updated timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS gov_instructions (
 scope text PRIMARY KEY,
 agent_id text GENERATED ALWAYS AS (CASE WHEN scope LIKE 'agent:%' THEN substr(scope,7) END) STORED REFERENCES gov_agents(id) ON DELETE CASCADE,
 content text NOT NULL, version bigint NOT NULL
);
CREATE TABLE IF NOT EXISTS gov_frameworks (
 agent text REFERENCES gov_agents(id) ON DELETE CASCADE,
 framework text NOT NULL, native json NOT NULL,
 version bigint NOT NULL, digest text NOT NULL,
 PRIMARY KEY(agent,framework)
);
CREATE TABLE IF NOT EXISTS gov_loads (
 agent text PRIMARY KEY REFERENCES gov_agents(id) ON DELETE CASCADE,
 container_id text NOT NULL, version bigint NOT NULL, digest text NOT NULL,
 framework_version text NOT NULL
);
