package tui

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/vtgrid"
)

// UsersModel is the TUI's Users screen (&): `user ls` as a list, with n to add
// a user, r to re-key, i to invite, L for a user's links and logins, x to disable, e to
// enable, t to set when the user expires, D to remove, enter to show only that user's tasks, P for the identity
// providers (oidc.go). It asks the server on opening and after each change, because
// a disabled user is an ended task the snapshot may have left out. A generated
// secret goes to the results pane and nowhere else, so the screen closes on it.
type UsersModel struct {
	open   bool
	mode   usersMode
	rows   []cli.UserRow
	cur    int
	status string // the last answer, or why the list could not be read
	bad    bool   // status is a refusal
	// The open form: add takes all three fields, re-key the last two, expiry
	// the ttl alone.
	name   textinput.Model
	pubkey textinput.Model
	ttl    textinput.Model
	// noKey is the add form's choice of an invitation over a key.
	noKey bool
	row   int
	// sub is the row in the links and logins view; confirm that x was pressed
	// on it.
	sub     int
	confirm bool
	w, h    int
}

type usersMode int

const (
	usersList usersMode = iota
	usersAdd
	usersRekey
	usersExpiry
	usersAskDisable
	usersAskRemove
	usersAccess
)

// UserRowsMsg is the list the screen shows.
type UserRowsMsg struct {
	Rows []cli.UserRow
	Err  error
}

func DoUserRows(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := runnerKeyCtx()
		defer cancel()
		rows, err := c.SnapshotUsers(ctx)
		return UserRowsMsg{Rows: rows, Err: err}
	}
}

func NewUsers() UsersModel {
	in := func(width, limit int, ph string) textinput.Model {
		t := textinput.New()
		t.Width, t.CharLimit, t.Placeholder = width, limit, ph
		return t
	}
	return UsersModel{
		name:   in(34, 32, "a-z, digits, -"),
		pubkey: in(66, 64, "64 hex from credential keygen; empty = make a key here"),
		ttl:    in(34, 32, ""),
	}
}

func (m *UsersModel) IsOpen() bool     { return m.open }
func (m *UsersModel) Close()           { m.open = false }
func (m *UsersModel) SetSize(w, h int) { m.w, m.h = w, h }

func (m *UsersModel) Open() { m.open, m.mode, m.status, m.bad = true, usersList, "", false }

func (m *UsersModel) setUsers(rows []cli.UserRow) {
	m.rows = rows
	m.cur = max(0, min(m.cur, len(rows)-1))
	m.sub, m.confirm = max(0, min(m.sub, len(m.accessRows())-1)), false
}

// Selected is the user under the cursor.
func (m *UsersModel) Selected() (cli.UserRow, bool) {
	if m.cur < 0 || m.cur >= len(m.rows) {
		return cli.UserRow{}, false
	}
	return m.rows[m.cur], true
}

func (m *UsersModel) openForm(mode usersMode) {
	m.mode, m.row, m.status, m.bad, m.noKey = mode, 0, "", false, false
	m.name.SetValue("")
	m.pubkey.SetValue("")
	m.ttl.SetValue("")
	m.ttl.Placeholder = map[usersMode]string{usersAdd: "30d, 12h; empty = never", usersRekey: "30d, 12h; empty = as it is", usersExpiry: "30d, 12h, or never"}[mode]
	m.focusRow()
}

// accessRow is one link or login of the selected user, and the verb that
// removes it.
type accessRow struct {
	text, ask string
	words     []string
}

func (m *UsersModel) accessRows() []accessRow {
	u, ok := m.Selected()
	if !ok || u.Access == nil {
		return nil
	}
	var out []accessRow
	for _, l := range u.Access.Links {
		name := string(l.Provider)
		if name == "" {
			name = string(l.Issuer) + " (not configured)"
		}
		who := string(l.Email)
		if who == "" {
			who = string(l.Subject)
		}
		out = append(out, accessRow{"link   " + name + "  " + vtgrid.SanitizeTitle(who, len(who)),
			"unlink " + u.Name + " from " + name + "? the logins through it end", []string{"unlink", u.ID, string(l.Issuer)}})
	}
	for i := range u.Access.Logins {
		l := &u.Access.Logins[i]
		out = append(out, accessRow{fmt.Sprintf("login  %s  %s from %s, until %s", cli.LoginID(l), l.Provider, cli.EnumWireName(l.Surface.String()),
			time.UnixMilli(int64(l.ExpiresAtUnixMs)).Format("2006-01-02 15:04")),
			"end login " + cli.LoginID(l) + " of " + u.Name + "?", []string{"logins", u.ID, "--end", cli.LoginID(l)}})
	}
	return out
}

// fields are the open form's inputs, in order; the add form then has the
// invitation's box, and the last row submits.
func (m *UsersModel) fields() []*textinput.Model {
	switch {
	case m.mode == usersExpiry:
		return []*textinput.Model{&m.ttl}
	case m.mode == usersAdd && m.noKey:
		return []*textinput.Model{&m.name, &m.ttl}
	case m.mode == usersAdd:
		return []*textinput.Model{&m.name, &m.pubkey, &m.ttl}
	}
	return []*textinput.Model{&m.pubkey, &m.ttl}
}

func (m *UsersModel) focusRow() {
	m.name.Blur()
	m.pubkey.Blur()
	m.ttl.Blur()
	if f := m.fields(); m.row < len(f) {
		f[m.row].Focus()
	}
}

// updateForm applies one key to the open form; the words after `user` when it
// is submitted. They go through the command line's own parser.
func (m *UsersModel) updateForm(msg tea.KeyMsg) []string {
	f := m.fields()
	send := len(f)
	if m.mode == usersAdd {
		send++ // the invitation's box
		if m.row == len(f) && msg.String() == " " {
			m.noKey = !m.noKey
			m.row = len(m.fields())
			return nil
		}
	}
	switch msg.String() {
	case "up", "shift+tab":
		m.row = max(0, m.row-1)
		m.focusRow()
		return nil
	case "down", "tab":
		m.row = min(send, m.row+1)
		m.focusRow()
		return nil
	case "enter":
		if m.row < send {
			m.row++
			m.focusRow()
			return nil
		}
		return m.formWords()
	}
	if m.row < len(f) {
		*f[m.row], _ = f[m.row].Update(msg)
		m.status, m.bad = "", false
	}
	return nil
}

func (m *UsersModel) formWords() []string {
	var words []string
	if m.mode == usersAdd {
		name := strings.TrimSpace(m.name.Value())
		if name == "" {
			m.status, m.bad = "a name", true
			return nil
		}
		words = []string{"add", name}
	} else {
		u, ok := m.Selected()
		if !ok {
			return nil
		}
		words = []string{"rekey", u.ID}
		if m.mode == usersExpiry {
			words[0] = "expiry"
		}
	}
	ttl := strings.TrimSpace(m.ttl.Value())
	switch {
	case m.mode == usersExpiry && ttl == "":
		m.status, m.bad = "a time from now, or never", true
		return nil
	case m.mode == usersExpiry && ttl == "never":
		return append(words, "--never")
	case ttl != "":
		words = append(words, "--ttl", ttl)
	}
	if m.mode == usersAdd && m.noKey {
		return append(words, "--invite")
	}
	if pk := strings.TrimSpace(m.pubkey.Value()); pk != "" {
		words = append(words, "--pubkey", pk)
	}
	return words
}

func (m *UsersModel) View() string {
	var b strings.Builder
	mark := func(on bool) string {
		if on {
			return "▸ "
		}
		return "  "
	}
	tail := 1
	status := m.status
	if status != "" {
		status = strings.TrimRight(wrapBody(status, max(38, min(m.w-4, 120)-2)), "\n")
		tail += 1 + strings.Count(status, "\n")
	}
	line := func() {
		if status == "" {
			return
		}
		if m.bad {
			b.WriteString(ErrorStyle.Render(status) + "\n")
		} else {
			b.WriteString(status + "\n")
		}
	}
	if m.mode == usersExpiry {
		u, _ := m.Selected()
		b.WriteString(FocusedStyle.Render("user expiry "+u.Name) + "\n\n")
		b.WriteString("  now         " + userExpiryText(u) + "\n")
		b.WriteString(mark(m.row == 0) + "expires in  " + m.ttl.View() + "\n")
		b.WriteString(mark(m.row == 1) + "[ send ]\n\n")
		b.WriteString(MutedStyle.Render("  then it is as if disabled: no login, no schedule, no credential. Its tasks go on.") + "\n")
		line()
		b.WriteString(MutedStyle.Render("↑/↓ move · type to edit · enter on [ send ] · esc back"))
		return modalFrame(b.String(), tail, m.w, m.h, 120)
	}
	if m.mode == usersAdd || m.mode == usersRekey {
		n := 0
		if m.mode == usersAdd {
			b.WriteString(FocusedStyle.Render("user add") + "\n\n")
			b.WriteString(mark(m.row == 0) + "name        " + m.name.View() + "\n")
			n = 1
		} else {
			u, _ := m.Selected()
			b.WriteString(FocusedStyle.Render("user rekey "+u.Name) + "\n\n")
		}
		if m.mode == usersRekey || !m.noKey {
			b.WriteString(mark(m.row == n) + "public key  " + m.pubkey.View() + "\n")
			n++
		}
		b.WriteString(mark(m.row == n) + "expires in  " + m.ttl.View() + "\n")
		n++
		if m.mode == usersAdd {
			box := "[ ]"
			if m.noKey {
				box = "[x]"
			}
			b.WriteString(mark(m.row == n) + box + " no key: invite them to log in through an identity provider (space)\n")
			n++
		}
		b.WriteString(mark(m.row == n) + "[ send ]\n\n")
		if m.mode == usersAdd && m.noKey {
			b.WriteString(MutedStyle.Render("  the invitation, a link that works once, is printed in the results pane. The providers: P on the list.") + "\n")
			line()
			b.WriteString(MutedStyle.Render("↑/↓ move · type to edit · enter on [ send ] · esc back"))
			return modalFrame(b.String(), tail, m.w, m.h, 120)
		}
		b.WriteString(MutedStyle.Render("  best: they run `harness-cli credential keygen --out FILE` and send you the public key it prints.") + "\n")
		b.WriteString(MutedStyle.Render("  empty: a key is made here, and its secret is printed once in the results pane.") + "\n")
		if m.mode == usersAdd {
			b.WriteString(MutedStyle.Render("  it holds every capability a user may; a on its row in the tasks table narrows them.") + "\n")
		}
		line()
		b.WriteString(MutedStyle.Render("↑/↓ move · type to edit · enter on [ send ] · esc back"))
		return modalFrame(b.String(), tail, m.w, m.h, 120)
	}
	if m.mode == usersAccess {
		u, _ := m.Selected()
		b.WriteString(FocusedStyle.Render("How "+u.Name+" logs in") + "\n\n")
		if u.Access == nil {
			b.WriteString(MutedStyle.Render("  (not shown to you)") + "\n")
		} else {
			key := "  a key of their own: no"
			if u.Access.HasKey() {
				key = "  a key of their own: yes"
			}
			b.WriteString(key + "\n")
			if ms := u.Access.InviteExpiresAtUnixMs; ms != 0 {
				b.WriteString("  an invitation, not used yet, until " + time.UnixMilli(int64(ms)).Format("2006-01-02 15:04") + "\n")
			}
			if u.Access.NoWayIn() {
				b.WriteString(WarnStyle.Render("  no way to log in: esc, then i invites them") + "\n")
			}
		}
		rows := m.accessRows()
		for i, r := range rows {
			b.WriteString(mark(i == m.sub) + r.text + "\n")
		}
		if len(rows) == 0 {
			b.WriteString(MutedStyle.Render("  (no identity linked, no login)") + "\n")
		}
		b.WriteString("\n")
		if m.confirm && m.sub < len(rows) {
			tail++
			b.WriteString(WarnStyle.Render(rows[m.sub].ask+" (y/n)") + "\n")
		}
		line()
		b.WriteString(MutedStyle.Render("↑/↓ select · x remove it · R reload · esc back"))
		return modalFrame(b.String(), tail, m.w, m.h, 120)
	}
	b.WriteString(FocusedStyle.Render("Users") + " " + MutedStyle.Render(fmt.Sprintf("(%d)", len(m.rows))) + "\n\n")
	if len(m.rows) == 0 {
		b.WriteString(MutedStyle.Render("  (none: every task is the operator's; n adds a user)") + "\n")
	}
	for i, u := range m.rows {
		state := OKStyle.Render("● live")
		if !u.Live {
			state = MutedStyle.Render("○ " + u.Status())
		}
		runners := fmt.Sprintf("runners=%d", u.Runners)
		if u.Runners == 0 && u.Live {
			runners = WarnStyle.Render("runners=0: its tasks do not start (K, then s on a key)")
		}
		b.WriteString(mark(i == m.cur) + HeaderStyle.Render(u.Name) + " " + MutedStyle.Render(u.ID[:8]) + "  " + state + "  " + runners + "\n")
		b.WriteString("    " + MutedStyle.Render(fmt.Sprintf("expires %s · tasks=%d live=%d · last login %s", userExpiryText(u), u.Owned, u.LiveRuns, cli.CredentialLastUsedLabel(&u.Task))) + "\n")
		if x := u.Access; x != nil {
			way := "logs in with: "
			if x.HasKey() {
				way += "a key"
			}
			for _, l := range x.Links {
				name := string(l.Provider)
				if name == "" {
					name = "a provider not configured"
				}
				if way != "logs in with: " {
					way += ", "
				}
				way += name
			}
			style := MutedStyle
			switch {
			case x.InviteExpiresAtUnixMs != 0:
				way += " (invited)"
			case x.NoWayIn():
				way, style = "no way to log in: i invites them", WarnStyle
			case way == "logs in with: ":
				way += "nothing"
			}
			b.WriteString("    " + style.Render(fmt.Sprintf("%s · logins=%d", way, len(x.Logins))) + "\n")
		}
		b.WriteString("    " + MutedStyle.Render("scope="+cli.ScopeLabel(u.Task.Scope)+" caps="+cli.CapsLabel(u.Task.Capabilities)) + "\n")
	}
	b.WriteString("\n")
	switch u, _ := m.Selected(); m.mode {
	case usersAskDisable:
		tail++
		b.WriteString(WarnStyle.Render(fmt.Sprintf("disable %s? its login, schedules and credentials stop. y: its %d live task(s) go on · c: cancel them too · n keeps it", u.Name, u.LiveRuns)) + "\n")
	case usersAskRemove:
		tail++
		b.WriteString(WarnStyle.Render("forget "+u.Name+"? (y/n)") + "\n")
	}
	line()
	tail += 2 // the keys take three lines
	b.WriteString(MutedStyle.Render("↑/↓ select · enter its tasks · n add · i invite\nL links and logins · r re-key · x disable · e enable · t expiry · D remove\nP identity providers · R reload · esc close"))
	return modalFrame(b.String(), tail, m.w, m.h, 120)
}

// userExpiryText is when the user expires, in local time, or "never".
func userExpiryText(u cli.UserRow) string {
	if u.Task.CredentialExpiresAt == 0 {
		return "never"
	}
	return cli.CredentialTimeCell(u.Task.CredentialExpiresAt)
}

// --- the App's side ---

// onUsers is `&`.
func (a *App) onUsers(tea.KeyMsg) (tea.Cmd, bool) {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("users: not connected"))
		return nil, true
	}
	a.users.SetSize(a.width, a.overlayHeight())
	a.users.Open()
	return DoUserRows(a.client), true
}

func (a *App) inUsers(msg tea.KeyMsg) tea.Cmd {
	m := &a.users
	u, ok := m.Selected()
	switch m.mode {
	case usersAdd, usersRekey, usersExpiry:
		if msg.Type == tea.KeyEsc {
			m.mode, m.status = usersList, ""
			return nil
		}
		words := m.updateForm(msg)
		if len(words) == 0 {
			return nil
		}
		if m.mode == usersExpiry {
			act, err := verb.ParseCmdUserExpiry(verb.TUI, words[1:], nil)
			if err != nil {
				m.status, m.bad = err.Error(), true
				return nil
			}
			return a.userExpiry(act)
		}
		act, err := verb.ParseCmdUserAdd(verb.TUI, words[1:], nil)
		if m.mode == usersRekey {
			act, err = verb.ParseCmdUserRekey(verb.TUI, words[1:], nil)
		}
		if err != nil {
			m.status, m.bad = err.Error(), true
			return nil
		}
		return a.userIssue("user "+words[0], act)
	case usersAskDisable:
		m.mode = usersList
		switch msg.String() {
		case modalKeys.ConfirmYes, modalKeys.ConfirmYesUpper:
			return a.userDisable(verb.UserDisableAction{User: u.ID})
		case modalKeys.UsersCancelTasks:
			return a.userDisable(verb.UserDisableAction{User: u.ID, CancelTasks: true})
		}
		return nil
	case usersAskRemove:
		m.mode = usersList
		if msg.String() == modalKeys.ConfirmYes || msg.String() == modalKeys.ConfirmYesUpper {
			return a.userRm(u.ID)
		}
		return nil
	}
	if m.mode == usersAccess {
		return a.inUserAccess(msg)
	}
	switch msg.String() {
	case modalKeys.Escape:
		m.Close()
	case modalKeys.UsersProviders:
		return a.openOIDC()
	case "up":
		m.cur = max(0, m.cur-1)
	case "down":
		m.cur = max(0, min(len(m.rows)-1, m.cur+1))
	case modalKeys.UsersAdd:
		m.openForm(usersAdd)
	case modalKeys.UsersRefresh:
		if a.client != nil {
			return DoUserRows(a.client)
		}
	}
	if !ok {
		return nil
	}
	switch msg.String() {
	case "enter":
		m.Close()
		a.setUserFilter(true, u.Task.Id, u.Name)
		a.setFocus(focusTasks)
	case modalKeys.UsersRekey:
		m.openForm(usersRekey)
	case modalKeys.UsersInvite:
		return a.userInvite(u.ID)
	case modalKeys.UsersEnable:
		return a.userEnable(u.ID)
	case modalKeys.UsersExpiry:
		m.openForm(usersExpiry)
	case modalKeys.UsersLogins:
		m.mode, m.status, m.sub, m.confirm = usersAccess, "", 0, false
	case modalKeys.UsersDisable:
		m.mode, m.status = usersAskDisable, ""
	case modalKeys.UsersRemove:
		m.mode, m.status = usersAskRemove, ""
	}
	return nil
}

// inUserAccess is a key in the links and logins view.
func (a *App) inUserAccess(msg tea.KeyMsg) tea.Cmd {
	m := &a.users
	rows, key := m.accessRows(), msg.String()
	if m.confirm {
		m.confirm = false
		if key != modalKeys.ConfirmYes && key != modalKeys.ConfirmYesUpper || m.sub >= len(rows) {
			return nil
		}
		w := rows[m.sub].words
		if w[0] == "unlink" {
			return a.userUnlink(verb.UserUnlinkAction{User: w[1], Issuer: w[2]})
		}
		return a.userLogins(verb.UserLoginsAction{User: w[1], End: w[3]})
	}
	switch key {
	case modalKeys.Escape:
		m.mode, m.status = usersList, ""
	case "up":
		m.sub = max(0, m.sub-1)
	case "down":
		m.sub = max(0, min(len(rows)-1, m.sub+1))
	case modalKeys.UsersDisable:
		m.confirm, m.status = len(rows) > 0, ""
	case modalKeys.UsersRefresh:
		if a.client != nil {
			return DoUserRows(a.client)
		}
	}
	return nil
}

// usersAnswered shows a user verb's answer in the open screen, which covers
// the results pane. A secret is not repeated here: the screen closes instead.
func (a *App) usersAnswered(msg RecordResultMsg) tea.Cmd {
	m := &a.users
	if !m.IsOpen() || !strings.HasPrefix(msg.Verb, "user ") {
		return nil
	}
	switch {
	case msg.Err != nil:
		m.status, m.bad = msg.Err.Error(), true
	case strings.Contains(msg.Text, "secret: "), strings.Contains(msg.Text, "invitation: http"):
		m.Close()
	default:
		m.status, m.bad = msg.Text, false
		if m.mode != usersAccess {
			m.mode = usersList
		}
	}
	if a.client == nil {
		return nil
	}
	return DoUserRows(a.client)
}

func (a *App) userIssue(verbName string, act verb.CredentialIssueAction) tea.Cmd {
	return a.credentialRecord(verbName, act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.CredentialIssueWith(ctx, c, act, out)
	})
}

func (a *App) userDisable(act verb.UserDisableAction) tea.Cmd {
	return a.credentialRecord("user disable", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserDisableWith(ctx, c, act, out)
	})
}

func (a *App) userRm(user string) tea.Cmd {
	return a.credentialRecord("user rm", verb.UserRmAction{User: user}, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserRmWith(ctx, c, user, out)
	})
}

func (a *App) userInvite(user string) tea.Cmd {
	return a.credentialRecord("user invite", verb.UserInviteAction{User: user}, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserInviteWith(ctx, c, user, out)
	})
}

func (a *App) userEnable(user string) tea.Cmd {
	return a.credentialRecord("user enable", verb.UserEnableAction{User: user}, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserEnableWith(ctx, c, user, out)
	})
}

func (a *App) userExpiry(act verb.UserExpiryAction) tea.Cmd {
	return a.credentialRecord("user expiry", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserExpiryWith(ctx, c, act, out)
	})
}

func (a *App) userUnlink(act verb.UserUnlinkAction) tea.Cmd {
	return a.credentialRecord("user unlink", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserUnlinkWith(ctx, c, act, out)
	})
}

func (a *App) userLogins(act verb.UserLoginsAction) tea.Cmd {
	return a.credentialRecord("user logins", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserLoginsWith(ctx, c, act, out)
	})
}

func (h tuiVerbs) UserInvite(v verb.UserInviteAction) tea.Cmd { return h.a.userInvite(v.User) }
func (h tuiVerbs) UserEnable(v verb.UserEnableAction) tea.Cmd { return h.a.userEnable(v.User) }
func (h tuiVerbs) UserExpiry(v verb.UserExpiryAction) tea.Cmd { return h.a.userExpiry(v) }
func (h tuiVerbs) UserUnlink(v verb.UserUnlinkAction) tea.Cmd { return h.a.userUnlink(v) }
func (h tuiVerbs) UserLogins(v verb.UserLoginsAction) tea.Cmd { return h.a.userLogins(v) }
func (h tuiVerbs) Logout(v verb.LogoutAction) tea.Cmd {
	return h.a.credentialRecord("logout", v, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.LogoutWith(ctx, c, out)
	})
}

func (h tuiVerbs) UserAdd(v verb.CredentialIssueAction) tea.Cmd { return h.a.userIssue("user add", v) }
func (h tuiVerbs) UserRekey(v verb.CredentialIssueAction) tea.Cmd {
	return h.a.userIssue("user rekey", v)
}
func (h tuiVerbs) UserDisable(v verb.UserDisableAction) tea.Cmd { return h.a.userDisable(v) }
func (h tuiVerbs) UserRm(v verb.UserRmAction) tea.Cmd           { return h.a.userRm(v.User) }
func (h tuiVerbs) UserLs(v verb.UserLsAction) tea.Cmd {
	return h.a.credentialRecord("user ls", v, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.UserLsWith(ctx, c, v.JSON, out)
	})
}

// userNames are the users of the snapshot the client holds.
func (a *App) userNames() cli.UserNames {
	tasks := make([]protocol.TaskInfo, 0, len(a.tasksByID))
	for _, t := range a.tasksByID {
		tasks = append(tasks, t)
	}
	return cli.UserNamesIn(tasks)
}

// principalLabel is the header's word for who this TUI connects as: "user
// NAME" once the snapshot shows its own row to be a user's.
func (a *App) principalLabel() string {
	for id, t := range a.tasksByID {
		if t.IsUser() && a.principal == "credential "+credShort(id) {
			return "user " + a.userNames().Label(t.Id)
		}
	}
	return a.principal
}

// --- the task table's user filter ---

// setUserFilter narrows the task table to one owner, or shows every task.
func (a *App) setUserFilter(on bool, owner protocol.TaskID, name string) {
	sel := a.tasks.SelectedID()
	a.tasks.SetUserFilter(on, owner, name)
	a.refreshTasksTable()
	a.tasks.SelectID(sel)
	if on {
		a.cmdresult.Append("tasks: " + name + "'s only (" + mainKeys.UserFilter + " for the next, then every task)")
	} else {
		a.cmdresult.Append("tasks: every user's")
	}
}

// onUserFilter is `%`: every task, the operator's, each user's in turn.
func (a *App) onUserFilter(tea.KeyMsg) (tea.Cmd, bool) {
	names := a.userNames()
	if len(names) == 0 {
		a.cmdresult.Append("tasks: no user has been added (" + mainKeys.Users + " adds one)")
		return nil, true
	}
	owners := make([]protocol.TaskID, 0, len(names)+1)
	for id := range names {
		owners = append(owners, id)
	}
	sort.Slice(owners, func(i, j int) bool { return names.Label(owners[i]) < names.Label(owners[j]) })
	owners = append([]protocol.TaskID{{}}, owners...)
	next := 0
	if on, owner := a.tasks.UserFilter(); on {
		next = slices.Index(owners, owner) + 1
	}
	if next >= len(owners) {
		a.setUserFilter(false, protocol.TaskID{}, "")
		return nil, true
	}
	a.setUserFilter(true, owners[next], names.Label(owners[next]))
	return nil, true
}

// --- whose tasks a runner takes ---

// ServesPicker is `runner serves` as a checklist: the operator and every user,
// for one enrolled key. Opened with U on a runner, or s on a key of the Runner
// keys screen.
type ServesPicker struct {
	open  bool
	key   string // hex
	title string
	rows  []servesRow
	cur   int
	bad   string
	w, h  int
}

type servesRow struct {
	word, label string // word is what the request names it by
	on          bool
}

func (m *ServesPicker) IsOpen() bool { return m.open }

func (m *ServesPicker) View() string {
	var b strings.Builder
	b.WriteString(FocusedStyle.Render("Whose tasks "+m.title+" takes") + "\n\n")
	for i, r := range m.rows {
		mark, box := "  ", "[ ] "
		if i == m.cur {
			mark = "▸ "
		}
		if r.on {
			box = "[x] "
		}
		b.WriteString(mark + box + r.label + "\n")
	}
	b.WriteString("\n" + MutedStyle.Render("  applies to the next task placed; what runs now goes on") + "\n")
	tail := 1
	if m.bad != "" {
		tail = 2
		b.WriteString(ErrorStyle.Render(m.bad) + "\n")
	}
	b.WriteString(MutedStyle.Render("↑/↓ move · space check · enter send · esc cancel"))
	return modalFrame(b.String(), tail, m.w, m.h, 100)
}

// openServes opens the picker on key with the owners in serves checked: each
// "operator", a user's name, or a 32-hex id. One no listed user answers to (a
// disabled user the snapshot left out) gets a row of its own, so that sending
// the list back does not drop it unseen.
func (a *App) openServes(key, title string, serves []string) {
	names := a.userNames()
	rows := []servesRow{{word: cli.OperatorOwner, label: cli.OperatorOwner, on: slices.Contains(serves, cli.OperatorOwner)}}
	known := map[string]bool{cli.OperatorOwner: true}
	for id, name := range names {
		full := hex.EncodeToString(id.Id[:])
		rows = append(rows, servesRow{word: full, label: name + " " + full[:8], on: slices.Contains(serves, name) || slices.Contains(serves, full)})
		known[name], known[full] = true, true
	}
	for _, w := range serves {
		if !known[w] {
			rows = append(rows, servesRow{word: w, label: w[:min(8, len(w))] + " (not in the list here)", on: true})
		}
	}
	sort.Slice(rows[1:], func(i, j int) bool { return rows[1+i].label < rows[1+j].label })
	a.serves = ServesPicker{open: true, key: key, title: title, rows: rows, w: a.width, h: a.overlayHeight()}
}

// onRunnerServes is U on the runners table.
func (a *App) onRunnerServes(tea.KeyMsg) (tea.Cmd, bool) {
	r := a.runners.SelectedRunner()
	if r == nil {
		a.cmdresult.Append(WarnStyle.Render("no runner selected"))
		return nil, true
	}
	a.openServes(hex.EncodeToString(r.Key[:]), string(r.Hostname)+" ("+cli.RunnerKeyStr(*r)+")", cli.ServesWords(r.Serves))
	return nil, true
}

func (a *App) inServes(msg tea.KeyMsg) tea.Cmd {
	m := &a.serves
	switch msg.String() {
	case modalKeys.Escape:
		m.open = false
	case "up":
		m.cur = max(0, m.cur-1)
	case "down":
		m.cur = min(len(m.rows)-1, m.cur+1)
	case " ":
		m.rows[m.cur].on, m.bad = !m.rows[m.cur].on, ""
	case "enter":
		var words, labels []string
		for _, r := range m.rows {
			if r.on {
				words = append(words, r.word)
				labels = append(labels, strings.Fields(r.label)[0])
			}
		}
		if len(words) == 0 {
			m.bad = "check at least one; `runner unenroll` is how a runner takes nobody's"
			return nil
		}
		m.open = false
		if a.client == nil {
			a.cmdresult.Append(ErrorStyle.Render("runner serves: not connected to server"))
			return nil
		}
		return DoRunnerServes(a.client, m.key, words, labels)
	}
	return nil
}

// DoRunnerServes runs runner serves; labels word the answer.
func DoRunnerServes(c *cli.Client, prefix string, serves, labels []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := runnerKeyCtx()
		defer cancel()
		st, key, err := cli.RunnerServesWith(ctx, c, prefix, serves)
		if err != nil {
			return RunnerKeyResultMsg{Verb: "runner serves", Err: err}
		}
		text, ok := cli.FormatRunnerServes(st, key, labels)
		return RunnerKeyResultMsg{Verb: "runner serves", Text: text, OK: ok, Refresh: ok}
	}
}

func (h tuiVerbs) RunnerServes(v verb.RunnerServesAction) tea.Cmd {
	serves, err := verb.ParseServes(v.Serves)
	if err != nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner serves: " + err.Error()))
		return nil
	}
	if h.a.client == nil {
		h.a.cmdresult.Append(ErrorStyle.Render("runner serves: not connected to server"))
		return nil
	}
	return DoRunnerServes(h.a.client, v.Prefix, serves, serves)
}
