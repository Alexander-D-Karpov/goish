# Deploy goish to issues.akarpov.ru

A runbook for an agent that works on the owner's machine and has SSH access to `sanspie@akarpov.ru`. Go from top to bottom. Every step ends with a check, do not continue when it fails.

**Stop and ask the owner** before you: change DNS, touch the nginx configuration of other sites, delete a volume, a database or a backup, open a port to the internet, or need a login in a browser. Never print secrets into the chat or into a log, never commit `.env`.

Marks: 🧑 is a step that only the owner can do in a browser.

## 0. What will run

| Container | Purpose | Reaches |
| --- | --- | --- |
| `db` | PostgreSQL 18 | nothing, internal network `data` |
| `migrate` | changes the schema and exits | `db` |
| `app` | pages, REST, MCP, live updates | `db`, `codex`, git hosts, sign-in providers |
| `worker` | jobs, webhooks, mail, notifications, the agent | the same |
| `codex` | Codex CLI with the OpenAI account | OpenAI only, never `db` |

Host ports, loopback only: 8095 pages, 9095 and 9096 metrics. About 1.5 GB of memory and 5 GB of disk are enough for the start.

## 1. Repository and module address

1. Create an empty repository `Alexander-D-Karpov/goish` on GitHub and push:

   ```sh
   cd goish
   git init -b main && git add -A
   git diff --cached --name-only | grep -v ^vendor/ | grep -E '\.env$|^backups/|\.dump|^data/' && echo "STOP: private files are staged"
   git commit -m "goish 1.1"
   git remote add origin git@github.com:Alexander-D-Karpov/goish.git
   git push -u origin main
   ```

2. Add the module to `modules.yaml` of `go-vanity` and deploy it the way that repository describes:

   ```yaml
     - id: goish
       title: goish
       description: Трекер задач с агентом, памятью решений и MCP.
       repository: https://github.com/Alexander-D-Karpov/goish
       documentation: https://github.com/Alexander-D-Karpov/goish/blob/main/README.md
       example: client
       modules:
         - {path: "", description: Сервер и командная строка}
         - {path: client, description: Клиент REST API}
   ```

**Check:** CI on GitHub is green. `curl -s 'https://go.akarpov.ru/goish?go-get=1' | grep go-import` shows the repository.

## 2. DNS

`issues.akarpov.ru` needs an A record (and AAAA when the server has IPv6) that points at the server.

**Check:** `dig +short issues.akarpov.ru` equals `dig +short akarpov.ru` or the address the owner names.

## 3. Checkout and settings

```sh
ssh sanspie@akarpov.ru
git clone https://github.com/Alexander-D-Karpov/goish.git ~/goish && cd ~/goish
cp .env.example .env && chmod 600 .env
for k in POSTGRES_PASSWORD GOISH_SECRET_KEY GOISH_ANALYST_SECRET; do sed -i "s|^$k=.*|$k=$(openssl rand -hex 32)|" .env; done
ss -ltn | grep -E ':(8095|9095|9096)\b' && echo "STOP: a port is taken, change it in .env and in nginx"
```

`GOISH_SECRET_KEY` encrypts webhook secrets and signs sessions and previews. Keep a copy of `.env` in the owner's password manager: a backup without it restores the data, but webhooks must be connected again.

At least one way to sign in must be filled before the start: see [INTEGRATIONS.md](INTEGRATIONS.md#sign-in). 🧑 The GitHub application takes two minutes and is the best first one, Gitea and `auth.akarpov.ru` can follow later.

**Check:** `grep -c '=$' .env` counts only things you left empty on purpose.

## 4. First start

```sh
docker compose up -d --build --wait
docker compose exec -T app /goish check
curl -fsS http://127.0.0.1:8095/readyz
```

To use images from CI instead of building on the server, uncomment `GOISH_IMAGE` and `GOISH_CODEX_IMAGE` in `.env` and run `docker compose pull && docker compose up -d --no-build --wait`.

**Check:** `check` ends without an error and lists what is on, `readyz` prints `ok`. Codex is not signed in yet, that is right for now. When something fails: `docker compose logs --tail 100 app worker migrate`.

## 5. nginx and TLS

```sh
sudo cp deploy/nginx/issues.akarpov.ru.conf /etc/nginx/sites-available/
sudo ln -s ../sites-available/issues.akarpov.ru.conf /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
sudo certbot --nginx -d issues.akarpov.ru --redirect
```

**Check:**

```sh
curl -sI https://issues.akarpov.ru/login | head -1                       # 200
curl -sI http://issues.akarpov.ru/ | grep -i location                    # https
curl -sN -m 3 -D - -o /dev/null https://issues.akarpov.ru/api/v1/events | grep -i event-stream   # live updates pass nginx
```

The address of a visitor must be real, limits depend on it: `docker compose logs app | tail` shows your own IP, not `172.x`. When it does not, compare `docker network inspect goish_default` with `GOISH_TRUSTED_PROXIES`.

## 6. The administrator

1. 🧑 The owner opens https://issues.akarpov.ru and signs in once.
2. On the server:

   ```sh
   docker compose exec -T app /goish admin grant LOGIN
   ```

   When two people have the same login on different providers, add `--provider github --subject ID`.

**Check:** 🧑 "Admin" and "Codex" appear in the menu after a reload. Nobody becomes an administrator by signing in first.

## 7. Connect everything else

In this order, each is described in [INTEGRATIONS.md](INTEGRATIONS.md):

1. Browser notifications: `docker compose run --rm app push-keys`, put both keys into `.env`, `docker compose up -d`.
2. 🧑 Codex: "Codex → Connection and limits → Get a code", then confirm it at OpenAI. The model is `gpt-6.3-astra` with medium thinking.
3. Tokens for reading code: `GOISH_GITEA_TOKEN` and `GOISH_GITHUB_TOKEN`, read-only.
4. 🧑 Projects, repositories and webhooks in the project settings.
5. `auth.akarpov.ru`: [AUTH.md](AUTH.md).
6. Mail, when it is wanted.

## 8. Backups

```sh
./scripts/backup.sh
crontab -l 2>/dev/null | { cat; echo '17 3 * * * cd $HOME/goish && ./scripts/backup.sh >> $HOME/goish-backup.log 2>&1'; } | crontab -
```

One file holds the database, attachments and checksums, the last 14 stay. The Codex sign-in is not in it on purpose. Set `BACKUP_GPG_RECIPIENT` to encrypt copies and `BACKUP_DIR` to another disk, and copy them to another machine: a copy on the same disk does not survive the disk.

Try a restore once, on another machine or in another folder with its own `.env`:

```sh
COMPOSE_PROJECT_NAME=goish-try APP_HOST_PORT=18095 METRICS_HOST_PORT=19095 WORKER_METRICS_HOST_PORT=19096 ./scripts/restore.sh backups/goish-….tar --yes
COMPOSE_PROJECT_NAME=goish-try docker compose down -v
```

A restore ends all sessions and tokens, because an old copy may still hold revoked ones.

**Check:** the file opens with `tar -tf`, the restored instance answers `readyz` and shows the same number of issues.

## 9. Monitoring

1. Put the name of the network of Prometheus into `METRICS_NETWORK` and start with both files:

   ```sh
   docker compose -f docker-compose.yml -f deploy/docker-compose.monitoring.yml up -d
   ```

   To make it permanent, add `COMPOSE_FILE=docker-compose.yml:deploy/docker-compose.monitoring.yml` to `.env`.
2. Append `deploy/prometheus/goish.yml` to `scrape_configs`, copy `deploy/prometheus/goish.rules.yml` next to the other rules, run `promtool check config`, reload Prometheus.
3. Import `deploy/grafana/goish-dashboard.json`.

**Check:** `up{job="goish"}` is 1 for `app` and `worker`. Metrics are not reachable from the internet: `curl -m 3 http://akarpov.ru:9095/metrics` fails.

## Update

```sh
cd ~/goish && ./scripts/backup.sh
git log -1 --format=%h > .previous
git pull --ff-only
docker compose up -d --build --wait
docker compose exec -T app /goish check
```

`app` finishes open requests before it stops, pages reconnect by themselves.

## Roll back

Migrations of one release only add things, so the previous build works with the new schema:

```sh
git checkout "$(cat .previous)" && docker compose up -d --build --wait
```

When the data itself is broken, restore the copy made before the update. Everything written after it is lost, so ask the owner first.

## When something is wrong

| Sign | Look at |
| --- | --- |
| 502 from nginx | `docker compose ps`, port in `.env` and in the nginx file |
| `readyz` says `database` | `docker compose logs db`, disk space |
| Sign-in returns "state" errors | `GOISH_URL` must be the exact public address, the clock of the server |
| Changes do not show up without a reload | the `/api/v1/events` block in nginx, buffering must be off |
| Reports wait and Codex does nothing | reports of other people wait for "Let the agent look", then the state on the Codex page |
| No events from Git | "Repositories" in project settings shows the last event, the host shows the answer to each delivery |
| Nobody can open a project | `docker compose exec app /goish force-owner KEY LOGIN "reason"` |
