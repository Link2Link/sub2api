ALTER TABLE redeem_codes
    ADD COLUMN max_uses integer NOT NULL DEFAULT 1 CHECK (max_uses >= 1),
    ADD COLUMN used_count integer NOT NULL DEFAULT 0 CHECK (used_count BETWEEN 0 AND max_uses),
    ADD CONSTRAINT redeem_codes_shared_types CHECK (max_uses = 1 OR type IN ('balance', 'concurrency', 'subscription')),
    -- A pre-upgrade instance must never consume a shared code as a single-use code.
    ADD CONSTRAINT redeem_codes_shared_owner CHECK (max_uses = 1 OR (used_by IS NULL AND used_at IS NULL));

CREATE TABLE redeem_code_usages (
    id bigserial PRIMARY KEY,
    redeem_code_id bigint NOT NULL REFERENCES redeem_codes(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    type varchar(20) NOT NULL,
    value decimal(20,8) NOT NULL,
    validity_days integer NOT NULL,
    used_at timestamptz NOT NULL,
    UNIQUE (redeem_code_id, user_id)
);
CREATE INDEX redeem_code_usages_user_history ON redeem_code_usages (user_id, used_at, redeem_code_id);

UPDATE redeem_codes SET used_count = 1 WHERE status = 'used' OR used_by IS NOT NULL OR used_at IS NOT NULL;
INSERT INTO redeem_code_usages (redeem_code_id, user_id, type, value, validity_days, used_at)
SELECT id, used_by, type, value, validity_days, COALESCE(used_at, created_at)
FROM redeem_codes WHERE used_by IS NOT NULL;

-- Single-use writers include registration, OAuth claim release and admin adjustments.
-- Mirror their existing writes in the same transaction (including during a rolling upgrade).
CREATE FUNCTION redeem_single_use_count() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.used_count := CASE WHEN NEW.status = 'used' OR NEW.used_by IS NOT NULL OR NEW.used_at IS NOT NULL THEN 1 ELSE 0 END;
    RETURN NEW;
END $$;
CREATE TRIGGER redeem_single_use_count BEFORE INSERT OR UPDATE OF status, used_by, used_at ON redeem_codes
FOR EACH ROW WHEN (NEW.max_uses = 1) EXECUTE FUNCTION redeem_single_use_count();

CREATE FUNCTION redeem_single_use_history() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.used_by IS NOT NULL AND OLD.used_by IS DISTINCT FROM NEW.used_by THEN
        DELETE FROM redeem_code_usages WHERE redeem_code_id = NEW.id AND user_id = OLD.used_by;
    END IF;
    IF NEW.used_by IS NOT NULL THEN
        INSERT INTO redeem_code_usages (redeem_code_id, user_id, type, value, validity_days, used_at)
        VALUES (NEW.id, NEW.used_by, NEW.type, NEW.value, NEW.validity_days, COALESCE(NEW.used_at, NEW.created_at))
        ON CONFLICT (redeem_code_id, user_id) DO UPDATE SET used_at = EXCLUDED.used_at;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER redeem_single_use_history AFTER INSERT OR UPDATE OF used_by, used_at ON redeem_codes
FOR EACH ROW WHEN (NEW.max_uses = 1) EXECUTE FUNCTION redeem_single_use_history();
