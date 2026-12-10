# AI Task Bridge

**[日本語版はこちら / Japanese version](README.ja.md)**

An **MCP server** (written in Go) that lets multiple AI agents running in different environments
delegate work, exchange information, report progress, and hand over artifacts asynchronously.

It is an asynchronous collaboration layer between Azure DevOps (via an ADO agent) and Linux-side AI.
It is **not a proxy** that grants direct access to Azure DevOps.

```
Azure DevOps ⇔ ADO agent ⇔ AI Task Bridge ⇔ Linux AI
                              │
                              ├─ SQLite (source of truth: state, leases, results, audit)
                              ├─ Gitea  (human-facing view: issues)
                              └─ Shared storage (/srv/ai-task-exchange: artifacts)
```

## Features

- **MCP Streamable HTTP** server built on the official Go SDK (`github.com/modelcontextprotocol/go-sdk`)
- **SQLite as the source of truth** for task state, leases, attempt history, and results
- **Exclusive claiming**: `BEGIN IMMEDIATE` + compare-and-swap makes double-claiming a task structurally impossible
- **Leases + heartbeat**: tasks held by a crashed agent are automatically reclaimed after expiry;
  updates from a stale lease are rejected
- **Gitea sync**: transactional outbox with exponential backoff; task data survives sync failures
- **30 MCP tools** covering submission, work management, information exchange, artifacts, and result review
- **Role-based authorization**: requester / worker / observer / admin × project × tool
- **Admin CLI**: validate config, manage the DB, sync with Gitea, and back up — without MCP
- **systemd + Caddy** deployment examples and encrypted credentials (TPM2 capable)

## Install

```bash
# Build a Debian package
make deb                    # dist/ai-task-bridge_<version>_amd64.deb
sudo apt install ./dist/ai-task-bridge_0.1.0_amd64.deb
sudo systemctl start ai-task-bridge
```

See `docs/install.md` for details.

### Configuration

Most settings are optional and have defaults — you only need `server.listen`,
`database.path`, `storage.root`, and at least one `projects` entry.

- `configs/config.minimal.yaml` — the smallest working configuration
- `configs/config.yaml.example` — every setting, marked `[required]` / `[optional]`

## Quick start (development)

```bash
# Build (static, no CGO)
make build cli

# Local smoke test
cat > /tmp/atb.yaml <<'EOF'
server: { listen: "127.0.0.1:8140", mcp_path: "/mcp" }
database: { path: "/tmp/atb/bridge.db" }
storage: { root: "/tmp/atb/exchange" }
gitea: { enabled: false }
projects:
  - key: sample-product
    name: "Sample Product"
    repositories:
      - { owner: example-org, repo: sample-product, primary: true }
log: { level: info, format: text }
EOF

./bin/ai-task-bridge-cli --config /tmp/atb.yaml db migrate
./bin/ai-task-bridge-cli --config /tmp/atb.yaml agent add \
  --id ado-agent --role requester --projects sample-product \
  --types bug-reproduction,test-plan,code-analysis
./bin/ai-task-bridge-cli --config /tmp/atb.yaml agent add \
  --id sample-worker-agent --role worker --projects sample-product \
  --types bug-reproduction,test-plan,code-analysis
./bin/ai-task-bridge --config /tmp/atb.yaml &
curl -s http://127.0.0.1:8140/healthz
```

`--types` restricts which task types an agent may submit or work on. If you omit it
for a non-admin agent, the agent is accepted for **every** task type; list the types
explicitly to keep the scope tight.

Only the following `task_type` values are accepted (anything else is rejected with
`TASK_TYPE_NOT_ALLOWED`):

```text
bug-reproduction  test-plan  regression-test  integration-test  unit-test
code-analysis  code-review  root-cause-analysis  security-test  performance-test
documentation  technical-research  custom
```

### Calling the tools

Some argument names and shapes are easy to guess wrong — the server validates them
strictly and rejects unknown properties:

- The task body is `description` (not `body`).
- `claim_next_task` takes `project` as an **array**: `{"project": ["sample-product"]}`
  (a bare string is rejected).
- `submit_result` has no `details` field; use `summary` plus the optional
  `markdown`, `repro_status`, `environment`, ... fields.

For production installs see `docs/install.md`; for AI client configuration see `docs/mcp-clients/`.

## Documentation

> **Code, configuration, CLI output, logs, and error messages are all in English.**
> The detailed design and operations documents under `docs/` are written in Japanese
> (see also [README.ja.md](README.ja.md)).

| Document | Contents |
|---|---|
| [docs/requirements.md](docs/requirements.md) | Requirements definition (generalized) |
| [docs/architecture.md](docs/architecture.md) | Architecture design |
| [docs/database.md](docs/database.md) | Database design |
| [docs/mcp-tools.md](docs/mcp-tools.md) | MCP tool specification (30 tools) |
| [docs/security.md](docs/security.md) | Security design |
| [docs/install.md](docs/install.md) | Installation guide |
| [docs/operations.md](docs/operations.md) | Operations guide |
| [docs/agents/ado-agent.md](docs/agents/ado-agent.md) | Guide for the ADO agent (requester) |
| [docs/agents/linux-worker.md](docs/agents/linux-worker.md) | Guide for Linux AI workers |
| [docs/agents/administrator.md](docs/agents/administrator.md) | Administrator guide |
| [docs/mcp-clients/README.md](docs/mcp-clients/README.md) | Client setup examples (Pi / Hermes / ADO agent) |
| [docs/licenses.md](docs/licenses.md) | OSS license inventory |

## Source layout

```
cmd/ai-task-bridge/         server binary
cmd/ai-task-bridge-cli/     admin CLI
internal/config/            YAML config loading and validation
internal/model/             domain types (including the state-transition graph)
internal/database/          SQLite connection, migrations, backup
internal/task/              business logic (state, leases, results, artifacts)
internal/mcpserver/         MCP tool definitions and auth middleware
internal/auth/              authentication and authorization policy
internal/storage/           shared storage (path validation, hashing)
internal/gitea/             Gitea client and sync outbox
internal/scheduler/         periodic lease reaping and Gitea sync
internal/app/               wiring (shared by server and CLI)
internal/bridgeerr/         structured errors
migrations/                 SQLite migrations
nfpm.yaml                   DEB package definition
packaging/deb/              maintainer scripts (postinst/prerm/postrm)
configs/                    configuration sample
deploy/systemd, deploy/caddy/   service and proxy examples
scripts/                    install / uninstall scripts
tests/results/              test result logs (make test-report)
docs/                       design, operations, and agent guides
```

> A note on package names: agent, artifact, and audit logic are consolidated into
> `internal/auth`, `internal/task`, and `internal/app` respectively to avoid
> overlapping responsibilities. The table above shows where each concern lives.

## Development

```bash
make build         # server
make cli           # CLI
make test          # go test ./...
make test-race     # go test -race ./...
make vet           # go vet ./...
make check         # build + vet + test-race
make test-report   # write test results to tests/results/
make deb           # build the DEB package (requires nfpm, dpkg-deb)
make deb-verify    # inspect the generated DEB
```

### Requirements

- Go **1.26.0+** (required by `go.mod`; the `modernc.org/sqlite` and `golang.org/x/sys`
  dependencies require Go 1.26 or newer)
  - Go 1.25 and earlier can still build via automatic toolchain download (requires network)
- amd64 only, no CGO (static linking)
- Ubuntu 24.04 / 26.04 LTS

## Status

### Implemented

- MCP Streamable HTTP server (with authentication), 30 tools
- Task submission and search (get/list/find), idempotency-key deduplication
- State machine (11 states, validated server-side), cancel and retry
- Exclusive claiming (claim / claim_next), leases, heartbeat, progress, block/fail/release
- Automatic reaping of expired leases, rejection of updates from stale leases
- Per-attempt (run) history retention — retries never lose earlier results
- Information requests and answers (waiting-information → resume)
- Result submission (structured JSON + auto-generated Markdown), review, revision requests,
  acknowledgement of publication, completion
- Artifact upload (Base64) / registration / listing / metadata retrieval with SHA-256 verification
- Rejection of path traversal, symlink escape, and oversize files
- Gitea issue creation / comments / labels / close (outbox + retries + deduplication)
- Authentication (Bearer / X-API-Key, stored as SHA-256), role/project/tool permissions
- Audit log, structured logging, no secrets in output
- Admin CLI (config validate / db migrate / status / task / artifact / gitea / agent / backup)
- systemd unit with multi-layer sandboxing, Caddy example, install/uninstall scripts
- Unit and integration tests (task / storage / auth / gitea (mock) / database / MCP end-to-end)

### Not implemented / limitations

- **No integration test against a real Gitea instance** (no token available in the build environment).
  Gitea integration is covered only by automated tests against a mock server; `gitea ping` can verify connectivity.
- Authenticated HTTP upload/download for large artifacts (currently shared storage + `register_artifact` with SHA-256 verification)
- Automatic retention-based deletion is available (`retention.enabled`, off by default). Only completed tasks whose results were acknowledged to the source system, with no pending/revision-requested results, are eligible. `cleanup --dry-run` previews it.
- OAuth / OIDC authentication (extension point only; currently Bearer tokens)
- Webhook notifications, scheduled execution, task dependencies, subtasks (future work)
- Rate limiting
- Performance/load testing

## Test results

```
$ go test -race ./...
ok  github.com/babashunsuke/ai-task-bridge/internal/auth
ok  github.com/babashunsuke/ai-task-bridge/internal/database
ok  github.com/babashunsuke/ai-task-bridge/internal/gitea
ok  github.com/babashunsuke/ai-task-bridge/internal/mcpserver
ok  github.com/babashunsuke/ai-task-bridge/internal/storage
ok  github.com/babashunsuke/ai-task-bridge/internal/task
$ go vet ./...      # no findings
```

Full logs are written to `tests/results/` by `make test-report`.

## Security notes

- Never put secrets in the configuration file (tokens belong in systemd credentials).
- `constraints` (no source changes, no production access) **must also be enforced in the worker's
  execution environment**. The bridge flags alone do not guarantee safety (`docs/security.md` §8).
- Communication assumes HTTPS. Bind to `127.0.0.1` and terminate TLS in Caddy.

## License

[MIT License](LICENSE)

This software is published as an individual technical exploration and reference implementation.
It makes no guarantee of fitness for any particular organization's operations or security
requirements. Evaluate it against your own policies before adopting it.
