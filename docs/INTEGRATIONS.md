# Integrations

Everything is optional except one way to sign in. Values go into `.env`, then `docker compose up -d`. Any variable can be read from a file: `GOISH_GITHUB_CLIENT_SECRET_FILE=/run/secrets/github`.

## Sign-in

| Provider | Where to create the application | Callback |
| --- | --- | --- |
| GitHub | https://github.com/settings/applications/new | `https://issues.akarpov.ru/auth/github/callback` |
| Gitea | https://git.akarpov.ru/user/settings/applications, a confidential client | `https://issues.akarpov.ru/auth/gitea/callback` |
| `auth.akarpov.ru` | Pocket ID → OIDC Clients | `https://issues.akarpov.ru/auth/oidc/callback` |

```ini
GOISH_GITHUB_CLIENT_ID=
GOISH_GITHUB_CLIENT_SECRET=
GOISH_GITEA_CLIENT_ID=
GOISH_GITEA_CLIENT_SECRET=
```

A person is the pair of provider and account number, never a name or an email, so a renamed account stays the same person. One person can connect several providers in "Settings → Sign-in and sessions". Pictures come from the account, then from Gravatar, then from initials, always through this server.

## Repositories and webhooks

A project can have repositories on GitHub and Gitea at the same time. "Project → Settings → Repositories → Connect" gives an address and a secret, shown once.

| | GitHub | Gitea |
| --- | --- | --- |
| Where | repository → Settings → Webhooks | repository → Settings → Webhooks → Gitea |
| Content type | `application/json` | `application/json` |
| Events | Pushes, Pull requests, Releases, Statuses, Check runs, Workflow runs | Push, Pull Request, Release, Status |

An issue key (`AEGO-12`) in a commit, a branch or the title of a pull request links them. Rules in the same settings can move an issue when a pull request opens or merges. A mirror on both hosts gives one commit with two marks, not two commits.

Tokens for reading code and history, read-only:

- **GitHub**: a fine-grained token, only the chosen repositories, `Contents: Read` and `Metadata: Read`. `GOISH_GITHUB_TOKEN`.
- **Gitea**: a separate account with read access to the chosen repositories and a token with `read:repository`. `GOISH_GITEA_TOKEN`.

Without tokens the agent reads public repositories only, and GitHub allows 60 requests per hour.

## Codex

The account lives in its own container with its own volume. The tracker and the database never see its secret, the container never sees the database.

1. An administrator opens "Codex → Connection and limits → Get a code" and confirms the code at OpenAI. An API key works too, then usage is billed by the API.
2. "Test connection" sends a made-up sentence and shows the model and tokens.
3. The model is `gpt-6.3-astra` with medium thinking. Change it on the same page, the list comes from Codex.
4. Turn the agent on for each project: "Project → Settings → Codex". It is off for a new project.

Every tool of Codex itself is switched off, shell and network included. The agent only answers with JSON, and goish looks things up for it. [AGENT.md](AGENT.md) has the details.

Set `GOISH_WEB_HOSTS` to a comma-separated list of exact public hostnames to let the worker read their homepages, OIDC discovery metadata and explicit page links from the request or search results. The worker uses anonymous HTTPS GET on port 443, no proxy, credentials, JavaScript, query parameters or redirects. It accepts at most four requests per run, with a 512 KiB limit per page. The default is empty.

Optional web search is off by default. Set `GOISH_WEB_SEARCH=1` for the worker and run the matching analyst image. The analyst sends up to three short keyword queries per run to [Exa MCP](https://exa.ai/mcp). Queries are visible to that third party. Keep search disabled for environments where external queries are prohibited. Search results are treated as untrusted text. Source URLs appear in the run history.

## Agents on your computer (MCP)

1. "Settings → Tokens and MCP → New token", kind MCP. Choose projects, rights, a term, and networks when the address is fixed.
2. Connect:

   ```sh
   export GOISH_TOKEN=goish_mcp_…
   claude mcp add --transport http goish https://issues.akarpov.ru/mcp --header "Authorization: Bearer $GOISH_TOKEN"
   codex mcp add goish --url https://issues.akarpov.ru/mcp --bearer-token-env-var GOISH_TOKEN
   ```

3. Press "Copy for an agent" in an issue and paste the text. It has the task, the decisions of the project and the calls for more.

Useful rights for a coding agent: read issues, comment, move issues, read the memory. Add "write decisions" when it should note them down. Personal ideas and the personal plan stay closed unless you open them.

Clients that speak OAuth get in through `docker compose exec app /goish oauth add "Name" https://callback…`, people then agree on a page that lists the rights. Applications cannot register themselves. For clients without HTTP there is a local bridge: `goish mcp-stdio https://issues.akarpov.ru`.

## Browser notifications

```sh
docker compose run --rm app push-keys
```

Put both keys and `GOISH_CONTACT=mailto:…` into `.env`. New keys end all subscriptions, so create them once. Each person turns notifications on in "Settings → Notifications" and chooses what is worth a message. On an iPhone the site must first be added to the home screen.

## Mail

Outgoing letters need `GOISH_SMTP_*`, `GOISH_MAIL_FROM`, `GOISH_MAIL_DOMAIN`. Port 465 uses TLS from the start, 587 uses STARTTLS and refuses to go without it.

Incoming letters need a separate mailbox and `GOISH_IMAP_*`. The mail server must deliver `name+anything@domain` into it. Two ways in:

- a **project address** from "Project → Settings → Mail" turns a letter of a known person into a report;
- an **answer** to a notification becomes a comment. Its address is personal and works for one issue.

A letter is accepted only when the mail server confirms its sender. Put the name of that server into `GOISH_MAIL_TRUSTED`, exactly as it stands in the `Authentication-Results` header, and make sure the server removes foreign headers with the same name. Without this setting nothing is accepted from outside.

## go.akarpov.ru

Go tools ask `https://go.akarpov.ru/goish?go-get=1` for the repository. Use tags like `v1.2.3` for the server and `client/v1.2.3` for the client.

## Creating projects over MCP

An administrator with an all-project token and `projects:create` can call `create_project` with a name, key, and unique `request_id`. Pass `codex: true` to enable automatic preparation. Direct creation always starts with a private project. Other clients use `preview_project` and submit the confirmed `confirmation_id`.
