package web

import (
	"html/template"
	"slices"
	"strings"
	"time"

	"go.akarpov.ru/goish/internal/db"
	"go.akarpov.ru/goish/internal/domain"
	"go.akarpov.ru/goish/internal/markdown"
	"go.akarpov.ru/goish/internal/service"
)

type issueData struct {
	DefaultAssignee string
	service.Detail
	HTML      template.HTML
	Source    template.HTML
	Log       []logItem
	Analysis  service.AnalysisView
	Statuses  []db.ProjectStatus
	Members   []db.ListMembersRow
	Palette   []db.Label
	Releases  []service.ReleaseView
	Kids      []service.Card
	Tree      *service.Tree
	Plan      *service.PlanJob
	Complete  *db.ProjectStatus
	Policy    bool
	Reason    template.HTML
	OnlyTalk  bool
	Runs      []service.RunView
	Mind      service.IssueMemory
	EpicParts map[string]template.HTML
}

type logItem struct {
	At      time.Time
	Comment *service.CommentView
	HTML    template.HTML
	Act     *service.ActivityView
}

func (d issueData) LabelIDs() []string {
	out := []string{}
	for _, l := range d.Labels {
		out = append(out, l.ID.String())
	}
	return out
}

func (d issueData) SetBy(field string) string { return d.Fields[field].Source }

// Closing is the result that the closing dialog offers first.
func (d issueData) Closing() string {
	if d.Type == "bug" {
		return "fixed"
	}
	return "completed"
}

func (d issueData) Locked(field string) bool { return d.Fields[field].Locked }

func (p *page) issue() error {
	d, err := p.loadIssue()
	if err != nil {
		return err
	}
	if p.view.Project.Visibility == "public" && !d.Hidden {
		text := markdown.Excerpt(d.Body, 200)
		if text == "" {
			text = p.view.Project.Name
		}
		p.view.Meta = Meta{Title: d.Key() + " " + d.Title, Description: text, URL: p.view.base + "/i/" + d.Key(), Image: p.view.base + "/og/i/" + d.Key() + ".png", Index: d.Intake != domain.IntakePending}
	} else {
		p.view.Meta = Meta{Title: "goish", Description: p.t("Sign in to open this page"), URL: p.view.base + "/i/" + d.Key(), Image: p.view.base + "/og/goish.png"}
	}
	name := "issue"
	if d.Type == domain.TypeEpic || d.Type == domain.TypeStory {
		name = "epic"
	}
	return p.render(name, d.Key()+" "+d.Title, d)
}

func (p *page) loadIssue() (issueData, error) {
	s := p.web.svc
	var d issueData
	d.DefaultAssignee = s.DefaultAssignee()
	ref := p.PathValue("ref")
	if r, ok := domain.ParseRef(ref, ""); ok && r.Project != "" && ref != r.String() {
		return d, moved("/i/" + r.String())
	}
	v, err := s.Issue(p.ctx(), p.actor, ref)
	if err != nil {
		return d, err
	}
	d.Detail = v
	p.SetPathValue("key", v.Project)
	x, err := p.project("issue", service.ReadIssues)
	if err != nil {
		return d, err
	}
	d.HTML, d.Source, d.Reason = p.html(v.Body), p.html(v.SourceText), p.html(v.ResolutionNote)
	d.OnlyTalk = p.query("log") == "comments"
	if d.Log, err = p.log(v.ID.String(), d.OnlyTalk); err != nil {
		return d, err
	}
	if d.Analysis, err = s.Analysis(p.ctx(), p.actor, ref); err != nil {
		return d, err
	}
	d.Policy = d.Analysis.State != "skipped" || d.Analysis.Result != nil
	if err = p.loadAgent(&d, x); err != nil {
		return d, err
	}
	if d.Statuses, err = s.Statuses(p.ctx(), p.actor, v.Project); err != nil {
		return d, err
	}
	for i, st := range d.Statuses {
		if st.Grp == domain.GroupDone && st.IsDefault {
			d.Complete = &d.Statuses[i]
		}
	}
	if x.Can(service.EditIssue) {
		if d.Members, err = s.Members(p.ctx(), p.actor, v.Project); err != nil {
			return d, err
		}
		if d.Palette, err = s.Labels(p.ctx(), p.actor, v.Project); err != nil {
			return d, err
		}
		if d.Releases, err = s.Releases(p.ctx(), p.actor, v.Project); err != nil {
			return d, err
		}
	}
	if v.Type == domain.TypeEpic || v.Type == domain.TypeStory {
		return d, p.loadTree(&d)
	}
	if v.Children > 0 {
		d.Kids, err = s.Children(p.ctx(), p.actor, ref)
	}
	return d, err
}

func (p *page) loadTree(d *issueData) error {
	t, err := p.web.svc.Tree(p.ctx(), p.actor, d.Key())
	if err != nil {
		return err
	}
	d.Tree = &t
	if d.Epic != nil {
		d.EpicParts = map[string]template.HTML{"goal": p.html(d.Epic.Goal), "scope": p.html(d.Epic.Scope), "done": p.html(d.Epic.DoneWhen)}
	}
	if p.view.Project.Access.Role >= domain.RoleMember {
		if plan, err := p.web.svc.Plan(p.ctx(), p.actor, d.Key()); err == nil {
			d.Plan = &plan
		}
	}
	return nil
}

// log mixes comments and history in the order they happened.
func (p *page) log(ref string, talk bool) ([]logItem, error) {
	comments, err := p.web.svc.Comments(p.ctx(), p.actor, ref, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	out := []logItem{}
	for i := range comments {
		out = append(out, logItem{At: comments[i].CreatedAt, Comment: &comments[i], HTML: p.html(comments[i].Body)})
	}
	if talk {
		return out, nil
	}
	acts, err := p.web.svc.Activity(p.ctx(), p.actor, ref, 0, 100)
	if err != nil {
		return nil, err
	}
	for i := range acts {
		if !domain.In([]string{"comment", "question", "reply", "comment_edited", "unlocked"}, acts[i].Kind) {
			out = append(out, logItem{At: acts[i].CreatedAt, Act: &acts[i]})
		}
	}
	slices.SortStableFunc(out, func(a, b logItem) int { return a.At.Compare(b.At) })
	return out, nil
}

func (p *page) history() error {
	d, err := p.loadIssue()
	if err != nil {
		return err
	}
	rows, err := p.web.svc.History(p.ctx(), p.actor, d.Key())
	if err != nil {
		return err
	}
	return p.render("history", d.Key(), struct {
		Issue service.Detail
		Rows  []db.RevisionsRow
	}{d.Detail, rows})
}

func (p *page) newIssue() error {
	projects, err := p.web.svc.Projects(p.ctx(), p.actor, "mine", "")
	if err != nil {
		return err
	}
	var d struct {
		DefaultAssignee string
		Projects        []service.ProjectView
		Chosen          *service.ProjectView
		Statuses        []db.ProjectStatus
		Members         []db.ListMembersRow
		Labels          []db.Label
		Releases        []service.ReleaseView
		Title           string
		Type            string
		Group           string
		Parent          string
	}
	d.DefaultAssignee = p.web.svc.DefaultAssignee()
	d.Title, d.Type, d.Group, d.Parent = p.query("title"), p.query("type"), p.query("group"), p.query("parent")
	d.Projects = slices.DeleteFunc(projects, func(v service.ProjectView) bool { return domain.ParseRole(v.Role) < domain.RoleMember })
	key := strings.ToUpper(p.query("project"))
	for i, v := range d.Projects {
		if v.Key == key || (d.Chosen == nil && key == "") {
			d.Chosen = &d.Projects[i]
		}
	}
	if d.Chosen != nil {
		s, k := p.web.svc, d.Chosen.Key
		if d.Statuses, err = s.Statuses(p.ctx(), p.actor, k); err != nil {
			return err
		}
		if d.Members, err = s.Members(p.ctx(), p.actor, k); err != nil {
			return err
		}
		if d.Labels, err = s.Labels(p.ctx(), p.actor, k); err != nil {
			return err
		}
		if d.Releases, err = s.Releases(p.ctx(), p.actor, k); err != nil {
			return err
		}
	}
	return p.render("issue-new", p.t("New issue"), d)
}
