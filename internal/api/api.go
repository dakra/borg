// Package api defines what the borg client and the vinculum say to each
// other: JSON over HTTP on the vinculum's Unix socket.
package api

import (
	"encoding/json"
	"time"
)

// BlockHeader carries the caller's REX_BLOCK. It is how the vinculum tells a
// drone from the Queen, and one drone from another.
const BlockHeader = "X-Borg-Block"

// DroneHeader carries the caller's BORG_DRONE. It identifies a drone whose
// first calls arrive before the vinculum has recorded its block.
const DroneHeader = "X-Borg-Drone"

// Error is the body of every response that is not a success.
type Error struct {
	Error string `json:"error"`
}

// Status describes a running vinculum.
type Status struct {
	Cube    string `json:"cube"`
	Home    string `json:"home"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// NewRequest starts a directive with a drone.
type NewRequest struct {
	Name  string `json:"name,omitempty"`  // derived from Words when empty
	Words string `json:"words,omitempty"` // the Queen's first words
	// Dir is where the drone works, when the Queen names it. Without it
	// the directive starts in the first project of the area she names;
	// else in the project of an area that holds Cwd; else in the cube's
	// directory; else in Cwd.
	Dir string `json:"dir,omitempty"`
	// Cwd is the directory she calls from.
	Cwd string `json:"cwd,omitempty"`
	// CubeDir asks for the cube's directory, wherever she calls from.
	CubeDir bool `json:"cube_dir,omitempty"`
	// Host is the machine the drone works on and Dir lies on, as Rex
	// names it: a host's label or a server's address. Empty for the
	// Queen's machine.
	Host string `json:"host,omitempty"`
	// Model names the model the drone runs on, outright. Without it the
	// drone runs on a model of the size Size, or of the size the cube
	// gives a directive of hers. Harness names the harness, in place of
	// the first one that has such a model. Effort is the reasoning effort,
	// in place of the cube's own for a directive of hers.
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Size    string `json:"size,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// Area is the area the drone belongs to. Without it, a directive that
	// starts in a project of an area is that area's.
	Area string `json:"area,omitempty"`
	// Workspace is "worktree" for a drone that works in a worktree of its
	// own, taken from Dir; empty for one that works in Dir itself.
	Workspace string `json:"workspace,omitempty"`
	// Grants are the lasting actions the vinculum performs for this
	// directive without asking the Queen.
	Grants []string `json:"grants,omitempty"`
	// Workflow names the workflow the directive follows. Without it that
	// is its area's, else the cube's.
	Workflow string `json:"workflow,omitempty"`
	// Reviews names the reviews of the directive's work, in place of those
	// of its workflow: each as a workflow names one, or "none" alone for
	// none.
	Reviews []string `json:"reviews,omitempty"`
	// DryRun asks for what the directive would start with, and starts
	// nothing. It needs no words.
	DryRun bool `json:"dry_run,omitempty"`
}

// Started names a directive and the drone that was started for it. Of a
// dry run of a new directive, it names neither.
type Started struct {
	Directive  string `json:"directive"`
	Drone      string `json:"drone"`
	RexSession string `json:"rex_session"`
	RexBlock   string `json:"rex_block"`
	// Host is the machine the drone works on, whose Rex server has its
	// session, as Rex names it; empty for the Queen's machine.
	Host string `json:"host,omitempty"`
	// Dir is where the drone of a new directive works; of a dry run of one
	// in a worktree, the directory the worktree is taken from.
	Dir string `json:"dir,omitempty"`
	// Text, when set, is for the caller to read: what a drone does next
	// after handing over, or why a new directive's namer gave it no name.
	Text string `json:"text,omitempty"`
	// Area, Workspace, Workflow and Grants are those of a new directive,
	// and Runs what its drone runs on. Plan is set where the workflow has
	// the Queen accept a plan before the drone builds. Reviews are the
	// reviews its drone is told to have.
	Area      string   `json:"area,omitempty"`
	Workspace string   `json:"workspace,omitempty"`
	Workflow  string   `json:"workflow,omitempty"`
	Plan      bool     `json:"plan,omitempty"`
	Grants    []string `json:"grants,omitempty"`
	Runs      *Runs    `json:"runs,omitempty"`
	Reviews   []Review `json:"reviews,omitempty"`
}

// Review is one review of the work under a new directive, and what its
// drone would be picked by.
type Review struct {
	Name     string `json:"name"` // as it is named, without the mark of an optional one
	Optional bool   `json:"optional,omitempty"`
	// By is "other" for a drone of another vendor than the one whose work
	// it is, else the subscription or the harness the review runs on.
	By string `json:"by"`
	// Size is the size of its model. Under a directive whose model the
	// Queen named, a review on that directive's harness that names no size
	// has Model, that model, in its place.
	Size  string `json:"size,omitempty"`
	Model string `json:"model,omitempty"`
	// Effort is the effort its drone is asked for. The harness may run
	// the model it gets at a lower one.
	Effort string `json:"effort,omitempty"`
}

// Text is a response that is prose for the caller to read.
type Text struct {
	Text string `json:"text"`
}

// NoteRequest adds an entry to the caller's directive record.
type NoteRequest struct {
	Kind string `json:"kind,omitempty"` // note, decision, state or open
	Text string `json:"text"`
}

// HandoverRequest asks for a fresh body. From a drone it concerns the
// drone's own directive; from the Queen, Directive names one.
type HandoverRequest struct {
	Directive string `json:"directive,omitempty"`
	Text      string `json:"text,omitempty"` // a last entry for the record
	// Replace lets the Queen hand over a directive whose drone still
	// runs: that drone's terminal is closed.
	Replace bool `json:"replace,omitempty"`
	// Size is the size of model the fresh body is picked at, and Effort
	// the effort it runs at, when the work is above the directive's own.
	Size   string `json:"size,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// RequestRequest asks an area for work: a directive of its own under the
// caller's, with a drone of that area.
type RequestRequest struct {
	Area string `json:"area"`
	Name string `json:"name,omitempty"` // derived from Text when empty
	Text string `json:"text"`           // the whole assignment
	// Workspace is worktree, shared or none.
	Workspace string `json:"workspace"`
	// Dir overrides where the drone works, or what its worktree is taken
	// from.
	Dir string `json:"dir,omitempty"`
	// Size is the size of model the drone is picked at, and Effort the
	// effort it runs at.
	Size   string `json:"size,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Review asks for a drone of another vendor than the caller's, and
	// Harness for a drone on that harness.
	Review  bool   `json:"review,omitempty"`
	Harness string `json:"harness,omitempty"`
}

// ReviewRequest asks for the reviews of the caller's top directive, or
// those of them that Only names, of the work that Text says.
type ReviewRequest struct {
	Text string   `json:"text"`
	Only []string `json:"only,omitempty"`
}

// AskRequest puts a quick question to an area, a drone, or "asker".
type AskRequest struct {
	Target string `json:"target"`
	Text   string `json:"text"`
	Wait   int    `json:"wait,omitempty"` // seconds to wait for the answer
}

// Asked is the answer to a question, or the news that it comes later as
// mail.
type Asked struct {
	Question int64  `json:"question,omitempty"`
	Answered bool   `json:"answered"`
	By       string `json:"by,omitempty"`
	Answer   string `json:"answer,omitempty"`
	// Item is the inbox item of a question that went to the Queen.
	Item int64 `json:"item,omitempty"`
}

// ActRequest asks the vinculum for a lasting action.
type ActRequest struct {
	Action string `json:"action"`        // commit, land, push, pr, run or area
	Why    string `json:"why,omitempty"` // what the Queen needs to know to decide

	Message   string   `json:"message,omitempty"`   // commit, land
	Files     []string `json:"files,omitempty"`     // commit: absolute paths
	Directive string   `json:"directive,omitempty"` // land: whose branch lands; the caller's when empty
	Remote    string   `json:"remote,omitempty"`    // push, pr
	Title     string   `json:"title,omitempty"`     // pr
	Body      string   `json:"body,omitempty"`      // pr; area: its rules
	Base      string   `json:"base,omitempty"`      // pr: the branch it asks to merge into
	Draft     bool     `json:"draft,omitempty"`     // pr
	Command   string   `json:"command,omitempty"`   // run: the command line
	Dir       string   `json:"dir,omitempty"`       // run: where; the drone's directory when empty

	// For area: the name of the area that is proposed or changed, its one
	// line, the directories it covers as absolute paths, its standing
	// grants, and the command lines that are run in a new worktree of its
	// projects and before one is removed. Body holds its rules. Of an area
	// that exists, what is left empty stays as it is.
	Area        string   `json:"area,omitempty"`
	Description string   `json:"description,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	Grants      []string `json:"grants,omitempty"`
	Setup       string   `json:"setup,omitempty"`
	Teardown    string   `json:"teardown,omitempty"`
}

// CubeRequest asks for a cube's settings, and changes its directory when
// Dir is set: to the directory it names, or to none for "".
type CubeRequest struct {
	Dir *string `json:"dir,omitempty"`
}

// Cube is a cube's settings.
type Cube struct {
	Name string `json:"name"`
	// Dir is the cube's directory, where a directive starts that names
	// no other place; empty when the cube has none.
	Dir string `json:"dir,omitempty"`
}

// Acted says what became of a request to act.
type Acted struct {
	// Item is the inbox item when the request waits for the Queen.
	Item int64  `json:"item,omitempty"`
	Done bool   `json:"done"`
	Text string `json:"text"`
}

// InboxRequest asks for the Queen's inbox: the open items, or one item in
// full.
type InboxRequest struct {
	ID  int64 `json:"id,omitempty"`
	All bool  `json:"all,omitempty"` // closed items too
}

// Inbox is what needs the Queen in one cube.
type Inbox struct {
	Cube  string `json:"cube"`
	Items []Item `json:"items"`
}

// Item is one inbox item. Kind is question, approval, result, stuck,
// blocked or gone.
type Item struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Directive string `json:"directive"`
	Area      string `json:"area,omitempty"`
	Drone     string `json:"drone,omitempty"`
	Title     string `json:"title"`
	Body      string `json:"body,omitempty"`
	// Draft is the exact thing an approval is for, and Seal stands for
	// it: an accept that carries the seal is carried out only while the
	// item still shows that draft. A list leaves both out.
	Draft string `json:"draft,omitempty"`
	Seal  string `json:"seal,omitempty"`
	// Repo is a directory in the repository of an approval that commits,
	// lands or publishes, on the machine Host, or on this one when Host is
	// empty. Range names the commits that are landed or published, as git
	// reads it there; it is empty for a commit of files, and where Draft
	// shows no changes. A list leaves them out.
	Repo  string `json:"repo,omitempty"`
	Host  string `json:"host,omitempty"`
	Range string `json:"range,omitempty"`
	// Outside is what content from outside the machine the session had
	// read when it raised the item.
	Outside string    `json:"outside,omitempty"`
	Created time.Time `json:"created"`
	Closed  time.Time `json:"closed,omitzero"`
	Verdict string    `json:"verdict,omitempty"`
	Answer  string    `json:"answer,omitempty"`
}

// RecordRequest names the directive whose record is shown.
type RecordRequest struct {
	Directive string `json:"directive"`
}

// Record is what happened in a directive, oldest first: what the Queen and
// its asker said, the entries of its record, its inbox items and its drones.
type Record struct {
	Directive string  `json:"directive"`
	State     string  `json:"state"`
	Entries   []Entry `json:"entries"`
}

// Entry is one thing that happened in a directive. Who is "Queen", "Queen
// to DRONE", a drone or "vinculum". Kind is "words" for what the Queen or
// the asker said, the kind of an entry of the record, such as "report",
// "note" or "action", "item" for an inbox item, and "started" or "ended"
// for a drone. Text is the words, the entry, the question of an item that
// is one, what a drone runs on, and why it ended.
type Entry struct {
	At   time.Time `json:"at"`
	Who  string    `json:"who"`
	Kind string    `json:"kind"`
	Text string    `json:"text,omitempty"`
	// Item is the inbox item, without its body and draft.
	Item *Item `json:"item,omitempty"`
}

// AnswerRequest is the Queen's answer to an inbox item.
type AnswerRequest struct {
	ID      int64  `json:"id"`
	Verdict string `json:"verdict,omitempty"` // accept or refuse; empty for an answer in words
	Text    string `json:"text,omitempty"`
	// Seen is the seal of the draft she looked at, for accepting an
	// approval; empty when the client does not say.
	Seen string `json:"seen,omitempty"`
}

// SettleRequest closes a question that the Queen answered in the drone's
// terminal.
type SettleRequest struct {
	ID   int64  `json:"id"`
	Text string `json:"text,omitempty"` // what she answered
}

// CloseRequest closes a directive: its drones end and its worktrees go.
type CloseRequest struct {
	Directive string `json:"directive"`
	// NoTeardown lets the Queen remove the worktrees without their areas'
	// teardown commands.
	NoTeardown bool `json:"no_teardown,omitempty"`
}

// GrantRequest shows or changes the grants of a directive the Queen started.
type GrantRequest struct {
	Directive string   `json:"directive"`
	Add       []string `json:"add,omitempty"`
	Revoke    []string `json:"revoke,omitempty"`
}

// ReplyRequest answers a question. Question may be left out by a body that
// was started for one question, and by a drone with one question open.
type ReplyRequest struct {
	Question int64  `json:"question,omitempty"`
	Text     string `json:"text"`
}

// ReportRequest is a directive's result, for its asker.
type ReportRequest struct {
	Text string `json:"text"`
}

// PlanRequest puts up a drone's plan for the Queen to accept.
type PlanRequest struct {
	Text string `json:"text"`
}

// AreaRequest names an area; an empty name asks for the list of areas.
type AreaRequest struct {
	Name string `json:"name,omitempty"`
}

// LearnRequest adds an entry to an area.
type LearnRequest struct {
	Area string `json:"area"`
	Text string `json:"text"`
	// Checked lists what the entry was checked against: a file as its
	// absolute path, or anything else in words.
	Checked []string `json:"checked,omitempty"`
	// Expires is the entry's last day as 2027-03-04, or a number of days
	// as 30d; empty for the usual time.
	Expires string `json:"expires,omitempty"`
	// Replaces lists the entries the new one takes the place of, for the
	// body that consolidates the area.
	Replaces []string `json:"replaces,omitempty"`
}

// ExpireRequest takes an entry out of an area.
type ExpireRequest struct {
	Area  string `json:"area"`
	Entry string `json:"entry"`
	Why   string `json:"why,omitempty"`
}

// PinRequest pins an entry of an area, or takes its pin away.
type PinRequest struct {
	Area   string `json:"area"`
	Entry  string `json:"entry"`
	Remove bool   `json:"remove,omitempty"`
}

// SearchRequest looks for words in mail, records and transcripts.
type SearchRequest struct {
	Words []string `json:"words"`
	Area  string   `json:"area,omitempty"`  // only what belongs to this area
	Limit int      `json:"limit,omitempty"` // hits shown from each source
}

// PresenceRequest says which terminal the Queen is in: its Rex block, or ""
// for none.
type PresenceRequest struct {
	Block string `json:"block"`
}

// BudgetRequest sets a top directive's budget. A zero limit is left as it is.
type BudgetRequest struct {
	Directive string `json:"directive"`
	Depth     int    `json:"depth,omitempty"`
	Bodies    int    `json:"bodies,omitempty"`
	// Size and Effort are the highest a request under the directive may
	// name.
	Size   string `json:"size,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// SubscriptionRequest asks for the cube's subscriptions, or with a name and
// a state marks one, or one of its models.
type SubscriptionRequest struct {
	Name string `json:"name,omitempty"`
	// State is "exhausted" for a subscription whose quota ran out, or
	// "available" for one whose quota is back.
	State string `json:"state,omitempty"`
	// Model, when set, is the one model of the subscription that the
	// state is about. A subscription that is available without one has
	// quota for every model.
	Model string `json:"model,omitempty"`
	// For is how long an exhausted subscription stays marked, such as 5h
	// or 2d; empty for until it is marked available.
	For string `json:"for,omitempty"`
}

// At is a size of model and a reasoning effort.
type At struct {
	Size   string `json:"size"`
	Effort string `json:"effort"`
}

// Subscriptions is what the cube's drones run on: the size and effort of a
// drone for which none is named, and the subscription list with the state
// of each.
type Subscriptions struct {
	Sizes   []string `json:"sizes"`   // the smallest first
	Efforts []string `json:"efforts"` // the lowest first
	// Directive is what a directive of the Queen's runs at, and Request
	// what a drone does that a drone asks for.
	Directive At             `json:"directive"`
	Request   At             `json:"request"`
	List      []Subscription `json:"subscriptions"` // in the order they are used
	// Text, when set, is for the caller to read: what a change means.
	Text string `json:"text,omitempty"`
}

// Subscription is one subscription and its state.
type Subscription struct {
	Name      string            `json:"name"`
	Harness   string            `json:"harness"`
	Vendor    string            `json:"vendor"`
	Config    string            `json:"config,omitempty"`
	Models    map[string]string `json:"models"`
	Exhausted bool              `json:"exhausted"`
	Until     time.Time         `json:"until,omitzero"` // when its quota is back, if that is known
	// ExhaustedModels are the models that are marked by themselves, by
	// name.
	ExhaustedModels []ExhaustedModel `json:"exhausted_models,omitempty"`
	// Problem says why no body can come from the subscription as it is
	// written.
	Problem string `json:"problem,omitempty"`
	Live    int    `json:"live"` // drones that run on it now
}

// ExhaustedModel is a model of a subscription that has no quota left.
type ExhaustedModel struct {
	Model string    `json:"model"`
	Until time.Time `json:"until,omitzero"` // when its quota is back, if that is known
}

// UsageRequest asks what was used: by the whole cube, or under one
// directive the Queen started.
type UsageRequest struct {
	Directive string `json:"directive,omitempty"`
}

// Usage is what was used, by subscription and by directive.
type Usage struct {
	Subscriptions []Used `json:"subscriptions"`
	Directives    []Used `json:"directives"`
}

// Used is what ran for one subscription or one directive.
type Used struct {
	Name    string  `json:"name"`
	Started int     `json:"started"` // bodies that were started
	Live    int     `json:"live"`    // of those, the ones that run now
	Hours   float64 `json:"hours"`   // the time its bodies have run, added up
}

// HookRequest is a harness hook's input, passed on as it came.
type HookRequest struct {
	Harness string          `json:"harness"`
	Event   string          `json:"event"`
	Input   json.RawMessage `json:"input,omitempty"`
}

// HookResponse is what the hook process prints.
type HookResponse struct {
	Stdout string `json:"stdout,omitempty"`
}

// Listing is the overview `borg ls` shows.
type Listing struct {
	Cube string `json:"cube"`
	// Dir is the cube's directory, where a directive starts that names
	// no other place; empty when the cube has none.
	Dir string `json:"dir,omitempty"`
	// Start is what a directive of the Queen's runs on for which she
	// names nothing.
	Start Runs `json:"start"`
	// Workflows are the names of the workflows there are.
	Workflows  []string    `json:"workflows,omitempty"`
	Directives []Directive `json:"directives"` // a requested directive follows the one it was requested from
	Areas      []Area      `json:"areas"`
}

// Runs is what a drone runs on.
type Runs struct {
	Size   string `json:"size,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Harness and Model are empty when no subscription has a model of
	// the size and quota left. Subscription is the one whose account the
	// drone runs on; empty for the harness's own account.
	Harness      string `json:"harness,omitempty"`
	Model        string `json:"model,omitempty"`
	Subscription string `json:"subscription,omitempty"`
}

// Area is one area in a listing.
type Area struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Projects are the directories the area covers, on the machine Host;
	// on the Queen's when that is empty.
	Projects []string `json:"projects,omitempty"`
	Host     string   `json:"host,omitempty"`
}

// Directive is one directive in a listing, with its drones.
type Directive struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	Asker     string    `json:"asker"`
	Parent    string    `json:"parent,omitempty"`
	Depth     int       `json:"depth"` // 1 for a directive the Queen started
	Area      string    `json:"area,omitempty"`
	Size      string    `json:"size,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	Dir       string    `json:"dir"`
	Host      string    `json:"host,omitempty"` // the machine Dir lies on; empty for the Queen's
	Created   time.Time `json:"created"`
	Grants    []string  `json:"grants,omitempty"`
	Workflow  string    `json:"workflow,omitempty"` // of a directive the Queen started
	Waiting   int       `json:"waiting"`            // mail not yet handed to its drone
	Items     int       `json:"items"`              // open inbox items
	Drones    []Drone   `json:"drones"`             // live ones only
}

// Drone is one live drone in a listing.
type Drone struct {
	Designation string `json:"designation"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	// Subscription is the subscription whose account the drone runs on,
	// and Size the size its model was picked at; Size is empty for a
	// drone whose model was named outright. Effort is the effort it was
	// started at.
	Subscription string `json:"subscription,omitempty"`
	Size         string `json:"size,omitempty"`
	Effort       string `json:"effort,omitempty"`
	// Question is set for a body that answers one question for the
	// directive's drone; CloneOf names the drone it is a clone of.
	Question int64  `json:"question,omitempty"`
	CloneOf  string `json:"clone_of,omitempty"`
	// Outside is what content from outside the machine the session read
	// first; no grant holds for a session that read some.
	Outside  string `json:"outside,omitempty"`
	Activity string `json:"activity"` // from its hooks
	Status   string `json:"status"`   // what the harness reports to Rex
	// StatusDetail says what a blocked drone waits for, in the harness's
	// words.
	StatusDetail string `json:"status_detail,omitempty"`
	// Host is the machine whose Rex server holds the drone's block; empty
	// for the Queen's.
	Host       string    `json:"host,omitempty"`
	RexSession string    `json:"rex_session"`
	RexBlock   string    `json:"rex_block"`
	StartedAt  time.Time `json:"started_at"`
}

// Event is one line of the change stream.
type Event struct {
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"` // such as directive.created, drone.started, drone.ended
	Directive string    `json:"directive,omitempty"`
	Drone     string    `json:"drone,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}
