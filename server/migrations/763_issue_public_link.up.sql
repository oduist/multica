CREATE TABLE issue_public_link (
    issue_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    project_id uuid,
    token uuid NOT NULL DEFAULT gen_random_uuid(),
    origin text NOT NULL,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '1 hour',
    lease_until timestamptz NOT NULL DEFAULT now() + interval '1 minute'
);
