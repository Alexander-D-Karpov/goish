-- name: GetProject :one
select * from projects where id = $1;

-- name: GetProjectByKey :one
select * from projects where key = $1;

-- name: ShareProject :one
select * from projects where id = $1 for key share;

-- name: LockProject :one
select * from projects where id = $1 for update;

-- name: AccessFacts :one
select coalesce((select m.role from members m where m.project_id = $1 and m.user_id = $2 for key share), '')::text as role,
  exists (select 1 from project_bans b where b.project_id = $1 and b.user_id = $2) as banned;

-- name: CreateProject :one
insert into projects (key, name, description, hue, visibility, public_reports, public_comments, tz, owner_id) values ($1, $2, $3, $4, $5, $6, $7, $8, $9) returning *;

-- name: UpdateProject :one
update projects set name = $2, description = $3, hue = $4, public_reports = $5, public_comments = $6, security_contact = $7, tz = $8, version = version + 1 where id = $1 returning *;

-- name: SetVisibility :one
update projects set visibility = $2, version = version + 1 where id = $1 returning *;

-- name: SetArchived :one
update projects set archived_at = $2, version = version + 1 where id = $1 returning *;

-- name: SetTransfer :one
update projects set transfer_to = $2, version = version + 1 where id = $1 returning *;

-- name: SetOwner :one
update projects set owner_id = $2, transfer_to = null, version = version + 1 where id = $1 returning *;

-- name: NextNumber :one
update projects set next_number = next_number + 1 where id = $1 returning next_number;

-- name: ProjectTotals :one
select (select count(*) from issues i where i.project_id = $1 and i.hidden_at is null) as issues,
  (select count(*) from comments c join issues i on i.id = c.issue_id where i.project_id = $1) as comments,
  (select count(*) from files f join issues i on i.id = f.issue_id where i.project_id = $1 and f.deleted_at is null) as files;

-- name: UpsertMember :exec
insert into members (project_id, user_id, role) values ($1, $2, $3) on conflict (project_id, user_id) do update set role = excluded.role;

-- name: AddMember :execrows
insert into members (project_id, user_id, role) values ($1, $2, $3) on conflict do nothing;

-- name: DeleteMember :execrows
delete from members where project_id = $1 and user_id = $2;

-- name: ListMembers :many
select u.id, u.login, u.name, m.role, m.created_at,
  (select count(*) from issues i where i.project_id = m.project_id and i.assignee_id = u.id and i.closed_at is null and i.hidden_at is null) as open_issues
from (select mm.project_id, mm.user_id, mm.role, mm.created_at from members mm where mm.project_id = $1
      union all select p.id, p.owner_id, 'owner', p.created_at from projects p where p.id = $1) m
join users u on u.id = m.user_id order by case m.role when 'owner' then 0 when 'maintainer' then 1 when 'member' then 2 else 3 end, u.login;

-- name: ProjectRole :one
select (case when p.owner_id = $2 then 'owner' else coalesce((select m.role from members m where m.project_id = p.id and m.user_id = $2), '') end)::text from projects p where p.id = $1;

-- name: Triagers :many
select p.owner_id as user_id from projects p where p.id = $1 union select m.user_id from members m where m.project_id = $1 and m.role = 'maintainer';

-- name: UnassignMember :many
update issues set assignee_id = null, version = version + 1, updated_at = now() where project_id = $1 and assignee_id = $2 and closed_at is null returning *;

-- name: AddBan :exec
insert into project_bans (project_id, user_id, reason) values ($1, $2, $3) on conflict (project_id, user_id) do update set reason = excluded.reason;

-- name: DeleteBan :execrows
delete from project_bans where project_id = $1 and user_id = $2;

-- name: ListBans :many
select b.*, u.login from project_bans b join users u on u.id = b.user_id where b.project_id = $1;

-- name: CreateInvitation :one
insert into invitations (project_id, role, secret_hash, user_id, provider, subject, created_by, expires_at) values ($1, $2, $3, $4, $5, $6, $7, $8) returning *;

-- name: LockInvitation :one
select * from invitations where secret_hash = $1 for update;

-- name: UseInvitation :exec
update invitations set used_at = now() where id = $1;

-- name: GetInvitation :one
select * from invitations where id = $1;

-- name: RevokeInvitation :execrows
update invitations set revoked_at = now() where id = $1 and used_at is null and revoked_at is null;

-- name: ListInvitations :many
select i.*, coalesce(u.login, '') as login from invitations i left join users u on u.id = i.user_id
where i.project_id = $1 and i.used_at is null and i.revoked_at is null and i.expires_at > now() order by i.created_at;

-- name: OwnsIdentity :one
select exists (select 1 from identities where user_id = $1 and provider = $2 and subject = $3);

-- name: CreateStatus :one
insert into project_statuses (project_id, name, grp, hue, position, is_default, wip_limit, wip_mode) values ($1, $2, $3, $4, $5, $6, $7, $8) returning *;

-- name: ListStatuses :many
select * from project_statuses where project_id = $1 order by position, id;

-- name: GetStatus :one
select * from project_statuses where id = $1;

-- name: LockStatuses :many
select * from project_statuses where id = any ($1::uuid[]) order by id for update;

-- name: DefaultStatus :one
select * from project_statuses where project_id = $1 and grp = $2 and is_default;

-- name: UpdateStatus :one
update project_statuses set name = $2, hue = $3, position = $4, is_default = $5, wip_limit = $6, wip_mode = $7, version = version + 1 where id = $1 returning *;

-- name: ClearDefault :exec
update project_statuses set is_default = false where project_id = $1 and grp = $2 and id <> $3;

-- name: DeleteStatus :exec
delete from project_statuses where id = $1;

-- name: CountInStatus :one
select count(*) from issues where status_id = $1 and intake = 'accepted' and hidden_at is null;

-- name: ShiftStatus :exec
update issues set status_id = sqlc.arg(target), rank = rank + sqlc.arg(shift), version = version + 1, updated_at = now() where status_id = sqlc.arg(source);

-- name: MaxRank :one
select coalesce(max(rank), 0)::bigint from issues where status_id = $1;

-- name: MinRank :one
select coalesce(min(rank), 0)::bigint from issues where status_id = $1;

-- name: CreateLabel :one
insert into labels (project_id, name, hue) values ($1, $2, $3) returning *;

-- name: ListLabels :many
select * from labels where project_id = $1 order by lower(name);

-- name: UpdateLabel :one
update labels set name = $3, hue = $4 where id = $1 and project_id = $2 returning *;

-- name: DeleteLabel :execrows
delete from labels where id = $1 and project_id = $2;

-- name: SetTemplate :one
insert into report_templates (project_id, kind, fields) values ($1, $2, $3)
on conflict (project_id, kind) do update set fields = excluded.fields, version = report_templates.version + 1 returning *;

-- name: ListTemplates :many
select * from report_templates where project_id = $1 order by kind;

-- name: SetBoardProjects :exec
insert into board_projects (user_id, project_id) select $1, unnest($2::uuid[]) on conflict do nothing;

-- name: ClearBoardProjects :exec
delete from board_projects where user_id = $1;

-- name: BoardProjects :many
select project_id from board_projects where user_id = $1;

-- name: SetPullRules :one
update projects set pull_opened_status = $2, pull_merged_status = $3, version = version + 1 where id = $1 returning *;

-- name: GetProjectLogo :one
select png from project_logos where project_id = $1;

-- name: SaveProjectLogo :exec
insert into project_logos(project_id, png) values($1,$2)
on conflict(project_id) do update set png=excluded.png;

-- name: DeleteProjectLogo :exec
delete from project_logos where project_id=$1;

-- name: MarkProjectLogo :one
update projects set has_logo=$2, logo_credit='', version=version+1 where id=$1 returning *;
