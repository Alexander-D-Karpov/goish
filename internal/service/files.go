package service

import (
	"context"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
)

type FileView struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	Mime    string    `json:"mime"`
	Size    int64     `json:"size"`
	Preview bool      `json:"preview"`
}

func fileView(f db.File) FileView {
	return FileView{f.ID, f.Name, f.Mime, f.Size, f.PreviewKey != nil}
}

type StoredFile struct {
	ID         uuid.UUID
	Name       string
	Mime       string
	Size       int64
	SHA256     []byte
	Key        string
	PreviewKey *string
}

// SaveUpload registers bytes that the file store already checked and wrote.
func (s *Service) SaveUpload(ctx context.Context, a *Actor, f StoredFile) (FileView, error) {
	if a.User == nil {
		return FileView{}, domain.ErrUnauthorized
	}
	used, err := s.q.OwnedBytes(ctx, a.User.ID)
	if err != nil {
		return FileView{}, translate(err)
	}
	if used+f.Size > s.opt.StorageLimit {
		return FileView{}, domain.ErrTooLarge.WithMessage("Your storage is full")
	}
	row, err := s.q.AddFile(ctx, db.AddFileParams{ID: f.ID, OwnerID: a.User.ID, Name: f.Name, Mime: f.Mime, Size: f.Size, Sha256: f.SHA256, StorageKey: f.Key, PreviewKey: f.PreviewKey})
	return fileView(row), translate(err)
}

// attach binds the caller's own free uploads to exactly one parent.
func (tx *Tx) attach(ctx context.Context, ids []uuid.UUID, issue, comment, idea *uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > 5 {
		return domain.Invalid("files", "Attach up to 5 files at once")
	}
	files, err := tx.LockFreeFiles(ctx, ids, tx.actor.User.ID)
	if err != nil {
		return err
	}
	if len(files) != len(ids) {
		return domain.Invalid("files", "Upload the files again")
	}
	total := int64(0)
	for _, f := range files {
		total += f.Size
		if err := tx.AttachFile(ctx, f.ID, issue, comment, idea); err != nil {
			return err
		}
	}
	if total > 25<<20 {
		return domain.ErrTooLarge
	}
	return nil
}

// File checks that the actor may read the parent of a file right now.
func (s *Service) File(ctx context.Context, a *Actor, id uuid.UUID) (db.File, error) {
	f, err := s.q.GetFile(ctx, id)
	if err != nil {
		return f, translate(err)
	}
	mine := a.User != nil && f.OwnerID == a.User.ID
	switch {
	case f.IdeaID != nil:
		if !mine || a.personal(ScopeIdeasRead) != nil {
			return f, domain.ErrNotFound
		}
	case f.IssueID != nil:
		_, _, err = s.readable(ctx, a, f.IssueID.String(), ReadIssues)
	case f.CommentID != nil:
		c, cerr := s.q.GetComment(ctx, *f.CommentID)
		if cerr != nil || c.HiddenAt != nil {
			return f, domain.ErrNotFound
		}
		_, _, err = s.readable(ctx, a, c.IssueID.String(), ReadIssues)
	case !mine:
		return f, domain.ErrNotFound
	}
	return f, err
}

func (s *Service) DeleteFile(ctx context.Context, a *Actor, id uuid.UUID) error {
	_, err := run(ctx, s, a, "delete_file", id, func(tx *Tx) (bool, error) {
		f, err := tx.GetFile(ctx, id)
		if err != nil {
			return false, err
		}
		if f.IssueID != nil || f.CommentID != nil {
			issue := deref(f.IssueID)
			if f.CommentID != nil {
				c, err := tx.GetComment(ctx, *f.CommentID)
				if err != nil {
					return false, err
				}
				issue = c.IssueID
			}
			i, x, err := tx.open(ctx, issue.String(), Comment)
			if err != nil {
				return false, err
			}
			if f.OwnerID != a.User.ID && x.Role < domain.RoleMaintainer {
				return false, domain.ErrForbidden
			}
			if err := tx.record(ctx, i, "file_removed", map[string]any{"name": f.Name}); err != nil {
				return false, err
			}
		} else if f.OwnerID != a.User.ID {
			return false, domain.ErrNotFound
		}
		return true, tx.Queries.DeleteFile(ctx, id)
	})
	return err
}
