CREATE TABLE orgs_organizations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    slug text NOT NULL UNIQUE,
    personal_user_id uuid UNIQUE REFERENCES auth_users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL
);

CREATE TABLE orgs_memberships (
    organization_id uuid NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES auth_users(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (organization_id, user_id)
);

CREATE INDEX orgs_memberships_user_id_idx ON orgs_memberships (user_id);

CREATE TABLE orgs_invitations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE,
    email text NOT NULL,
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    token_hash text NOT NULL UNIQUE,
    invited_by_id uuid REFERENCES auth_users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    accepted_at timestamptz,
    accepted_by_id uuid REFERENCES auth_users(id) ON DELETE SET NULL,
    revoked_at timestamptz
);

CREATE INDEX orgs_invitations_organization_id_idx ON orgs_invitations (organization_id);
