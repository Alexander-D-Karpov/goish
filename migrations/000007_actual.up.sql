-- Freeze the baseline on first entry. Corrections must not rewrite the forecast.
create table issue_actuals (
 issue_id uuid primary key references issues on delete cascade,
 minutes integer not null check (minutes between 0 and 525600),
 scope text, low integer, likely integer, high integer,
 recorded_at timestamptz not null default now()
);
