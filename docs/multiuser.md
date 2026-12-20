# Multi-user session isolation

Reviewed against the working tree on 2026-09-29. This page describes account and API ownership, not verified tenant process containment. See [current status](project-status.md) and [security boundaries](security.md).

One server, two modes. With **no users file configured**, pogo runs the
classic single-user shared-token server and nothing about it changes. With
`POGO_USERS_FILE` armed (password login, users.json) — the same full-featured
server switches to **per-user session isolation**: every user gets their own
session space, workspace and memory. The deployment web token is mapped to the admin account rather than providing an anonymous shared session space.

(The former delegated-JWT channel — `POGO_IDENTITY_CONFIG`, business backends
signing Ed25519 credentials for their users — has been removed. Local accounts
and their fixed tokens are the only identity source now.)

Users share the server runtime. Studio definitions select capabilities and pin a conversation snapshot; MCP connections can use account-specific credentials. These mechanisms do not establish a private operating-system environment for each account.

## What isolation means, precisely

- **Sessions.** Ownership lives in an authoritative SQLite registry
  (`catalog.db`, beside the transcripts). Listing, reading, renaming,
  deleting, messaging and streaming all answer through the owner's scope;
  another user's session id returns 404 exactly like a missing one. Session
  ids in this mode carry a 128-bit random suffix and are globally unique —
  one id never names two owners, even after deletion (tombstone).
- **Workspace.** Each user's sessions resolve workspace requests under
  `<server root>/users/<subject prefix>/`. Studio adds a default `agents/<id>`
  directory. File tools, uploads and file-panel requests apply path guards;
  starting a shell in this directory does not by itself confine that shell.
- **Memory.** Per user, under their own root (`<root>/.pogo/memory`). One
  user's notes are not injected into another user's system prompt or granted
  through its file-tool write roots. Memory remains shared across one user's Agents.
  That holds through symbolic links too (since 2026-11-15): the directory is
  a path in the user's own workspace, and one that leaves the user's root
  once links are followed — the user's own, or an Agent's under
  `agents/<id>` — is not listed, not granted to the file tools and not read
  or written through, until it is a real directory again (`docs/security.md`).
- **Checkpoints and the file journal.** Per-user instances, keyed by the
  owner's root: rewinding files or reviewing workspace changes touches only
  that user's tree.
- **Operator surfaces.** The configuration, MCP, sandbox, skills-upload,
  starters, panels, scheduler and log endpoints answer only to the admin
  grant: the default admin account, or accounts flagged `"admin": true` in
  users.json.
  Ordinary accounts can use the published Agent surfaces, Agent-private workflows and their own
  session space, but cannot use administrator-only configuration routes.
  Conversation surfaces (models, skills listing, tools, attachments policy)
  stay open to every authenticated user.
- **Tokens are bound to accounts and never expire.** In multi-user mode
  `POGO_WEB_TOKEN` maps to the default **admin** account (identity, session
  space and the operator grant); every other account can carry its own fixed
  token in users.json (`"token"` field, minted with `pogo -gen-token`) and
  enters exactly that account's space via `Authorization: Bearer` or
  `?token=`. Rotating a token is editing the file and restarting. In
  single-user deployments (no identity sources) the shared token keeps its
  classic meaning unchanged.
- **pogo-as-MCP server (`/mcp`, `/sse`)** keeps its own operator-configured
  machine credential. Its tasks run unowned and are invisible in user lists;
  it is an operator integration, not a per-user surface. Agent-scoped MCP also
  checks the selected Agent and its MCP-export binding; machine callers cannot
  use that binding to continue an owned Web conversation.

## Process boundary still requiring work

The current ordinary session registry does not pass the available strict
`tools.CommandScope` to Bash. `Session.Terminal` calls `startTerminal`, which
passes a nil scope. The generic Linux sandbox exposes a read-only view of the
filesystem and makes configured roots, including HOME, writable; masking the
private Skill store is a separate protection. Therefore API ownership and
separate default directories must not be advertised as full cross-user shell
or terminal isolation. This is a static finding; live cross-user containment
has not been accepted in this review.

## Accounts and fixed tokens (users.json)

Password login and fixed tokens are two shapes of the same account table.
Manage it by editing `POGO_USERS_FILE` (writable-mounted in deployments) —
each row is one account:

```json
{
  "users": [
    {"username": "admin",  "hash": "pbkdf2-sha256$…", "created": "2026-09-11"},
    {"username": "ywapi",  "hash": "pbkdf2-sha256$…", "token": "kM8…32chars", "created": "2026-09-11"},
    {"username": "ops",    "hash": "pbkdf2-sha256$…", "admin": true}
  ]
}
```

- **Passwords**: `pogo -hash-password` (reads stdin) prints a paste-ready
  line. Change from the UI's settings dialog writes through to the file.
- **Fixed tokens**: `pogo -gen-token` prints a candidate; paste it into the
  account's `"token"` field and restart. No expiry by design — rotation is
  editing the value. External systems integrate with
  `Authorization: Bearer <token>` or `?token=<token>` on any API call, or
  with username/password via `POST /api/login` (HttpOnly cookie follows).
- **Admin**: the `admin` account (or `"admin": true`) holds the operator
  grant; `POGO_WEB_TOKEN` is bound to it.
- The gate page offers both shapes: the token field always, the
  username/password form one toggle away when accounts exist.
- **From the settings panel**: an admin creates an account under 账号与安全 →
  新建账号 (`POST /api/accounts`, admin only; body `{username, access_key,
  password?}`). The account is an ordinary user whose `"token"` is the
  access key typed in the form (or generated there, 32 characters like
  `-gen-token`); that person picks 访问密钥 on the sign-in page and enters it.
  Rules: the key is 16–128 URL-safe characters (letters, digits, `- _ . ~`)
  and must differ from every other account's key and from `POGO_WEB_TOKEN`
  (otherwise one identity would shadow the other); the password is optional
  (none means a random one nobody knows, so the key is the only way in until
  an admin sets a password in the same panel); `admin` is reserved.
  Failures answer `{error, code}` — `username_taken`, `access_key_taken`,
  `invalid_username`, `invalid_access_key`, `invalid_password`. Effective
  at once, no restart; the response never echoes the key, and the list only
  shows that one is set.
- **Agents are per account** (2026-11-11): the Agents page
  (`GET /api/manage/agents`) lists only the caller's own Agents, drafts and
  instructions included; every account may create Agents and edit or delete
  its own (`POST/PATCH/DELETE /api/manage/agents…`, someone else's answers
  404); the capability catalog, template list and starter generation are open
  to accounts, saving or deleting templates stays the operator's. Ownership is
  kept in `agent-owners.json` beside `agent-studio.json` (the registry is
  decoded strictly, so an older binary must not meet an unknown field after a
  rollback). Agents from before ownership have no entry and stay the
  operators' — every account with the admin grant lists and edits them. A
  published Agent stays reachable by others through its link and in rooms
  (`GET /api/apps/{id}`), with its instructions hidden and `can_edit` false;
  the chat page's starter cards, and `POST /api/sessions/{sid}/starter-assets`
  for an Agent conversation, follow the owner. Every route that takes an Agent
  id asks the same question as that page (2026-11-15): another account's
  draft, another account's own assistant and an id that is no Agent are
  answered alike, as missing. That covers the Agent's flows
  (`/api/apps/{id}/agent-workflows…`, 404 like the page), the tools list and
  a scheduled task for an Agent, adding an Agent to a room, and what an
  account keeps beside an Agent — its shortcuts, the skills written with it,
  its bookmarks — which the Agent's own account also reaches while it is a
  draft, where "published, or an operator" used to be asked. The list answers
  `{agents, can_manage, admin}`: `can_manage` is "may manage its own Agents",
  `admin` the operator grant. Ordinary accounts do not see the model, MCP,
  account and settings modules in the Studio sidebar.
- **Confirming Agent deletion**. Both deleting an Agent and manually resuming
  a partial deletion use `DELETE /api/manage/agents/{id}` with a JSON body
  `{"credential":"…"}`. In both modes, enter the dedicated Agent deletion key.
  Login passwords and access keys cannot authorize this action. The session
  still needs permission to manage the Agent. A preview only needs that session.
  - `deploy.sh start` and `deploy.sh restart` create `agent-delete.key` in the
    deployment directory if missing and reuse it on later starts. Keep the file
    private. Only its SHA-256 digest goes to the application container.
  - For a standalone `pogo -web`, set `POGO_AGENT_DELETE_KEY_FILE` to a private
    file outside Agent workspaces (created if missing), or provide
    `POGO_AGENT_DELETE_KEY_SHA256` with the digest of the key text without
    its trailing newline. Without a configured key, deletion is unavailable.
  - Operator scripts that delete Agents must explicitly set
    `POGO_AGENT_DELETE_KEY_FILE` to the local file path. Never paste its
    contents into chat, command arguments, or logs.
  - Re-enter the key for each manual attempt. A server restart can finish an
    already confirmed deletion without storing the key with the deletion job.
- **Self-provisioning**: `POST /api/login` with an unknown username and an
  extra `admin_password` field (the admin account's password, or the
  deployment token — the same operator key in its two spellings) creates the
  account on the spot and logs it in. This is the external-system onboarding
  flow: send url + username + password (+ admin key) and the account exists.
  Rules: 8–128 character password (rune count), sane username (no control
  characters, not the reserved `admin`), the new account is an ordinary user,
  every failed attempt counts into the per-IP login lockout, and failures
  answer a uniform 401 that does not reveal which check failed.
- **Login lockout behind a reverse proxy**: the lockout (5 failures, 15
  minutes) counts per client address, which is the connection's address
  unless `POGO_TRUSTED_PROXIES` names the proxy. Behind a reverse proxy
  without that setting, everyone shares one count: five failures from anyone
  lock everyone out. Set it to the proxy's addresses or ranges (commas or
  spaces, e.g. `10.0.0.0/8, ::1`); then, for connections from those
  addresses only, the client is the rightmost `X-Forwarded-For` entry that is
  not one of them. A value that does not parse stops the server.

## Legacy sessions

Sessions written before isolation (CLI-era transcripts, files copied in) have
no ownership row and are **invisible** in multi-user mode — ownership is
never inferred from a file's presence. Before deciding who owns legacy
records, take a read-only inventory (ids, sizes, hashes; no conversation
bodies):

```powershell
node scripts/session-ownership-inventory.mjs C:/legacy/sessions > ownership-inventory.json
```

Backfilling owners onto existing transcripts is the explicit migration stage
(`catalog.Create` per row, from the inventory's `owner_mapping`); it has not
been automated in this batch.

## Known limits of this batch

- No per-user run/stream/session quotas yet (the first batch's counters went
  with its restricted server; they return as generic limits if the business
  needs them).
- No general immediate user-disable/revocation callback. Fixed account tokens
  do not expire; rotate them through the account configuration and restart.
  There is no current business-signed short-lived JWT channel.
- Ordinary scheduled prompt jobs run as CLI child processes whose transcripts
  land unowned. Agent-bound schedules use the Web Agent runtime with their
  existing owner and Agent bindings. Retired platform-workflow schedules are
  excluded rather than converted into ordinary prompt jobs.
- The old delegated embed bridge is not a supported integration contract.
  External systems must use the current local-account/token API or explicitly
  design and implement a new identity integration.
