-- An organization keeps an active owner when a user row is deleted, whoever
-- deletes it. The memberships go with the user, so the refusal has to come
-- before the delete.
CREATE FUNCTION orgs_keep_an_owner() RETURNS trigger
LANGUAGE plpgsql
SET search_path FROM CURRENT
AS $$
DECLARE
    owned uuid;
BEGIN
    -- Every write of a membership in this app locks the organization row first.
    -- Taking the same locks, in the order of the ids, lets none of them change
    -- the owners between the count below and the delete.
    PERFORM 1 FROM orgs_organizations
        WHERE id IN (SELECT organization_id FROM orgs_memberships WHERE user_id = OLD.id AND role = 'owner')
        ORDER BY id
        FOR UPDATE;

    -- The user's own personal organization goes with them, and so does the one
    -- of a user who is already deleted.
    FOR owned IN
        SELECT o.id FROM orgs_organizations o
        JOIN orgs_memberships m ON m.organization_id = o.id
        WHERE m.user_id = OLD.id AND m.role = 'owner'
          AND o.personal_user_id IS DISTINCT FROM OLD.id
          AND (o.personal_user_id IS NULL OR EXISTS (SELECT 1 FROM auth_users p WHERE p.id = o.personal_user_id))
    LOOP
        -- The row of the owner who stays is locked, so a transaction that reads
        -- an older snapshot (REPEATABLE READ, SERIALIZABLE) fails instead of
        -- counting an owner who is gone.
        PERFORM 1 FROM orgs_memberships others
            JOIN auth_users u ON u.id = others.user_id
            WHERE others.organization_id = owned AND others.role = 'owner'
              AND others.user_id <> OLD.id AND u.is_active
            LIMIT 1
            FOR SHARE OF others;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'orgs_last_owner: the user is the last active owner of organization %', owned
                USING ERRCODE = '23001', CONSTRAINT = 'orgs_last_owner';
        END IF;
    END LOOP;
    RETURN OLD;
END
$$;
--bun:split
CREATE TRIGGER orgs_keep_an_owner BEFORE DELETE ON auth_users
    FOR EACH ROW EXECUTE FUNCTION orgs_keep_an_owner();
