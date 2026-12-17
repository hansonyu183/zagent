ALTER TABLE scheduler_batches ADD COLUMN IF NOT EXISTS collaboration_id uuid;

CREATE TABLE IF NOT EXISTS recovery_plans(
 snapshot text,agent text,plan text,original jsonb NOT NULL,released_at timestamptz,
 PRIMARY KEY(snapshot,agent,plan)
);
CREATE TABLE IF NOT EXISTS recovery_source(snapshot text PRIMARY KEY);

-- Each import of the same snapshot is a separate authorization scope.
ALTER TABLE recovery_source ADD COLUMN IF NOT EXISTS instance uuid NOT NULL DEFAULT gen_random_uuid();
CREATE TABLE IF NOT EXISTS recovery_ab_targets(
 instance uuid NOT NULL, agent text NOT NULL, plan text NOT NULL, id bigint NOT NULL,
 occurrence text NOT NULL, attempt integer NOT NULL CHECK(attempt>0),
 ledger text NOT NULL, operator text NOT NULL, number text NOT NULL,
 PRIMARY KEY(instance,id,attempt)
);
CREATE OR REPLACE VIEW scheduler_ab_scope AS
 SELECT s.instance,s.snapshot,p.agent,p.plan FROM recovery_source s JOIN recovery_plans p USING(snapshot)
 WHERE p.released_at IS NOT NULL AND p.original->>'resource'='tool:oit';
