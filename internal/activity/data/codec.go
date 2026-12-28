package data

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// entryBody is this package's stored Entry format, decoupled from the
// domain field names. Owner, Tree, Branch, Listed and Title live in
// columns.
type entryBody struct {
	Parent         kernel.BranchID  `json:"parent,omitempty"`
	Origin         domain.Origin    `json:"origin"`
	Spawn          *spawnCol        `json:"spawn,omitempty"`
	TitleSource    wire.TitleSource `json:"title_source,omitempty"`
	Pinned         bool             `json:"pinned,omitempty"`
	PreviewRole    string           `json:"preview_role,omitempty"`
	PreviewText    string           `json:"preview_text,omitempty"`
	CreatedAt      time.Time        `json:"created_at,omitzero"`
	LastActivityAt time.Time        `json:"last_activity_at"`
	ForkBranch     kernel.BranchID  `json:"fork_branch,omitempty"`
	ForkSeq        kernel.Seq       `json:"fork_seq,omitempty"`
	ForkNo         int64            `json:"fork_no,omitempty"`
	HeadSeq        kernel.Seq       `json:"head_seq,omitempty"`
	OwnNodes       int              `json:"own_nodes,omitempty"`
	MaxNo          int64            `json:"max_no,omitempty"`
	VisibleNo      int64            `json:"visible_no,omitempty"`
	ActiveRun      kernel.RunID     `json:"active_run,omitempty"`
	Starting       *startCol        `json:"starting,omitempty"`
	Questions      []string         `json:"questions,omitempty"`
	Inputs         []string         `json:"inputs,omitempty"`
	Runs           []runCol         `json:"runs,omitempty"`
	EndedRuns      kernel.Seq       `json:"ended_runs,omitempty"`
	Marks          []markCol        `json:"marks,omitempty"`
	Inherited      []markCol        `json:"inherited,omitempty"`
	Spans          []spanCol        `json:"spans,omitempty"`
	Turns          []turnCol        `json:"turns,omitempty"`
	Group          string           `json:"group,omitempty"`
	Primary        bool             `json:"primary,omitempty"`
	LineTitle      string           `json:"line_title,omitempty"`
	PreviousTitles []string         `json:"previous_titles,omitempty"`
}

type spanCol struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

type turnCol struct {
	No     int64            `json:"no"`
	Title  string           `json:"title,omitempty"`
	Source wire.TitleSource `json:"source,omitempty"`
}

type spawnCol struct {
	ParentTree   kernel.TreeID   `json:"parent_tree,omitempty"`
	ParentBranch kernel.BranchID `json:"parent_branch,omitempty"`
	RootTree     kernel.TreeID   `json:"root_tree,omitempty"`
	Depth        int             `json:"depth,omitempty"`
	ToolCall     string          `json:"tool_call,omitempty"`
	AgentID      string          `json:"agent_id,omitempty"`
	AgentName    string          `json:"agent_name,omitempty"`
	Task         string          `json:"task,omitempty"`
}

type runCol struct {
	Run       kernel.RunID     `json:"run"`
	ClientRun string           `json:"client_run,omitempty"`
	Status    domain.RunStatus `json:"status"`
	StartedAt time.Time        `json:"started_at"`
	EndedNo   kernel.Seq       `json:"ended_no,omitempty"`
	Stop      *wire.RunStop    `json:"stop,omitempty"`
	FinalNo   int64            `json:"final_no,omitempty"`
}

// startCol is a held RunStarted.
type startCol struct {
	Branch    kernel.BranchID `json:"branch"`
	Run       kernel.RunID    `json:"run"`
	ClientRun string          `json:"client_run,omitempty"`
	At        time.Time       `json:"at"`
}

type responderCol struct {
	Agent    string `json:"agent,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Model    string `json:"model,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

type markCol struct {
	No int64 `json:"no"`
	responderCol
}

func encodeEntry(e domain.Entry) (string, error) {
	b := entryBody{Parent: e.Parent, Origin: e.Origin, TitleSource: e.TitleSource, Pinned: e.Pinned, PreviewRole: e.Preview.Role,
		PreviewText: e.Preview.Text, CreatedAt: e.CreatedAt.UTC(), LastActivityAt: e.LastActivityAt.UTC(), ForkBranch: e.ForkAt.Branch,
		ForkSeq: e.ForkAt.Seq, ForkNo: e.ForkNo, HeadSeq: e.HeadSeq, OwnNodes: e.OwnNodes, MaxNo: e.MaxNo, VisibleNo: e.VisibleNo,
		ActiveRun: e.ActiveRunID, EndedRuns: e.LastEndedSeq, Group: e.Group, Primary: e.Primary, LineTitle: e.LineTitle,
		PreviousTitles: e.PreviousTitles}
	if sp := e.Spawn; sp != nil {
		c := spawnCol(*sp)
		b.Spawn = &c
	}
	if st := e.Starting; st != nil {
		b.Starting = &startCol{Branch: st.Branch, Run: st.Run, ClientRun: st.ClientRun, At: st.At.UTC()}
	}
	for _, q := range e.PendingQuestions {
		b.Questions = append(b.Questions, string(q))
	}
	for _, i := range e.PendingInputs {
		b.Inputs = append(b.Inputs, string(i))
	}
	for _, r := range e.Runs {
		b.Runs = append(b.Runs, runCol(r))
	}
	for _, m := range e.Marks {
		b.Marks = append(b.Marks, markCol{No: m.No, responderCol: responderCol(m.Responder)})
	}
	for _, m := range e.Inherited {
		b.Inherited = append(b.Inherited, markCol{No: m.No, responderCol: responderCol(m.Responder)})
	}
	for _, sp := range e.Spans {
		b.Spans = append(b.Spans, spanCol(sp))
	}
	for _, t := range e.Turns {
		b.Turns = append(b.Turns, turnCol(t))
	}
	out, err := json.Marshal(b)
	return string(out), err
}

// entryCols are the columns an Entry, its receipt and its tree's version
// are read from; the receipt columns are NULL when there is none.
type entryCols struct {
	owner, tree, branch, title, body string
	listed                           bool
	version                          *int64
	readSeq                          *int64
	manual                           *bool
}

// entrySelect reads entries as e joined with their receipts and their
// tree's version row.
const entrySelect = `SELECT e.owner, e.tree, e.branch, e.title, e.body, e.listed, t.version, r.read_seq, r.manual_unread
	FROM activity_entries e LEFT JOIN activity_receipts r ON r.owner = e.owner AND r.branch = e.branch
	LEFT JOIN activity_trees t ON t.owner = e.owner AND t.tree = e.tree`

// entryOnlySelect reads only activity_entries columns without joining receipts
// or tree versions, for fold and line-title lookups that do not read them.
const entryOnlySelect = `SELECT owner, tree, branch, title, body, listed FROM activity_entries`

func (c *entryCols) dest() []any {
	return []any{&c.owner, &c.tree, &c.branch, &c.title, &c.body, &c.listed, &c.version, &c.readSeq, &c.manual}
}

func (c *entryCols) entryDest() []any {
	return []any{&c.owner, &c.tree, &c.branch, &c.title, &c.body, &c.listed}
}

// viewRow is a read Entry with its receipt, the zero ReadReceipt when
// missing, and its tree's version.
type viewRow struct {
	entry   domain.Entry
	receipt domain.ReadReceipt
	version kernel.Seq
}

func (c entryCols) row() (viewRow, error) {
	e, err := c.entry()
	if err != nil {
		return viewRow{}, err
	}
	rc := domain.NewReadReceipt(e.Owner, e.Branch)
	if c.readSeq != nil {
		s := domain.ReceiptSnapshot{Owner: e.Owner, Branch: e.Branch, ReadSeq: kernel.Seq(*c.readSeq), ManualUnread: c.manual != nil && *c.manual}
		if rc, err = domain.RestoreReadReceipt(s); err != nil {
			return viewRow{}, err
		}
	}
	r := viewRow{entry: e, receipt: rc}
	if c.version != nil {
		r.version = kernel.Seq(*c.version)
	}
	return r, nil
}

func (c entryCols) entry() (domain.Entry, error) {
	var b entryBody
	if err := json.Unmarshal([]byte(c.body), &b); err != nil {
		return domain.Entry{}, fmt.Errorf("activity: entry %s body: %w", c.branch, err)
	}
	e := domain.Entry{Owner: kernel.OwnerID(c.owner), Tree: kernel.TreeID(c.tree), Branch: kernel.BranchID(c.branch),
		Parent: b.Parent, Origin: b.Origin, Title: c.title, TitleSource: b.TitleSource, Pinned: b.Pinned,
		Preview: domain.Preview{Role: b.PreviewRole, Text: b.PreviewText}, CreatedAt: b.CreatedAt.UTC(), LastActivityAt: b.LastActivityAt.UTC(),
		ForkAt: wire.NodeRef{Branch: b.ForkBranch, Seq: b.ForkSeq}, ForkNo: b.ForkNo, HeadSeq: b.HeadSeq,
		OwnNodes: b.OwnNodes, MaxNo: b.MaxNo, VisibleNo: b.VisibleNo, ActiveRunID: b.ActiveRun, LastEndedSeq: b.EndedRuns, Listed: c.listed,
		Group: b.Group, Primary: b.Primary, LineTitle: b.LineTitle, PreviousTitles: b.PreviousTitles}
	if b.Spawn != nil {
		sp := domain.Spawn(*b.Spawn)
		e.Spawn = &sp
	}
	if st := b.Starting; st != nil {
		e.Starting = &domain.RunStarted{Branch: st.Branch, Run: st.Run, ClientRun: st.ClientRun, At: st.At.UTC()}
	}
	for _, q := range b.Questions {
		e.PendingQuestions = append(e.PendingQuestions, domain.QuestionID(q))
	}
	for _, i := range b.Inputs {
		e.PendingInputs = append(e.PendingInputs, domain.InputID(i))
	}
	for _, r := range b.Runs {
		r.StartedAt = r.StartedAt.UTC()
		e.Runs = append(e.Runs, domain.RunRecord(r))
	}
	for _, m := range b.Marks {
		e.Marks = append(e.Marks, domain.ResponderMark{No: m.No, Responder: domain.Responder(m.responderCol)})
	}
	for _, m := range b.Inherited {
		e.Inherited = append(e.Inherited, domain.ResponderMark{No: m.No, Responder: domain.Responder(m.responderCol)})
	}
	for _, sp := range b.Spans {
		e.Spans = append(e.Spans, domain.NoSpan(sp))
	}
	for _, t := range b.Turns {
		e.Turns = append(e.Turns, domain.TurnMark(t))
	}
	return e, nil
}
