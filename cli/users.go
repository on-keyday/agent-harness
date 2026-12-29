package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Users (docs/superpowers/specs/2026-12-29-users-design.md): a user is a
// credential task with no expiry, whose tasks belong to it. The verbs reuse a
// credential's requests (issue, re-key, cancel, prune); this file is what they
// add, and how a task's owner is shown. Every surface goes through it.

// UserNames is the users of one listing by id.
type UserNames map[protocol.TaskID]string

// UserNamesIn reads the users among tasks.
func UserNamesIn(tasks []protocol.TaskInfo) UserNames {
	names := UserNames{}
	for i := range tasks {
		if tasks[i].IsUser() {
			names[tasks[i].Id] = taskNameText(tasks[i].Name)
		}
	}
	return names
}

// Label is how an owner is shown: "operator" for the zero owner, the user's
// name, or its id8 when the listing does not carry the user's row.
func (n UserNames) Label(owner protocol.TaskID) string {
	if isZeroTaskID(owner) {
		return OperatorOwner
	}
	if name := n[owner]; name != "" {
		return name
	}
	return hex.EncodeToString(owner.Id[:4])
}

// OperatorOwner is the owner of every task no user owns, as --user, --serves
// and `runner serves` spell it. No user may take the name.
const OperatorOwner = "operator"

// userColumn is a human row's user=, printed only on a user's own tasks: the
// operator's tasks belong to nobody, which is an absence.
func userColumn(owner protocol.TaskID, names UserNames) string {
	if isZeroTaskID(owner) {
		return ""
	}
	return "  user=" + names.Label(owner)
}

// ServesLabel is whose tasks a runner takes: "operator", users' names, or
// "nobody".
func ServesLabel(s protocol.RunnerServes, names UserNames) string {
	parts := ServesList(s, names)
	if len(parts) == 0 {
		return "nobody"
	}
	return strings.Join(parts, ",")
}

// ServesList is ServesLabel's parts, never nil.
func ServesList(s protocol.RunnerServes, names UserNames) []string {
	parts := []string{}
	if s.Operator() {
		parts = append(parts, OperatorOwner)
	}
	for _, u := range s.Users {
		parts = append(parts, names.Label(u))
	}
	return parts
}

// ServesWords is the list in the words `runner serves` takes, ids whole.
func ServesWords(s protocol.RunnerServes) []string {
	parts := []string{}
	if s.Operator() {
		parts = append(parts, OperatorOwner)
	}
	for _, u := range s.Users {
		parts = append(parts, hex.EncodeToString(u.Id[:]))
	}
	return parts
}

// userIDsIn finds the users word names in tasks: a full id, or a name. More
// than one match is possible only for a name, when a log restored two.
func userIDsIn(tasks []protocol.TaskInfo, word string) []protocol.TaskID {
	var out []protocol.TaskID
	for i := range tasks {
		t := &tasks[i]
		if t.IsUser() && (hex.EncodeToString(t.Id.Id[:]) == strings.ToLower(word) || string(t.Name) == word) {
			out = append(out, t.Id)
		}
	}
	return out
}

func resolveUserIn(tasks []protocol.TaskInfo, word string) (protocol.TaskID, error) {
	switch ids := userIDsIn(tasks, word); len(ids) {
	case 1:
		return ids[0], nil
	case 0:
		return protocol.TaskID{}, fmt.Errorf("no user %q (user ls lists them)", word)
	default:
		return protocol.TaskID{}, fmt.Errorf("%d users are named %q: give the 32-hex id from user ls", len(ids), word)
	}
}

// ownerIn is resolveUserIn with "operator" as the zero owner.
func ownerIn(tasks []protocol.TaskInfo, word string) (protocol.TaskID, error) {
	if word == OperatorOwner {
		return protocol.TaskID{}, nil
	}
	return resolveUserIn(tasks, word)
}

// allTasks is every task the caller can see, ended ones included: a disabled
// user is one.
func (c *Client) allTasks(ctx context.Context) ([]protocol.TaskInfo, error) {
	lr, err := c.SnapshotFinished(ctx, verb.FinishedAll)
	if err != nil {
		return nil, err
	}
	return lr.Tasks, nil
}

// namesFor is the users' names when some owner in owners needs one. A listing
// that fails leaves the ids, which are right if harder to read.
func (c *Client) namesFor(ctx context.Context, owners []protocol.TaskID) UserNames {
	for _, o := range owners {
		if isZeroTaskID(o) {
			continue
		}
		tasks, err := c.allTasks(ctx)
		if err != nil {
			return nil
		}
		return UserNamesIn(tasks)
	}
	return nil
}

// OnlyUser narrows this client's `ls` forms to one owner's tasks (`ls --user`):
// a user's name or id, or "operator".
func (c *Client) OnlyUser(word string) { c.lsUser = word }

// snapshotForLs is the snapshot the `ls` forms print. The names are read from
// it before it is narrowed.
func (c *Client) snapshotForLs(ctx context.Context, finished uint32) (*protocol.ListResultBody, UserNames, error) {
	lr, err := c.SnapshotFinished(ctx, finished)
	if err != nil {
		return nil, nil, err
	}
	names := UserNamesIn(lr.Tasks)
	if c.lsUser == "" {
		return lr, names, nil
	}
	owner, err := ownerIn(lr.Tasks, c.lsUser)
	if err != nil {
		// A disabled user is an ended task, which the default bound may have
		// left out: look once more without it.
		all, aerr := c.allTasks(ctx)
		if aerr != nil {
			return nil, nil, aerr
		}
		if owner, err = ownerIn(all, c.lsUser); err != nil {
			return nil, nil, fmt.Errorf("ls --user: %w", err)
		}
		names = UserNamesIn(all)
	}
	lr.Tasks = TasksOwnedBy(lr.Tasks, owner)
	return lr, names, nil
}

// TasksOwnedBy is the tasks of one owner, in order.
func TasksOwnedBy(tasks []protocol.TaskInfo, owner protocol.TaskID) []protocol.TaskInfo {
	out := []protocol.TaskInfo{}
	for _, t := range tasks {
		if t.Owner == owner {
			out = append(out, t)
		}
	}
	return out
}

// --- the rows ---

// UserRow is one user as `user ls` and the users' screens show it.
type UserRow struct {
	Task     protocol.TaskInfo
	ID       string
	Name     string
	Live     bool
	LiveRuns int // tasks it owns that have not ended, itself not counted
	Owned    int // every task it owns, itself not counted
	Runners  int // connected runners that serve it
	// Access is how it logs in (SnapshotUsers); nil when the caller may not ask.
	Access *protocol.UserLoginsRow
}

// Status is "live" or "disabled".
func (u UserRow) Status() string {
	switch {
	case u.Live:
		return "live"
	case u.Task.EndReason == protocol.EndReason_Expired:
		return "expired"
	}
	return "disabled"
}

// UserRows are the users in a listing, in its order.
func UserRows(lr *protocol.ListResultBody) []UserRow {
	rows := []UserRow{}
	at := map[protocol.TaskID]int{}
	for _, t := range lr.Tasks {
		if t.IsUser() {
			at[t.Id] = len(rows)
			rows = append(rows, UserRow{Task: t, ID: hex.EncodeToString(t.Id.Id[:]), Name: taskNameText(t.Name), Live: !protocol.FinishedStatus(t.Status)})
		}
	}
	for i := range lr.Tasks {
		t := &lr.Tasks[i]
		if r, ok := at[t.Owner]; ok && !t.IsUser() {
			rows[r].Owned++
			if !protocol.FinishedStatus(t.Status) {
				rows[r].LiveRuns++
			}
		}
	}
	for i := range lr.Runners {
		for _, u := range lr.Runners[i].Serves.Users {
			if r, ok := at[u]; ok {
				rows[r].Runners++
			}
		}
	}
	return rows
}

// UserRowLine is one `user ls` row. runners=0 is printed: it is why a user's
// tasks do not start.
func UserRowLine(u UserRow) string {
	return fmt.Sprintf("%s  %-8s  %s  tasks=%d live=%d  runners=%d%s  expires=%s  last_used=%s  caps=%s  scope=%s",
		u.ID, u.Status(), u.Name, u.Owned, u.LiveRuns, u.Runners, userAccessColumn(u.Access), CredentialExpiryLabel(&u.Task), CredentialLastUsedLabel(&u.Task),
		CapsLabel(u.Task.Capabilities), ScopeLabel(u.Task.Scope))
}

// UserListText writes `user ls`; UserListJSON is its --json document.
func UserListText(out io.Writer, rows []UserRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "no users")
	}
	for _, u := range rows {
		fmt.Fprintln(out, UserRowLine(u))
	}
}

type userJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Tasks      int    `json:"tasks"`
	LiveTasks  int    `json:"live_tasks"`
	Runners    int    `json:"runners"`
	ExpiresAt  string `json:"expires_at"` // "never" for a user without an expiry
	LastUsedAt string `json:"last_used_at"`
	Caps       string `json:"caps"`
	Scope      string `json:"scope"`
	// Access is what `user logins --json` prints; null when not shown to the caller.
	Access *userAccessJSON `json:"access"`
}

func UserListJSON(out io.Writer, users []UserRow) error {
	rows := []userJSON{}
	for _, u := range users {
		var access *userAccessJSON
		if u.Access != nil {
			d := userAccessDoc(u)
			access = &d
		}
		rows = append(rows, userJSON{Access: access, ID: u.ID, Name: u.Name, Status: u.Status(), Tasks: u.Owned, LiveTasks: u.LiveRuns, Runners: u.Runners,
			ExpiresAt: CredentialExpiryLabel(&u.Task), LastUsedAt: CredentialLastUsedLabel(&u.Task), Caps: CapsLabel(u.Task.Capabilities), Scope: ScopeLabel(u.Task.Scope)})
	}
	return writeIndented(out, rows)
}

// --- the verbs ---

// `user add` and `user rekey` build a CredentialIssueAction, as the credential
// verbs do; these three read which of the four it is.

// issuesUser reports an action of user add / user rekey.
func issuesUser(a verb.CredentialIssueAction) bool {
	return a.Sub == verb.SubUserAdd || a.Sub == verb.SubUserRekey
}

// rekeys reports an action that gives an existing id a new key.
func rekeys(a verb.CredentialIssueAction) bool {
	return a.Sub == verb.SubRekey || a.Sub == verb.SubUserRekey
}

// issueVerb is the verb as typed, for an error's prefix.
func issueVerb(a verb.CredentialIssueAction) string {
	switch a.Sub {
	case verb.SubUserAdd:
		return "user add"
	case verb.SubUserRekey:
		return "user rekey"
	case verb.SubRekey:
		return "credential rekey"
	}
	return "credential new"
}

// UserLsWith runs user ls.
func UserLsWith(ctx context.Context, c *Client, asJSON bool, out io.Writer) error {
	rows, err := c.SnapshotUsers(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return UserListJSON(out, rows)
	}
	UserListText(out, rows)
	return nil
}

// withUserDefaults fills what `user add` leaves unsaid. A person opens tasks
// that hold caps of their own, so an unnamed half is the most a user may hold
// (authority.UserDefaultCaps), not a credential's nothing.
func withUserDefaults(a verb.CredentialIssueAction) verb.CredentialIssueAction {
	if !a.CapsPresent {
		caps := authority.UserDefaultCaps
		a.Caps, a.CapsPresent = &caps, true
	}
	if !a.DelegateCapsPresent {
		a.DelegateCaps, a.DelegateCapsPresent = a.Caps, true
	}
	return a
}

// UserDisableResult is what `user disable` did.
type UserDisableResult struct {
	ID              string
	Name            string
	AlreadyDisabled bool
	// Live are the tasks the user owns that had not ended; Cancelled how many
	// of them were cancelled (--cancel-tasks).
	Live      int
	Cancelled int
}

// Line is the one result line every surface prints.
func (r UserDisableResult) Line() string {
	s := fmt.Sprintf("user %s (%s): disabled", r.Name, r.ID[:8])
	if r.AlreadyDisabled {
		s = fmt.Sprintf("user %s (%s): already disabled", r.Name, r.ID[:8])
	}
	return s + fmt.Sprintf("; its schedules do not fire and its credentials are refused; tasks still live: %d, cancelled: %d (user enable %s enables it again)",
		r.Live-r.Cancelled, r.Cancelled, r.Name)
}

// UserDisable ends a user's login, then, with cancelTasks, every task it still
// has. In that order: nothing it owns can start one in between.
func UserDisable(ctx context.Context, c *Client, word string, cancelTasks bool) (UserDisableResult, error) {
	tasks, err := c.allTasks(ctx)
	if err != nil {
		return UserDisableResult{}, err
	}
	id, err := resolveUserIn(tasks, word)
	if err != nil {
		return UserDisableResult{}, fmt.Errorf("user disable: %w", err)
	}
	res := UserDisableResult{ID: hex.EncodeToString(id.Id[:]), Name: UserNamesIn(tasks).Label(id)}
	for _, t := range tasks {
		if t.Id == id {
			res.AlreadyDisabled = protocol.FinishedStatus(t.Status)
		}
	}
	if !res.AlreadyDisabled {
		if err := c.Cancel(ctx, res.ID); err != nil {
			return res, fmt.Errorf("user disable: %w", err)
		}
		// What it started between the first listing and the cancel counts too.
		if tasks, err = c.allTasks(ctx); err != nil {
			return res, fmt.Errorf("user disable: %s is disabled, but its tasks could not be listed: %w", res.Name, err)
		}
	}
	var failed []error
	for _, t := range TasksOwnedBy(tasks, id) {
		if t.IsUser() || protocol.FinishedStatus(t.Status) {
			continue
		}
		res.Live++
		if !cancelTasks {
			continue
		}
		tid := hex.EncodeToString(t.Id.Id[:])
		if err := c.Cancel(ctx, tid); err != nil {
			failed = append(failed, fmt.Errorf("cancel %s: %w", tid[:8], err))
			continue
		}
		res.Cancelled++
	}
	return res, errors.Join(failed...)
}

// UserDisableWith runs user disable.
func UserDisableWith(ctx context.Context, c *Client, a verb.UserDisableAction, out io.Writer) error {
	res, err := UserDisable(ctx, c, a.User, a.CancelTasks)
	if res.ID != "" && (err == nil || res.Live > 0) {
		fmt.Fprintln(out, res.Line())
	}
	return err
}

// UserRmWith runs user rm: the row is forgotten, once nothing belongs to it.
func UserRmWith(ctx context.Context, c *Client, word string, out io.Writer) error {
	lr, err := c.SnapshotFinished(ctx, verb.FinishedAll)
	if err != nil {
		return err
	}
	id, err := resolveUserIn(lr.Tasks, word)
	if err != nil {
		return fmt.Errorf("user rm: %w", err)
	}
	for _, u := range UserRows(lr) {
		if u.Task.Id != id {
			continue
		}
		if u.Live {
			return fmt.Errorf("user rm: %s can still log in: user disable %s first", u.Name, u.Name)
		}
		if u.Owned > 0 {
			return fmt.Errorf("user rm: %s still owns %d task(s), %d of them live: prune them first (ls --user %s lists them)", u.Name, u.Owned, u.LiveRuns, u.Name)
		}
		res, err := c.PruneTasks(ctx, time.Time{}, []string{u.ID})
		if err != nil {
			return fmt.Errorf("user rm: %w", err)
		}
		if res.Removed == 0 {
			return fmt.Errorf("user rm: %s was not removed: it still owns a schedule (schedule ls), or something of its own appeared meanwhile", u.Name)
		}
		fmt.Fprintf(out, "user %s (%s): removed\n", u.Name, u.ID[:8])
	}
	return nil
}

// UserIssuedLine is the first line for a user added or re-keyed. No secret.
func UserIssuedLine(a verb.CredentialIssueAction, h CredentialHandover) string {
	what := "added"
	if a.Sub == verb.SubUserRekey {
		what = "re-keyed; the old key stopped"
	}
	line := fmt.Sprintf("user %s: %s, id %s", h.User, what, hex.EncodeToString(h.TaskID.Id[:]))
	if !h.ExpiresAt.IsZero() {
		line += ", expires " + h.ExpiresAt.Format(time.RFC3339)
	}
	return line
}

// UserLoginFragment is the WebUI login for cred: what goes after the page's
// address. It holds the seed.
func UserLoginFragment(cred *connauth.Credential) string { return "#cred=" + cred.Secret() }
