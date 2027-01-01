-- name: SequenceOutbox :many
with batch as (select o.id from outbox o where o.seq is null order by o.id limit 500 for update),
numbered as (select b.id, nextval('outbox_seq') as n from (select id from batch order by id) b)
update outbox o set seq = numbered.n from numbered where o.id = numbered.id returning o.id, o.seq;

-- name: RelayLock :exec
select pg_advisory_xact_lock(727001);

-- name: EventsAfter :many
select * from outbox where seq > $1 order by seq limit $2;

-- name: LastSeq :one
select coalesce(max(seq), 0)::bigint from outbox;

-- name: FirstSeq :one
select coalesce(min(seq), 0)::bigint from outbox;

-- name: TakeOutbox :many
select * from outbox where delivered_at is null and next_try_at <= now() and attempts < 10 order by id limit $1 for update skip locked;

-- name: DoneOutbox :exec
update outbox set delivered_at = now(), last_error = '' where id = $1;

-- name: RetryOutbox :exec
update outbox set attempts = attempts + 1, next_try_at = now() + make_interval(secs => least(3600, 5 * power(3, attempts))), last_error = $2 where id = $1;

-- name: PurgeOutbox :exec
delete from outbox where delivered_at < now() - interval '7 days';

-- name: PurgeIdempotency :exec
delete from idempotency_keys where created_at < now() - interval '48 hours';

-- name: AddNotification :one
insert into notifications (user_id, event_id, kind, issue_id, idea_id, actor_id, data) values ($1, $2, $3, $4, $5, $6, $7) on conflict (user_id, event_id) do nothing returning id;

-- name: ListNotifications :many
select n.*, coalesce(p.key || '-' || i.number, '')::text as issue_key, coalesce(i.title, d.title, '')::text as title, coalesce(p.hue, '')::text as hue, coalesce(u.login, '')::text as actor_login
from notifications n left join issues i on i.id = n.issue_id left join projects p on p.id = i.project_id left join ideas d on d.id = n.idea_id left join users u on u.id = n.actor_id
where n.user_id = $1 and not (n.kind = 'agent' and n.actor_id = n.user_id and coalesce(n.data->>'change','') in ('comment','assignee','status') and coalesce(n.data->>'to_group','') <> 'testing' and coalesce(n.data->>'to','') not in ('Testing','Тестирование')) and (n.issue_id is null or (i.hidden_at is null and i.project_id in (select visible_projects($1, null)))) and ($2::bigint = 0 or n.id < $2) order by n.id desc limit 50;

-- name: UnreadCount :one
select count(*) from notifications n left join issues i on i.id = n.issue_id where n.user_id = $1 and not (n.kind = 'agent' and n.actor_id = n.user_id and coalesce(n.data->>'change','') in ('comment','assignee','status') and coalesce(n.data->>'to_group','') <> 'testing' and coalesce(n.data->>'to','') not in ('Testing','Тестирование')) and n.read_at is null and (n.issue_id is null or (i.hidden_at is null and i.project_id in (select visible_projects($1, null))));

-- name: ReadNotifications :exec
update notifications set read_at = now() where user_id = $1 and read_at is null and id <= $2;

-- name: ReadNotification :exec
update notifications set read_at = now() where user_id = $1 and id = $2 and read_at is null;

-- name: Enqueue :exec
insert into jobs (kind, key, payload, run_at, max_attempts) values ($1, $2, $3, $4, $5) on conflict (kind, key) where state in ('ready', 'running') do nothing;

-- name: TakeJobs :many
update jobs set state = 'running', attempts = attempts + 1, locked_until = now() + interval '5 minutes' where id in (
  select j.id from jobs j where j.kind = any ($1::text[]) and ((j.state = 'ready' and j.run_at <= now()) or (j.state = 'running' and j.locked_until < now())) order by j.run_at limit $2 for update skip locked) returning *;

-- name: ExtendJob :exec
update jobs set locked_until = now() + interval '5 minutes' where id = $1 and state = 'running';

-- name: FinishJob :exec
update jobs set state = 'done', finished_at = now(), last_error = '' where id = $1;

-- name: RetryJob :exec
update jobs set state = case when attempts >= max_attempts then 'failed' else 'ready' end, run_at = sqlc.arg(run_at), last_error = sqlc.arg(error), finished_at = case when attempts >= max_attempts then now() end where id = sqlc.arg(id);

-- name: DelayJob :exec
update jobs set state = 'ready', attempts = attempts - 1, run_at = $2, last_error = $3 where id = $1;

-- name: ListFailedJobs :many
select * from jobs where state = 'failed' order by finished_at desc limit 50;

-- name: RestartJob :execrows
update jobs set state = 'ready', attempts = 0, run_at = now() where id = $1 and state = 'failed';

-- name: PurgeJobs :exec
delete from jobs where state = 'done' and finished_at < now() - interval '7 days';

-- name: StaleUploads :many
select * from files where issue_id is null and comment_id is null and idea_id is null and deleted_at is null and created_at < now() - interval '24 hours' limit 200;

-- name: PurgeableFiles :many
select * from files where deleted_at < now() - interval '45 days' and purged_at is null limit 200;

-- name: MarkPurged :exec
update files set purged_at = now() where id = $1;

-- name: Gauges :one
select (select count(*) from issues where intake = 'pending' and hidden_at is null) as pending,
  coalesce((select extract(epoch from now() - min(created_at)) from issues where intake = 'pending' and hidden_at is null), 0)::float8 as oldest_pending,
  coalesce((select extract(epoch from now() - min(created_at)) from outbox where delivered_at is null), 0)::float8 as oldest_event,
  (select count(*) from issues where analysis_state = 'queued') as queued, (select count(*) from issues where analysis_state = 'running') as running,
  (select count(*) from issues where analysis_state = 'retry_wait') as retrying, (select count(*) from issues where analysis_state = 'paused') as paused, (select count(*) from issues where analysis_state = 'failed') as failed;
