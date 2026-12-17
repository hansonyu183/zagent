CREATE TABLE IF NOT EXISTS recovery_log(
 at timestamptz NOT NULL DEFAULT now(),kind text NOT NULL,agent text NOT NULL,receipts jsonb NOT NULL
);
CREATE OR REPLACE FUNCTION recovery_disable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  IF EXISTS (SELECT FROM sandbox_holds WHERE agent=NEW.id AND phase='deleted') THEN
   RAISE EXCEPTION 'retired identifier' USING ERRCODE='23503';
  END IF;
 ELSIF OLD.enabled AND NOT NEW.enabled THEN
  INSERT INTO sandbox_schedule(agent,active) VALUES(NEW.id,false)
   ON CONFLICT(agent) DO UPDATE SET active=false;
  INSERT INTO sandbox_holds(agent,phase) VALUES(NEW.id,'pending')
   ON CONFLICT(agent) DO UPDATE SET phase='pending';
 ELSIF NEW.enabled AND NOT OLD.enabled THEN
  IF EXISTS(SELECT FROM sandbox_holds WHERE agent=NEW.id AND phase IN ('pending','failed','deleted','quarantined')) THEN
   RAISE EXCEPTION 'archive pending' USING ERRCODE='23503';
  END IF;
  DELETE FROM sandbox_holds WHERE agent=NEW.id;
 END IF;
 RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER recovery_disable AFTER INSERT OR UPDATE OF enabled ON gov_agents
 FOR EACH ROW EXECUTE FUNCTION recovery_disable();
CREATE TABLE IF NOT EXISTS recovery_confirm(
 agent text PRIMARY KEY, challenge uuid NOT NULL DEFAULT gen_random_uuid(),
 impact jsonb NOT NULL, expires timestamptz NOT NULL DEFAULT now()+interval '10 minutes'
);

-- Inert checkpoints. The scheduler never reads these tables.
CREATE TABLE IF NOT EXISTS recovery_identities(
 snapshot text, agent text, original jsonb NOT NULL, checked_at timestamptz,
 PRIMARY KEY(snapshot,agent)
);
CREATE TABLE IF NOT EXISTS recovery_plans(
 snapshot text,agent text,plan text,original jsonb NOT NULL,released_at timestamptz,
 PRIMARY KEY(snapshot,agent,plan)
);
CREATE TABLE IF NOT EXISTS recovery_batches(
 snapshot text,agent text,plan text,id bigint,original jsonb NOT NULL,
 PRIMARY KEY(snapshot,id)
);
CREATE TABLE IF NOT EXISTS recovery_source(snapshot text PRIMARY KEY);
