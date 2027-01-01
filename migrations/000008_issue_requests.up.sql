-- Link a single proposed issue to its originating grant, never to a bearer token.
create table issue_requests (
 reply_id uuid primary key references chat_messages(id) on delete cascade,
 project_id uuid not null references projects(id) on delete cascade,
 grant_id text not null,
 client_ip text not null,
 session_digest bytea,
 owner_id uuid not null references users(id) on delete cascade,
 request_id uuid not null,
 unique (owner_id,grant_id,request_id)
);
