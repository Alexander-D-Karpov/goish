-- name: GetPolicy :one
select * from analysis_policies where project_id = $1;

-- name: SavePolicy :one
insert into analysis_policies (project_id, mode, read_code, read_projects, ask_author, branch, directories, daily_runs, daily_tokens, memory, rules) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
on conflict (project_id) do update set mode = excluded.mode, read_code = excluded.read_code, read_projects = excluded.read_projects, ask_author = excluded.ask_author, branch = excluded.branch, directories = excluded.directories, daily_runs = excluded.daily_runs, daily_tokens = excluded.daily_tokens, memory = excluded.memory, rules = excluded.rules, version = analysis_policies.version + 1 returning *;

-- name: LatestAnalysis :one
select * from analyses where issue_id = $1 order by revision desc limit 1;

-- name: GetAnalysis :one
select * from analyses where id = $1;

-- name: AddAnalysis :one
insert into analyses (issue_id, project_id, revision, source_hash, generation, requested_by, feedback) values ($1, $2, (select coalesce(max(a.revision), 0) + 1 from analyses a where a.issue_id = $1), $3, $4, $5, $6) returning *;

-- name: StartAnalysis :exec
update analyses set state = 'running', started_at = now() where id = $1;

-- name: FinishAnalysis :exec
update analyses set state = $2, error = $3, result = $4, private_note = $5, applied = $6, sha = $7, tokens_in = $8, tokens_out = $9, finished_at = now() where id = $1;

-- name: SetApplied :exec
update analyses set applied = $2 where id = $1;

-- name: RunningIn :one
select count(*) from analyses where project_id = $1 and state = 'running' and started_at > now() - interval '20 minutes';

-- name: Dismiss :exec
insert into dismissed_links (issue_id, target_id, relation) values ($1, $2, $3) on conflict do nothing;

-- name: Dismissed :many
select d.relation, p.key || '-' || i.number as key from dismissed_links d join issues i on i.id = d.target_id join projects p on p.id = i.project_id where d.issue_id = $1;

-- name: PausedIssues :many
select id from issues where analysis_state = 'paused' and hidden_at is null limit 1000;

-- name: CountPolicies :one
select count(*) from analysis_policies where mode <> 'off';

-- name: Repositories :many
select * from repositories where project_id = $1 order by is_main desc, created_at;

-- name: MainRepository :one
select * from repositories where project_id = $1 order by is_main desc, created_at limit 1;

-- name: GetRepository :one
select * from repositories where id = $1;

-- name: AddRepository :one
insert into repositories (project_id, provider, owner, name, remote_id, private, branch, is_main, audience) values ($1, $2, $3, $4, $5, $6, $7, $8, $9) returning *;

-- name: SaveRepository :one
update repositories set branch = $2, private = $3, audience = $4, is_main = $5, version = version + 1 where id = $1 returning *;

-- name: ClearMain :exec
update repositories set is_main = false where project_id = $1 and is_main;

-- name: SetHookSecret :exec
update repositories set hook_secret = $2, version = version + 1 where id = $1;

-- name: SetHistoryGap :exec
update repositories set history_gap = $2 where id = $1;

-- name: NoteEvent :exec
update repositories set last_event = $2, last_event_at = now() where id = $1;

-- name: DeleteRepository :exec
delete from repositories where id = $1;

-- name: AddDelivery :execrows
insert into git_deliveries (repository_id, delivery) values ($1, $2) on conflict do nothing;

-- name: AddCommit :execrows
insert into issue_commits (repository_id, sha, issue_id, title, author, committed_at) values ($1, $2, $3, $4, $5, $6) on conflict do nothing;

-- name: CommitShown :one
select exists (select 1 from issue_commits c join repositories r on r.id = c.repository_id where c.issue_id = $1 and c.sha = $2 and c.repository_id <> $3 and (not r.private or sqlc.arg(private)::boolean));

-- name: IssueCommits :many
select c.*, r.provider, r.owner, r.name, r.private, r.audience from issue_commits c join repositories r on r.id = c.repository_id where c.issue_id = $1 order by c.committed_at desc limit 50;

-- name: SavePull :one
insert into pulls (repository_id, number, title, url, state, author, branch) values ($1, $2, $3, $4, $5, $6, $7)
on conflict (repository_id, number) do update set title = excluded.title, url = excluded.url, state = excluded.state, author = excluded.author, branch = excluded.branch, updated_at = now() returning *;

-- name: SetPullChecks :many
update pulls set checks = $3, updated_at = now() where repository_id = $1 and branch = $2 and state in ('open', 'draft') returning *;

-- name: LinkPull :execrows
insert into pull_issues (repository_id, number, issue_id) values ($1, $2, $3) on conflict do nothing;

-- name: PullIssues :many
select issue_id from pull_issues where repository_id = $1 and number = $2;

-- name: IssuePulls :many
select p.*, r.provider, r.owner, r.name, r.private, r.audience from pulls p join pull_issues i on i.repository_id = p.repository_id and i.number = p.number join repositories r on r.id = p.repository_id where i.issue_id = $1 order by p.updated_at desc;

-- name: AddGitEvent :exec
insert into git_events (repository_id, project_id, kind, title, url, actor, issue_id) values ($1, $2, $3, $4, $5, $6, $7);

-- name: GitEvents :many
select e.*, r.provider, r.private, r.audience, coalesce(i.number, 0)::int as number from git_events e join repositories r on r.id = e.repository_id left join issues i on i.id = e.issue_id where e.project_id = $1 order by e.id desc limit 50;

-- name: IssueByNumber :one
select * from issues where project_id = $1 and number = $2 and hidden_at is null;

-- name: AddConfirmation :one
insert into confirmations (user_id, client, operation, params, preview, expires_at) values ($1, $2, $3, $4, $5, now() + interval '10 minutes') returning *;

-- name: GetConfirmation :one
select * from confirmations where id = $1 and user_id = $2;

-- name: LockConfirmation :one
select * from confirmations where id = $1 and user_id = $2 for update;

-- name: Confirm :execrows
update confirmations set confirmed_at = now() where id = $1 and user_id = $2 and expires_at > now() and used_at is null;

-- name: UseConfirmation :exec
update confirmations set used_at = now(), result = $2 where id = $1;

-- name: AddThread :one
insert into chat_threads (user_id, title) values ($1, $2) returning *;

-- name: GetThread :one
select * from chat_threads where id = $1 and user_id = $2;

-- name: ListThreads :many
select t.* from chat_threads t
where t.user_id = $1 and exists (
  select 1 from chat_messages m join issue_requests r on r.reply_id = m.id
  where m.thread_id = t.id
) = sqlc.arg(agent)::boolean
order by t.updated_at desc, t.id desc limit 50;

-- name: DeleteThread :execrows
delete from chat_threads where id = $1 and user_id = $2;

-- name: TouchThread :exec
update chat_threads set updated_at = now() where id = $1;

-- name: AddMessage :one
insert into chat_messages (thread_id, role, text, state, created_at) values ($1, $2, $3, $4, clock_timestamp()) returning *;

-- name: ListMessages :many
select * from chat_messages where thread_id = $1 order by created_at, role desc, id;

-- name: FirstWaiting :one
select id from chat_messages where thread_id = $1 and role = 'codex' and state = 'waiting'
order by created_at, id limit 1;

-- name: ChatHistory :many
select m.* from chat_messages m join chat_messages answer on m.thread_id = answer.thread_id
where answer.id = $1 and m.state = 'done'
and (m.created_at < answer.created_at or (m.created_at = answer.created_at and m.role = 'user'))
order by m.created_at desc, m.role, m.id desc limit 12;

-- name: GetMessage :one
select sqlc.embed(m), t.user_id, t.idea_version,
  (select count(*) from chat_messages q where m.state = 'waiting' and q.thread_id = m.thread_id
   and q.role = 'codex' and q.state = 'waiting' and (q.created_at, q.id) < (m.created_at, m.id))::bigint as queue_position
from chat_messages m join chat_threads t on t.id = m.thread_id where m.id = $1;

-- name: LockMessage :one
select * from chat_messages where id = $1 for update;

-- name: FinishMessage :exec
update chat_messages set text = $2, actions = $3, state = $4, error = $5, tokens_in = $6, tokens_out = $7 where id = $1;

-- name: SetActions :exec
update chat_messages set actions = $2 where id = $1;

-- name: SavePlan :exec
insert into plans (issue_id, user_id, hint) values ($1, $2, $3) on conflict (issue_id) do update set user_id = excluded.user_id, hint = excluded.hint, state = 'queued', error = '', result = null, created_at = now();

-- name: GetPlan :one
select * from plans where issue_id = $1;

-- name: FinishPlan :exec
update plans set state = $2, error = $3, result = $4 where issue_id = $1;

-- name: PlanForIdea :one
select * from chat_threads where idea_id=$1 and idea_version=$2 and user_id=$3;

-- name: AddIdeaPlan :one
insert into chat_threads (user_id,title,idea_id,idea_version) values ($1,$2,$3,$4) returning *;

-- name: LockThread :one
select * from chat_threads where id=$1 and user_id=$2 for update;

-- name: LatestReply :one
select id from chat_messages where thread_id=$1 and role='codex' order by created_at desc, id desc limit 1;

-- name: LastIdeaThread :one
select id from chat_threads where idea_id=$1 and user_id=$2 order by idea_version desc limit 1;
