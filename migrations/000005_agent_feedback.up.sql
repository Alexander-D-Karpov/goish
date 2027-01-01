alter table analyses add column requested_by uuid references users(id) on delete set null;
alter table analyses add column feedback jsonb;

alter table projects add column has_logo boolean not null default false;
create table project_logos (
 project_id uuid primary key references projects(id) on delete cascade,
 png bytea not null check (octet_length(png) between 1 and 262144)
);
alter table projects drop constraint projects_key_check,
 add constraint projects_key_check check (key ~ '^[A-Z][A-Z0-9]{0,11}$');
