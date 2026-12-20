CREATE TABLE orgs_organizations (
    id text PRIMARY KEY,
    name text NOT NULL,
    slug text NOT NULL UNIQUE,
    personal_user_id text UNIQUE REFERENCES auth_users(id) ON DELETE CASCADE,
    created_at timestamp NOT NULL
);
CREATE TABLE orgs_memberships (
    organization_id text NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE,
    user_id text NOT NULL REFERENCES auth_users(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at timestamp NOT NULL,
    PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX orgs_memberships_user_id_idx ON orgs_memberships (user_id);
CREATE TABLE orgs_invitations (
    id text PRIMARY KEY,
    organization_id text NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE,
    email text NOT NULL,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    token_hash text NOT NULL UNIQUE,
    invited_by_id text REFERENCES auth_users(id) ON DELETE SET NULL,
    created_at timestamp NOT NULL,
    expires_at timestamp NOT NULL,
    accepted_at timestamp,
    accepted_by_id text REFERENCES auth_users(id) ON DELETE SET NULL,
    revoked_at timestamp
);
CREATE INDEX orgs_invitations_organization_id_idx ON orgs_invitations (organization_id);
