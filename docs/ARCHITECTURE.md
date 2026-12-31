# Architecture

One binary with several commands, PostgreSQL as the only store, a separate container for Codex. No Redis, no queue server, no build step for the interface.

```
browser ─┐                      ┌─ worker: jobs, mail, push, webhooks, agent ─┐
REST ────┼─ app: pages, API, MCP ┤                                            ├─ PostgreSQL
MCP ─────┘        │             └─ outbox and jobs ──────────────────────────┘
                  └─ HTTP with a shared secret ─ codex container ─ OpenAI
```

## Packages

| Package | Responsibility |
| --- | --- |
| `cmd/goish` | commands |
| `internal/domain` | types, errors, checks, no database |
| `internal/service` | every rule: rights, issues, boards, memory. Pages, REST, MCP and jobs call only this |
| `internal/db` | generated queries, `queries/*.sql` are the source |
| `internal/web` | pages, templates, styles, browser modules |
| `internal/httpapi` | REST, the contract is generated from its Go types |
| `internal/mcpserver` | MCP tools |
| `internal/triage` | the agent: steps, prompts, schemas |
| `internal/source` | read-only snapshots of repositories in memory |
| `internal/codex` | the container side and the client of Codex |
| `internal/githost` | GitHub and Gitea: API and webhooks |
| `internal/authn` | sessions, tokens, limits by address |
| `internal/live` | live updates (SSE) |
| `internal/worker`, `push`, `mailer` | background work |
| `internal/i18n` | English text is the key, `ru.json` the translation |
| `client` | Go client, a module of its own without dependencies |

## Rules that must not break

1. **Rights are checked in `service`**, once, inside the transaction. A token can only narrow the rights of its owner. A closed thing answers "not found", not "forbidden".
2. **A change, its history, its event and its job are one transaction.** Events go through `outbox`, live updates and notifications read it.
3. **Every change carries a version.** A stale version is a conflict, never a silent overwrite. Every command can be repeated with the same key.
4. **Order inside a column** is a number with gaps, moves name a neighbour. Columns are locked in one order, so limits hold and deadlocks do not happen.
5. **The agent has no rights of its own.** It gives an answer, `service` checks and applies it like a change of a person and keeps the previous value.
6. **Text of other people is data.** Reports start no agent without permission, never enter the memory and are escaped everywhere.
7. **Private code never reaches a public field.** It goes into a separate note with its own readers.

## Interface

Pages are rendered on the server and work without scripts. A form posts to `/do/METHOD/api/path`, which turns fields into the same JSON the API takes, so there is one set of handlers. Scripts then ask for named parts of the page (`X-Part: board,tabs`) and patch only what differs by element `id`. A live event about one card asks for that card.

Styles and scripts are served under names with a hash of their content and cached forever, an import map connects modules. The policy forbids foreign scripts and inline ones without a nonce.

## Data

Migrations in `migrations/` run by the `migrate` container. One release only adds, a later release may remove. The full list of tables with their constraints is the best description of the model, start with `000001_core.up.sql`.

## Decisions that differ from the specification

| Specification | Here | Why |
| --- | --- | --- |
| `ory/fosite` for OAuth | a small OAuth 2.1 server in `internal/service/oauth.go`: code with PKCE, rotation, revocation | the library brings 33 MB of dependencies for a fraction of its functions |
| Three modules and `go.work` | the server and `client` | the contract is generated and embedded in the server, nobody imports it as Go code, and without such imports a workspace adds nothing |
| Codex reads chosen fragments once | the agent looks around in steps | it finds the place by itself, within the same limits of rights |
