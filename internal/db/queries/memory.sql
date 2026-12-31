-- name: AddMemory :one
insert into memories (project_id, kind, state, title, body, reason, pinned, open, source, quote, issue_id, comment_id, author_id, replaces, decided_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) returning id;

-- name: LockMemory :one
select id, project_id, kind, state, title, body, reason, pinned, open, replaces, version from memories where id = $1 for update;

-- name: SaveMemory :exec
update memories set kind = $2, state = $3, title = $4, body = $5, reason = $6, pinned = $7, open = $8, version = version + 1, updated_at = now() where id = $1;

-- name: EraseMemory :exec
delete from memories where id = $1;

-- name: MemoryTitle :one
select id from memories where project_id = $1 and state in ('active', 'proposed') and lower(title) = lower(sqlc.arg(title)::text) limit 1;

-- name: CountPinned :one
select count(*) from memories where project_id = $1 and pinned and state = 'active';

-- name: AddMemoryRevision :exec
insert into memory_revisions (memory_id, action, actor_id, source, client, before) values ($1, $2, $3, $4, $5, $6);

-- name: LastMemoryRevision :one
select * from memory_revisions where memory_id = $1 order by id desc limit 1;

-- name: DropMemoryRevision :exec
delete from memory_revisions where id = $1;

-- name: MemoryRevisions :many
select r.id, r.action, r.source, r.client, r.before, r.created_at, coalesce(u.login, '') as login from memory_revisions r left join users u on u.id = r.actor_id where r.memory_id = $1 order by r.id desc limit 50;

-- name: UseMemories :exec
insert into memory_uses (memory_id, issue_id) select m.id, i.id from memories m join issues i on i.project_id = m.project_id where i.id = $1 and m.id = any (sqlc.arg(memories)::uuid[]) and m.state = 'active' on conflict do nothing;

-- name: MemoryNumbers :one
select count(*) filter (where state = 'active') as active, count(*) filter (where state = 'proposed') as proposed, count(*) filter (where state = 'replaced') as replaced, count(*) filter (where state = 'forgotten') as forgotten from memories where project_id = $1;

-- name: LastMemoryRun :one
select * from agent_runs where project_id = $1 and kind = 'memory' and state <> 'running' order by started_at desc limit 1;

-- name: MemoryMark :one
select read_at, read_id from memory_marks where project_id = $1;

-- name: SetMemoryMark :exec
insert into memory_marks (project_id, read_at, read_id) values ($1, $2, $3) on conflict (project_id) do update set read_at = excluded.read_at, read_id = excluded.read_id;

-- name: LearnSoon :exec
insert into jobs (kind, key, payload, run_at, max_attempts)
select 'memory', p.project_id::text, jsonb_build_object('project', p.project_id), $2, 3 from analysis_policies p where p.project_id = $1 and p.mode <> 'off' and p.memory <> 'off'
on conflict (kind, key) where state in ('ready', 'running') do nothing;

-- name: SetMessageMemories :exec
update chat_messages set memories = $2 where id = $1;

-- name: SpentToday :one
select count(*) as runs, coalesce(sum(tokens_in + tokens_out), 0)::bigint as tokens from agent_runs
where started_at > date_trunc('day', now()) and (sqlc.narg(project)::uuid is null or project_id = sqlc.narg(project)::uuid);

-- name: AddRun :one
insert into agent_runs (kind, project_id, user_id, issue_id, subject, title, model) values ($1, $2, $3, $4, $5, $6, $7) returning *;

-- name: SpendRun :exec
update agent_runs set tokens_in = $2, tokens_out = $3 where id = $1;

-- name: EndRun :exec
update agent_runs set state = $2, error = $3, items = $4, saved = $5, tokens_in = $6, tokens_out = $7, finished_at = now() where id = $1;

-- name: AddStep :one
insert into agent_steps (run_id, tool, target, private) values ($1, $2, $3, $4) returning id;

-- name: EndStep :exec
update agent_steps set state = $2, note = $3, found = $4, finished_at = now() where id = $1;

-- name: StopLostRuns :exec
with lost as (update agent_runs set state = 'failed', error = 'The run was interrupted', finished_at = now() where state = 'running' and started_at < now() - interval '20 minutes' returning id)
update agent_steps set state = 'failed', finished_at = now() where state = 'running' and run_id in (select id from lost);

-- name: DropOldSteps :exec
delete from agent_steps where started_at < now() - interval '60 days';
