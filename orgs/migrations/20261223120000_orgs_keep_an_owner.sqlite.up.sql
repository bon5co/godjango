-- An organization keeps an active owner when a user row is deleted, whoever
-- deletes it. The memberships go with the user, so the refusal has to come
-- before the delete. The user's own personal organization goes with them, and so
-- does the one of a user who is already deleted.
CREATE TRIGGER orgs_keep_an_owner BEFORE DELETE ON auth_users
WHEN EXISTS (
    SELECT 1 FROM orgs_memberships m
    JOIN orgs_organizations o ON o.id = m.organization_id
    WHERE m.user_id = OLD.id AND m.role = 'owner'
      AND o.personal_user_id IS NOT OLD.id
      AND (o.personal_user_id IS NULL OR EXISTS (SELECT 1 FROM auth_users p WHERE p.id = o.personal_user_id))
      AND NOT EXISTS (
          SELECT 1 FROM orgs_memberships others
          JOIN auth_users u ON u.id = others.user_id
          WHERE others.organization_id = o.id AND others.role = 'owner'
            AND others.user_id <> OLD.id AND u.is_active
      )
)
BEGIN
    SELECT RAISE(ABORT, 'orgs_last_owner: the user is the last active owner of an organization');
END;
