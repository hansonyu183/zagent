-- Remove empty legacy columns only. Never release bound work as personal work.
DO $$
BEGIN
 IF EXISTS (SELECT FROM pg_attribute WHERE attrelid='scheduler_batches'::regclass AND attname='collaboration_id') THEN
   LOCK TABLE scheduler_batches IN ACCESS EXCLUSIVE MODE;
   IF EXISTS (SELECT FROM scheduler_batches WHERE collaboration_id IS NOT NULL) THEN
     RAISE EXCEPTION 'Isolate legacy scheduler batches before startup or restore';
   END IF;
   ALTER TABLE scheduler_batches DROP COLUMN collaboration_id;
 END IF;
 IF EXISTS (SELECT FROM pg_attribute WHERE attrelid='scheduler_plans'::regclass AND attname='time_target') THEN
   LOCK TABLE scheduler_plans IN ACCESS EXCLUSIVE MODE;
   IF EXISTS (SELECT FROM scheduler_plans WHERE time_target IS NOT NULL) THEN
     RAISE EXCEPTION 'Isolate legacy scheduler plans before startup or restore';
   END IF;
   ALTER TABLE scheduler_plans DROP COLUMN time_target;
 END IF;
END $$;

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
