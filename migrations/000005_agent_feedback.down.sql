alter table analyses drop column feedback, drop column requested_by;
drop table project_logos;
alter table projects drop column has_logo;
alter table projects drop constraint projects_key_check,
 add constraint projects_key_check check (key ~ '^[A-Z][A-Z0-9]{1,11}$');
