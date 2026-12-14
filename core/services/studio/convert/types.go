// Package convert turns what the old chat, agents, tasks, skills and
// connectors left on disk and in the database into the definitions of the chats:
// saved agents, triggers, personal and shared skills and chats. It reads the old data with its own structs, so it needs none of the
// code that is removed, and it never deletes or changes what it reads.
//
// A run is safe to repeat. Each source item that was converted is marked, and
// is not converted again; one that failed is tried again at the next run, with
// its error in the report. Nothing converted runs, answers or acts by itself:
// triggers are made switched off.
package convert

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// Kinds of item in a report.
const (
	KindAgent     = "agent"
	KindTrigger   = "trigger"
	KindSkill     = "skill"
	KindChat      = "chat"
	KindConnector = "connector"
)

// ReasonNoOwner is the reason of an item of no user on a server with accounts
// and no legacy owner (LOCALAI_AUTH_LEGACY_OWNER): nobody can see it.
const ReasonNoOwner = "the item has no owner: make it again in the new pages"

// Statuses of an item.
const (
	StatusConverted = "converted"
	StatusSkipped   = "skipped" // already converted, or nothing to do
	StatusFailed    = "failed"  // tried again at the next run
	StatusDropped   = "dropped" // has no counterpart, on purpose
)

// Item is one line of a report. Reason names what was dropped or what went
// wrong. It never holds a secret or the text of a prompt.
type Item struct {
	Kind   string `json:"kind"`
	User   string `json:"-"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Report is the outcome of a run.
type Report struct {
	At    time.Time `json:"at"`
	Items []Item    `json:"items"`
	// Notable lists the items of a run that are news to their user: converted or
	// dropped for the first time, or failed with a reason the report before did
	// not hold. It is what a notification is about, and it is not stored.
	Notable []Item `json:"-"`
}

// Counts returns how many items have each status.
func (r Report) Counts() map[string]int {
	c := map[string]int{}
	for _, i := range r.Items {
		c[i.Status]++
	}
	return c
}

// Unowned returns how many items were left because they have no owner.
func (r Report) Unowned() int {
	n := 0
	for _, i := range r.Items {
		if i.User == "" && i.Reason == ReasonNoOwner {
			n++
		}
	}
	return n
}

// ForUser returns the items of one user, as a report.
func (r Report) ForUser(user string) Report {
	out := Report{At: r.At}
	for _, i := range r.Items {
		if i.User == user {
			out.Items = append(out.Items, i)
		}
	}
	return out
}

// Users lists the users the report has items for.
func (r Report) Users() []string {
	seen := map[string]bool{}
	var out []string
	for _, i := range r.Items {
		if !seen[i.User] {
			seen[i.User] = true
			out = append(out, i.User)
		}
	}
	return out
}

// Sources says where the old data is.
type Sources struct {
	// StateDir is the state directory of the old agent pool; DataDir the data
	// directory that held the task files (often the same).
	StateDir, DataDir string
	// DB is the auth database that held the tables of distributed mode and the
	// chat history. Nil when the server has none.
	DB *gorm.DB
	// AuthEnabled says whether users have accounts. Without it every old item
	// belongs to the one anonymous user.
	AuthEnabled bool
	// RootOwner is the user that owns the items of no user: the legacy owner
	// (LOCALAI_AUTH_LEGACY_OWNER), who keeps the storage created while auth was
	// off. Empty: with accounts, such items are not converted.
	RootOwner string
	// Zone is the IANA name of the zone the old cron tasks ran in, the server's
	// local zone. It is empty when that zone is UTC or cannot be named; then
	// ZoneNote says what the report tells about it. See LocalZone.
	Zone, ZoneNote string
}

// ErrNameTaken means a target already has an agent with the name.
var ErrNameTaken = errors.New("convert: the name is taken")

// ErrInvalid means a target refused an item for good: its name, size or form
// is not valid there. The item is dropped, not tried again.
var ErrInvalid = errors.New("convert: the item is not valid")

// ErrCollectionsUnavailable means the collections cannot be listed now (the
// service is off or has not started). An agent that needs a collection grant is
// then left for the next run.
var ErrCollectionsUnavailable = errors.New("convert: the collections are not available")

// ErrConnectorsUnavailable means a connector binding cannot be made now: the
// connectors are off, or the add-on of the platform is not installed or not
// running. The binding is made at a start where it is.
var ErrConnectorsUnavailable = errors.New("convert: the connectors are not available")

// AgentIn is a saved agent to make.
type AgentIn struct {
	Name, Description, Instructions, Model string
	Collections, Skills                    []string
	// Connectors are the IDs of MCP connectors the agent names, made before it.
	Connectors []string
}

// MCPIn is an MCP connector to make, switched off. Transport is "http" or
// "stdio". Token and Env are secrets: the target seals them, and nothing in a
// report holds them.
type MCPIn struct {
	Name, Transport, URL, Token, Command string
	Args                                 []string
	Env                                  map[string]string
}

// ConnectorIn is a connector binding to make, switched off, for an agent that
// is already saved. Token is a secret: the target seals it, and nothing in a
// report holds it.
type ConnectorIn struct {
	Name, Kind, Token, AgentID string
	// Allow lists the senders that may talk to the bot (chat IDs or @names).
	Allow []string
}

// TriggerIn is a schedule trigger to make, switched off.
type TriggerIn struct {
	Name, Prompt, Model, Schedule, AgentID string
	// TZ is the zone of Schedule; empty is UTC.
	TZ string
}

// EntryIn is one line of a transcript to import.
type EntryIn struct {
	Role, Text string
	At         time.Time
}

// ChatIn is a chat to import.
type ChatIn struct {
	Title, Model     string
	Created, Updated time.Time
	Entries          []EntryIn
}

// Targets is where converted things go. The application implements it over the
// services of the chats; a test implements it with fakes. user is the owner as
// the old data named it: "" is the user of a server with no accounts.
type Targets interface {
	UserExists(ctx context.Context, user string) (bool, error)
	// Collections lists the names of the user's collections. It returns an error
	// wrapping ErrCollectionsUnavailable when the service is off or not started.
	Collections(ctx context.Context, user string) ([]string, error)
	// SaveAgent returns the new ID, or an error wrapping ErrNameTaken.
	SaveAgent(ctx context.Context, user string, in AgentIn) (string, error)
	// CreateTrigger returns an error wrapping ErrNameTaken when the user has a
	// trigger with the name, or ErrInvalid.
	CreateTrigger(ctx context.Context, user string, in TriggerIn) error
	SkillExists(ctx context.Context, user string, shared bool, name string) (bool, error)
	WriteSkill(ctx context.Context, user string, shared bool, name, description, body string) error
	ImportChat(ctx context.Context, user string, in ChatIn) error
	// DiscardChat deletes the chats of the user with this title and creation
	// time: what an import that a crash cut short left behind.
	DiscardChat(ctx context.Context, user, title string, created time.Time) error
	// IsAdmin says whether the user may have a local MCP command. A server with
	// no accounts has one user, who is the administrator.
	IsAdmin(ctx context.Context, user string) (bool, error)
	// CreateMCPConnector makes a switched-off connector of the user and returns
	// its ID, or an error wrapping ErrNameTaken or ErrInvalid.
	CreateMCPConnector(ctx context.Context, user string, in MCPIn) (string, error)
	// CreateConnector makes a switched-off connector binding of the user and
	// returns its ID, or an error wrapping ErrInvalid (for good) or
	// ErrConnectorsUnavailable (it may pass).
	CreateConnector(ctx context.Context, user string, in ConnectorIn) (string, error)
}

// SkillRec is a skill as a target stores it (used by tests of the targets).
type SkillRec struct{ Name, Description, Body string }

// MaxMessages is how many messages of one old conversation are imported (the newest).
const MaxMessages = 5000

// Marks remembers what was converted and keeps reports.
type Marks interface {
	// Ref returns what a source item became, and whether it was converted.
	Ref(ctx context.Context, key string) (string, bool, error)
	Mark(ctx context.Context, key, ref string) error
	SaveReport(ctx context.Context, r Report) error
	// Report returns the stored report, with every user's items.
	Report(ctx context.Context) (Report, bool, error)
}
