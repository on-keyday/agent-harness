package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Login through an identity provider
// (docs/superpowers/specs/2026-12-29-oidc-login-design.md): the server's
// configuration (oidc ...), a user's identity links and logins (user logins /
// invite / unlink / enable), and logout. Every surface goes through this file.
// Making a login is login.go, on a host, and the WebUI's own page.

// --- the configuration ---

// OIDCAffected are the users a change was refused for: they have a login
// through the provider it drops, or no other way in.
type OIDCAffected struct {
	Provider string
	Users    []protocol.OIDCProviderUser
}

func (e *OIDCAffected) Error() string {
	return "users would lose their login: " + e.List() + "; --force does it anyway"
}

// List is the affected users in words.
func (e *OIDCAffected) List() string {
	var parts []string
	for _, u := range e.Users {
		if u.Logins == 0 && !u.OnlyWayIn() {
			continue
		}
		s := fmt.Sprintf("%s (%d login(s)", taskNameText(u.Name), u.Logins)
		if u.OnlyWayIn() {
			s += ", no other way in"
		}
		parts = append(parts, s+")")
	}
	return strings.Join(parts, ", ")
}

// oidcRoundTrip sends one oidc request; provider names what in_use is about.
func (c *Client) oidcRoundTrip(ctx context.Context, verbName, provider string, req *protocol.TaskControlRequest) (*protocol.OIDCConfigBody, error) {
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", verbName, err)
	}
	var r *protocol.OIDCResponse
	switch resp.Kind {
	case protocol.TaskControlKind_OidcShow:
		r = resp.OidcShow()
	case protocol.TaskControlKind_OidcSet:
		r = resp.OidcSet()
	case protocol.TaskControlKind_OidcProviderSet:
		r = resp.OidcProviderSet()
	case protocol.TaskControlKind_OidcProviderRm:
		r = resp.OidcProviderRm()
	}
	if r == nil || resp.Kind != req.Header.Kind {
		return nil, fmt.Errorf("%s: unexpected response kind=%v", verbName, resp.Kind)
	}
	body := &protocol.OIDCConfigBody{}
	if r.StreamId != 0 {
		if err := ReadResponseBody(ctx, c.Transport(), r.StreamId, body); err != nil {
			return nil, fmt.Errorf("%s: %w", verbName, err)
		}
	}
	switch r.Status {
	case protocol.OIDCStatus_Ok:
		if r.StreamId == 0 {
			return nil, fmt.Errorf("%s: done, but the server could not send the configuration", verbName)
		}
		return body, nil
	case protocol.OIDCStatus_InUse:
		e := &OIDCAffected{Provider: provider}
		for _, p := range body.Providers {
			if string(p.Name) == provider {
				e.Users = p.Users
			}
		}
		return nil, fmt.Errorf("%s: %w", verbName, e)
	case protocol.OIDCStatus_OperatorOnly:
		return nil, fmt.Errorf("%s: only the operator may", verbName)
	case protocol.OIDCStatus_CheckFailed:
		return nil, fmt.Errorf("%s: nothing stored, the provider does not check out: %s (--no-check stores it anyway)", verbName, r.Message)
	}
	return nil, fmt.Errorf("%s: %s", verbName, r.Message)
}

func (c *Client) OIDCShow(ctx context.Context) (*protocol.OIDCConfigBody, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OidcShow}}
	req.SetOidcShow(protocol.OIDCShowRequest{})
	return c.oidcRoundTrip(ctx, "oidc ls", "", req)
}

// OIDCSet changes what is not empty.
func (c *Client) OIDCSet(ctx context.Context, publicURL string, ttl time.Duration) (*protocol.OIDCConfigBody, error) {
	r := protocol.OIDCSetRequest{}
	if publicURL != "" {
		r.SetPublicUrlPresent(true)
		if !r.SetPublicUrl([]byte(publicURL)) {
			return nil, errors.New("oidc set: the public URL is too long")
		}
	}
	if ttl != 0 {
		r.SetLoginTtlPresent(true)
		r.LoginTtlMs = uint64(ttl / time.Millisecond)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OidcSet}}
	req.SetOidcSet(r)
	return c.oidcRoundTrip(ctx, "oidc set", "", req)
}

// OIDCProviderChange is `oidc provider set`: an empty Issuer, ClientID or
// Scopes keeps what the provider has, and a nil Secret the stored one.
type OIDCProviderChange struct {
	Name, Issuer, ClientID, Scopes string
	Secret                         *string // "" removes it
	NoCheck, Force                 bool
}

func (c *Client) OIDCProviderSet(ctx context.Context, p OIDCProviderChange) (*protocol.OIDCConfigBody, error) {
	const verbName = "oidc provider set"
	if p.Issuer == "" || p.ClientID == "" || p.Scopes == "" {
		cur, err := c.OIDCShow(ctx)
		if err != nil {
			return nil, err
		}
		for _, o := range cur.Providers {
			if string(o.Name) == p.Name {
				p.Issuer = orElse(p.Issuer, string(o.Issuer))
				p.ClientID = orElse(p.ClientID, string(o.ClientId))
				p.Scopes = orElse(p.Scopes, string(o.Scopes))
			}
		}
		if p.Issuer == "" || p.ClientID == "" {
			return nil, fmt.Errorf("%s: %s is new: --issuer and --client-id are required", verbName, p.Name)
		}
	}
	r := protocol.OIDCProviderSetRequest{}
	ok := r.SetName([]byte(p.Name)) && r.SetIssuer([]byte(p.Issuer)) && r.SetClientId([]byte(p.ClientID)) && r.SetScopes([]byte(p.Scopes))
	if p.Secret != nil {
		r.SetClientSecretPresent(true)
		ok = ok && r.SetClientSecret([]byte(*p.Secret))
	}
	if !ok {
		return nil, fmt.Errorf("%s: a value is longer than 255 bytes", verbName)
	}
	r.SetNoCheck(p.NoCheck)
	r.SetForce(p.Force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OidcProviderSet}}
	req.SetOidcProviderSet(r)
	return c.oidcRoundTrip(ctx, verbName, p.Name, req)
}

func orElse(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *Client) OIDCProviderRm(ctx context.Context, name string, force bool) (*protocol.OIDCConfigBody, error) {
	r := protocol.OIDCProviderRmRequest{}
	if !r.SetName([]byte(name)) {
		return nil, errors.New("oidc provider rm: the name is too long")
	}
	r.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_OidcProviderRm}}
	req.SetOidcProviderRm(r)
	return c.oidcRoundTrip(ctx, "oidc provider rm", name, req)
}

// LoginTTLText is a login lifetime as --login-ttl takes it.
func LoginTTLText(ms uint64) string {
	const day = 24 * time.Hour
	d := time.Duration(ms) * time.Millisecond
	if d >= day && d%day == 0 {
		return fmt.Sprintf("%dd", d/day)
	}
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// OIDCConfigText writes `oidc ls`.
func OIDCConfigText(out io.Writer, b *protocol.OIDCConfigBody) {
	if len(b.PublicUrl) == 0 {
		fmt.Fprintln(out, "public url: not set, so nobody can log in through a provider (oidc set --public-url https://HOST)")
	} else {
		fmt.Fprintf(out, "public url: %s\nredirect uri: %s (register it at the provider)\n", b.PublicUrl, b.RedirectUri)
	}
	fmt.Fprintf(out, "login ttl: %s\n", LoginTTLText(b.LoginTtlMs))
	if len(b.Providers) == 0 {
		fmt.Fprintln(out, "no providers")
	}
	for i := range b.Providers {
		fmt.Fprintln(out, OIDCProviderLine(&b.Providers[i]))
	}
}

// OIDCProviderLine is one provider's row. The secret itself is never answered.
func OIDCProviderLine(p *protocol.OIDCProviderRow) string {
	logins := 0
	for _, u := range p.Users {
		logins += int(u.Logins)
	}
	secret := "not set"
	if p.HasClientSecret() {
		secret = "set"
	}
	return fmt.Sprintf("provider %s  issuer=%s  client_id=%s  client_secret=%s  scopes=%s  users=%d  logins=%d",
		p.Name, p.Issuer, p.ClientId, secret, strings.ReplaceAll(string(p.Scopes), " ", ","), len(p.Users), logins)
}

type oidcConfigJSON struct {
	PublicURL    string             `json:"public_url"`
	RedirectURI  string             `json:"redirect_uri"`
	LoginTTLSecs uint64             `json:"login_ttl_seconds"`
	Providers    []oidcProviderJSON `json:"providers"`
}

type oidcProviderJSON struct {
	Name            string           `json:"name"`
	Issuer          string           `json:"issuer"`
	ClientID        string           `json:"client_id"`
	ClientSecretSet bool             `json:"client_secret_set"`
	Scopes          []string         `json:"scopes"`
	Users           []oidcLinkedJSON `json:"users"`
}

type oidcLinkedJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Logins    int    `json:"logins"`
	OnlyWayIn bool   `json:"only_way_in"`
}

func OIDCConfigJSON(out io.Writer, b *protocol.OIDCConfigBody) error {
	doc := oidcConfigJSON{PublicURL: string(b.PublicUrl), RedirectURI: string(b.RedirectUri), LoginTTLSecs: b.LoginTtlMs / 1000, Providers: []oidcProviderJSON{}}
	for _, p := range b.Providers {
		row := oidcProviderJSON{Name: string(p.Name), Issuer: string(p.Issuer), ClientID: string(p.ClientId), ClientSecretSet: p.HasClientSecret(),
			Scopes: strings.Fields(string(p.Scopes)), Users: []oidcLinkedJSON{}}
		for _, u := range p.Users {
			row.Users = append(row.Users, oidcLinkedJSON{ID: hex.EncodeToString(u.User.Id[:]), Name: string(u.Name), Logins: int(u.Logins), OnlyWayIn: u.OnlyWayIn()})
		}
		doc.Providers = append(doc.Providers, row)
	}
	return writeIndented(out, doc)
}

func writeIndented(out io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", b)
	return err
}

func OIDCLsWith(ctx context.Context, c *Client, asJSON bool, out io.Writer) error {
	b, err := c.OIDCShow(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return OIDCConfigJSON(out, b)
	}
	OIDCConfigText(out, b)
	return nil
}

func OIDCSetWith(ctx context.Context, c *Client, a verb.OIDCSetAction, out io.Writer) error {
	b, err := c.OIDCSet(ctx, a.PublicURL, a.LoginTTL)
	if err != nil {
		return err
	}
	OIDCConfigText(out, b)
	if a.PublicURL != "" {
		fmt.Fprintln(out, "an invitation link names the address it was made with: after a change of address, user invite makes a new one")
	}
	return nil
}

// OIDCProviderSetWith runs oidc provider set; secret as in OIDCProviderChange.
func OIDCProviderSetWith(ctx context.Context, c *Client, a verb.OIDCProviderSetAction, secret *string, out io.Writer) error {
	if a.NoClientSecret {
		secret = new(string)
	}
	b, err := c.OIDCProviderSet(ctx, OIDCProviderChange{Name: a.Name, Issuer: a.Issuer, ClientID: a.ClientID,
		Scopes: strings.Join(strings.FieldsFunc(a.Scopes, func(r rune) bool { return r == ',' || r == ' ' }), " "),
		Secret: secret, NoCheck: a.NoCheck, Force: a.Force})
	if err != nil {
		return err
	}
	for i := range b.Providers {
		if string(b.Providers[i].Name) == a.Name {
			fmt.Fprintln(out, OIDCProviderLine(&b.Providers[i]))
		}
	}
	if len(b.PublicUrl) == 0 {
		fmt.Fprintln(out, "nobody can log in through it until a public URL is set: oidc set --public-url https://HOST")
	} else {
		fmt.Fprintf(out, "redirect uri to register at the provider: %s\n", b.RedirectUri)
	}
	return nil
}

func OIDCProviderRmWith(ctx context.Context, c *Client, a verb.OIDCProviderRmAction, out io.Writer) error {
	if _, err := c.OIDCProviderRm(ctx, a.Name, a.Force); err != nil {
		return err
	}
	fmt.Fprintf(out, "provider %s: removed; the logins through it ended. Users stay linked to it: setting the same issuer again lets them log in again\n", a.Name)
	return nil
}

// --- users' links and logins ---

// userLoginRoundTrip sends one user_* login request.
func (c *Client) userLoginRoundTrip(ctx context.Context, verbName, word string, req *protocol.TaskControlRequest) (*protocol.UserLoginResponse, error) {
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", verbName, err)
	}
	var r *protocol.UserLoginResponse
	switch resp.Kind {
	case protocol.TaskControlKind_UserLogins:
		r = resp.UserLogins()
	case protocol.TaskControlKind_UserLoginEnd:
		r = resp.UserLoginEnd()
	case protocol.TaskControlKind_UserInvite:
		r = resp.UserInvite()
	case protocol.TaskControlKind_UserUnlink:
		r = resp.UserUnlink()
	case protocol.TaskControlKind_UserEnable:
		r = resp.UserEnable()
	case protocol.TaskControlKind_UserExpiry:
		r = resp.UserExpiry()
	}
	if r == nil || resp.Kind != req.Header.Kind {
		return nil, fmt.Errorf("%s: unexpected response kind=%v", verbName, resp.Kind)
	}
	switch r.Status {
	case protocol.UserLoginStatus_Ok:
		return r, nil
	case protocol.UserLoginStatus_OperatorOnly:
		return nil, fmt.Errorf("%s: only the operator may", verbName)
	case protocol.UserLoginStatus_NoSuchUser:
		return nil, fmt.Errorf("%s: no user %q within your reach (a user reaches their own logins only)", verbName, word)
	}
	return nil, fmt.Errorf("%s: %w", verbName, &userLoginRefusal{r.Status, string(r.Message)})
}

type userLoginRefusal struct {
	status protocol.UserLoginStatus
	msg    string
}

func (e *userLoginRefusal) Error() string { return e.msg }

// UserLogins is the links and logins of every user the caller may ask about:
// all of them for the operator, themself for a user.
func (c *Client) UserLogins(ctx context.Context) (map[protocol.TaskID]protocol.UserLoginsRow, error) {
	r := protocol.UserLoginsRequest{}
	r.SetAll(true)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserLogins}}
	req.SetUserLogins(r)
	resp, err := c.userLoginRoundTrip(ctx, "user logins", "", req)
	if err != nil {
		return nil, err
	}
	var b protocol.UserLoginsBody
	if err := ReadResponseBody(ctx, c.Transport(), resp.StreamId, &b); err != nil {
		return nil, fmt.Errorf("user logins: %w", err)
	}
	out := map[protocol.TaskID]protocol.UserLoginsRow{}
	for _, u := range b.Users {
		out[u.User] = u
	}
	return out, nil
}

// SnapshotUsers is `user ls`'s rows, each with its links and logins.
func (c *Client) SnapshotUsers(ctx context.Context) ([]UserRow, error) {
	lr, err := c.SnapshotFinished(ctx, verb.FinishedAll)
	if err != nil {
		return nil, err
	}
	rows := UserRows(lr)
	if len(rows) == 0 {
		return rows, nil
	}
	logins, err := c.UserLogins(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if l, ok := logins[rows[i].Task.Id]; ok {
			rows[i].Access = &l
		}
	}
	return rows, nil
}

// UserInvitation is an unused one-time link.
type UserInvitation struct {
	URL       string
	ExpiresAt time.Time
}

// InvitationText is what every surface shows for one.
func (i UserInvitation) Text() string {
	return fmt.Sprintf("invitation: %s\nit works once, until %s: whoever opens it first and logs in at a provider becomes this user. In a terminal: harness-cli login - (it asks for the link, which then stays out of the shell's history)",
		i.URL, i.ExpiresAt.Format(time.RFC3339))
}

func (c *Client) userByWord(ctx context.Context, verbName, word string) (protocol.TaskID, string, error) {
	tasks, err := c.allTasks(ctx)
	if err != nil {
		return protocol.TaskID{}, "", fmt.Errorf("%s: %w", verbName, err)
	}
	id, err := resolveUserIn(tasks, word)
	if err != nil {
		return protocol.TaskID{}, "", fmt.Errorf("%s: %w", verbName, err)
	}
	return id, UserNamesIn(tasks).Label(id), nil
}

func (c *Client) inviteUser(ctx context.Context, verbName string, id protocol.TaskID) (UserInvitation, error) {
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserInvite}}
	req.SetUserInvite(protocol.UserIDRequest{User: id})
	r, err := c.userLoginRoundTrip(ctx, verbName, hex.EncodeToString(id.Id[:4]), req)
	if err != nil {
		return UserInvitation{}, err
	}
	return UserInvitation{URL: string(r.InviteUrl), ExpiresAt: time.UnixMilli(int64(r.InviteExpiresAtUnixMs))}, nil
}

// UserInvite makes a user's one-time link; it replaces an unused one.
func UserInvite(ctx context.Context, c *Client, word string) (UserInvitation, string, error) {
	id, name, err := c.userByWord(ctx, "user invite", word)
	if err != nil {
		return UserInvitation{}, "", err
	}
	inv, err := c.inviteUser(ctx, "user invite", id)
	return inv, name, err
}

func UserInviteWith(ctx context.Context, c *Client, word string, out io.Writer) error {
	inv, name, err := UserInvite(ctx, c, word)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "user %s: invited\n%s\n", name, inv.Text())
	return nil
}

func UserUnlinkWith(ctx context.Context, c *Client, a verb.UserUnlinkAction, out io.Writer) error {
	id, name, err := c.userByWord(ctx, "user unlink", a.User)
	if err != nil {
		return err
	}
	r := protocol.UserUnlinkRequest{User: id}
	if !r.SetIssuer([]byte(a.Issuer)) {
		return errors.New("user unlink: the issuer is too long")
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserUnlink}}
	req.SetUserUnlink(r)
	if _, err := c.userLoginRoundTrip(ctx, "user unlink", a.User, req); err != nil {
		return err
	}
	fmt.Fprintf(out, "user %s: unlinked from %s; the logins through it ended (user invite %s links another identity)\n", name, a.Issuer, name)
	return nil
}

func UserEnableWith(ctx context.Context, c *Client, word string, out io.Writer) error {
	id, name, err := c.userByWord(ctx, "user enable", word)
	if err != nil {
		return err
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserEnable}}
	req.SetUserEnable(protocol.UserIDRequest{User: id})
	if _, err := c.userLoginRoundTrip(ctx, "user enable", word, req); err != nil {
		return err
	}
	fmt.Fprintf(out, "user %s: enabled, with the key and identity links it had; its schedules fire again and its credentials work. Its ended logins stay ended\n", name)
	return nil
}

// UserExpiryWith runs user expiry and prints the user as it is afterwards.
func UserExpiryWith(ctx context.Context, c *Client, a verb.UserExpiryAction, out io.Writer) error {
	r := protocol.UserExpiryRequest{}
	if !a.Never {
		d, err := verb.ParseUserTTL(a.TTL)
		if err != nil {
			return fmt.Errorf("user expiry: %w", err)
		}
		r.TtlMs = uint64(d / time.Millisecond)
	}
	id, name, err := c.userByWord(ctx, "user expiry", a.User)
	if err != nil {
		return err
	}
	r.User = id
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserExpiry}}
	req.SetUserExpiry(r)
	if _, err := c.userLoginRoundTrip(ctx, "user expiry", a.User, req); err != nil {
		return err
	}
	tasks, err := c.allTasks(ctx)
	if err != nil {
		return fmt.Errorf("user expiry: %s was changed, but could not be read back: %w", name, err)
	}
	for i := range tasks {
		if tasks[i].Id != id {
			continue
		}
		line := fmt.Sprintf("user %s: expires %s", name, CredentialExpiryLabel(&tasks[i]))
		if protocol.FinishedStatus(tasks[i].Status) {
			line += "; still disabled (user enable " + name + " enables it)"
		}
		fmt.Fprintln(out, line)
	}
	return nil
}

func (c *Client) endLogins(ctx context.Context, verbName, word string, id protocol.TaskID, prefix string) error {
	r := protocol.UserLoginEndRequest{User: id}
	if !r.SetKeyPrefix([]byte(prefix)) {
		return fmt.Errorf("%s: the login's id is too long", verbName)
	}
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_UserLoginEnd}}
	req.SetUserLoginEnd(r)
	_, err := c.userLoginRoundTrip(ctx, verbName, word, req)
	return err
}

// LoginID is how a login is named: the first 16 hex of its key.
func LoginID(k *protocol.UserLoginKey) string { return hex.EncodeToString(k.Key[:8]) }

// UserLoginsWith runs user logins: the list, or --end.
func UserLoginsWith(ctx context.Context, c *Client, a verb.UserLoginsAction, out io.Writer) error {
	if a.End != "" {
		id, name, err := c.userByWord(ctx, "user logins", a.User)
		if err != nil {
			return err
		}
		prefix, what := a.End, "login "+a.End
		if a.End == verb.AllLogins {
			prefix, what = "", "every login"
		}
		if err := c.endLogins(ctx, "user logins", a.User, id, prefix); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: %s ended\n", name, what)
		return nil
	}
	rows, err := c.SnapshotUsers(ctx)
	if err != nil {
		return err
	}
	if a.User != "" {
		id, _, err := c.userByWord(ctx, "user logins", a.User)
		if err != nil {
			return err
		}
		kept := rows[:0]
		for _, u := range rows {
			if u.Task.Id == id {
				kept = append(kept, u)
			}
		}
		rows = kept
	}
	if a.JSON {
		docs := []userAccessJSON{}
		for _, u := range rows {
			docs = append(docs, userAccessDoc(u))
		}
		return writeIndented(out, docs)
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "no users")
	}
	for _, u := range rows {
		fmt.Fprintf(out, "user %s\n", u.Name)
		for _, l := range UserAccessLines(u) {
			fmt.Fprintln(out, "  "+l)
		}
	}
	return nil
}

// UserAccessLines are how a user can log in and where they are logged in.
func UserAccessLines(u UserRow) []string {
	if u.Access == nil {
		return []string{"logins: not shown to you"}
	}
	lines := []string{"key: " + yesNo(u.Access.HasKey())}
	for _, l := range u.Access.Links {
		provider := string(l.Provider)
		if provider == "" {
			provider = "(not configured, so it does nothing)"
		}
		lines = append(lines, fmt.Sprintf("link: %s  issuer=%s  subject=%s  email=%s  since=%s", provider, l.Issuer,
			taskNameText(l.Subject), orElse(taskNameText(l.Email), "-"), msTime(l.LinkedAtUnixMs)))
	}
	if len(u.Access.Links) == 0 {
		lines = append(lines, "links: none")
	}
	for i := range u.Access.Logins {
		l := &u.Access.Logins[i]
		lines = append(lines, fmt.Sprintf("login: %s  provider=%s  from=%s  since=%s  until=%s", LoginID(l), l.Provider,
			EnumWireName(l.Surface.String()), msTime(l.CreatedAtUnixMs), msTime(l.ExpiresAtUnixMs)))
	}
	if len(u.Access.Logins) == 0 {
		lines = append(lines, "logins: none")
	}
	if u.Access.InviteExpiresAtUnixMs != 0 {
		lines = append(lines, "invitation: unused, until "+msTime(u.Access.InviteExpiresAtUnixMs))
	}
	if u.Access.NoWayIn() {
		lines = append(lines, "no way to log in: user invite "+u.Name)
	}
	return lines
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func msTime(ms uint64) string { return time.UnixMilli(int64(ms)).Format(time.RFC3339) }

// userAccessColumn is `user ls`'s part about logging in.
func userAccessColumn(a *protocol.UserLoginsRow) string {
	if a == nil {
		return ""
	}
	links := []string{}
	for _, l := range a.Links {
		links = append(links, orElse(string(l.Provider), "(not configured)"))
	}
	s := fmt.Sprintf("  key=%s  links=%s  logins=%d", yesNo(a.HasKey()), orElse(strings.Join(links, ","), "none"), len(a.Logins))
	if a.InviteExpiresAtUnixMs != 0 {
		s += "  invited"
	}
	if a.NoWayIn() {
		s += "  NO WAY TO LOG IN"
	}
	return s
}

type userAccessJSON struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	HasKey          bool            `json:"has_key"`
	NoWayIn         bool            `json:"no_way_in"`
	InviteExpiresAt string          `json:"invite_expires_at,omitempty"`
	Links           []userLinkJSON  `json:"links"`
	Logins          []userLoginJSON `json:"logins"`
}

type userLinkJSON struct {
	Provider string `json:"provider"` // "" = the issuer is not configured
	Issuer   string `json:"issuer"`
	Subject  string `json:"subject"`
	Email    string `json:"email"`
	LinkedAt string `json:"linked_at"`
}

type userLoginJSON struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Surface   string `json:"surface"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

func userAccessDoc(u UserRow) userAccessJSON {
	doc := userAccessJSON{ID: u.ID, Name: u.Name, Links: []userLinkJSON{}, Logins: []userLoginJSON{}}
	if u.Access == nil {
		return doc
	}
	doc.HasKey, doc.NoWayIn = u.Access.HasKey(), u.Access.NoWayIn()
	if ms := u.Access.InviteExpiresAtUnixMs; ms != 0 {
		doc.InviteExpiresAt = msTime(ms)
	}
	for _, l := range u.Access.Links {
		doc.Links = append(doc.Links, userLinkJSON{Provider: string(l.Provider), Issuer: string(l.Issuer), Subject: string(l.Subject), Email: string(l.Email), LinkedAt: msTime(l.LinkedAtUnixMs)})
	}
	for i := range u.Access.Logins {
		l := &u.Access.Logins[i]
		doc.Logins = append(doc.Logins, userLoginJSON{ID: LoginID(l), Provider: string(l.Provider), Surface: EnumWireName(l.Surface.String()), CreatedAt: msTime(l.CreatedAtUnixMs), ExpiresAt: msTime(l.ExpiresAtUnixMs)})
	}
	return doc
}

// LogoutWith ends the login this process connects with. A user's own key is no
// login and stays.
func LogoutWith(ctx context.Context, c *Client, out io.Writer) error {
	if c.loginKey == nil {
		return errors.New("logout: this connection is no user's login")
	}
	err := c.endLogins(ctx, "logout", hex.EncodeToString(c.self.Id[:4]), c.self, hex.EncodeToString(c.loginKey))
	var refused *userLoginRefusal
	if errors.As(err, &refused) && refused.status == protocol.UserLoginStatus_NotFound {
		return errors.New("logout: this is a key of the user's own, not a login, so it has no end (user rekey or user disable stops it)")
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "logged out: the login's key no longer works")
	return nil
}
