-- name: GetUser :one
select * from users where id = $1;

-- name: GetUserByLogin :one
select * from users where lower(login) = lower($1) and blocked_at is null order by created_at limit 1;

-- name: GetUserByIdentity :one
select u.* from users u join identities i on i.user_id = u.id where i.provider = $1 and i.subject = $2;

-- name: CreateUser :one
insert into users (login, name, email, email_verified, lang) values ($1, $2, $3, $4, $5) returning *;

-- name: TouchIdentity :exec
update identities set login = $3, last_used_at = now() where provider = $1 and subject = $2;

-- name: CreateIdentity :exec
insert into identities (provider, subject, user_id, login) values ($1, $2, $3, $4);

-- name: ListIdentities :many
select * from identities where user_id = $1 order by created_at;

-- name: DeleteIdentity :execrows
delete from identities where user_id = $1 and provider = $2;

-- name: SetEmail :exec
update users set email = $2, email_verified = $3 where id = $1;

-- name: UpdateProfile :one
update users set name = $2, tz = $3, lang = $4, theme = $5, shortcuts = $6, muted_kinds = $7, mail_kinds = $8, push_kinds = $9, digest = $10 where id = $1 returning *;

-- name: ListUsers :many
select * from users where ($1::text = '' or login ilike '%' || $1 || '%' or name ilike '%' || $1 || '%') order by created_at limit 200;

-- name: SetUserFlags :one
update users set is_admin = $2, can_create = $3, can_chat = $4, blocked_at = $5 where id = $1 returning *;

-- name: CountAdmins :one
select count(*) from users where is_admin and blocked_at is null;

-- name: CreateSession :one
insert into sessions (token_hash, csrf, user_id, agent) values ($1, $2, $3, $4) returning *;

-- name: GetSession :one
select sqlc.embed(s), sqlc.embed(u) from sessions s join users u on u.id = s.user_id
where s.token_hash = $1 and s.revoked_at is null and u.blocked_at is null
  and s.last_seen_at > now() - interval '7 days' and s.created_at > now() - interval '30 days';

-- name: TouchSession :exec
update sessions set last_seen_at = now() where id = $1 and last_seen_at < now() - interval '1 minute';

-- name: ListSessions :many
select * from sessions where user_id = $1 and revoked_at is null and last_seen_at > now() - interval '7 days' order by last_seen_at desc;

-- name: RevokeSession :execrows
update sessions set revoked_at = now() where id = $1 and user_id = $2 and revoked_at is null;

-- name: RevokeSessions :exec
update sessions set revoked_at = now() where user_id = $1 and revoked_at is null and id <> $2;

-- name: CreateToken :one
insert into api_tokens (user_id, name, kind, description, scopes, all_projects, projects, project_scopes, networks, secret_hash, expires_at) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) returning *;

-- name: UpdateToken :one
update api_tokens set name = $3, description = $4, scopes = $5, all_projects = $6, projects = $7, project_scopes = $8, networks = $9 where id = $1 and user_id = $2 and revoked_at is null returning *;

-- name: RotateToken :one
update api_tokens set secret_hash = $3, expires_at = $4, last_used_at = null where id = $1 and user_id = $2 and revoked_at is null returning *;

-- name: ListTokens :many
select * from api_tokens where user_id = $1 and revoked_at is null order by created_at desc;

-- name: RevokeToken :execrows
update api_tokens set revoked_at = now() where id = $1 and user_id = $2 and revoked_at is null;

-- name: RevokeUserTokens :exec
update api_tokens set revoked_at = now() where user_id = $1 and revoked_at is null;

-- name: GetTokenBySecret :one
select sqlc.embed(t), sqlc.embed(u) from api_tokens t join users u on u.id = t.user_id
where t.secret_hash = $1 and t.revoked_at is null and t.expires_at > now() and u.blocked_at is null;

-- name: TouchToken :exec
update api_tokens set last_used_at = now() where id = $1 and (last_used_at is null or last_used_at < now() - interval '1 minute');

-- name: DropTokenProject :exec
update api_tokens t set projects = array_remove(projects, $2::uuid) where t.user_id = $1;

-- name: DropGrantProject :exec
update oauth_grants g set projects = array_remove(projects, $2::uuid) where g.user_id = $1;

-- name: ListGrants :many
select g.*, c.name as client_name from oauth_grants g join oauth_clients c on c.id = g.client_id where g.user_id = $1 and g.revoked_at is null and g.expires_at > now() order by g.created_at desc;

-- name: RevokeGrant :execrows
update oauth_grants set revoked_at = now() where id = $1 and user_id = $2 and revoked_at is null;

-- name: RevokeUserGrants :exec
update oauth_grants set revoked_at = now() where user_id = $1 and revoked_at is null;

-- name: AddPush :exec
insert into push_subscriptions (endpoint, user_id, p256dh, auth, agent) values ($1, $2, $3, $4, $5)
on conflict (endpoint) do update set user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth, agent = excluded.agent;

-- name: DeletePush :exec
delete from push_subscriptions where endpoint = $1;

-- name: DeleteOwnPush :exec
delete from push_subscriptions where endpoint = $1 and user_id = $2;

-- name: ListPush :many
select * from push_subscriptions where user_id = $1;

-- name: Audit :exec
insert into audit_log (actor_id, client, action, object, project_id, data, request_id) values ($1, $2, $3, $4, $5, $6, $7);

-- name: ListAudit :many
select a.*, coalesce(u.login, '') as login from audit_log a left join users u on u.id = a.actor_id where ($1::uuid is null or a.project_id = $1) order by a.id desc limit 100;

-- name: GetSetting :one
select value from instance_settings where key = $1;

-- name: SetSetting :exec
insert into instance_settings (key, value) values ($1, $2) on conflict (key) do update set value = excluded.value, updated_at = now();

-- name: StartIdempotent :execrows
insert into idempotency_keys (subject, key, operation, fingerprint) values ($1, $2, $3, $4) on conflict do nothing;

-- name: GetIdempotent :one
select * from idempotency_keys where subject = $1 and key = $2;

-- name: FinishIdempotent :exec
update idempotency_keys set response = $3, project_id = $4 where subject = $1 and key = $2;

-- name: SetAvatar :exec
update users set avatar_url = $2 where id = $1;
