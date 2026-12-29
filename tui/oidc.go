package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// OIDCModel is the TUI's login-provider screen, P on the Users screen: `oidc
// ls`, with n to add a provider, e to change one, x to remove one and s for the
// public URL and the login lifetime. A change that would end somebody's login
// comes back refused with who that is, and is sent again with force on y.
type OIDCModel struct {
	open   bool
	mode   oidcMode
	conf   *protocol.OIDCConfigBody
	cur    int
	status string
	bad    bool
	// The open form. provider: name, issuer, client id, secret, scopes;
	// settings: public URL, lifetime.
	in    [5]textinput.Model
	row   int
	check bool
	// The change a refusal was about, sent again with force.
	set    verb.OIDCProviderSetAction
	secret *string
	rm     verb.OIDCProviderRmAction
	w, h   int
}

type oidcMode int

const (
	oidcList oidcMode = iota
	oidcAdd
	oidcEdit
	oidcSettings
	oidcAskRemove
	oidcAskForceRemove
	oidcAskForceSet
)

type OIDCConfigMsg struct {
	Conf *protocol.OIDCConfigBody
	Err  error
}

func DoOIDCShow(c *cli.Client) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := runnerKeyCtx()
		defer cancel()
		b, err := c.OIDCShow(ctx)
		return OIDCConfigMsg{Conf: b, Err: err}
	}
}

func NewOIDC() OIDCModel {
	m := OIDCModel{}
	for i := range m.in {
		m.in[i] = textinput.New()
		m.in[i].Width, m.in[i].CharLimit = 72, 255
	}
	return m
}

func (m *OIDCModel) IsOpen() bool     { return m.open }
func (m *OIDCModel) Close()           { m.open = false }
func (m *OIDCModel) SetSize(w, h int) { m.w, m.h = w, h }
func (m *OIDCModel) Open()            { m.open, m.mode, m.status, m.bad = true, oidcList, "", false }

func (m *OIDCModel) setConfig(b *protocol.OIDCConfigBody) {
	m.conf = b
	m.cur = max(0, min(m.cur, len(b.Providers)-1))
}

func (m *OIDCModel) Selected() (*protocol.OIDCProviderRow, bool) {
	if m.conf == nil || m.cur >= len(m.conf.Providers) {
		return nil, false
	}
	return &m.conf.Providers[m.cur], true
}

// oidcField is one row of a form.
type oidcField struct {
	in    *textinput.Model
	label string
}

func (m *OIDCModel) fields() []oidcField {
	if m.mode == oidcSettings {
		return []oidcField{{&m.in[0], "public url"}, {&m.in[1], "login ttl"}}
	}
	f := []oidcField{{&m.in[1], "issuer"}, {&m.in[2], "client id"}, {&m.in[3], "client secret"}, {&m.in[4], "scopes"}}
	if m.mode == oidcAdd {
		f = append([]oidcField{{&m.in[0], "name"}}, f...)
	}
	return f
}

func (m *OIDCModel) openForm(mode oidcMode) {
	m.mode, m.row, m.status, m.bad, m.check = mode, 0, "", false, true
	for i := range m.in {
		m.in[i].SetValue("")
		m.in[i].Placeholder, m.in[i].EchoMode = "", textinput.EchoNormal
	}
	switch mode {
	case oidcSettings:
		m.in[0].Placeholder, m.in[1].Placeholder = "https://HOST, where browsers reach this server", "7d"
		if m.conf != nil {
			m.in[0].SetValue(string(m.conf.PublicUrl))
			m.in[1].SetValue(cli.LoginTTLText(m.conf.LoginTtlMs))
		}
	default:
		m.in[0].Placeholder, m.in[1].Placeholder, m.in[4].Placeholder = "a-z, digits, -", "https://... exactly as its discovery document names it", "openid,email"
		m.in[3].EchoMode = textinput.EchoPassword
		m.in[3].Placeholder = "empty = none"
		if p, ok := m.Selected(); ok && mode == oidcEdit {
			m.in[0].SetValue(string(p.Name))
			m.in[1].SetValue(string(p.Issuer))
			m.in[2].SetValue(string(p.ClientId))
			m.in[4].SetValue(strings.ReplaceAll(string(p.Scopes), " ", ","))
			if p.HasClientSecret() {
				m.in[3].Placeholder = "empty = keep the stored one"
			}
		}
	}
	m.focusRow()
}

func (m *OIDCModel) focusRow() {
	for i := range m.in {
		m.in[i].Blur()
	}
	if f := m.fields(); m.row < len(f) {
		f[m.row].in.Focus()
	}
}

// rows is the form's length: the fields, the check for a provider, and send.
func (m *OIDCModel) rows() int {
	if m.mode == oidcSettings {
		return len(m.fields()) + 1
	}
	return len(m.fields()) + 2
}

// updateForm applies one key; true when the form is submitted.
func (m *OIDCModel) updateForm(msg tea.KeyMsg) bool {
	f := m.fields()
	onCheck := m.mode != oidcSettings && m.row == len(f)
	switch s := msg.String(); {
	case s == "up" || s == "shift+tab":
		m.row = max(0, m.row-1)
	case s == "down" || s == "tab":
		m.row = min(m.rows()-1, m.row+1)
	case onCheck && s == " ":
		m.check = !m.check
	case s == "enter":
		if m.row == m.rows()-1 {
			return true
		}
		m.row++
	case m.row < len(f):
		*f[m.row].in, _ = f[m.row].in.Update(msg)
		m.status, m.bad = "", false
	}
	m.focusRow()
	return false
}

func (m *OIDCModel) View() string {
	var b strings.Builder
	mark := func(on bool) string {
		if on {
			return "▸ "
		}
		return "  "
	}
	width := max(38, min(m.w-4, 120)-2)
	tail := 1
	foot := func(keys string) string {
		if m.status != "" {
			s := strings.TrimRight(wrapBody(m.status, width), "\n")
			tail += 1 + strings.Count(s, "\n")
			if m.bad {
				s = ErrorStyle.Render(s)
			}
			b.WriteString(s + "\n")
		}
		b.WriteString(MutedStyle.Render(keys))
		return modalFrame(b.String(), tail, m.w, m.h, 120)
	}
	if m.mode == oidcAdd || m.mode == oidcEdit || m.mode == oidcSettings {
		title := map[oidcMode]string{oidcAdd: "oidc provider set (a new one)", oidcEdit: "oidc provider set " + m.in[0].Value(), oidcSettings: "oidc set"}[m.mode]
		b.WriteString(FocusedStyle.Render(title) + "\n\n")
		f := m.fields()
		for i, x := range f {
			b.WriteString(mark(m.row == i) + fmt.Sprintf("%-14s", x.label) + x.in.View() + "\n")
		}
		if m.mode != oidcSettings {
			box := "[ ]"
			if m.check {
				box = "[x]"
			}
			b.WriteString(mark(m.row == len(f)) + box + " read the provider's discovery document first (space)\n")
		}
		b.WriteString(mark(m.row == m.rows()-1) + "[ send ]\n\n")
		if m.mode == oidcSettings {
			b.WriteString(MutedStyle.Render("  a shorter lifetime also cuts the logins there are; a longer one applies to new ones only.") + "\n")
		}
		return foot("↑/↓ move · type to edit · enter on [ send ] · esc back")
	}
	b.WriteString(FocusedStyle.Render("Login through identity providers") + "\n\n")
	if c := m.conf; c != nil {
		if len(c.PublicUrl) == 0 {
			b.WriteString(WarnStyle.Render("  public url: not set, so nobody can log in through a provider (s sets it)") + "\n")
		} else {
			b.WriteString("  public url    " + string(c.PublicUrl) + "\n  redirect uri  " + string(c.RedirectUri) + MutedStyle.Render("  register it at the provider") + "\n")
		}
		b.WriteString("  login ttl     " + cli.LoginTTLText(c.LoginTtlMs) + "\n\n")
		if len(c.Providers) == 0 {
			b.WriteString(MutedStyle.Render("  (no provider; n adds one)") + "\n")
		}
		for i, p := range c.Providers {
			secret := "no client secret"
			if p.HasClientSecret() {
				secret = "client secret set"
			}
			b.WriteString(mark(i == m.cur) + HeaderStyle.Render(string(p.Name)) + "  " + string(p.Issuer) + "\n")
			b.WriteString("    " + MutedStyle.Render(fmt.Sprintf("client_id=%s · %s · scopes=%s", p.ClientId, secret, strings.ReplaceAll(string(p.Scopes), " ", ","))) + "\n")
			users := "users=0"
			if len(p.Users) > 0 {
				var names []string
				for _, u := range p.Users {
					names = append(names, fmt.Sprintf("%s (%d)", u.Name, u.Logins))
				}
				users = "users (logins): " + strings.Join(names, ", ")
			}
			b.WriteString("    " + MutedStyle.Render(users) + "\n")
		}
	} else if m.status == "" {
		b.WriteString(MutedStyle.Render("  loading…") + "\n")
	}
	b.WriteString("\n")
	ask := ""
	switch m.mode {
	case oidcAskRemove:
		ask = "remove provider " + m.rm.Name + "? the logins through it end (y/n)"
	case oidcAskForceRemove, oidcAskForceSet:
		ask = "do it anyway? (y/n)"
	}
	if ask != "" {
		if m.status != "" {
			s := strings.TrimRight(wrapBody(m.status, width), "\n")
			tail += 1 + strings.Count(s, "\n")
			b.WriteString(WarnStyle.Render(s) + "\n")
			b.WriteString(WarnStyle.Render(ask))
			return modalFrame(b.String(), tail, m.w, m.h, 120)
		}
		b.WriteString(WarnStyle.Render(ask))
		return modalFrame(b.String(), tail, m.w, m.h, 120)
	}
	return foot("↑/↓ select · n add · e change · x remove · s public url, login ttl · R reload · esc close")
}

// --- the App's side ---

func (a *App) openOIDC() tea.Cmd {
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("oidc: not connected"))
		return nil
	}
	a.oidc.SetSize(a.width, a.overlayHeight())
	a.oidc.Open()
	return DoOIDCShow(a.client)
}

func (a *App) inOIDC(msg tea.KeyMsg) tea.Cmd {
	m := &a.oidc
	key := msg.String()
	yes := key == modalKeys.ConfirmYes || key == modalKeys.ConfirmYesUpper
	switch m.mode {
	case oidcAdd, oidcEdit, oidcSettings:
		if msg.Type == tea.KeyEsc {
			m.mode, m.status = oidcList, ""
			return nil
		}
		if !m.updateForm(msg) {
			return nil
		}
		return a.submitOIDC()
	case oidcAskRemove:
		m.mode = oidcList
		if yes {
			return a.oidcProviderRm(m.rm)
		}
		return nil
	case oidcAskForceRemove:
		m.mode, m.status = oidcList, ""
		if yes {
			m.rm.Force = true
			return a.oidcProviderRm(m.rm)
		}
		return nil
	case oidcAskForceSet:
		m.mode, m.status = oidcList, ""
		if yes {
			m.set.Force = true
			return a.oidcProviderSet(m.set, m.secret)
		}
		m.secret = nil
		return nil
	}
	switch key {
	case modalKeys.Escape:
		m.Close()
	case "up":
		m.cur = max(0, m.cur-1)
	case "down":
		if m.conf != nil {
			m.cur = max(0, min(len(m.conf.Providers)-1, m.cur+1))
		}
	case modalKeys.OIDCAdd:
		m.openForm(oidcAdd)
	case modalKeys.OIDCSettings:
		m.openForm(oidcSettings)
	case modalKeys.UsersRefresh:
		if a.client != nil {
			return DoOIDCShow(a.client)
		}
	case modalKeys.OIDCEdit:
		if _, ok := m.Selected(); ok {
			m.openForm(oidcEdit)
		}
	case modalKeys.OIDCRemove:
		if p, ok := m.Selected(); ok {
			m.rm = verb.OIDCProviderRmAction{Name: string(p.Name)}
			m.mode, m.status = oidcAskRemove, ""
		}
	}
	return nil
}

// submitOIDC sends the open form through the command line's own parser, but for
// the secret, which never becomes a word of a command.
func (a *App) submitOIDC() tea.Cmd {
	m := &a.oidc
	val := func(i int) string { return strings.TrimSpace(m.in[i].Value()) }
	refuse := func(err error) tea.Cmd {
		m.status, m.bad = err.Error(), true
		return nil
	}
	var words []string
	add := func(flag, v string) {
		if v != "" {
			words = append(words, flag, v)
		}
	}
	if m.mode == oidcSettings {
		add("--public-url", val(0))
		add("--login-ttl", val(1))
		act, err := verb.ParseCmdOidcSet(verb.TUI, words, nil)
		if err != nil {
			return refuse(err)
		}
		return a.oidcSet(act)
	}
	if val(0) == "" {
		return refuse(errors.New("a name"))
	}
	words = []string{val(0)}
	add("--issuer", val(1))
	add("--client-id", val(2))
	add("--scopes", val(4))
	if !m.check {
		words = append(words, "--no-check")
	}
	act, err := verb.ParseCmdOidcProviderSet(verb.TUI, words, nil)
	if err != nil {
		return refuse(err)
	}
	var secret *string
	if s := val(3); s != "" {
		secret = &s
	}
	m.status, m.bad = "asking the provider…", false
	return a.oidcProviderSet(act, secret)
}

// oidcAnswered shows an oidc verb's answer in the open screen, which covers the
// results pane.
func (a *App) oidcAnswered(msg RecordResultMsg) tea.Cmd {
	m := &a.oidc
	if !m.IsOpen() || !strings.HasPrefix(msg.Verb, "oidc ") {
		return nil
	}
	var hit *cli.OIDCAffected
	switch {
	case errors.As(msg.Err, &hit):
		m.status, m.mode = "users would lose their login: "+hit.List(), oidcAskForceRemove
		if msg.Verb == "oidc provider set" {
			m.mode = oidcAskForceSet
		}
	case msg.Err != nil:
		m.status, m.bad = msg.Err.Error(), true
	default:
		m.mode, m.status, m.bad, m.secret = oidcList, "", false, nil
		if msg.Verb != "oidc set" {
			m.status = msg.Text
		}
	}
	if a.client == nil {
		return nil
	}
	return DoOIDCShow(a.client)
}

func (a *App) oidcSet(act verb.OIDCSetAction) tea.Cmd {
	return a.credentialRecord("oidc set", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.OIDCSetWith(ctx, c, act, out)
	})
}

func (a *App) oidcProviderSet(act verb.OIDCProviderSetAction, secret *string) tea.Cmd {
	a.oidc.set, a.oidc.secret = act, secret
	return a.credentialRecord("oidc provider set", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.OIDCProviderSetWith(ctx, c, act, secret, out)
	})
}

func (a *App) oidcProviderRm(act verb.OIDCProviderRmAction) tea.Cmd {
	return a.credentialRecord("oidc provider rm", act, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.OIDCProviderRmWith(ctx, c, act, out)
	})
}

func (h tuiVerbs) OidcLs(v verb.OIDCLsAction) tea.Cmd {
	return h.a.credentialRecord("oidc ls", v, func(ctx context.Context, c *cli.Client, out io.Writer) error {
		return cli.OIDCLsWith(ctx, c, v.JSON, out)
	})
}
func (h tuiVerbs) OidcSet(v verb.OIDCSetAction) tea.Cmd { return h.a.oidcSet(v) }
func (h tuiVerbs) OidcProviderSet(v verb.OIDCProviderSetAction) tea.Cmd {
	secret, err := cli.ReadClientSecret(v.ClientSecretFile, nil)
	if err != nil {
		h.a.cmdresult.Append(ErrorStyle.Render("oidc provider set: " + err.Error()))
		return nil
	}
	return h.a.oidcProviderSet(v, secret)
}
func (h tuiVerbs) OidcProviderRm(v verb.OIDCProviderRmAction) tea.Cmd { return h.a.oidcProviderRm(v) }
