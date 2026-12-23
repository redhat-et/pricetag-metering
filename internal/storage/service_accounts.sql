-- Called under the existing migration lock. No backfill or changes to usage.
CREATE UNIQUE INDEX IF NOT EXISTS policy_subjects_typed_ref
    ON policy_subjects (tenant_id, subject_id, principal_type);

CREATE TABLE IF NOT EXISTS service_account_policies (
    tenant_id uuid NOT NULL REFERENCES policy_tenants,
    policy_id uuid NOT NULL,
    name text NOT NULL CHECK (btrim(name) <> ''),
    monthly_cents bigint NOT NULL CHECK (monthly_cents >= 0),
    monthly_tokens bigint CHECK (monthly_tokens > 0),
    free_only boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    retired_at timestamptz,
    PRIMARY KEY (tenant_id, policy_id),
    UNIQUE (tenant_id, name)
);

-- NULL for reusable policies. A dedicated payer stays bound to its original
-- account across edits so changing the budget cannot reset monthly spend.
ALTER TABLE service_account_policies ADD COLUMN IF NOT EXISTS dedicated_subject_id uuid;
CREATE UNIQUE INDEX IF NOT EXISTS service_policy_dedicated
    ON service_account_policies(tenant_id,dedicated_subject_id) WHERE dedicated_subject_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS service_account_policy_groups (
    tenant_id uuid NOT NULL,
    policy_id uuid NOT NULL,
    group_id uuid NOT NULL,
    kind text GENERATED ALWAYS AS ('group'::text) STORED,
    PRIMARY KEY (tenant_id, policy_id, group_id),
    FOREIGN KEY (tenant_id, policy_id) REFERENCES service_account_policies,
    FOREIGN KEY (tenant_id, group_id, kind)
        REFERENCES policy_subjects (tenant_id, subject_id, principal_type)
);

CREATE TABLE IF NOT EXISTS service_account_policy_models (
    tenant_id uuid NOT NULL,
    policy_id uuid NOT NULL,
    model_id text NOT NULL CHECK (btrim(model_id) <> ''),
    PRIMARY KEY (tenant_id, policy_id, model_id),
    FOREIGN KEY (tenant_id, policy_id) REFERENCES service_account_policies
);

-- Status and display name live on policy_subjects. The login is derived
-- from the globally unique actor UUID and never from a display name.
CREATE TABLE IF NOT EXISTS service_accounts (
    tenant_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    kind text GENERATED ALWAYS AS ('service_identity'::text) STORED,
    owner_id uuid NOT NULL,
    owner_kind text NOT NULL CHECK (owner_kind IN ('partner_user','group')),
    policy_id uuid,
    purpose text NOT NULL,
    cost_center text NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    free_only boolean NOT NULL DEFAULT false,
    monthly_cap_cents bigint CHECK (monthly_cap_cents >= 0),
    created_by uuid NOT NULL,
    request_id uuid NOT NULL,
    request_fingerprint text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, subject_id),
    UNIQUE (tenant_id, created_by, request_id),
    CHECK ((owner_kind = 'group') = (policy_id IS NOT NULL)),
    FOREIGN KEY (tenant_id, subject_id, kind)
        REFERENCES policy_subjects (tenant_id, subject_id, principal_type),
    FOREIGN KEY (tenant_id, owner_id, owner_kind)
        REFERENCES policy_subjects (tenant_id, subject_id, principal_type),
    FOREIGN KEY (tenant_id, policy_id, owner_id) REFERENCES service_account_policy_groups
);
CREATE INDEX IF NOT EXISTS service_accounts_owner ON service_accounts (tenant_id, owner_id);
ALTER TABLE service_accounts ADD COLUMN IF NOT EXISTS request_fingerprint text;

CREATE TABLE IF NOT EXISTS service_account_models (
    tenant_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    model_id text NOT NULL CHECK (btrim(model_id) <> ''),
    PRIMARY KEY (tenant_id, subject_id, model_id),
    FOREIGN KEY (tenant_id, subject_id) REFERENCES service_accounts
);

CREATE TABLE IF NOT EXISTS service_account_managers (
    tenant_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    manager_id uuid NOT NULL,
    kind text GENERATED ALWAYS AS ('partner_user'::text) STORED,
    PRIMARY KEY (tenant_id, subject_id, manager_id),
    FOREIGN KEY (tenant_id, subject_id) REFERENCES service_accounts,
    FOREIGN KEY (tenant_id, manager_id, kind)
        REFERENCES policy_subjects (tenant_id, subject_id, principal_type)
);

-- Existing assignments retain their live directory membership requirement.
ALTER TABLE service_account_managers ADD COLUMN IF NOT EXISTS direct_assignment boolean NOT NULL DEFAULT false;

-- An intent exists before contacting the key service. Never store a key value.
CREATE TABLE IF NOT EXISTS service_account_keys (
    tenant_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    created_by uuid NOT NULL,
    key_id uuid UNIQUE,
    name text NOT NULL,
    state text NOT NULL CHECK (state IN ('minting','active','revoking','revoked','uncertain')),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    last_used_at timestamptz,
    PRIMARY KEY (tenant_id,subject_id,operation_id),
    FOREIGN KEY (tenant_id,subject_id) REFERENCES service_accounts,
    CHECK (state <> 'active' OR (key_id IS NOT NULL AND expires_at IS NOT NULL))
);

CREATE TABLE IF NOT EXISTS service_admissions (
    admission_id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    key_id uuid NOT NULL REFERENCES service_account_keys(key_id),
    payer_id uuid NOT NULL,
    payer_login text NOT NULL,
    owner_kind text NOT NULL,
    cost_center text NOT NULL,
    selection_revision bigint NOT NULL,
    policy_revision bigint NOT NULL,
    admitted_at timestamptz NOT NULL DEFAULT now(),
    model text NOT NULL,
    input_cost_per_mtok numeric NOT NULL,
    output_cost_per_mtok numeric NOT NULL,
    cache_read_cost_per_mtok numeric NOT NULL,
    cache_write_cost_per_mtok numeric NOT NULL,
    event_id text UNIQUE,
    settled_at timestamptz,
    spent_usd numeric(20,8),
    tokens bigint,
    FOREIGN KEY (tenant_id,subject_id) REFERENCES service_accounts
);
CREATE INDEX IF NOT EXISTS service_actor_period ON service_admissions (tenant_id,subject_id,settled_at);
CREATE INDEX IF NOT EXISTS service_payer_period ON service_admissions (tenant_id,payer_id,settled_at);
