# auth.akarpov.ru

A runbook for the local agent: one identity provider for Gitea (`git.akarpov.ru`) and goish (`issues.akarpov.ru`). It is independent of goish, goish works without it.

**Stop and ask the owner** before you restart Gitea, change its `app.ini`, or switch off any existing way to sign in. 🧑 marks steps in a browser that only the owner can do.

## Why Pocket ID

| | Pocket ID | Authentik | Keycloak |
| --- | --- | --- | --- |
| Containers | 1, SQLite inside | server, worker, PostgreSQL | server, PostgreSQL |
| Memory | tens of MB | 1.5–2 GB | about 1 GB |
| Sign-in | passkeys only, one-time links for recovery | passwords, passkeys, many flows | passwords, passkeys, many flows |
| Also | OIDC, groups, LDAP import | SAML, proxy for apps without sign-in, LDAP server | SAML, federation |

Two applications and a few people need OIDC and nothing else, so Pocket ID is enough and there is almost nothing to maintain. Take Authentik when you need SAML or must protect applications that cannot sign people in themselves. goish and Gitea speak plain OIDC, so a later change of the provider means new client IDs, not new code.

Passkeys mean no passwords to leak. They also mean that every person needs a device with a passkey, and you should add a second one on the first day.

## 1. DNS and files

`auth.akarpov.ru` points at the server. Choose the name for good: passkeys are bound to it and stop working when it changes.

```sh
ssh sanspie@akarpov.ru
mkdir -p ~/auth && cp ~/goish/deploy/auth/docker-compose.yml ~/auth/ && cp ~/goish/deploy/auth/.env.example ~/auth/.env
cd ~/auth && chmod 600 .env
sed -i "s|^ENCRYPTION_KEY=.*|ENCRYPTION_KEY=$(openssl rand -base64 32)|" .env
ss -ltn | grep ':1411\b' && echo "STOP: the port is taken"
```

🧑 Save `ENCRYPTION_KEY` in the password manager. Without it a backup is useless.

Before the start, compare the major version of the image with https://pocket-id.org/docs/setup/installation. This file uses `v3`, current in December 2026.

## 2. Start behind nginx

```sh
sudo cp ~/goish/deploy/auth/auth.akarpov.ru.conf /etc/nginx/sites-available/
sudo ln -s ../sites-available/auth.akarpov.ru.conf /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
sudo certbot --nginx -d auth.akarpov.ru --redirect
docker compose up -d --wait
```

Get the certificate first and start the container after it: whoever opens the setup page first becomes the administrator.

**Check:** `curl -s https://auth.akarpov.ru/.well-known/openid-configuration | jq -r .issuer` prints `https://auth.akarpov.ru`, without a slash at the end.

## 3. 🧑 The first administrator

1. Open https://auth.akarpov.ru **right away** and finish "Set up Pocket ID".
2. Use the login and the email of your Gitea account, it makes linking easier.
3. Add a second passkey on another device.
4. In the settings: registration closed, email verified for your account.

The agent checks that the setup is closed: `curl -s https://auth.akarpov.ru/ | grep -i "set up"` finds nothing, or opens the page in a private window.

## 4. Groups

Create the group `friends` and allow the clients below only for it. A person outside the group can have an account and still not enter Gitea.

## 5. Gitea

1. 🧑 In Pocket ID, "OIDC clients → Add": name `Gitea`, callback `https://git.akarpov.ru/user/oauth2/auth/callback`, PKCE off unless your Gitea version sends it, allowed group `friends`. Copy the client ID and secret.
2. Look at the current settings first: `gitea admin auth list` and the sections `[service]`, `[oauth2_client]` of `app.ini`. Make a copy of the file.
3. Set in `app.ini`:

   ```ini
   [oauth2_client]
   ENABLE_AUTO_REGISTRATION = false
   ACCOUNT_LINKING = login
   OPENID_CONNECT_SCOPES = openid profile email
   ```

   `ACCOUNT_LINKING = login` asks for the existing Gitea password once before it ties the accounts. Do not use `auto`: it links by name or email, and a person who can choose a name in the provider could take over an account.
4. Add the source. The name `auth` is part of the callback address:

   ```sh
   gitea admin auth add-oauth --name auth --provider openidConnect --key CLIENT_ID --secret CLIENT_SECRET \
     --auto-discover-url https://auth.akarpov.ru/.well-known/openid-configuration --scopes "openid profile email"
   ```

   In Docker: `docker exec -u git CONTAINER gitea admin auth add-oauth …`. A leading space keeps the secret out of the shell history when `HISTCONTROL=ignorespace` is set.
5. Ask the owner, then restart Gitea.
6. 🧑 Sign in with the new button and enter the Gitea password once to link the account.

**Check:** the owner lands in the old account with all repositories, `gitea admin user list` shows no new user, `git push` and tokens work as before. Keep the sign-in by password on until everybody has linked an account.

## 6. goish

1. 🧑 In Pocket ID, add a client `goish`: callback `https://issues.akarpov.ru/auth/oidc/callback`, **PKCE on**, group `friends`.
2. In `~/goish/.env`:

   ```ini
   GOISH_OIDC_CLIENT_ID=…
   GOISH_OIDC_CLIENT_SECRET=…
   GOISH_OIDC_ISSUER=https://auth.akarpov.ru
   GOISH_OIDC_NAME=auth.akarpov.ru
   ```
3. `cd ~/goish && docker compose up -d --wait`
4. 🧑 The owner who already uses goish does **not** press the new button on the sign-in page, that would create a second account. Open "Settings → Sign-in and sessions" and connect `auth.akarpov.ru` there. goish never joins accounts by email by itself.

**Check:** sign out, sign in with `auth.akarpov.ru`, the same projects are there. Another account of the provider cannot be connected to a person who already has one.

## 7. Backup and recovery

```sh
cd ~/auth && docker compose exec -T pocket-id /app/pocket-id export --path - > "auth-$(date -u +%F).zip" && chmod 600 auth-*.zip
```

The archive is not encrypted and holds names and the audit log, keep it like a password. Add the command to cron next to the backup of goish.

- **Lost passkey:** `docker compose exec pocket-id /app/pocket-id one-time-access-token LOGIN` prints a link for one sign-in, then add a new passkey.
- **Restore:** stop the service, run `import` with the same `ENCRYPTION_KEY`, start it again.
- **Update:** export first, then `docker compose pull && docker compose up -d --wait`. Read the release notes before a new major version.

## Roll back

Nothing here replaces an old way to sign in, so a rollback is short:

- goish: empty `GOISH_OIDC_CLIENT_ID` and `GOISH_OIDC_CLIENT_SECRET`, `docker compose up -d`. People who connected GitHub or Gitea sign in as before. Check first that nobody has only `auth.akarpov.ru`.
- Gitea: `gitea admin auth delete --id N` after `gitea admin auth list`, return the copy of `app.ini`, restart.
- Pocket ID: `docker compose down`. The volume stays until the owner removes it.
