-- name: Children :many
select i.*, coalesce(s.name, '') as status, coalesce(u.login, '') as assignee from issues i left join project_statuses s on s.id = i.status_id left join users u on u.id = i.assignee_id where i.parent_id = $1 and i.hidden_at is null and i.intake <> 'rejected' order by i.rank, i.number;

-- name: Descendants :many
with recursive tree (id, depth) as (select i.id, 0 from issues i where i.id = $1 union all select c.id, t.depth + 1 from issues c join tree t on c.parent_id = t.id where t.depth < 6)
select i.*, t.depth::int as depth, coalesce(s.name, '')::text as status, coalesce(u.login, '')::text as assignee from tree t join issues i on i.id = t.id left join project_statuses s on s.id = i.status_id left join users u on u.id = i.assignee_id where i.hidden_at is null and i.intake <> 'rejected';

-- name: Ancestors :many
with recursive up (id, parent_id, depth) as (select i.id, i.parent_id, 0 from issues i where i.id = $1 union all select p.id, p.parent_id, u.depth + 1 from issues p join up u on p.id = u.parent_id where u.depth < 6)
select i.id, i.number, i.title, i.type, up.depth::int as depth from up join issues i on i.id = up.id where up.depth > 0 order by up.depth desc;

-- name: Criteria :many
select * from story_criteria where issue_id = $1 order by position, id;

-- name: AddCriterion :one
insert into story_criteria (issue_id, text, position) values ($1, $2, (select coalesce(max(c.position), 0) + 1 from story_criteria c where c.issue_id = $1)) returning *;

-- name: LockCriterion :one
select * from story_criteria where id = $1 for update;

-- name: SaveCriterion :one
update story_criteria set text = $2, result = $3, checked_by = $4, checked_at = $5, version = version + 1 where id = $1 returning *;

-- name: DeleteCriterion :exec
delete from story_criteria where id = $1;

-- name: GetEpic :one
select * from epic_details where issue_id = $1;

-- name: SaveEpic :exec
insert into epic_details (issue_id, goal, scope, done_when, starts_on, ends_on) values ($1, $2, $3, $4, $5, $6) on conflict (issue_id) do update set goal = excluded.goal, scope = excluded.scope, done_when = excluded.done_when, starts_on = excluded.starts_on, ends_on = excluded.ends_on;

-- name: CreateRelease :one
insert into releases (project_id, name, goal, description, planned_on, position) values ($1, $2, $3, $4, $5, (select coalesce(max(r.position), 0) + 1 from releases r where r.project_id = $1)) returning *;

-- name: ListReleases :many
select r.*, (select count(*) from issues i where i.release_id = r.id and i.intake = 'accepted' and i.hidden_at is null and i.type not in ('epic', 'story') and not exists (select 1 from issues c where c.parent_id = i.id and c.hidden_at is null)) as total,
  (select count(*) from issues i where i.release_id = r.id and i.intake = 'accepted' and i.hidden_at is null and i.closed_at is not null and i.type not in ('epic', 'story') and not exists (select 1 from issues c where c.parent_id = i.id and c.hidden_at is null)) as done
from releases r where r.project_id = $1 order by r.released_at desc nulls first, r.planned_on nulls last, r.position;

-- name: GetRelease :one
select * from releases where id = $1;

-- name: LockRelease :one
select * from releases where id = $1 for update;

-- name: SaveRelease :one
update releases set name = $3, goal = $4, description = $5, notes = $6, planned_on = $7, state = $8, released_at = $9, version = version + 1 where id = $1 and version = $2 returning *;

-- name: ReleaseIssues :many
select i.*, coalesce(s.name, '') as status from issues i left join project_statuses s on s.id = i.status_id where i.release_id = $1 and i.intake = 'accepted' and i.hidden_at is null order by i.type, i.number;

-- name: SnapshotRelease :exec
insert into release_items (release_id, issue_id, title, type) select i.release_id, i.id, i.title, i.type from issues i where i.release_id = $1 and i.closed_at is not null and i.intake = 'accepted' and i.hidden_at is null on conflict do nothing;

-- name: ReleaseItems :many
select r.title, r.type, i.number, p.key, i.hidden_at from release_items r join issues i on i.id = r.issue_id join projects p on p.id = i.project_id where r.release_id = $1 order by r.type, i.number;

-- name: MoveReleaseIssues :execrows
update issues set release_id = $2, version = version + 1, updated_at = now() where release_id = $1 and closed_at is null;

-- name: AddView :one
insert into saved_views (owner_id, project_id, name, query) values ($1, $2, $3, $4) returning *;

-- name: ListViews :many
select v.*, coalesce(p.key, '')::text as project_key from saved_views v left join projects p on p.id = v.project_id where (v.project_id is null and v.owner_id = sqlc.narg(viewer)) or (v.project_id is not null and v.project_id in (select visible_projects(sqlc.narg(viewer), sqlc.narg(scope)::uuid[]))) order by lower(v.name);

-- name: GetView :one
select * from saved_views where id = $1;

-- name: DeleteView :exec
delete from saved_views where id = $1;

-- name: GetRoute :one
select * from mail_routes where project_id = $1;

-- name: RouteByAddress :one
select * from mail_routes where lower(address) = lower($1);

-- name: SaveRoute :one
insert into mail_routes (project_id, address, accept_reports, accept_replies, send) values ($1, $2, $3, $4, $5) on conflict (project_id) do update set address = excluded.address, accept_reports = excluded.accept_reports, accept_replies = excluded.accept_replies, send = excluded.send, version = mail_routes.version + 1 returning *;

-- name: AddMailConfirmation :exec
insert into mail_confirmations (token_hash, user_id, email, expires_at) values ($1, $2, $3, now() + interval '24 hours');

-- name: TakeMailConfirmation :one
delete from mail_confirmations where token_hash = $1 and expires_at > now() returning *;

-- name: AddMailThread :exec
insert into mail_threads (token_hash, user_id, issue_id, message_id) values ($1, $2, $3, $4) on conflict do nothing;

-- name: ThreadByToken :one
select * from mail_threads where token_hash = $1;

-- name: ThreadByMessage :one
select * from mail_threads where message_id = any ($1::text[]) order by created_at desc limit 1;

-- name: ClaimDelivery :execrows
insert into mail_deliveries (event_id, user_id, message_id) values ($1, $2, $3) on conflict (event_id, user_id) do update set state = 'sending', updated_at = now() where mail_deliveries.state = 'failed';

-- name: FinishDelivery :exec
update mail_deliveries set state = $3, error = $4, updated_at = now() where event_id = $1 and user_id = $2;

-- name: ProblemDeliveries :many
select d.*, u.login from mail_deliveries d join users u on u.id = d.user_id where d.state in ('failed', 'unknown') order by d.updated_at desc limit 50;

-- name: GetCursor :one
select * from mail_cursors where mailbox = $1;

-- name: SaveCursor :exec
insert into mail_cursors (mailbox, uid_validity, uid) values ($1, $2, $3) on conflict (mailbox) do update set uid_validity = excluded.uid_validity, uid = excluded.uid;

-- name: AddInbound :one
insert into inbound_messages (dedup, sender, user_id, project_id, issue_id, text, state, reason, expires_at) values ($1, $2, $3, $4, $5, $6, $7, $8, $9) on conflict (dedup) do nothing returning *;

-- name: LockInbound :one
select * from inbound_messages where id = $1 and user_id = $2 and state = 'draft' and expires_at > now() for update;

-- name: SetInbound :exec
update inbound_messages set state = $2, issue_id = $3 where id = $1;

-- name: OwnDrafts :many
select m.*, coalesce(p.key, '')::text as key from inbound_messages m left join projects p on p.id = m.project_id where m.user_id = $1 and m.state = 'draft' and m.expires_at > now() order by m.created_at desc;

-- name: PurgeInbound :exec
delete from inbound_messages where state = 'draft' and expires_at < now();
