package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/codex"
	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/files"
	"go.akarpov.ru/goish/internal/service"
)

var filters = params("q", "project", "status", "group", "type", "intake", "author", "assignee", "label", "all_labels", "priority", "severity", "min_hours", "max_hours", "blocked", "analysis", "due", "since", "until", "state", "release", "parent", "under", "slice", "sort", "cursor", "limit")

func filter(c *call) service.Filter { return service.FilterFrom(c.URL.Query()) }

func (a *API) register() {
	a.account()
	a.projects()
	a.issues()
	a.boards()
	a.ideas()
	a.planning()
	a.triage()
	a.memory()
	a.integrations()
	a.administration()
	a.streams()
}

func (a *API) account() {
	add(a, "GET", "/me", "Your profile", func(c *call, _ none) (Profile, error) {
		if c.actor.User == nil {
			return Profile{}, domain.ErrUnauthorized
		}
		return profile(*c.actor.User), nil
	})
	add(a, "PATCH", "/me", "Change your profile", func(c *call, in service.ProfileInput) (Profile, error) {
		u, err := c.svc.UpdateProfile(c.Context(), c.actor, in)
		return profile(u), err
	})
	add(a, "GET", "/me/sessions", "Browsers where you are signed in", func(c *call, _ none) (List[Session], error) {
		l, err := c.svc.Sessions(c.Context(), c.actor)
		return each(l, err, func(s db.Session) Session { return Session{s.ID, s.Agent, s.CreatedAt, s.LastSeenAt} })
	}, browser)
	add(a, "DELETE", "/me/sessions/{id}", "Sign out one browser", func(c *call, _ none) (none, error) {
		return none{}, c.svc.EndSession(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "GET", "/me/tokens", "Your access tokens", func(c *call, _ none) (List[service.TokenView], error) {
		return list(c.svc.Tokens(c.Context(), c.actor))
	}, browser)
	add(a, "POST", "/me/tokens", "Issue a token, the secret is shown once", func(c *call, in service.TokenInput) (service.TokenView, error) {
		return c.svc.CreateToken(c.Context(), c.actor, in)
	}, browser, created)
	add(a, "PATCH", "/me/tokens/{id}", "Change what a token may do", func(c *call, in service.TokenInput) (service.TokenView, error) {
		return c.svc.UpdateToken(c.Context(), c.actor, c.id(), in)
	}, browser)
	add(a, "POST", "/me/tokens/{id}/rotate", "Replace the secret of a token", func(c *call, _ none) (service.TokenView, error) {
		return c.svc.RotateToken(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "DELETE", "/me/tokens/{id}", "Revoke a token", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RevokeToken(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "DELETE", "/me/grants/{grant}", "Disconnect an application", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RevokeGrant(c.Context(), c.actor, c.PathValue("grant"))
	}, browser)
	add(a, "PUT", "/me/favorites/{kind}/{ref}", "Star a project or an issue", func(c *call, _ none) (none, error) {
		return none{}, c.svc.Favorite(c.Context(), c.actor, c.PathValue("kind"), c.ref(), true)
	})
	add(a, "DELETE", "/me/favorites/{kind}/{ref}", "Remove a star", func(c *call, _ none) (none, error) {
		return none{}, c.svc.Favorite(c.Context(), c.actor, c.PathValue("kind"), c.ref(), false)
	})
	add(a, "GET", "/notifications", "Your notifications, newest first", func(c *call, _ none) (Notices, error) {
		before, _ := strconv.ParseInt(c.query("cursor"), 10, 64)
		rows, unread, err := c.svc.Notifications(c.Context(), c.actor, before)
		out := Notices{Items: rows, Unread: unread}
		if len(rows) == 50 {
			out.Next = strconv.FormatInt(rows[49].ID, 10)
		}
		return out, err
	}, params("cursor"))
	add(a, "POST", "/notifications/read", "Mark one notification or everything up to one as read", func(c *call, in struct {
		IDs  []int64 `json:"ids,omitempty"`
		UpTo int64   `json:"up_to,omitempty"`
		ID   int64   `json:"id,omitempty"`
	}) (none, error) {
		if in.IDs != nil {
			return none{}, c.svc.ReadVisible(c.Context(), c.actor, in.IDs)
		}
		return none{}, c.svc.ReadNotifications(c.Context(), c.actor, in.UpTo, in.ID)
	})
	add(a, "POST", "/me/push", "Turn on notifications in this browser", func(c *call, in service.PushInput) (none, error) {
		return none{}, c.svc.AddPush(c.Context(), c.actor, in, c.UserAgent())
	}, browser)
	add(a, "DELETE", "/me/push", "Turn off notifications in this browser", func(c *call, in struct {
		Endpoint string `json:"endpoint"`
	}) (none, error) {
		return none{}, c.svc.RemovePush(c.Context(), c.actor, in.Endpoint)
	}, browser)
}

func (a *API) projects() {
	add(a, "GET", "/projects", "Projects you can open", func(c *call, _ none) (List[service.ProjectView], error) {
		if !c.actor.Can(service.ScopeProjectsRead) {
			return List[service.ProjectView]{}, domain.ErrForbidden
		}
		return list(c.svc.Projects(c.Context(), c.actor, c.query("scope"), c.query("q")))
	}, params("scope", "q"))
	add(a, "POST", "/projects", "Create a project", func(c *call, in service.CreateProject) (service.ProjectView, error) {
		return c.svc.CreateProject(c.Context(), c.actor, in)
	}, created)
	add(a, "GET", "/projects/{key}", "One project", func(c *call, _ none) (service.ProjectView, error) {
		return c.svc.ProjectView(c.Context(), c.actor, c.key())
	})
	add(a, "PATCH", "/projects/{key}", "Change project settings", func(c *call, in service.UpdateProject) (service.ProjectView, error) {
		return c.svc.UpdateProject(c.Context(), c.actor, c.key(), in)
	}, versioned)
	add(a, "POST", "/projects/{key}/archive", "Make a project read-only", func(c *call, _ none) (service.ProjectView, error) {
		return c.svc.Archive(c.Context(), c.actor, c.key(), true)
	})
	add(a, "POST", "/projects/{key}/restore", "Return a project from the archive", func(c *call, _ none) (service.ProjectView, error) {
		return c.svc.Archive(c.Context(), c.actor, c.key(), false)
	})
	add(a, "GET", "/projects/{key}/visibility", "What would become public", func(c *call, _ none) (service.VisibilityPreview, error) {
		return c.svc.VisibilityPreview(c.Context(), c.actor, c.key())
	})
	add(a, "POST", "/projects/{key}/visibility", "Open or close a project", func(c *call, in service.SetVisibility) (service.ProjectView, error) {
		return c.svc.SetVisibility(c.Context(), c.actor, c.key(), in)
	})
	add(a, "POST", "/projects/{key}/transfer", "Offer the project to another member", func(c *call, in struct {
		Login string `json:"login"`
	}) (none, error) {
		return none{}, c.svc.Transfer(c.Context(), c.actor, c.key(), in.Login)
	}, browser)
	add(a, "POST", "/projects/{key}/transfer/answer", "Accept or decline ownership", func(c *call, in struct {
		Accept bool `json:"accept"`
	}) (none, error) {
		return none{}, c.svc.AnswerTransfer(c.Context(), c.actor, c.key(), in.Accept)
	}, browser)
	add(a, "GET", "/projects/{key}/members", "People in a project", func(c *call, _ none) (List[Member], error) {
		l, err := c.svc.Members(c.Context(), c.actor, c.key())
		return each(l, err, member)
	})
	type role struct {
		Login string `json:"login,omitempty"`
		Role  string `json:"role"`
	}
	add(a, "POST", "/projects/{key}/members", "Add a person", func(c *call, in role) (none, error) {
		return none{}, c.svc.AddMember(c.Context(), c.actor, c.key(), in.Login, in.Role)
	}, browser)
	add(a, "PATCH", "/projects/{key}/members/{id}", "Change a role", func(c *call, in role) (none, error) {
		return none{}, c.svc.SetMember(c.Context(), c.actor, c.key(), c.id(), in.Role)
	}, browser)
	add(a, "DELETE", "/projects/{key}/members/{id}", "Remove a person or leave", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RemoveMember(c.Context(), c.actor, c.key(), c.id())
	}, browser)
	add(a, "POST", "/projects/{key}/bans", "Block or unblock an outside author", func(c *call, in struct {
		Login   string `json:"login"`
		Reason  string `json:"reason,omitempty"`
		Blocked bool   `json:"blocked"`
	}) (none, error) {
		return none{}, c.svc.Ban(c.Context(), c.actor, c.key(), in.Login, in.Reason, in.Blocked)
	}, browser)
	add(a, "POST", "/projects/{key}/invitations", "Invite a person, the link is shown once", func(c *call, in service.Invite) (service.InviteResult, error) {
		return c.svc.Invite(c.Context(), c.actor, c.key(), in)
	}, browser, created)
	add(a, "DELETE", "/invitations/{id}", "Revoke an invitation", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RevokeInvitation(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "POST", "/invitations/accept", "Open or accept an invitation", func(c *call, in struct {
		Secret  string     `json:"secret,omitempty"`
		ID      *uuid.UUID `json:"id,omitempty"`
		Preview bool       `json:"preview,omitempty"`
	}) (service.InvitationView, error) {
		if in.ID != nil {
			return c.svc.AcceptInvitation(c.Context(), c.actor, *in.ID)
		}
		return c.svc.OpenInvitation(c.Context(), c.actor, in.Secret, !in.Preview)
	}, browser)
	add(a, "GET", "/project-templates", "Templates for new projects", func(*call, none) (List[service.ProjectTemplate], error) {
		return list(service.Templates(), nil)
	})
	add(a, "GET", "/projects/{key}/templates", "Report forms of a project", func(c *call, _ none) (List[service.ReportTemplate], error) {
		return list(c.svc.ReportTemplates(c.Context(), c.actor, c.key()))
	})
	add(a, "PUT", "/projects/{key}/templates/{kind}", "Change a report form", func(c *call, in struct {
		Fields []service.TemplateField `json:"fields"`
	}) (none, error) {
		return none{}, c.svc.SetTemplate(c.Context(), c.actor, c.key(), c.PathValue("kind"), in.Fields)
	})
	add(a, "GET", "/projects/{key}/labels", "Labels", func(c *call, _ none) (List[Label], error) {
		l, err := c.svc.Labels(c.Context(), c.actor, c.key())
		return each(l, err, label)
	})
	type labelInput struct {
		Name string `json:"name"`
		Hue  string `json:"hue,omitempty"`
	}
	add(a, "POST", "/projects/{key}/labels", "Create a label", func(c *call, in labelInput) (Label, error) {
		l, err := c.svc.SaveLabel(c.Context(), c.actor, c.key(), nil, in.Name, in.Hue)
		return label(l), err
	}, created)
	add(a, "PATCH", "/projects/{key}/labels/{id}", "Rename a label", func(c *call, in labelInput) (Label, error) {
		id := c.id()
		l, err := c.svc.SaveLabel(c.Context(), c.actor, c.key(), &id, in.Name, in.Hue)
		return label(l), err
	})
	add(a, "DELETE", "/projects/{key}/labels/{id}", "Delete a label", func(c *call, _ none) (none, error) {
		return none{}, c.svc.DeleteLabel(c.Context(), c.actor, c.key(), c.id())
	})
	add(a, "GET", "/projects/{key}/statuses", "Board columns", func(c *call, _ none) (List[Status], error) {
		l, err := c.svc.Statuses(c.Context(), c.actor, c.key())
		return each(l, err, status)
	})
	add(a, "POST", "/projects/{key}/statuses", "Add a column", func(c *call, in service.StatusInput) (Status, error) {
		s, err := c.svc.CreateStatus(c.Context(), c.actor, c.key(), in)
		return status(s), err
	}, created)
	add(a, "PATCH", "/projects/{key}/statuses/{id}", "Change a column", func(c *call, in service.StatusInput) (Status, error) {
		s, err := c.svc.UpdateStatus(c.Context(), c.actor, c.key(), c.id(), in)
		return status(s), err
	}, versioned)
	add(a, "DELETE", "/projects/{key}/statuses/{id}", "Delete a column and move its cards", func(c *call, in struct {
		MoveTo *uuid.UUID `json:"move_to,omitempty"`
	}) (none, error) {
		return none{}, c.svc.DeleteStatus(c.Context(), c.actor, c.key(), c.id(), in.MoveTo)
	})
}

func (a *API) issues() {
	add(a, "GET", "/issues", "Find issues", func(c *call, _ none) (service.Page, error) {
		return c.svc.Issues(c.Context(), c.actor, filter(c))
	}, filters)
	add(a, "POST", "/projects/{key}/issues", "Create a work issue", func(c *call, in service.CreateIssue) (service.IssueRef, error) {
		return c.svc.CreateIssue(c.Context(), c.actor, c.key(), in)
	}, created)
	add(a, "GET", "/issues/{ref}", "One issue", func(c *call, _ none) (service.Detail, error) {
		return c.svc.Issue(c.Context(), c.actor, c.ref())
	})
	add(a, "PATCH", "/issues/{ref}", "Change ordinary fields", func(c *call, in service.UpdateIssue) (service.IssueRef, error) {
		return c.svc.UpdateIssue(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "PUT", "/issues/{ref}/priority", "Set the priority and its reason", func(c *call, in service.SetPriority) (service.IssueRef, error) {
		return c.svc.SetPriority(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/issues/{ref}/delete", "Delete an issue after confirming its key", func(c *call, in service.DeleteIssue) (none, error) {
		return none{}, c.svc.DeleteIssue(c.Context(), c.actor, c.ref(), in)
	}, versioned, browser)
	add(a, "PUT", "/issues/{ref}/actual", "Record total active work in minutes", func(c *call, in service.SetActual) (service.IssueRef, error) {
		return c.svc.SetActual(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "PUT", "/issues/{ref}/estimate", "Set the estimate and its reason", func(c *call, in service.SetEstimate) (service.IssueRef, error) {
		return c.svc.SetEstimate(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/issues/{ref}/move", "Move, close, reopen or reorder", func(c *call, in service.Move) (service.Moved, error) {
		return c.svc.Move(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/issues/{ref}/claim", "Take an issue", func(c *call, in service.Claim) (service.IssueRef, error) {
		return c.svc.Claim(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/projects/{key}/issues/claim-next", "Take the next free issue", func(c *call, in service.ClaimNext) (service.Claimed, error) {
		in.Project = c.key()
		return c.svc.ClaimNext(c.Context(), c.actor, in)
	})
	add(a, "POST", "/issues/batch", "Change up to 100 issues or none", func(c *call, in service.BatchChange) (service.BatchResult, error) {
		return c.svc.Batch(c.Context(), c.actor, in)
	})
	add(a, "GET", "/issues/{ref}/comments", "Discussion", func(c *call, _ none) (List[service.CommentView], error) {
		after, _ := time.Parse(time.RFC3339Nano, c.query("cursor"))
		l, err := list(c.svc.Comments(c.Context(), c.actor, c.ref(), after, c.number("limit")))
		if n := len(l.Items); n > 0 && (n == 200 || n == c.number("limit")) {
			l.Next = l.Items[n-1].CreatedAt.Format(time.RFC3339Nano)
		}
		return l, err
	}, params("cursor", "limit"))
	add(a, "POST", "/issues/{ref}/comments", "Add a comment", func(c *call, in service.AddComment) (service.CommentRef, error) {
		return c.svc.AddComment(c.Context(), c.actor, c.ref(), in)
	}, created)
	add(a, "PATCH", "/comments/{id}", "Edit your comment", func(c *call, in struct {
		Version int64  `json:"version"`
		Body    string `json:"body"`
	}) (service.CommentRef, error) {
		return c.svc.EditComment(c.Context(), c.actor, c.id(), in.Version, in.Body)
	}, versioned)
	add(a, "GET", "/issues/{ref}/activity", "History of an issue", func(c *call, _ none) (List[service.ActivityView], error) {
		before, _ := strconv.ParseInt(c.query("cursor"), 10, 64)
		l, err := list(c.svc.Activity(c.Context(), c.actor, c.ref(), before, c.number("limit")))
		if n := len(l.Items); n > 0 && n == max(c.number("limit"), 30) {
			l.Next = strconv.FormatInt(l.Items[n-1].ID, 10)
		}
		return l, err
	}, params("cursor", "limit"))
	add(a, "PUT", "/issues/{ref}/subscription", "Follow", func(c *call, _ none) (none, error) {
		return none{}, c.svc.Follow(c.Context(), c.actor, c.ref(), true)
	})
	add(a, "DELETE", "/issues/{ref}/subscription", "Stop following", func(c *call, _ none) (none, error) {
		return none{}, c.svc.Follow(c.Context(), c.actor, c.ref(), false)
	})
	add(a, "GET", "/issues/{ref}/checklist", "Checklist", func(c *call, _ none) (List[service.ChecklistView], error) {
		d, err := c.svc.Issue(c.Context(), c.actor, c.ref())
		return list(d.Checklist, err)
	})
	add(a, "POST", "/issues/{ref}/checklist", "Add checklist items", func(c *call, in struct {
		Items []string `json:"items"`
	}) (List[service.ItemRef], error) {
		return list(c.svc.AddChecklist(c.Context(), c.actor, c.ref(), in.Items))
	}, created)
	add(a, "PATCH", "/checklist/{id}", "Check, rename or restore an item", func(c *call, in service.UpdateItem) (service.ItemRef, error) {
		return c.svc.UpdateItem(c.Context(), c.actor, c.id(), in)
	})
	add(a, "DELETE", "/checklist/{id}", "Remove an item", func(c *call, _ none) (none, error) {
		gone := true
		_, err := c.svc.UpdateItem(c.Context(), c.actor, c.id(), service.UpdateItem{Deleted: &gone})
		return none{}, err
	})
	add(a, "POST", "/checklist/{id}/move", "Reorder an item", func(c *call, in struct {
		After *uuid.UUID `json:"after,omitempty"`
	}) (service.ItemRef, error) {
		return c.svc.UpdateItem(c.Context(), c.actor, c.id(), service.UpdateItem{After: in.After, First: in.After == nil})
	})
	add(a, "POST", "/checklist/{id}/issue", "Turn an item into a child issue", func(c *call, _ none) (service.IssueRef, error) {
		return c.svc.ItemToIssue(c.Context(), c.actor, c.id())
	}, created)
	add(a, "GET", "/issues/{ref}/links", "Relations and mentions", func(c *call, _ none) (List[service.LinkView], error) {
		d, err := c.svc.Issue(c.Context(), c.actor, c.ref())
		return list(append(d.Links, d.Backlinks...), err)
	})
	add(a, "POST", "/issues/{ref}/links", "Relate two issues", func(c *call, in service.LinkInput) (service.LinkRef, error) {
		return c.svc.AddLink(c.Context(), c.actor, c.ref(), in)
	}, created)
	add(a, "DELETE", "/links/{id}", "Remove a relation", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RemoveLink(c.Context(), c.actor, c.id())
	})
	add(a, "GET", "/issues/{ref}/commits", "Commits you may see", func(c *call, _ none) (List[service.CommitView], error) {
		d, err := c.svc.Issue(c.Context(), c.actor, c.ref())
		return list(d.Commits, err)
	})
	add(a, "DELETE", "/issues/{ref}/locks/{field}", "Let Codex change a field again", func(c *call, _ none) (none, error) {
		return none{}, c.svc.UnlockField(c.Context(), c.actor, c.ref(), c.PathValue("field"))
	})
	add(a, "GET", "/resolve", "Open an issue by key, number or link", func(c *call, _ none) (service.Resolution, error) {
		return c.svc.Resolve(c.Context(), c.actor, c.query("q"), c.query("project"))
	}, params("q", "project"))
	add(a, "POST", "/resolve/batch", "Resolve up to 50 references", func(c *call, in struct {
		Items   []string `json:"items"`
		Project string   `json:"project,omitempty"`
	}) (List[service.Resolution], error) {
		var out []service.Resolution
		for _, q := range in.Items[:min(len(in.Items), 50)] {
			r, err := c.svc.Resolve(c.Context(), c.actor, q, in.Project)
			if err != nil {
				return List[service.Resolution]{}, err
			}
			out = append(out, r)
		}
		return list(out, nil)
	})
	add(a, "GET", "/search", "Search everything you may read", func(c *call, _ none) (service.SearchResult, error) {
		if !c.actor.Can(service.ScopeIssuesRead) {
			return service.SearchResult{}, domain.ErrForbidden
		}
		return c.svc.Search(c.Context(), c.actor, c.query("q"), c.query("project"), c.query("archived") == "1")
	}, params("q", "project", "archived"))
	add(a, "GET", "/projects/{key}/similar", "Issues that look like a text", func(c *call, _ none) (List[service.Similar], error) {
		return list(c.svc.SimilarIssues(c.Context(), c.actor, c.key(), c.query("q")))
	}, params("q"))
	add(a, "DELETE", "/files/{id}", "Delete a file", func(c *call, _ none) (none, error) {
		return none{}, c.svc.DeleteFile(c.Context(), c.actor, c.id())
	})
}

func (a *API) boards() {
	add(a, "GET", "/projects/{key}/board", "Project board, 20 cards per column", func(c *call, _ none) (service.Board, error) {
		b, _, err := c.svc.ProjectBoard(c.Context(), c.actor, c.key(), filter(c), c.query("all_done") == "1")
		return b, err
	}, filters)
	add(a, "GET", "/projects/{key}/board/{status}", "Next cards of one column", func(c *call, _ none) (service.Column, error) {
		col, _, err := c.svc.ProjectColumn(c.Context(), c.actor, c.key(), c.uuid("status"), filter(c), c.query("all_done") == "1")
		return col, err
	}, filters)
	mode := func(c *call) string {
		if m := c.query("mode"); m != "" {
			return m
		}
		return "plan"
	}
	add(a, "GET", "/me/board", "Your board over all projects", func(c *call, _ none) (service.Board, error) {
		return c.svc.PersonalBoard(c.Context(), c.actor, mode(c), filter(c), c.query("all_done") == "1")
	}, params("mode", "all_done"))
	add(a, "GET", "/me/board/{group}", "Next cards of one group", func(c *call, _ none) (service.Column, error) {
		return c.svc.PersonalColumn(c.Context(), c.actor, mode(c), c.PathValue("group"), filter(c), c.query("all_done") == "1")
	}, params("mode", "cursor"))
	add(a, "PUT", "/me/board/projects", "Choose projects of the common board", func(c *call, in struct {
		Projects []string `json:"projects"`
	}) (none, error) {
		return none{}, c.svc.SetBoardProjects(c.Context(), c.actor, in.Projects)
	})
	add(a, "GET", "/me/tasks", "Your open work in your order", func(c *call, _ none) (service.Page, error) {
		return c.svc.MyTasks(c.Context(), c.actor, filter(c))
	}, params("cursor", "limit"))
	add(a, "PUT", "/me/plan/{ref}", "Pin an issue to your plan", func(c *call, _ none) (none, error) {
		return none{}, c.svc.SetPlanItem(c.Context(), c.actor, c.ref(), true)
	})
	add(a, "DELETE", "/me/plan/{ref}", "Unpin an issue", func(c *call, _ none) (none, error) {
		return none{}, c.svc.SetPlanItem(c.Context(), c.actor, c.ref(), false)
	})
	add(a, "POST", "/me/plan/{ref}/reorder", "Change only your own order", func(c *call, in service.Position) (service.PlanResult, error) {
		return c.svc.ReorderPlan(c.Context(), c.actor, c.ref(), in)
	})
}

func (a *API) ideas() {
	add(a, "GET", "/ideas", "Your private ideas", func(c *call, _ none) (List[service.IdeaView], error) {
		return list(c.svc.Ideas(c.Context(), c.actor, service.IdeaFilter{Search: c.query("q"), State: c.query("state"), Tag: c.query("tag"), Project: c.query("project"), Collection: c.query("collection"), Sort: c.query("sort"), Deleted: c.query("deleted") == "1", Limit: c.number("limit")}))
	}, params("q", "state", "tag", "project", "collection", "sort", "deleted", "limit"))
	add(a, "POST", "/ideas", "Write down an idea", func(c *call, in service.IdeaInput) (service.IdeaView, error) {
		return c.svc.CreateIdea(c.Context(), c.actor, in)
	}, created)
	add(a, "GET", "/ideas/{id}", "One idea", func(c *call, _ none) (service.IdeaView, error) {
		return c.svc.Idea(c.Context(), c.actor, c.id())
	})
	add(a, "PATCH", "/ideas/{id}", "Change an idea", func(c *call, in service.IdeaInput) (service.IdeaView, error) {
		return c.svc.UpdateIdea(c.Context(), c.actor, c.id(), in)
	}, versioned)
	add(a, "DELETE", "/ideas/{id}", "Move an idea to the bin for 30 days", func(c *call, _ none) (none, error) {
		_, err := c.svc.DeleteIdea(c.Context(), c.actor, c.id(), true)
		return none{}, err
	})
	add(a, "POST", "/ideas/{id}/restore", "Return an idea from the bin", func(c *call, _ none) (service.IdeaView, error) {
		return c.svc.DeleteIdea(c.Context(), c.actor, c.id(), false)
	})
	add(a, "POST", "/ideas/{id}/merge", "Join other ideas into this one", func(c *call, in struct {
		Sources []uuid.UUID `json:"sources"`
	}) (service.IdeaView, error) {
		return c.svc.MergeIdeas(c.Context(), c.actor, c.id(), in.Sources)
	})
	add(a, "POST", "/ideas/{id}/preview", "What a conversion would publish", func(c *call, in service.ConvertIdea) (service.ConversionPreview, error) {
		return c.svc.PreviewConversion(c.Context(), c.actor, c.id(), in)
	})
	add(a, "POST", "/ideas/{id}/convert", "Turn an idea into an issue, a project or a plan", func(c *call, in service.ConvertIdea) (service.Conversion, error) {
		return c.svc.ConvertIdea(c.Context(), c.actor, c.id(), in)
	}, created)
}

func (a *API) planning() {
	add(a, "GET", "/issues/{ref}/tree", "Epic with stories, issues and progress", func(c *call, _ none) (service.Tree, error) {
		return c.svc.Tree(c.Context(), c.actor, c.ref())
	})
	add(a, "GET", "/issues/{ref}/progress", "Progress and remaining estimate", func(c *call, _ none) (service.Progress, error) {
		t, err := c.svc.Tree(c.Context(), c.actor, c.ref())
		return t.Progress, err
	})
	add(a, "PUT", "/issues/{ref}/parent", "Move an issue in the tree", func(c *call, in service.SetParent) (service.IssueRef, error) {
		return c.svc.SetParent(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "PUT", "/issues/{ref}/epic", "Goal, scope and period of an epic", func(c *call, in service.EpicInput) (none, error) {
		return none{}, c.svc.SaveEpic(c.Context(), c.actor, c.ref(), in)
	})
	add(a, "GET", "/issues/{ref}/criteria", "Acceptance criteria", func(c *call, _ none) (List[service.CriterionRef], error) {
		d, err := c.svc.Issue(c.Context(), c.actor, c.ref())
		return list(d.Criteria, err)
	})
	add(a, "POST", "/issues/{ref}/criteria", "Add a criterion", func(c *call, in struct {
		Text string `json:"text"`
	}) (service.CriterionRef, error) {
		return c.svc.AddCriterion(c.Context(), c.actor, c.ref(), in.Text)
	}, created)
	add(a, "PATCH", "/criteria/{id}", "Change or check a criterion", func(c *call, in service.CriterionInput) (service.CriterionRef, error) {
		return c.svc.UpdateCriterion(c.Context(), c.actor, c.id(), in)
	}, versioned)
	type treeInput struct {
		Items []service.TreeNode `json:"items"`
	}
	add(a, "POST", "/issues/{ref}/decomposition/preview", "Ask Codex for a plan", func(c *call, in struct {
		Hint string `json:"hint,omitempty"`
	}) (service.PlanJob, error) {
		return c.svc.RequestPlan(c.Context(), c.actor, c.ref(), in.Hint)
	})
	add(a, "GET", "/issues/{ref}/decomposition", "The plan Codex prepared", func(c *call, _ none) (service.PlanJob, error) {
		return c.svc.Plan(c.Context(), c.actor, c.ref())
	})
	add(a, "POST", "/issues/{ref}/decomposition/apply", "Create the whole plan or nothing", func(c *call, in treeInput) (List[service.IssueRef], error) {
		return list(c.svc.ApplyDecomposition(c.Context(), c.actor, c.ref(), in.Items))
	}, created)
	add(a, "GET", "/projects/{key}/releases", "Releases", func(c *call, _ none) (List[Release], error) {
		l, err := c.svc.Releases(c.Context(), c.actor, c.key())
		return each(l, err, func(r service.ReleaseView) Release {
			v := release(r.Release)
			v.Total, v.Done = r.Total, r.Done
			return v
		})
	})
	add(a, "POST", "/projects/{key}/releases", "Plan a release", func(c *call, in service.ReleaseInput) (Release, error) {
		r, err := c.svc.CreateRelease(c.Context(), c.actor, c.key(), in)
		return release(r), err
	}, created)
	add(a, "GET", "/releases/{id}", "One release with its issues", func(c *call, _ none) (ReleaseDetail, error) {
		r, _, err := c.svc.Release(c.Context(), c.actor, c.id())
		v := ReleaseDetail{Release: release(r.Release), Blockers: r.Open, Issues: r.Cards, Draft: r.Draft}
		v.Total, v.Done = r.Total, r.Done
		return v, err
	})
	add(a, "PATCH", "/releases/{id}", "Change a release", func(c *call, in service.ReleaseInput) (Release, error) {
		r, err := c.svc.UpdateRelease(c.Context(), c.actor, c.id(), in)
		return release(r), err
	}, versioned)
	add(a, "POST", "/releases/{id}/publish", "Publish a release and fix its contents", func(c *call, in service.PublishRelease) (Release, error) {
		r, err := c.svc.PublishRelease(c.Context(), c.actor, c.id(), in)
		return release(r), err
	}, versioned)
	add(a, "GET", "/projects/{key}/roadmap", "Work grouped by release", func(c *call, _ none) (service.Roadmap, error) {
		return c.svc.Roadmap(c.Context(), c.actor, c.key())
	})
	add(a, "GET", "/views", "Saved filters", func(c *call, _ none) (List[service.SavedView], error) {
		return list(c.svc.Views(c.Context(), c.actor))
	})
	add(a, "POST", "/views", "Save a filter for yourself or a project", func(c *call, in struct {
		Name    string `json:"name"`
		Project string `json:"project,omitempty"`
		Query   string `json:"query"`
	}) (service.SavedView, error) {
		return c.svc.SaveView(c.Context(), c.actor, in.Name, in.Project, in.Query)
	}, created)
	add(a, "DELETE", "/views/{id}", "Delete a saved filter", func(c *call, _ none) (none, error) {
		return none{}, c.svc.DeleteView(c.Context(), c.actor, c.id())
	})
}

func (a *API) triage() {
	add(a, "POST", "/projects/{key}/reports", "Send a report, one line is enough", func(c *call, in service.SubmitReport) (service.Receipt, error) {
		return c.svc.SubmitReport(c.Context(), c.actor, c.key(), in)
	}, created)
	add(a, "GET", "/triage", "Reports that wait for a decision", func(c *call, _ none) (Triage, error) {
		f := filter(c)
		f.Projects = nil
		q, err := c.svc.Triage(c.Context(), c.actor, c.query("project"), f)
		out := Triage{Items: q.Items, Next: q.Next, Held: []Held{}, Complaints: []ComplaintItem{}}
		for _, h := range q.Held {
			out.Held = append(out.Held, Held{h.ID, h.Key, h.Login, h.Text, h.Reason, h.CreatedAt})
		}
		for _, x := range q.Complaints {
			out.Complaints = append(out.Complaints, ComplaintItem{x.ID, domain.Ref{Project: x.Key, Number: x.Number}.String(), x.Title, x.CommentID, x.Login, x.Reason, x.CreatedAt})
		}
		return out, err
	}, filters)
	add(a, "POST", "/issues/{ref}/triage", "Accept, ask, decline, mark as duplicate, hide", func(c *call, in service.TriageInput) (service.IssueRef, error) {
		return c.svc.TriageIssue(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/moderation/reports", "Complain about content", func(c *call, in service.Complaint) (none, error) {
		return none{}, c.svc.Complain(c.Context(), c.actor, in)
	})
	add(a, "POST", "/moderation/actions", "Decide on a held report or hide a comment", func(c *call, in struct {
		Held    *uuid.UUID `json:"held_id,omitempty"`
		Comment *uuid.UUID `json:"comment_id,omitempty"`
		Action  string     `json:"action" jsonschema:"approve, reject, block, hide or restore"`
		Reason  string     `json:"reason,omitempty"`
	}) (service.Receipt, error) {
		switch {
		case in.Held != nil && domain.In([]string{"approve", "reject", "block"}, in.Action):
			return c.svc.DecideHeld(c.Context(), c.actor, *in.Held, in.Action == "approve", in.Action == "block")
		case in.Comment != nil && domain.In([]string{"hide", "restore"}, in.Action):
			return service.Receipt{}, c.svc.HideComment(c.Context(), c.actor, *in.Comment, in.Action == "hide", in.Reason)
		}
		return service.Receipt{}, domain.Invalid("action", "Unknown action")
	})
	add(a, "GET", "/issues/{ref}/analysis", "What Codex prepared", func(c *call, _ none) (service.AnalysisView, error) {
		return c.svc.Analysis(c.Context(), c.actor, c.ref())
	})
	add(a, "POST", "/issues/{ref}/analysis/feedback", "Answer Codex questions and request a revision", func(c *call, in service.ReviseIssue) (service.IssueRef, error) {
		return c.svc.ReviseAnalysis(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/issues/{ref}/analysis/rerun", "Ask Codex again", func(c *call, _ none) (service.IssueRef, error) {
		return c.svc.RerunAnalysis(c.Context(), c.actor, c.ref())
	})
	add(a, "POST", "/issues/{ref}/analysis/apply", "Use offered values", func(c *call, in service.ApplyAnalysis) (service.IssueRef, error) {
		return c.svc.ApplyAnalysis(c.Context(), c.actor, c.ref(), in)
	}, versioned)
	add(a, "POST", "/issues/{ref}/analysis/revert", "Return the value Codex replaced", func(c *call, in struct {
		Version int64  `json:"version"`
		Field   string `json:"field"`
	}) (service.IssueRef, error) {
		return c.svc.RevertField(c.Context(), c.actor, c.ref(), in.Field, in.Version)
	}, versioned)
	add(a, "POST", "/issues/{ref}/analysis/dismiss", "Reject an offered relation", func(c *call, in struct {
		Target   string `json:"target"`
		Relation string `json:"relation"`
	}) (none, error) {
		return none{}, c.svc.DismissLink(c.Context(), c.actor, c.ref(), in.Target, in.Relation)
	})
}

func (a *API) memory() {
	add(a, "GET", "/projects/{key}/memory", "Decisions, constraints, conventions and facts; a query orders them as the agent sees them", func(c *call, _ none) (List[service.Memory], error) {
		n := c.number("limit")
		return list(c.svc.Memories(c.Context(), c.actor, c.key(), service.MemoryFilter{Search: c.query("q"), Kind: c.query("kind"), State: c.query("state"), Limit: n}))
	}, params("q", "kind", "state", "limit"))
	add(a, "POST", "/projects/{key}/memory", "Write down a decision", func(c *call, in service.Remember) (service.Memory, error) {
		return c.svc.Remember(c.Context(), c.actor, c.key(), in)
	}, created)
	add(a, "POST", "/projects/{key}/memory/learn", "Let the agent read new texts, or the whole history", func(c *call, in struct {
		All bool `json:"all,omitempty"`
	}) (none, error) {
		return none{}, c.svc.LearnAgain(c.Context(), c.actor, c.key(), in.All)
	})
	add(a, "GET", "/memory/{id}", "One entry with its history and the issues it shaped", func(c *call, _ none) (service.MemoryDetail, error) {
		m, _, err := c.svc.Memory(c.Context(), c.actor, c.id())
		return m, err
	})
	add(a, "PATCH", "/memory/{id}", "Edit, approve, forget, pin or bring back", func(c *call, in service.ReviseMemory) (service.Memory, error) {
		return c.svc.ReviseMemory(c.Context(), c.actor, c.id(), in)
	}, versioned)
	add(a, "POST", "/memory/{id}/revert", "Take back the last change", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RevertMemory(c.Context(), c.actor, c.id())
	})
	add(a, "DELETE", "/memory/{id}", "Erase an entry with its history", func(c *call, _ none) (none, error) {
		return none{}, c.svc.EraseMemory(c.Context(), c.actor, c.id())
	})
	add(a, "GET", "/issues/{ref}/memory", "Decisions behind an issue and those that match it", func(c *call, _ none) (service.IssueMemory, error) {
		return c.svc.IssueMemory(c.Context(), c.actor, c.ref())
	})
	add(a, "GET", "/issues/{ref}/runs", "What the agent did for an issue, step by step", func(c *call, _ none) (List[service.RunView], error) {
		return list(c.svc.IssueRuns(c.Context(), c.actor, c.ref(), 20))
	})
	add(a, "GET", "/issues/{ref}/brief", "The whole issue as one text for a coding agent", func(c *call, _ none) (Brief, error) {
		text, err := c.svc.Brief(c.Context(), c.actor, c.ref())
		return Brief{text}, err
	})
}

// Brief is Markdown made for a coding agent.
type Brief struct {
	Markdown string `json:"markdown"`
}

func (a *API) integrations() {
	add(a, "GET", "/projects/{key}/analysis-policy", "What Codex may read and change", func(c *call, _ none) (service.PolicyView, error) {
		return c.svc.Policy(c.Context(), c.actor, c.key())
	})
	add(a, "PUT", "/projects/{key}/analysis-policy", "Change the Codex policy", func(c *call, in service.Policy) (service.Policy, error) {
		return c.svc.SetPolicy(c.Context(), c.actor, c.key(), in)
	}, versioned, browser)
	add(a, "GET", "/projects/{key}/repositories", "Connected repositories you may see", func(c *call, _ none) (List[service.RepositoryView], error) {
		return list(c.svc.Repositories(c.Context(), c.actor, c.key()))
	})
	add(a, "POST", "/projects/{key}/repositories", "Connect a repository on Gitea or GitHub", func(c *call, in service.RepositoryInput) (service.RepositoryView, error) {
		return c.svc.ConnectRepository(c.Context(), c.actor, c.key(), in)
	}, created, browser)
	add(a, "PATCH", "/repositories/{id}", "Change branch, audience or the main repository", func(c *call, in service.RepositoryInput) (service.RepositoryView, error) {
		return c.svc.UpdateRepository(c.Context(), c.actor, c.id(), in)
	}, browser)
	add(a, "DELETE", "/repositories/{id}", "Disconnect a repository", func(c *call, _ none) (none, error) {
		return none{}, c.svc.RemoveRepository(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "POST", "/repositories/{id}/webhook", "New webhook secret, shown once", func(c *call, _ none) (service.RepositoryView, error) {
		return c.svc.RotateHook(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "GET", "/projects/{key}/git", "Recent commits, pull requests and releases", func(c *call, _ none) (List[service.GitEventView], error) {
		return list(c.svc.GitFeed(c.Context(), c.actor, c.key()))
	})
	add(a, "PUT", "/projects/{key}/pull-rules", "Move issues when pull requests open or merge", func(c *call, in service.PullRules) (none, error) {
		return none{}, c.svc.SetPullRules(c.Context(), c.actor, c.key(), in)
	}, browser)
	add(a, "GET", "/projects/{key}/mail", "Mail address of a project", func(c *call, _ none) (service.MailRoute, error) {
		return c.svc.MailRoute(c.Context(), c.actor, c.key())
	}, browser)
	add(a, "PUT", "/projects/{key}/mail", "Change mail settings", func(c *call, in service.MailRoute) (service.MailRoute, error) {
		return c.svc.SetMailRoute(c.Context(), c.actor, c.key(), in)
	}, browser)
	add(a, "POST", "/mail/drafts/{id}", "Publish or drop a letter that waits for you", func(c *call, in struct {
		Publish bool `json:"publish"`
	}) (none, error) {
		return none{}, c.svc.DecideDraft(c.Context(), c.actor, c.id(), in.Publish)
	}, browser)
	add(a, "POST", "/confirmations/{id}", "Confirm a change prepared by an agent", func(c *call, _ none) (none, error) {
		return none{}, c.svc.Confirm(c.Context(), c.actor, c.id())
	}, browser)
}

func (a *API) administration() {
	add(a, "GET", "/admin/codex", "Codex connection and load", func(c *call, _ none) (codex.Overview, error) {
		return a.codex.Overview(c.Context(), c.actor)
	}, browser)
	add(a, "PATCH", "/admin/codex", "Pause, resume, choose the model and limits", func(c *call, in codex.Change) (service.CodexSettings, error) {
		return a.codex.Change(c.Context(), c.actor, in)
	}, browser)
	add(a, "POST", "/admin/codex/login", "Start the sign-in by code", func(c *call, _ none) (codex.Login, error) {
		return a.codex.StartLogin(c.Context(), c.actor)
	}, browser)
	add(a, "GET", "/admin/codex/login/{login}", "State of your sign-in attempt", func(c *call, _ none) (codex.Login, error) {
		return a.codex.LoginState(c.Context(), c.actor, c.PathValue("login"))
	}, browser)
	add(a, "DELETE", "/admin/codex/login/{login}", "Cancel your sign-in attempt", func(c *call, _ none) (none, error) {
		return none{}, a.codex.CancelLogin(c.Context(), c.actor, c.PathValue("login"))
	}, browser)
	add(a, "POST", "/admin/codex/key", "Connect with an API key", func(c *call, in struct {
		Key string `json:"key"`
	}) (none, error) {
		return none{}, a.codex.Key(c.Context(), c.actor, in.Key)
	}, browser)
	add(a, "POST", "/admin/codex/test", "Run a short made-up task", func(c *call, _ none) (codex.TestResult, error) {
		return a.codex.Test(c.Context(), c.actor)
	}, browser)
	add(a, "POST", "/admin/codex/logout", "Disconnect Codex", func(c *call, _ none) (none, error) {
		return none{}, a.codex.Logout(c.Context(), c.actor)
	}, browser)
	add(a, "PATCH", "/admin/users/{id}", "Rights of an account", func(c *call, in service.UserFlags) (none, error) {
		_, err := c.svc.SetFlags(c.Context(), c.actor, c.id(), in)
		return none{}, err
	}, browser)
	add(a, "POST", "/admin/jobs/{job}/retry", "Run a failed job again", func(c *call, _ none) (none, error) {
		id, _ := strconv.ParseInt(c.PathValue("job"), 10, 64)
		return none{}, c.svc.RetryJob(c.Context(), c.actor, id)
	}, browser)
	add(a, "POST", "/chat", "Tell Codex what to create or change", func(c *call, in service.ChatInput) (service.ChatSent, error) {
		return c.svc.Say(c.Context(), c.actor, in)
	}, browser, created)
	add(a, "GET", "/chat/messages/{id}", "One answer", func(c *call, _ none) (service.ChatMessage, error) {
		return c.svc.Message(c.Context(), c.actor, c.id())
	}, browser)
	add(a, "POST", "/chat/messages/{id}/actions/{index}", "Apply, skip or undo one action", func(c *call, in struct {
		Decision string `json:"decision" jsonschema:"apply, skip or undo"`
	}) (service.ChatMessage, error) {
		n, err := strconv.Atoi(c.PathValue("index"))
		if err != nil {
			return service.ChatMessage{}, domain.ErrNotFound
		}
		return c.svc.ChatDecision(c.Context(), c.actor, c.id(), n, in.Decision)
	}, browser)
	add(a, "DELETE", "/chat/{id}", "Delete a chat, its issues stay", func(c *call, _ none) (none, error) {
		return none{}, c.svc.DeleteThread(c.Context(), c.actor, c.id())
	}, browser)
}

func (a *API) streams() {
	a.mux.HandleFunc("POST /api/v1/files", a.upload)
	a.mux.HandleFunc("GET /api/v1/files/{id}", func(w http.ResponseWriter, r *http.Request) { a.Download(w, r) })
	a.mux.HandleFunc("GET /api/v1/events", a.events)
	a.mux.HandleFunc("GET /api/v1/events/ws", a.events)
	a.mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(a.OpenAPI())
	})
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	if err := a.hub.Serve(w, r, actorOf(r)); err != nil {
		a.fail(w, r, err)
	}
}

func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	actor := actorOf(r)
	if actor.User == nil {
		a.fail(w, r, domain.ErrUnauthorized)
		return
	}
	if !actor.Can(service.ScopeIssuesWrite) && !actor.Can(service.ScopeReportsWrite) && !actor.Can(service.ScopeCommentsWrite) && !actor.Can(service.ScopeIdeasWrite) {
		a.fail(w, r, domain.ErrForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxFile+1<<20)
	m, err := r.MultipartReader()
	if err != nil {
		a.fail(w, r, &domain.Error{Code: "bad_request", Status: 400, Message: "Send the file as multipart/form-data"})
		return
	}
	for {
		part, err := m.NextPart()
		if err != nil {
			a.fail(w, r, domain.Invalid("file", "Choose a file"))
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		f, err := a.store.Save(r.Context(), part.FileName(), part)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		v, err := a.svc.SaveUpload(r.Context(), actor, f)
		if err != nil {
			_ = a.store.Delete(f.Key)
			if f.PreviewKey != nil {
				_ = a.store.Delete(*f.PreviewKey)
			}
			a.fail(w, r, err)
			return
		}
		a.write(w, http.StatusCreated, v)
		return
	}
}

// Download checks the parent object on every request and never lets a browser run a file.
func (a *API) Download(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, domain.ErrNotFound)
		return
	}
	f, err := a.svc.File(r.Context(), actorOf(r), id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	key, mime, inline := f.StorageKey, f.Mime, false
	if r.URL.Query().Get("preview") == "1" && f.PreviewKey != nil {
		key, mime, inline = *f.PreviewKey, "image/jpeg", true
	}
	body, err := a.store.Read(key)
	if err != nil {
		a.log.Error("stored file is missing", "file", f.ID)
		a.fail(w, r, domain.ErrUnavailable.WithMessage("The file storage is not available"))
		return
	}
	defer body.Close()
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cache-Control", "private, no-store")
	if !inline {
		h.Set("Content-Disposition", disposition(f.Name))
	}
	http.ServeContent(w, r, "", f.CreatedAt, body)
}

func disposition(name string) string {
	return "attachment; filename*=UTF-8''" + strings.ReplaceAll(urlEscape(name), "+", "%20")
}
