package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/service"
)

type (
	ctx   = context.Context
	svc   = *service.Service
	actor = *service.Actor
)

type issueIn struct {
	Issue string `json:"issue" jsonschema:"key like AEGO-123"`
}

type projectIn struct {
	Project string `json:"project" jsonschema:"project key"`
}

func (p projectIn) key() string { return strings.ToUpper(p.Project) }

type ideaIn struct {
	ID uuid.UUID `json:"id"`
}

type brief struct {
	Key      string           `json:"key"`
	Title    string           `json:"title"`
	Type     string           `json:"type"`
	Priority string           `json:"priority"`
	Severity *string          `json:"severity"`
	Intake   string           `json:"intake_state"`
	Status   string           `json:"status"`
	Group    string           `json:"group"`
	Assignee string           `json:"assignee"`
	Author   string           `json:"author"`
	DueOn    string           `json:"due_on"`
	Estimate *domain.Estimate `json:"estimate"`
	Blockers []string         `json:"blocked_by"`
	Parent   string           `json:"parent"`
	Version  int64            `json:"version"`
	URL      string           `json:"url"`
}

type briefs struct {
	Items []brief `json:"items"`
	Next  string  `json:"next_cursor"`
}

func shorten(s svc, list []service.Card, next string) briefs {
	out := briefs{Items: []brief{}, Next: next}
	for _, c := range list {
		out.Items = append(out.Items, brief{c.Key(), c.Title, c.Type, c.Priority, c.Severity, c.Intake, c.Status, c.Group, c.Assignee, c.Author, c.Due, c.Estimate, c.Blockers, c.ParentKey(), c.Version, s.BaseURL() + "/i/" + c.Key()})
	}
	return out
}

type paging struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"20 by default, 50 at most"`
	Cursor string `json:"cursor,omitempty"`
}

func (p paging) apply(f *service.Filter) {
	if f.Limit = p.Limit; f.Limit <= 0 {
		f.Limit = 20
	}
	f.Limit, f.Cursor = min(f.Limit, 50), p.Cursor
}

type done struct {
	OK bool `json:"ok"`
}

func scopes(s ...string) []string { return s }

func registry() []tool {
	return slices.Concat(reading(), memory(), changing(), personal(), planning())
}

func memory() []tool {
	return []tool{
		define("get_task_context", "Everything about one issue as Markdown: text, criteria, decisions of the project, code hints, relations and how to finish it.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in issueIn) (out struct {
			Markdown string `json:"markdown"`
		}, err error) {
			out.Markdown, err = s.Brief(c, a, in.Issue)
			return out, err
		}),
		define("recall_memory", "Search decisions, constraints, conventions and facts of a project by words, best match first. Without a query it returns the latest ones.", reads, scopes(service.ScopeMemoryRead), func(c ctx, s svc, a actor, in struct {
			projectIn
			service.MemoryFilter
		}) (out struct {
			Items []service.Memory `json:"items"`
		}, err error) {
			if in.Limit <= 0 {
				in.Limit = 20
			}
			out.Items, err = s.Memories(c, a, in.key(), in.MemoryFilter)
			return out, err
		}),
		define("remember_decision", "Write down something the person or the team has settled, never your own idea. Pass replaces when it changes an old entry.", writes, scopes(service.ScopeMemoryWrite), func(c ctx, s svc, a actor, in struct {
			write
			projectIn
			service.Remember
		}) (service.Memory, error) {
			return s.Remember(c, a, in.projectIn.key(), in.Remember)
		}),
		define("revise_memory", "Correct an entry, or set state to forgotten when it is no longer true. The old text stays in the history.", replaces, scopes(service.ScopeMemoryWrite), func(c ctx, s svc, a actor, in struct {
			write
			ID uuid.UUID `json:"id"`
			expect
			service.ReviseMemory
		}) (service.Memory, error) {
			in.Version = in.Expected
			return s.ReviseMemory(c, a, in.ID, in.ReviseMemory)
		}),
	}
}

func reading() []tool {
	return []tool{
		define("list_projects", "Projects this connection may open.", reads, scopes(service.ScopeProjectsRead), func(c ctx, s svc, a actor, in struct {
			Search string `json:"search,omitempty"`
		}) (out struct {
			Items []service.ProjectView `json:"items"`
		}, err error) {
			out.Items, err = s.Projects(c, a, "", in.Search)
			return out, err
		}),
		define("get_project", "Settings, columns and labels of a project.", reads, scopes(service.ScopeProjectsRead), func(c ctx, s svc, a actor, in projectIn) (out struct {
			Project  service.ProjectView `json:"project"`
			Statuses []column            `json:"statuses"`
			Labels   []service.LabelView `json:"labels"`
		}, err error) {
			if out.Project, err = s.ProjectView(c, a, in.key()); err != nil {
				return out, err
			}
			if out.Statuses, err = columns(c, s, a, in.key()); err != nil {
				return out, err
			}
			labels, err := s.Labels(c, a, in.key())
			out.Labels = []service.LabelView{}
			for _, l := range labels {
				out.Labels = append(out.Labels, service.LabelView{ID: l.ID, Name: l.Name, Hue: l.Hue})
			}
			return out, err
		}),
		define("get_board", "Columns of a project with the first cards of each.", reads, scopes(service.ScopeProjectsRead, service.ScopeIssuesRead), func(c ctx, s svc, a actor, in projectIn) (out struct {
			Columns []boardColumn `json:"columns"`
		}, err error) {
			b, _, err := s.ProjectBoard(c, a, in.key(), service.Filter{}, false)
			for _, col := range b.Columns {
				out.Columns = append(out.Columns, boardColumn{column{*col.ID, col.Name, col.Group, col.Limit}, col.Total, shorten(s, col.Cards, "").Items})
			}
			return out, err
		}),
		define("search_issues", "Find issues by text and filters.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in struct {
			Text  string `json:"text,omitempty"`
			Query string `json:"query,omitempty" jsonschema:"filter like in the address of the issue list, for example project=AEGO&group=todo&priority=high&state=all"`
			paging
		}) (briefs, error) {
			f := service.ParseFilter(in.Query)
			if in.Text != "" {
				f.Search = in.Text
				if f.Sort == "" {
					f.Sort = "relevance"
				}
			}
			in.apply(&f)
			p, err := s.Issues(c, a, f)
			return shorten(s, p.Items, p.Next), err
		}),
		define("get_issue", "One issue with description, checklist, relations and allowed actions. Comments are separate.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in issueIn) (service.Detail, error) {
			return s.Issue(c, a, in.Issue)
		}),
		define("list_comments", "Discussion of an issue, oldest first.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in struct {
			issueIn
			After *time.Time `json:"after,omitempty"`
			Limit int        `json:"limit,omitempty"`
		}) (out struct {
			Items []service.CommentView `json:"items"`
		}, err error) {
			var after time.Time
			if in.After != nil {
				after = *in.After
			}
			if in.Limit <= 0 {
				in.Limit = 20
			}
			out.Items, err = s.Comments(c, a, in.Issue, after, min(in.Limit, 50))
			return out, err
		}),
		define("resolve_issue", "Turn a key, a number or a link into an issue. Ask the person when the result is ambiguous.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in struct {
			Reference string `json:"reference"`
			Project   string `json:"project,omitempty"`
		}) (service.Resolution, error) {
			return s.Resolve(c, a, in.Reference, in.Project)
		}),
		define("get_issue_links", "Relations, blockers and mentions this connection may see.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in issueIn) (out struct {
			Links     []service.LinkView `json:"links"`
			Mentioned []service.LinkView `json:"mentioned_in"`
			Blockers  []string           `json:"open_blockers"`
		}, err error) {
			d, err := s.Issue(c, a, in.Issue)
			out.Links, out.Mentioned, out.Blockers = d.Links, d.Backlinks, d.Blockers
			return out, err
		}),
		define("list_triage", "Reports that wait for a decision of a maintainer.", reads, scopes(service.ScopeTriageRead), func(c ctx, s svc, a actor, in struct {
			Project string `json:"project,omitempty"`
			paging
		}) (briefs, error) {
			f := service.Filter{}
			in.apply(&f)
			q, err := s.Triage(c, a, in.Project, f)
			return shorten(s, q.Items, q.Next), err
		}),
		define("get_analysis", "What Codex prepared for an issue.", reads, scopes(service.ScopeAnalysisRead), func(c ctx, s svc, a actor, in issueIn) (service.AnalysisView, error) {
			return s.Analysis(c, a, in.Issue)
		}),
		define("get_issue_tree", "Epic, stories and issues with progress.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in issueIn) (service.Tree, error) {
			return s.Tree(c, a, in.Issue)
		}),
		define("list_releases", "Releases of a project with progress.", reads, scopes(service.ScopeProjectsRead), func(c ctx, s svc, a actor, in projectIn) (out struct {
			Items []releaseOut `json:"items"`
		}, err error) {
			l, err := s.Releases(c, a, in.key())
			for _, r := range l {
				out.Items = append(out.Items, releaseOut{r.ID, r.Name, r.State, r.Goal, r.PlannedOn, r.ReleasedAt, r.Total, r.Done, r.Version})
			}
			return out, err
		}),
	}
}

type column struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Group string    `json:"group"`
	Limit *int32    `json:"wip_limit"`
}

type boardColumn struct {
	column
	Total int64   `json:"total"`
	Cards []brief `json:"issues"`
}

type releaseOut struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	State      string     `json:"state"`
	Goal       string     `json:"goal"`
	PlannedOn  *time.Time `json:"planned_on"`
	ReleasedAt *time.Time `json:"released_at"`
	Total      int64      `json:"total"`
	Done       int64      `json:"done"`
	Version    int64      `json:"version"`
}

func columns(c ctx, s svc, a actor, key string) ([]column, error) {
	list, err := s.Statuses(c, a, key)
	out := []column{}
	for _, st := range list {
		out = append(out, column{st.ID, st.Name, st.Grp, st.WipLimit})
	}
	return out, err
}

type expect struct {
	Expected int64 `json:"expected_version" jsonschema:"version from the last time you read the object"`
}

func changing() []tool {
	return []tool{
		define("submit_report", "Send a report to the inbox of a project. One line is enough.", writes, scopes(service.ScopeReportsWrite), func(c ctx, s svc, a actor, in struct {
			write
			projectIn
			service.SubmitReport
		}) (service.Receipt, error) {
			return s.SubmitReport(c, a, in.projectIn.key(), in.SubmitReport)
		}),
		define("triage_report", "Accept, ask, decline, mark as duplicate, return, hide or restore a report.", replaces, scopes(service.ScopeTriageWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			service.TriageInput
		}) (service.IssueRef, error) {
			in.Version = in.Expected
			return s.TriageIssue(c, a, in.Issue, in.TriageInput)
		}),
		define("ensure_label", "Reuse an existing project label, creating one reusable category only if missing.", writes, scopes(service.ScopeProjectsWrite), func(c ctx, s svc, a actor, in struct {
			write
			projectIn
			Name string `json:"name"`
		}) (service.LabelView, error) {
			return s.EnsureLabel(c, a, in.projectIn.key(), in.Name)
		}),
		define("request_issue", "Send the original user request to the Goish Codex chat for one project. Reuse request_id on retry and poll get_issue_request.", writes, service.IssueRequestScopes(), func(c ctx, s svc, a actor, in struct {
			write
			projectIn
			Text string `json:"text"`
		}) (service.ChatSent, error) {
			return s.RequestIssue(c, a, in.projectIn.key(), in.Text)
		}),
		define("get_issue_request", "Poll the original request_id until created, clarification, confirmation or failed. Verify the resulting issue with get_issue.", reads, service.IssueRequestScopes(), func(c ctx, s svc, a actor, in struct {
			RequestID uuid.UUID `json:"request_id"`
		}) (service.RequestResult, error) {
			return s.IssueRequest(c, a, in.RequestID)
		}),
		define("confirm_issue_request", "Create only your verified proposal. Check can_confirm, project, fields, privacy and duplicates first. Use a fresh request_id and the original_request_id.", writes, service.IssueRequestScopes(), func(c ctx, s svc, a actor, in struct {
			write
			service.ConfirmIssueRequest
		}) (service.RequestResult, error) {
			return s.ConfirmIssueRequest(c, a, in.ConfirmIssueRequest)
		}),
		define("create_issue", "Low-level direct creation for explicit manual imports only. For user tasks use request_issue.", writes, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			projectIn
			service.CreateIssue
		}) (service.IssueRef, error) {
			return s.CreateIssue(c, a, in.projectIn.key(), in.CreateIssue)
		}),
		define("update_issue", "Change title, description, type, assignee, labels, due date or release. Status, priority and estimate have their own tools.", replaces, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			service.UpdateIssue
		}) (service.IssueRef, error) {
			in.Version = in.Expected
			return s.UpdateIssue(c, a, in.Issue, in.UpdateIssue)
		}),
		define("set_issue_priority", "Set the priority. Explain it with facts.", replaces, scopes(service.ScopeIssuesPriority), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			Priority string `json:"priority" jsonschema:"urgent, high, normal, low or none"`
			Reason   string `json:"reason"`
		}) (service.IssueRef, error) {
			return s.SetPriority(c, a, in.Issue, service.SetPriority{Version: in.Expected, Priority: in.Priority, Reason: in.Reason})
		}),
		define("estimate_history", "Project median actual effort as a percentage of likely estimates, by type and scope.", reads, scopes(service.ScopeIssuesRead), func(c ctx, s svc, a actor, in projectIn) (struct {
			Items []service.Calibration `json:"items"`
		}, error) {
			var out struct {
				Items []service.Calibration `json:"items"`
			}
			rows, err := s.EstimateHistory(c, a, in.key())
			out.Items = rows
			return out, err
		}),
		define("set_issue_actual", "Record cumulative active minutes before review. Include existing time, exclude pauses.", replaces, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			Minutes int32 `json:"minutes"`
		}) (service.IssueRef, error) {
			return s.SetActual(c, a, in.Issue, service.SetActual{Version: in.Expected, Minutes: &in.Minutes})
		}),
		define("set_issue_estimate", "Set minimum, likely and maximum effort in minutes with a reason.", replaces, scopes(service.ScopeIssuesEstimate), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			domain.Estimate
		}) (service.IssueRef, error) {
			return s.SetEstimate(c, a, in.Issue, service.SetEstimate{Version: in.Expected, Estimate: in.Estimate})
		}),
		define("update_checklist", "Add items or check, rename and remove one item.", writes, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			Add  []string   `json:"add,omitempty"`
			Item *uuid.UUID `json:"item_id,omitempty"`
			Done *bool      `json:"done,omitempty"`
			Text *string    `json:"text,omitempty"`
			Gone *bool      `json:"removed,omitempty"`
			Seen int64      `json:"item_version,omitempty"`
		}) (out struct {
			Items []service.ItemRef `json:"items"`
		}, err error) {
			if in.Item == nil {
				out.Items, err = s.AddChecklist(c, a, in.Issue, in.Add)
				return out, err
			}
			i, err := s.UpdateItem(c, a, *in.Item, service.UpdateItem{Version: in.Seen, Text: in.Text, Done: in.Done, Deleted: in.Gone})
			out.Items = []service.ItemRef{i}
			return out, err
		}),
		define("link_issues", "Relate two issues or mark a blocker.", writes, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			service.LinkInput
		}) (service.LinkRef, error) {
			return s.AddLink(c, a, in.Issue, in.LinkInput)
		}),
		define("add_comment", "Add a comment on behalf of the account, marked with the name of this connection.", writes, scopes(service.ScopeCommentsWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			Body string `json:"body" jsonschema:"Markdown"`
		}) (service.CommentRef, error) {
			return s.AddComment(c, a, in.Issue, service.AddComment{Body: in.Body})
		}),
		define("move_issue", "Change the column, close with a result or reopen. Closing a bug as fixed needs verification.", replaces, scopes(service.ScopeIssuesMove), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			service.Move
		}) (service.Moved, error) {
			in.Version = in.Expected
			return s.Move(c, a, in.Issue, in.Move)
		}),
		define("claim_next_issue", "Take the next free unblocked issue and start it. Returns item null when nothing fits.", writes, scopes(service.ScopeIssuesClaim, service.ScopeIssuesMove, service.ScopeIssuesRead), func(c ctx, s svc, a actor, in struct {
			write
			service.ClaimNext
		}) (service.Claimed, error) {
			return s.ClaimNext(c, a, in.ClaimNext)
		}),
		define("rerun_analysis", "Ask Codex to look at an issue again within the budget of the project.", writes, scopes(service.ScopeAnalysisRun), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
		}) (service.IssueRef, error) {
			return s.RerunAnalysis(c, a, in.Issue)
		}),
	}
}

func personal() []tool {
	convert := scopes(service.ScopeIdeasRead, service.ScopeIdeasConvert)
	return []tool{
		define("get_my_plan", "Open work of the account in its personal order.", reads, scopes(service.ScopePlanRead, service.ScopeIssuesRead), func(c ctx, s svc, a actor, in paging) (briefs, error) {
			f := service.Filter{}
			in.apply(&f)
			p, err := s.MyTasks(c, a, f)
			return shorten(s, p.Items, p.Next), err
		}),
		define("set_plan_item", "Pin an issue to the personal plan or unpin it.", writes, scopes(service.ScopePlanWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			Planned bool `json:"planned"`
		}) (done, error) {
			return done{true}, s.SetPlanItem(c, a, in.Issue, in.Planned)
		}),
		define("reorder_plan", "Move a card only in the personal order.", writes, scopes(service.ScopePlanWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			service.Position
		}) (service.PlanResult, error) {
			in.ExpectedVersion = 0
			return s.ReorderPlan(c, a, in.Issue, in.Position)
		}),
		define("list_ideas", "Private ideas of the account.", reads, scopes(service.ScopeIdeasRead), func(c ctx, s svc, a actor, in struct {
			Search string `json:"search,omitempty"`
			State  string `json:"state,omitempty"`
			Limit  int    `json:"limit,omitempty"`
		}) (out struct {
			Items []service.IdeaView `json:"items"`
		}, err error) {
			if in.Limit <= 0 {
				in.Limit = 20
			}
			out.Items, err = s.Ideas(c, a, service.IdeaFilter{Search: in.Search, State: in.State, Limit: min(in.Limit, 50)})
			return out, err
		}),
		define("get_idea", "One private idea.", reads, scopes(service.ScopeIdeasRead), func(c ctx, s svc, a actor, in ideaIn) (service.IdeaView, error) {
			return s.Idea(c, a, in.ID)
		}),
		define("create_idea", "Write down a private idea.", writes, scopes(service.ScopeIdeasWrite), func(c ctx, s svc, a actor, in struct {
			write
			Title string `json:"title"`
			Body  string `json:"body,omitempty"`
		}) (service.IdeaView, error) {
			return s.CreateIdea(c, a, service.IdeaInput{Title: &in.Title, Body: &in.Body})
		}),
		define("update_idea", "Change a private idea.", replaces, scopes(service.ScopeIdeasWrite), func(c ctx, s svc, a actor, in struct {
			write
			ideaIn
			expect
			service.IdeaInput
		}) (service.IdeaView, error) {
			in.Version = in.Expected
			return s.UpdateIdea(c, a, in.ID, in.IdeaInput)
		}),
		define("preview_idea_conversion", "Prepare the transfer of an idea. The owner confirms the returned link in the browser, then call convert_idea.", reads, convert, func(c ctx, s svc, a actor, in struct {
			ideaIn
			Kind    string               `json:"kind" jsonschema:"issue, project or tree"`
			Project string               `json:"project,omitempty"`
			Issue   *service.CreateIssue `json:"issue,omitempty"`
			Body    bool                 `json:"copy_description,omitempty"`
			Tree    []service.TreeNode   `json:"tree,omitempty"`
		}) (service.Proposal, error) {
			return s.ProposeConversion(c, a, in.ID, service.ConvertIdea{Kind: in.Kind, Project: in.Project, Issue: in.Issue, Body: in.Body, Tree: in.Tree})
		}),
		define("convert_idea", "Apply a conversion that the owner confirmed.", writes, convert, func(c ctx, s svc, a actor, in confirmation) (service.Conversion, error) {
			return execute[service.Conversion](c, s, a, in, "convert_idea")
		}),
		define("preview_project", "Prepare a closed project. The owner confirms the returned link in the browser, then call create_project.", reads, scopes(service.ScopeProjectsCreate), func(c ctx, s svc, a actor, in struct {
			Key         string `json:"key"`
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
		}) (service.Proposal, error) {
			return s.ProposeProject(c, a, service.CreateProject{Key: in.Key, Name: in.Name, Description: in.Description})
		}),
		define("create_project", "Create a private project directly with key and name on an admin connection with all projects and projects:create. Other connections use preview_project and confirmation_id.", writes, scopes(service.ScopeProjectsCreate), func(c ctx, s svc, a actor, in struct {
			write
			ID          uuid.UUID `json:"confirmation_id,omitempty"`
			Key         string    `json:"key,omitempty"`
			Name        string    `json:"name,omitempty"`
			Description string    `json:"description,omitempty"`
			Codex       bool      `json:"codex,omitempty"`
		}) (service.ProjectView, error) {
			if in.ID != uuid.Nil {
				return execute[service.ProjectView](c, s, a, confirmation{in.write, in.ID}, "create_project")
			}
			if a.User == nil || !a.User.IsAdmin || a.Grant == nil || !a.Grant.All {
				return service.ProjectView{}, domain.ErrForbidden
			}
			return s.CreateProject(c, a, service.CreateProject{Key: in.Key, Name: in.Name, Description: in.Description, Visibility: "private", Codex: in.Codex})
		}),
	}
}

type confirmation struct {
	write
	ID uuid.UUID `json:"confirmation_id"`
}

func execute[T any](c ctx, s svc, a actor, in confirmation, operation string) (T, error) {
	var out T
	b, err := s.Execute(c, a, in.ID, operation)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(b, &out)
}

func planning() []tool {
	return []tool{
		define("set_issue_parent", "Move an issue under another parent or detach it.", replaces, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			expect
			service.SetParent
		}) (service.IssueRef, error) {
			in.Version = in.Expected
			return s.SetParent(c, a, in.Issue, in.SetParent)
		}),
		define("update_criteria", "Add an acceptance criterion or record the result of checking one.", writes, scopes(service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in struct {
			write
			issueIn
			ID     *uuid.UUID `json:"criterion_id,omitempty" jsonschema:"leave empty to add a new one"`
			Seen   int64      `json:"criterion_version,omitempty"`
			Text   *string    `json:"text,omitempty"`
			Result *string    `json:"result,omitempty" jsonschema:"pending, pass or fail"`
		}) (service.CriterionRef, error) {
			if in.ID == nil {
				text := ""
				if in.Text != nil {
					text = *in.Text
				}
				return s.AddCriterion(c, a, in.Issue, text)
			}
			return s.UpdateCriterion(c, a, *in.ID, service.CriterionInput{Version: in.Seen, Text: in.Text, Result: in.Result})
		}),
		define("preview_batch", "Prepare the same change for 1 to 100 issues. The owner confirms the returned link in the browser, then call apply_batch.", reads, scopes(service.ScopeIssuesBatch), func(c ctx, s svc, a actor, in service.BatchChange) (service.Proposal, error) {
			return s.ProposeBatch(c, a, in)
		}),
		define("apply_batch", "Apply a batch that the owner confirmed.", replaces, scopes(service.ScopeIssuesBatch), func(c ctx, s svc, a actor, in confirmation) (service.BatchResult, error) {
			return execute[service.BatchResult](c, s, a, in, "batch")
		}),
		define("preview_decomposition", "Without items: ask Codex for a plan or read the prepared one. With items: check your own plan and get a link for the owner to confirm.", reads, scopes(service.ScopeAnalysisRun), func(c ctx, s svc, a actor, in struct {
			issueIn
			Items []service.TreeNode `json:"items,omitempty"`
			Ask   bool               `json:"ask_codex,omitempty"`
			Hint  string             `json:"hint,omitempty"`
		}) (out struct {
			Plan     *service.PlanJob  `json:"plan,omitempty"`
			Proposal *service.Proposal `json:"proposal,omitempty"`
		}, err error) {
			switch {
			case len(in.Items) > 0:
				p, err := s.ProposeTree(c, a, in.Issue, in.Items)
				out.Proposal = &p
				return out, err
			case in.Ask:
				p, err := s.RequestPlan(c, a, in.Issue, in.Hint)
				out.Plan = &p
				return out, err
			}
			p, err := s.Plan(c, a, in.Issue)
			out.Plan = &p
			return out, err
		}),
		define("apply_decomposition", "Create a plan that the owner confirmed, all of it or nothing.", writes, scopes(service.ScopeIssuesBatch, service.ScopeIssuesWrite), func(c ctx, s svc, a actor, in confirmation) (out struct {
			Items []service.IssueRef `json:"items"`
		}, err error) {
			out.Items, err = execute[[]service.IssueRef](c, s, a, in, "apply_decomposition")
			return out, err
		}),
	}
}
