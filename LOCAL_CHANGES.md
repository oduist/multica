# Local changes in oduist/multica

This file tracks behavior the fork maintains across updates from [multica-ai/multica](https://github.com/multica-ai/multica). Target the fork's `main` branch for integration PRs.

Before integrating upstream changes, identify which entries overlap the incoming diff. Resolve conflicts against the behavior below and verify each affected entry after integration. If upstream now provides equivalent functionality, verify existing data and user workflows before retiring local code. Keep the link to this register at the top of [AGENTS.md](AGENTS.md).

## Temporary public issue links

- **Access.** Only the human creator of a workspace-visible issue can create, retrieve, or revoke its link. Keep the action in the shared web and desktop [issue menu](packages/views/issues/actions/issue-actions-menu-items.tsx) and [dialog](packages/views/modals/issue-public-link.tsx). Ordinary issue links still require workspace access.
- **Public page.** The [server](server/internal/handler/issue_public_link.go) renders the current title, description, comments, replies, and author names on each visit. Keep attachments, link targets, system events, and agent run history out of the public response.
- **Transport.** The [Quick Tunnel connector](server/internal/handler/issue_share_tunnel.go) exposes only the dedicated read-only page. Keep `cloudflared` available in the [server image](Dockerfile) and preserve connector shutdown and expiry handling.
- **Revocation.** Links last up to one hour. Revoke them on request, issue deletion, project moves (including batch edits), and project visibility changes. Moving an issue back or restoring visibility must never reactivate a link. Preserve the `issue_public_link` migration and transactional cleanup when updating SQL and regenerating sqlc.

Run [TestIssuePublicLink](server/internal/handler/issue_public_link_test.go) against a migrated worktree database and the [API response tests](packages/core/api/issue-public-link.test.ts). For a tunnel smoke test, share a synthetic issue, refresh after adding a comment, then revoke the link and verify that the old URL no longer returns the discussion.
