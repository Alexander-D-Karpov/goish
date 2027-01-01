package service

import (
	"context"

	"go.akarpov.ru/goish/internal/domain"
)

type DeleteIssue struct {
	Version int64  `json:"version"`
	Confirm string `json:"confirm" jsonschema:"exact issue key from the confirmation dialog"`
}

func (x Access) CanDeleteIssue() bool {
	return x.actor != nil && x.actor.interactive(false) == nil && !x.Banned && x.Project.ArchivedAt == nil && (x.Role == domain.RoleOwner || x.actor.User.IsAdmin)
}

func (s *Service) DeleteIssue(ctx context.Context, a *Actor, ref string, in DeleteIssue) error {
	if err := a.interactive(false); err != nil {
		return err
	}
	_, err := run(ctx, s, a, "delete_issue", in, func(tx *Tx) (struct{}, error) {
		var empty struct{}
		i, err := s.issueByRef(ctx, tx.Queries, ref)
		if err != nil {
			return empty, err
		}
		x, err := tx.access(ctx, i.ProjectID)
		if err != nil {
			return empty, err
		}
		if x.Project.ArchivedAt != nil {
			return empty, domain.ErrArchived
		}
		if !x.CanDeleteIssue() {
			return empty, domain.ErrForbidden
		}
		i, err = tx.LockIssue(ctx, i.ID)
		if err != nil {
			return empty, err
		}
		if in.Version != i.Version {
			return empty, stale(in.Version, i.Version)
		}
		key := s.issueRef(x.Project, i).Key
		if in.Confirm != key {
			return empty, domain.Invalid("confirm", "Confirm deletion of this issue")
		}
		// Keep closed duplicates closed, retaining the original key for their history.
		if _, err = tx.Exec(ctx, `update issues set duplicate_of=null,resolution='declined',resolution_note=concat_ws(' ',nullif(resolution_note,''),$2::text),version=version+1,updated_at=now() where duplicate_of=$1`, i.ID, key); err != nil {
			return empty, err
		}
		for _, q := range []string{
			`update issues set parent_id=null,type=case when type='subtask' then 'task' else type end,version=version+1,updated_at=now() where parent_id=$1`,
			`update checklist_items set child_id=null,version=version+1 where child_id=$1`,
			`update idea_conversions set issue_id=null where issue_id=$1`,
			`update files set deleted_at=coalesce(deleted_at,now()),issue_id=null,comment_id=null where issue_id=$1 or comment_id in (select id from comments where issue_id=$1)`,
			`update quarantine set issue_id=null where issue_id=$1`,
			`update inbound_messages set issue_id=null where issue_id=$1`,
			`delete from release_items where issue_id=$1`,
			`delete from issues where id=$1`,
		} {
			if _, err = tx.Exec(ctx, q, i.ID); err != nil {
				return empty, err
			}
		}
		if err = tx.audit(ctx, "issue.delete", key, &i.ProjectID, nil); err != nil {
			return empty, err
		}
		return empty, tx.projectEvent(ctx, "project", x.Project)
	})
	return err
}
