-- name: CreateIdea :one
insert into ideas (owner_id, project_id, title, body, links, tags, state, remind_on) values ($1, $2, $3, $4, $5, $6, $7, $8) returning *;

-- name: GetIdea :one
select * from ideas where id = $1 and owner_id = $2;

-- name: LockIdea :one
select * from ideas where id = $1 and owner_id = $2 for update;

-- name: SaveIdea :one
update ideas set project_id = $3, title = $4, body = $5, links = $6, tags = $7, state = $8, pinned = $9, remind_on = $10, collection = $11, value = $12, effort = $13, merged_into = $14, deleted_at = $15, version = version + 1, updated_at = now()
where id = $1 and version = $2 returning *;

-- name: AddConversion :exec
insert into idea_conversions (idea_id, kind, issue_id, project_id) values ($1, $2, $3, $4);

-- name: GetConversion :one
select c.*, coalesce(p2.key || '-' || i.number, p.key, '')::text as result_key, coalesce(i.project_id, p.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid as result_project from idea_conversions c left join issues i on i.id = c.issue_id left join projects p2 on p2.id = i.project_id left join projects p on p.id = c.project_id where c.idea_id = $1;

-- name: MergedIdeas :many
select * from ideas where merged_into = $1 and deleted_at is null;

-- name: DueIdeas :many
select i.id, i.owner_id, i.title, i.remind_on from ideas i join users u on u.id = i.owner_id
where i.remind_on is not null and i.reminded_on is distinct from i.remind_on and i.deleted_at is null and i.state not in ('done', 'archived')
  and (i.remind_on + time '09:00') at time zone u.tz <= $1::timestamptz for update of i skip locked limit 200;

-- name: MarkReminded :exec
update ideas set reminded_on = remind_on where id = $1;

-- name: PurgeIdeas :many
delete from ideas where deleted_at < now() - interval '30 days' and not exists (select 1 from ideas x where x.merged_into = ideas.id) returning id;

-- name: DetachIdeaFiles :exec
update files set deleted_at = coalesce(deleted_at, now()), idea_id = null where idea_id in (select i.id from ideas i where i.deleted_at < now() - interval '30 days');

-- name: DueIssues :many
select i.id, i.project_id, i.assignee_id, i.due_on, (i.due_on < ($1::timestamptz at time zone p.tz)::date) as overdue from issues i join projects p on p.id = i.project_id
where i.closed_at is null and i.hidden_at is null and i.intake = 'accepted' and i.assignee_id is not null and p.archived_at is null and i.due_on <= ($1::timestamptz at time zone p.tz)::date
  and not exists (select 1 from reminders r where r.user_id = i.assignee_id and r.target_id = i.id and r.due_on = i.due_on and r.kind = case when i.due_on < ($1::timestamptz at time zone p.tz)::date then 'overdue' else 'due' end) limit 500;

-- name: AddReminder :execrows
insert into reminders (user_id, kind, target_id, due_on) values ($1, $2, $3, $4) on conflict do nothing;

-- name: DigestUsers :many
select * from users where digest and email is not null and email_verified and blocked_at is null;
