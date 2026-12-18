-- Platform mirror of sandbox-native long-term memory. Contents are
-- user-visible memory only: credentials are refused before they ever reach
-- this schema, in the sandbox adapter and again during sync.
CREATE TABLE IF NOT EXISTS memory_entries (
 agent text NOT NULL,
 id text NOT NULL,
 content text NOT NULL,
 session text NOT NULL DEFAULT '',
 revision integer NOT NULL DEFAULT 1,
 sealed boolean NOT NULL DEFAULT false,
 deleted boolean NOT NULL DEFAULT false,
 ledger text NOT NULL DEFAULT '',
 operator_id text NOT NULL DEFAULT '',
 message_id text NOT NULL DEFAULT '',
 conversation text NOT NULL DEFAULT '',
 turn bigint NOT NULL DEFAULT 0,
 sources jsonb NOT NULL DEFAULT '{}',
 created timestamptz NOT NULL DEFAULT now(),
 updated timestamptz NOT NULL DEFAULT now(),
 search tsvector GENERATED ALWAYS AS (to_tsvector('simple', content)) STORED,
 PRIMARY KEY (agent,id)
);
CREATE TABLE IF NOT EXISTS memory_history (
 agent text NOT NULL,
 id text NOT NULL,
 revision integer NOT NULL,
 content text NOT NULL,
 at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (agent,id,revision)
);
CREATE INDEX IF NOT EXISTS memory_search_idx ON memory_entries USING gin (search);
CREATE INDEX IF NOT EXISTS memory_turn_idx ON memory_entries (agent,turn);
