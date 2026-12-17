CREATE TABLE IF NOT EXISTS collaboration_requests (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 requester text NOT NULL REFERENCES gov_agents,
 department text NOT NULL,
 responder text NOT NULL REFERENCES gov_agents,
 scope jsonb NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','approved','rejected','cancelled','revoked')),
 created_at timestamptz NOT NULL DEFAULT now(),
 decided_by text REFERENCES gov_agents,
 decided_at timestamptz,
 stopped_at timestamptz
);

-- Personal users act for themselves. A dedicated Agent needs an active owner.
CREATE OR REPLACE VIEW collaboration_participants AS
 SELECT a.id, a.department, u.id AS responsible
 FROM gov_agents a JOIN gov_agents u ON u.id=coalesce(a.owner_id,a.id)
 WHERE a.enabled AND u.enabled AND u.owner_id IS NULL;
