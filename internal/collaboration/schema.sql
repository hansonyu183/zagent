CREATE TABLE IF NOT EXISTS collaboration_transfers (
 id uuid PRIMARY KEY, spec jsonb NOT NULL, manifest jsonb,
 created_at timestamptz NOT NULL DEFAULT now()
);

-- Keep the original scheduler identity independent of current ownership.
CREATE TABLE IF NOT EXISTS collaboration_tasks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 agent text NOT NULL, plan text NOT NULL, occurrence text NOT NULL,
 batch_id bigint NOT NULL UNIQUE,
 parent_id uuid REFERENCES collaboration_tasks,
 dispatched_by text NOT NULL REFERENCES gov_agents,
 withdrawn_at timestamptz,
 owner text NOT NULL REFERENCES gov_agents,
 transfer_id uuid REFERENCES collaboration_transfers, accepted_at timestamptz, accepted_attempt integer,
 paused boolean NOT NULL DEFAULT false,
 UNIQUE(agent,plan,occurrence)
);

CREATE INDEX IF NOT EXISTS collaboration_children ON collaboration_tasks(parent_id);

-- A restored scheduler is never the authority for registration or resumption.
CREATE OR REPLACE VIEW collaboration_batches AS
 SELECT b.agent,b.plan,b.occurrence,b.id,b.state,b.attempt,p.resource,
        b.state='waiting' AND b.operation_ref='' AND b.evidence='' AND b.progress='' AS clean_wait
 FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan)
 WHERE NOT p.cancelled AND b.state IN ('queued','running','waiting','checking','verify','held')
 AND NOT EXISTS (SELECT FROM recovery_source);

CREATE OR REPLACE VIEW collaboration_current_tasks AS
 SELECT t.id,t.agent,t.plan,t.occurrence,t.batch_id,t.owner,t.transfer_id,
        t.paused OR (t.transfer_id IS NOT NULL AND t.accepted_at IS NULL) AS paused,
        t.parent_id,t.dispatched_by,
        CASE WHEN b.clean_wait AND b.attempt=t.accepted_attempt THEN b.attempt END AS accepted_attempt
 FROM collaboration_tasks t JOIN collaboration_batches b USING(agent,plan,occurrence)
 WHERE b.id=t.batch_id AND t.withdrawn_at IS NULL;

CREATE TABLE IF NOT EXISTS collaboration_requests (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 task_id uuid NOT NULL REFERENCES collaboration_tasks,
 transfer_id uuid REFERENCES collaboration_transfers,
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
