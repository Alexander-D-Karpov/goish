update issues set analysis_state = 'skipped' where analysis_state = 'needs_approval';
alter table issues drop constraint issues_analysis_state_check;
alter table issues add constraint issues_analysis_state_check check (analysis_state in ('queued', 'running', 'ready', 'needs_review', 'retry_wait', 'paused', 'failed', 'skipped'));
alter table chat_messages drop column memories;
alter table analysis_policies drop column memory, drop column rules;
drop table agent_steps, agent_runs, memory_marks, memory_uses, memory_revisions, memories;
