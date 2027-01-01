-- name: GetIssue :one
select * from issues where id = $1;

-- name: GetIssueByRef :one
select i.* from issues i join projects p on p.id = i.project_id where p.key = $1 and i.number = $2;

-- name: LockIssue :one
select * from issues where id = $1 for no key update;

-- name: LockIssues :many
select * from issues where id = any ($1::uuid[]) order by id for no key update;

-- name: ResolveRefs :many
select i.id, i.project_id, p.key, i.number, i.title, (i.closed_at is not null)::bool as closed from issues i join projects p on p.id = i.project_id
where i.hidden_at is null and i.project_id in (select visible_projects(sqlc.narg(viewer), sqlc.narg(scope)::uuid[])) and (p.key || '-' || i.number) = any (sqlc.arg(refs)::text[]) and p.key = any (sqlc.arg(keys)::text[]);

-- name: ResolveNumber :many
select i.id, p.key, i.number, i.title, p.name as project_name, coalesce(s.name, '') as status from issues i join projects p on p.id = i.project_id left join project_statuses s on s.id = i.status_id
where i.number = sqlc.arg(number) and i.hidden_at is null and i.project_id in (select visible_projects(sqlc.narg(viewer), sqlc.narg(scope)::uuid[])) order by p.key limit 50;

-- name: CreateIssue :one
insert into issues (project_id, number, type, type_guess, title, body, source_text, report, intake, status_id, priority, severity, author_id, assignee_id, due_on, rank, parent_id, release_id, channel, analysis_state)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20) returning *;

-- name: SaveIssue :one
update issues set type = $3, type_guess = $4, title = $5, body = $6, intake = $7, needs_reply = $8, replied_at = $9, risk = $10, status_id = $11, resolution = $12, resolution_note = $13, duplicate_of = $14,
  priority = $15, severity = $16, est_scope = $17, est_min = $18, est_likely = $19, est_max = $20, est_confidence = $21, est_reason = $22, assignee_id = $23, due_on = $24, rank = $25,
  parent_id = $26, release_id = $27, analysis_state = $28, hidden_at = $29, closed_at = $30, source_text = $31, report = $32, version = version + 1, updated_at = now(), last_activity_at = now()
where id = $1 and version = $2 returning *;

-- name: SetAnalysisState :exec
update issues set analysis_state = $2 where id = $1;

-- name: TouchActivity :exec
update issues set last_activity_at = now() where id = $1;

-- name: Renumber :exec
update issues i set rank = r.n * 1048576 from (select x.id, row_number() over (order by x.rank, x.id) as n from issues x where x.status_id = $1) r where i.id = r.id;

-- name: OpenBlockers :many
select b.id, b.number, p.key from issue_links l join issues b on b.id = l.from_id join projects p on p.id = b.project_id where l.kind = 'blocks' and l.to_id = $1 and b.closed_at is null and b.hidden_at is null order by b.number;

-- name: BlockedBy :many
select i.* from issue_links l join issues i on i.id = l.to_id where l.kind = 'blocks' and l.from_id = $1 and i.closed_at is null and i.hidden_at is null;

-- name: BlocksPath :one
with recursive walk (id) as (select sqlc.arg(start)::uuid union select l.to_id from issue_links l join walk w on l.from_id = w.id where l.kind = 'blocks')
select exists (select 1 from walk where id = sqlc.arg(target)::uuid);

-- name: DuplicatePath :one
with recursive walk (id) as (select sqlc.arg(start)::uuid union select i.duplicate_of from issues i join walk w on i.id = w.id where i.duplicate_of is not null)
select exists (select 1 from walk where id = sqlc.arg(target)::uuid);

-- name: AddLink :one
insert into issue_links (kind, from_id, to_id, source, reason, created_by, id) values ($1, $2, $3, $4, $5, $6, $7) on conflict (kind, from_id, to_id) do update set reason = case when excluded.reason = '' then issue_links.reason else excluded.reason end returning *;

-- name: GetLink :one
select * from issue_links where id = $1;

-- name: DeleteLink :execrows
delete from issue_links where id = $1;

-- name: IssueLinks :many
select l.id, l.kind, l.source, l.reason, (l.from_id = sqlc.arg(issue))::bool as outgoing, o.id as other_id, p.key, o.number, o.title, coalesce(s.name, '') as status, (o.closed_at is not null)::bool as closed, p.hue
from issue_links l join issues o on o.id = case when l.from_id = sqlc.arg(issue) then l.to_id else l.from_id end join projects p on p.id = o.project_id left join project_statuses s on s.id = o.status_id
where (l.from_id = sqlc.arg(issue) or l.to_id = sqlc.arg(issue)) and o.hidden_at is null and o.project_id in (select visible_projects(sqlc.narg(viewer), sqlc.narg(scope)::uuid[])) order by l.kind, l.created_at;

-- name: ClearIssueMentions :exec
delete from mentions where source_issue = $1 and comment_id is null;

-- name: ClearCommentMentions :exec
delete from mentions where comment_id = $1;

-- name: AddMention :exec
insert into mentions (source_issue, comment_id, target_issue) values ($1, $2, $3) on conflict do nothing;

-- name: Backlinks :many
select distinct i.id, p.key, i.number, i.title, (i.closed_at is not null)::bool as closed, p.hue, m.comment_id from mentions m join issues i on i.id = m.source_issue join projects p on p.id = i.project_id left join comments c on c.id = m.comment_id
where m.target_issue = sqlc.arg(issue) and i.hidden_at is null and (c.id is null or c.hidden_at is null) and i.project_id in (select visible_projects(sqlc.narg(viewer), sqlc.narg(scope)::uuid[])) limit 50;

-- name: SetProvenance :exec
insert into field_provenance (issue_id, field, source, locked, reason, previous, user_id) values ($1, $2, $3, $4, $5, $6, $7)
on conflict (issue_id, field) do update set source = excluded.source, locked = excluded.locked, reason = excluded.reason, previous = excluded.previous, user_id = excluded.user_id, updated_at = now();

-- name: Provenance :many
select * from field_provenance where issue_id = $1;

-- name: Unlock :execrows
update field_provenance set locked = false where issue_id = $1 and field = $2;

-- name: ClearLabels :exec
delete from issue_labels where issue_id = $1;

-- name: AddLabel :exec
insert into issue_labels (project_id, issue_id, label_id) values ($1, $2, $3) on conflict do nothing;

-- name: AddRevision :exec
insert into text_revisions (issue_id, comment_id, editor_id, title, body) values ($1, $2, $3, $4, $5);

-- name: Revisions :many
select r.*, coalesce(u.login, 'codex') as login from text_revisions r left join users u on u.id = r.editor_id where r.issue_id = $1 order by r.id desc limit 50;

-- name: AddActivity :exec
insert into activity (issue_id, project_id, actor_id, source, client, kind, data) values ($1, $2, $3, $4, $5, $6, $7);

-- name: AddComment :one
insert into comments (issue_id, author_id, body, kind, client) values ($1, $2, $3, $4, $5) returning *;

-- name: GetComment :one
select * from comments where id = $1;

-- name: EditComment :one
update comments set body = $3, version = version + 1, edited_at = now() where id = $1 and version = $2 returning *;

-- name: HideComment :exec
update comments set hidden_at = $2, version = version + 1 where id = $1;

-- name: AddChecklistItem :one
insert into checklist_items (issue_id, text, position, source, author_id, child_id) values ($1, $2, $3, $4, $5, $6) returning *;

-- name: Checklist :many
select c.*, ch.number as child_number, ch.closed_at as child_closed from checklist_items c left join issues ch on ch.id = c.child_id where c.issue_id = $1 and c.deleted_at is null order by c.position, c.id;

-- name: AllChecklistTexts :many
select text from checklist_items where issue_id = $1;

-- name: GetChecklistItem :one
select * from checklist_items where id = $1;

-- name: LockChecklistItem :one
select * from checklist_items where id = $1 for update;

-- name: SaveChecklistItem :one
update checklist_items set text = $2, position = $3, done = $4, done_by = $5, done_at = $6, deleted_at = $7, child_id = $8, version = version + 1 where id = $1 returning *;

-- name: LastChecklistPosition :one
select coalesce(max(position), 0)::bigint from checklist_items where issue_id = $1 and deleted_at is null;

-- name: ShiftChecklist :exec
update checklist_items set position = position + 1048576 where issue_id = $1 and position >= $2;

-- name: AddPlanItem :exec
insert into plan_items (user_id, issue_id) values ($1, $2) on conflict do nothing;

-- name: RemovePlanItem :execrows
delete from plan_items where user_id = $1 and issue_id = $2;

-- name: InPlan :one
select exists (select 1 from plan_items where user_id = $1 and issue_id = $2);

-- name: LockPersonalVersion :one
insert into personal_versions (user_id) values ($1) on conflict (user_id) do update set version = personal_versions.version returning version;

-- name: BumpPersonalVersion :one
update personal_versions set version = version + 1 where user_id = $1 returning version;

-- name: PersonalVersion :one
select coalesce((select version from personal_versions where user_id = $1), 1)::bigint;

-- name: SetPersonalRank :exec
insert into personal_ranks (user_id, grp, issue_id, rank) values ($1, $2, $3, $4) on conflict (user_id, issue_id) do update set grp = excluded.grp, rank = excluded.rank;

-- name: DropPersonalRank :exec
delete from personal_ranks where issue_id = $1 and grp <> $2;

-- name: AddFavorite :exec
insert into favorites (user_id, kind, target_id) values ($1, $2, $3) on conflict do nothing;

-- name: RemoveFavorite :execrows
delete from favorites where user_id = $1 and kind = $2 and target_id = $3;

-- name: IsFavorite :one
select exists (select 1 from favorites where user_id = $1 and kind = $2 and target_id = $3);

-- name: Subscribe :exec
insert into subscriptions (user_id, issue_id) values ($1, $2) on conflict do nothing;

-- name: SetSubscription :exec
insert into subscriptions (user_id, issue_id, muted) values ($1, $2, $3) on conflict (issue_id, user_id) do update set muted = excluded.muted;

-- name: IsSubscribed :one
select exists (select 1 from subscriptions where user_id = $1 and issue_id = $2 and not muted);

-- name: Followers :many
select user_id from subscriptions where issue_id = $1 and not muted;

-- name: Muters :many
select user_id from subscriptions where issue_id = $1 and muted;

-- name: AddOutbox :one
insert into outbox (kind, project_id, user_id, issue_id, idea_id, actor_id, version, data) values ($1, $2, $3, $4, $5, $6, $7, $8) returning id;

-- name: AddFile :one
insert into files (id, owner_id, name, mime, size, sha256, storage_key, preview_key) values ($1, $2, $3, $4, $5, $6, $7, $8) returning *;

-- name: GetFile :one
select * from files where id = $1 and deleted_at is null;

-- name: LockFreeFiles :many
select * from files where id = any ($1::uuid[]) and owner_id = $2 and deleted_at is null and issue_id is null and comment_id is null and idea_id is null for update;

-- name: AttachFile :exec
update files set issue_id = $2, comment_id = $3, idea_id = $4 where id = $1;

-- name: IssueFiles :many
select * from files where issue_id = $1 and deleted_at is null order by created_at;

-- name: CommentFiles :many
select f.* from files f join comments c on c.id = f.comment_id where c.issue_id = $1 and f.deleted_at is null and c.hidden_at is null order by f.created_at;

-- name: IdeaFiles :many
select * from files where idea_id = $1 and deleted_at is null order by created_at;

-- name: DeleteFile :exec
update files set deleted_at = now() where id = $1;

-- name: OwnedBytes :one
select coalesce(sum(size), 0)::bigint from files where owner_id = $1 and deleted_at is null;

-- name: AddComplaint :exec
insert into complaints (project_id, issue_id, comment_id, reporter_id, reason) values ($1, $2, $3, $4, $5);

-- name: ResolveComplaints :exec
update complaints set resolved_at = now() where issue_id = $1 and resolved_at is null;

-- name: ListComplaints :many
select c.*, u.login, p.key, i.number, i.title from complaints c join users u on u.id = c.reporter_id join projects p on p.id = c.project_id join issues i on i.id = c.issue_id where c.project_id = any ($1::uuid[]) and c.resolved_at is null order by c.created_at;

-- name: Hold :one
insert into quarantine (project_id, user_id, text, payload, channel, reason) values ($1, $2, $3, $4, $5, $6) returning *;

-- name: LockHeld :one
select * from quarantine where id = $1 for update;

-- name: DecideHeld :exec
update quarantine set state = $2, issue_id = $3, decided_by = $4, decided_at = now() where id = $1;

-- name: ListHeld :many
select q.*, u.login, p.key from quarantine q join users u on u.id = q.user_id join projects p on p.id = q.project_id where q.project_id = any ($1::uuid[]) and q.state = 'held' order by q.created_at desc limit 100;

-- name: OwnHeld :many
select q.id, q.text, q.state, q.created_at, p.key from quarantine q join projects p on p.id = q.project_id where q.user_id = $1 order by q.created_at desc limit 20;

-- name: RecentReports :one
select (select count(*) from issues i where i.author_id = $1 and i.created_at > now() - interval '10 minutes' and i.source_text <> '') + (select count(*) from quarantine q where q.user_id = $1 and q.created_at > now() - interval '10 minutes');

-- name: RecentComments :one
select count(*) from comments where author_id = $1 and created_at > now() - interval '10 minutes';

-- name: SameText :one
select (select count(*) from issues i where i.author_id = $1 and i.source_text = $2 and i.created_at > now() - interval '1 day') + (select count(*) from quarantine q where q.user_id = $1 and q.text = $2 and q.created_at > now() - interval '1 day');

-- name: TextElsewhere :one
select count(distinct author_id) from issues where source_text = $1 and author_id <> $2 and created_at > now() - interval '1 day';
