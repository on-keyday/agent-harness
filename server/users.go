package server

import (
	"cmp"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// Users (docs/superpowers/specs/2026-12-29-users-design.md): a user is a
// credential task marked IsUser, whose expiry is optional. Every task records the user it
// belongs to in TaskEntry.Owner, all-zero for the operator. The owner is written
// at creation and inherited from the creator; it is not derived from the parent
// links, which a prune can break. It decides where a task may run and what stops
// with the user, and grants nothing.

var (
	// ErrUserNameTaken: another user has the name.
	ErrUserNameTaken = errors.New("another user has that name")
	// ErrCreatorGone: the creating task's record was pruned before its child
	// was inserted, so whose child it would be is unknown.
	ErrCreatorGone = errors.New("the creating task's record is gone")
)

var userNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// userNameProblem is why name cannot be a user's, "" when it can. "operator"
// is the word runner assignment uses for the tasks no user owns.
func userNameProblem(name string) string {
	switch {
	case !userNameRE.MatchString(name):
		return "a user's name is 1 to 32 characters: a-z first, then a-z, 0-9 or -"
	case name == "operator":
		return `"operator" is not a user's name`
	}
	return ""
}

func isZeroOwner(o protocol.TaskID) bool { return o.Id == ([16]byte{}) }

// ownerOfLocked is whose child a task created by creator is. Caller holds s.mu.
func (s *TaskStore) ownerOfLocked(creator protocol.TaskID) (protocol.TaskID, error) {
	if isZeroOwner(creator) {
		return protocol.TaskID{}, nil
	}
	c, ok := s.tasks[hex.EncodeToString(creator.Id[:])]
	if !ok {
		return protocol.TaskID{}, ErrCreatorGone
	}
	return c.Owner, nil
}

// OwnerOf is the user task id (hex) belongs to; zero for the operator's, and
// for one the store does not hold.
func (s *TaskStore) OwnerOf(idHex string) protocol.TaskID {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e, ok := s.tasks[idHex]; ok {
		return e.Owner
	}
	return protocol.TaskID{}
}

// placing is what a runner pick for a start is asked with: the task taskHex
// ("" or an id not in the store yet for one being created) and its owner, which
// for a new task is its creator's.
func (s *TaskStore) placing(taskHex string, creator protocol.TaskID) placedTask {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e, ok := s.tasks[taskHex]; ok {
		return placedTask{id: taskHex, owner: e.Owner}
	}
	p := placedTask{id: taskHex}
	if c, ok := s.tasks[hex.EncodeToString(creator.Id[:])]; ok {
		p.owner = c.Owner
	}
	return p
}

// ownerLiveLocked: the operator always is; a user is while its row is active
// and its expiry, if it has one, ahead, with or without a key of its own (an
// OIDC user has none). The expiry is compared here because the deadline watcher
// that ends the row runs a moment after it.
// Caller holds s.mu.
func (s *TaskStore) ownerLiveLocked(owner protocol.TaskID, now time.Time) bool {
	if isZeroOwner(owner) {
		return true
	}
	u, ok := s.tasks[hex.EncodeToString(owner.Id[:])]
	return ok && u.IsUser && u.userLive(now)
}

// OwnerLive reports whether owner may still start things: false once the user
// is disabled (U11) or past its expiry, or its row is gone.
func (s *TaskStore) OwnerLive(owner protocol.TaskID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ownerLiveLocked(owner, time.Now())
}

func (e *TaskEntry) userLive(now time.Time) bool {
	return e.Status == protocol.TaskStatus_Active && !e.expired(now)
}

// expired reports a credential past its expiry; a user may have none.
func (e *TaskEntry) expired(now time.Time) bool {
	return !(e.IsUser && e.ExpiresAt.IsZero()) && !e.ExpiresAt.After(now)
}

// ErrUserExpired: the user was ended by its expiry, so changing that means
// making it live again (TaskHandler.reviveUser).
var ErrUserExpired = errors.New("the user has expired")

// SetUserExpiry writes when user id stops by itself; zero = never. A live user
// stays connected and a disabled one stays disabled. One the expiry has ended
// is answered ErrUserExpired, with nothing written.
func (s *TaskStore) SetUserExpiry(p gate.Permit[gate.Rekey], id string, expiresAt time.Time) error {
	if !p.Covers(id, 0) {
		return ErrNoSuchTask
	}
	s.mu.Lock()
	e, ok := s.tasks[id]
	if !ok || !e.IsUser {
		s.mu.Unlock()
		return ErrNoSuchTask
	}
	if e.Status != protocol.TaskStatus_Active && e.EndReason == protocol.EndReason_Expired {
		s.mu.Unlock()
		return ErrUserExpired
	}
	e.ExpiresAt = expiresAt
	if s.wal != nil {
		ev := WALEvent{Type: "user_expiry_changed", TaskID: id, ExpiresAtNs: expiryToWAL(expiresAt), Ts: time.Now().UnixNano()}
		if err := s.wal.Write(ev); err != nil {
			slog.Error("WAL write failed", "op", "user_expiry_changed", "task_id", id, "err", err)
		}
	}
	s.mu.Unlock()
	s.deadlineSet(true)
	return nil
}

// actorHasOwner reports a caller that is a user or a user's task. One that may
// not read a topic, and wrote nothing on it, is told the topic does not exist:
// that it does would say another user's task is there.
func (h *TaskHandler) actorHasOwner(p gate.Principal) bool {
	actor := p.Actor()
	return !isZeroOwner(h.Tasks.OwnerOf(hex.EncodeToString(actor.Id[:])))
}

// UserName is the name of the user owner, "" when there is no such user.
func (s *TaskStore) UserName(owner protocol.TaskID) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if u, ok := s.tasks[hex.EncodeToString(owner.Id[:])]; ok && u.IsUser {
		return u.Name
	}
	return ""
}

// IsUser reports whether idHex is a user's row.
func (s *TaskStore) IsUser(idHex string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.tasks[idHex]
	return ok && u.IsUser
}

// userRow is a user as the login requests need it.
type userRow struct {
	ID     string // 32 hex
	Name   string
	Live   bool
	HasKey bool // a key of its own, besides logins
}

// Users is every user, disabled ones included, by name.
func (s *TaskStore) Users() []userRow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	var out []userRow
	for id, t := range s.tasks {
		if t.IsUser {
			out = append(out, userRow{ID: id, Name: t.Name, Live: t.userLive(now), HasKey: t.CredentialPubKey != [32]byte{}})
		}
	}
	slices.SortFunc(out, func(a, b userRow) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return out
}

// userNameTakenLocked reports a user other than exceptHex with name, disabled
// ones included. Caller holds s.mu.
func (s *TaskStore) userNameTakenLocked(name, exceptHex string) bool {
	for id, t := range s.tasks {
		if t.IsUser && t.Name == name && id != exceptHex {
			return true
		}
	}
	return false
}

// ownsOtherLocked reports a task other than its own row that names user idHex
// as owner. Caller holds s.mu.
func (s *TaskStore) ownsOtherLocked(idHex string) bool {
	owner := taskIDFromHex(idHex)
	for id, t := range s.tasks {
		if id != idHex && t.Owner == owner {
			return true
		}
	}
	return false
}

// boundToOwner is g as a task of owner may hold it: UserMaskedCaps removed and
// no global rank. The operator's tasks are not bounded. The handlers refuse such
// a grant by name (ownedGrantProblem); this is the store's last line, for the
// writes that carry a grant recorded earlier (a schedule, an issue decision).
func boundToOwner(owner protocol.TaskID, g authority.Grant) authority.Grant {
	if isZeroOwner(owner) {
		return g
	}
	g.Caps &^= authority.UserMaskedCaps
	g.DelegateCaps &^= authority.UserMaskedCaps
	g.Scope = g.Scope.WithinOwner()
	g.DelegateScope = g.DelegateScope.WithinOwner()
	return g
}

// boundAuthority applies boundToOwner to what e holds. Caller holds the store's
// lock and writes the record after it.
func (e *TaskEntry) boundAuthority() {
	g := boundToOwner(e.Owner, authority.Grant{Caps: e.Capabilities, Scope: e.Scope, DelegateCaps: e.DelegateCaps, DelegateScope: e.DelegateScope})
	e.Capabilities, e.Scope, e.DelegateCaps, e.DelegateScope = g.Caps, g.Scope, g.DelegateCaps, g.DelegateScope
}

// ownedGrantProblem is why a task of a user may not be given these halves, ""
// when it may: masked names the bits, msg says a global reach. Pass zero values
// for a half that is not written.
func ownedGrantProblem(caps, delegate protocol.Capability, scopes ...authority.Scope) (masked protocol.Capability, msg string) {
	if m := (caps | delegate) & authority.UserMaskedCaps; m != 0 {
		return m, "a user, or a task a user owns, can never hold " + authority.CapsLabel(m)
	}
	for _, s := range scopes {
		if s.ReachesEveryone() {
			return 0, "a user, or a task a user owns, cannot be given a global scope: use subtree, and name the ids of single tasks to share"
		}
	}
	return 0, ""
}

// checkUserLocked refuses a user whose name is malformed or another user's.
// Caller holds s.mu.
func (c *credentialFields) checkUserLocked(s *TaskStore) error {
	if !c.user {
		return nil
	}
	if why := userNameProblem(c.name); why != "" {
		return errors.New(why)
	}
	if s.userNameTakenLocked(c.name, "") {
		return ErrUserNameTaken
	}
	return nil
}

// ErrOwnerRefused is a move that would give a subtree to an owner who may not
// have it (SetParentStatus.owner_refused).
var ErrOwnerRefused = errors.New("set_parent: the subtree cannot belong to that owner")

// subtreeLocked is rootHex and every task under it. Caller holds s.mu.
func (s *TaskStore) subtreeLocked(rootHex string) []*TaskEntry {
	children := make(map[string][]string, len(s.tasks))
	for id, t := range s.tasks {
		if !isZeroOwner(t.CreatorTaskID) {
			p := hex.EncodeToString(t.CreatorTaskID.Id[:])
			children[p] = append(children[p], id)
		}
	}
	under := map[string]bool{}
	authority.DescendantsOf(children, rootHex, under)
	out := make([]*TaskEntry, 0, len(under))
	for id := range under {
		if e, ok := s.tasks[id]; ok {
			out = append(out, e)
		}
	}
	return out
}

// checkMoveLocked is the refusal of a move that makes owner the subtree's
// (users spec §4.3): a task in it runs where owner is not served, or holds what
// a user's task may not. serves may be nil (tests without runners).
// Caller holds s.mu.
func checkMoveLocked(subtree []*TaskEntry, owner protocol.TaskID, serves func(runner protocol.RunnerID, owner protocol.TaskID) bool) error {
	for _, e := range subtree {
		if e.Owner == owner {
			continue
		}
		live := e.Status == protocol.TaskStatus_Running || e.Status == protocol.TaskStatus_Detached || e.Status == protocol.TaskStatus_Held
		if live && serves != nil && !serves(e.AssignedTo, owner) {
			return fmt.Errorf("%w: task %s runs on a runner that does not serve it", ErrOwnerRefused, short(e.ID))
		}
		if isZeroOwner(owner) {
			continue
		}
		if _, why := ownedGrantProblem(e.Capabilities, e.DelegateCaps, e.Scope, e.DelegateScope); why != "" {
			return fmt.Errorf("%w: task %s: %s", ErrOwnerRefused, short(e.ID), why)
		}
	}
	return nil
}

// setOwnerLocked gives each task of subtree to owner, one record per change.
// Caller holds s.mu.
func (s *TaskStore) setOwnerLocked(subtree []*TaskEntry, owner protocol.TaskID) {
	for _, e := range subtree {
		if e.Owner == owner {
			continue
		}
		e.Owner = owner
		if s.wal != nil {
			if err := s.wal.Write(WALEvent{Type: "task_owner_changed", TaskID: e.ID, Owner: ownerToWAL(owner)}); err != nil {
				slog.Error("WAL write failed", "op", "task_owner_changed", "task_id", e.ID, "err", err)
			}
		}
	}
}

func ownerToWAL(o protocol.TaskID) string {
	if isZeroOwner(o) {
		return ""
	}
	return hex.EncodeToString(o.Id[:])
}

func ownerFromWAL(taskID, h string) protocol.TaskID {
	var o protocol.TaskID
	if h == "" {
		return o
	}
	raw, err := hex.DecodeString(h)
	if err != nil || len(raw) != len(o.Id) {
		// Not read as the operator's: an owner no user has starts nothing.
		slog.Error("WAL: a task's owner does not decode; it belongs to no user until the operator moves it", "task_id", taskID)
		for i := range o.Id {
			o.Id[i] = 0xff
		}
		return o
	}
	copy(o.Id[:], raw)
	return o
}

// maxServedUsers bounds a runner's list: it rides one control message.
const maxServedUsers = 16

// servedOwners is whose tasks a runner takes (U9), recorded on its enrolled
// key. The zero value is the operator's only (U10): what a record that says
// nothing, and a runner without an enrolled key, mean.
type servedOwners struct {
	notOperator bool
	users       []protocol.TaskID
}

func (v servedOwners) takes(owner protocol.TaskID) bool {
	if isZeroOwner(owner) {
		return !v.notOperator
	}
	return slices.Contains(v.users, owner)
}

func (v servedOwners) wire() protocol.RunnerServes {
	var w protocol.RunnerServes
	w.SetOperator(!v.notOperator)
	w.SetUsers(append([]protocol.TaskID(nil), v.users...))
	return w
}

// servedFromWire reads a request's list against the store: every id must be a
// user's row.
func (h *TaskHandler) servedFromWire(w protocol.RunnerServes) (servedOwners, error) {
	v := servedOwners{notOperator: !w.Operator()}
	for _, u := range w.Users {
		if !h.Tasks.IsUser(hex.EncodeToString(u.Id[:])) {
			return servedOwners{}, fmt.Errorf("%s is no user", hex.EncodeToString(u.Id[:]))
		}
		if !slices.Contains(v.users, u) {
			v.users = append(v.users, u)
		}
	}
	if len(v.users) > maxServedUsers {
		return servedOwners{}, fmt.Errorf("at most %d users, got %d", maxServedUsers, len(v.users))
	}
	return v, nil
}

// placedTask is the task a runner is picked for: its id (hex, "" for one that
// does not exist yet) and the user it belongs to. Registry's picks take it
// whole, so none can be asked without an owner.
type placedTask struct {
	id    string
	owner protocol.TaskID
}

func placedOf(t TaskEntry) placedTask { return placedTask{id: t.ID, owner: t.Owner} }

// runnerServes reports whether the connected runner r takes owner's tasks: the
// check a move between owners makes of a task already running there.
func (r *Registry) runnerServes(id protocol.RunnerID, owner protocol.TaskID) bool {
	e, ok := r.GetByIdentity(id)
	if !ok {
		// Not connected: nothing says it does. The task's record keeps the key.
		if host, known := r.HostOf(id); known {
			return r.serves(host.Key).takes(owner)
		}
		return false
	}
	return r.serves(e.Key).takes(owner)
}

// lastRunner is the connected runner t runs on or last ran on. An ended task's
// is its runner only while that still serves t's owner: `runner serves` leaves a
// running task where it is, and an ended one has nothing left there to keep.
func (r *Registry) lastRunner(t TaskEntry) (RunnerEntry, bool) {
	e, ok := r.GetByIdentity(t.AssignedTo)
	if ok && scheduleTerminal(t.Status) && !r.serves(e.Key).takes(t.Owner) {
		return RunnerEntry{}, false
	}
	return e, ok
}

// serves is whose tasks the runner on key takes, read from the enrolled keys at
// each question, so `runner serves` applies to the next placement.
func (r *Registry) serves(key ed25519.PublicKey) servedOwners {
	if r.ServesOf == nil || key == nil {
		return servedOwners{}
	}
	return r.ServesOf(key)
}

// userEnded closes what a disabled or expired user's credentials still hold open (U11):
// their connections, which already hold nothing (CredentialLive reads the
// user), and the data-plane grants they minted.
func (s *Server) userEnded(idHex string) {
	owner := taskIDFromHex(idHex)
	for _, t := range s.tasks.List(0) {
		if t.Kind != protocol.TaskKind_Credential || t.IsUser || t.Owner != owner {
			continue
		}
		s.dropStaleCredentialConns(t.ID)
		if !s.credentialRevived(t.ID) {
			s.revokeDataPlaneForTask(t.ID)
		}
	}
}

// ownsSchedule reports a schedule that belongs to user idHex: `user rm` is
// refused while one does.
func (s *Server) ownsSchedule(idHex string) bool {
	if s.cfg.Schedules == nil {
		return false
	}
	owner := taskIDFromHex(idHex)
	for _, sc := range s.cfg.Schedules.List() {
		if scheduleOwner(s.tasks, sc) == owner {
			return true
		}
	}
	return false
}

// scheduleOwner is whose schedule sc is: its bound task's owner, while it has
// none its creator's, and once that is pruned too the owner recorded.
func scheduleOwner(tasks *TaskStore, sc Schedule) protocol.TaskID {
	if sc.State == protocol.ScheduleTaskState_Bound {
		if t, ok := tasks.Get(sc.TaskID); ok {
			return t.Owner
		}
	}
	if t, ok := tasks.Get(sc.Creator); ok {
		return t.Owner
	}
	return sc.Owner
}

// scheduleMoveProblem is why the schedules of the tasks in moved cannot become
// owner's with them, "" when they can: one stores a grant a user's may not hold.
func (h *TaskHandler) scheduleMoveProblem(moved map[string]bool, owner protocol.TaskID) string {
	if h.Sched == nil || h.Sched.Store == nil {
		return ""
	}
	for _, sc := range h.Sched.Store.List() {
		of := sc.Creator
		if sc.State == protocol.ScheduleTaskState_Bound {
			of = sc.TaskID
		}
		if !moved[of] {
			continue
		}
		if why := ownedStoredGrantProblem(owner, sc.Grant); why != "" {
			return "schedule " + short(sc.ID) + ": " + why
		}
	}
	return ""
}

// recordScheduleOwner writes owner to the schedules the tasks in moved created,
// for when their creator is pruned; until then scheduleOwner reads the creator.
func (h *TaskHandler) recordScheduleOwner(moved map[string]bool, owner protocol.TaskID) {
	if h.Sched == nil || h.Sched.Store == nil {
		return
	}
	for _, sc := range h.Sched.Store.List() {
		if !moved[sc.Creator] || sc.Owner == owner {
			continue
		}
		err := h.Sched.Store.Update(sc.ID, func(s *Schedule) error { s.Owner = owner; return nil })
		if err != nil && !errors.Is(err, ErrScheduleNotFound) {
			slog.Error("set_parent: a schedule's new owner was not recorded", "schedule", sc.ID, "err", err)
		}
	}
}

// ownedStoredGrantProblem is ownedGrantProblem for a grant stored to be used
// later, by a schedule that belongs to owner.
func ownedStoredGrantProblem(owner protocol.TaskID, g authority.Grant) string {
	if isZeroOwner(owner) {
		return ""
	}
	_, why := ownedGrantProblem(g.Caps, g.DelegateCaps, g.Scope, g.DelegateScope)
	return why
}

// shownTo is v as a caller that belongs to owner reads it: the operator's side
// all of it, a user only whether it is itself served.
func (v servedOwners) shownTo(owner protocol.TaskID) protocol.RunnerServes {
	if isZeroOwner(owner) {
		return v.wire()
	}
	only := servedOwners{notOperator: true}
	if v.takes(owner) {
		only.users = []protocol.TaskID{owner}
	}
	return only.wire()
}
