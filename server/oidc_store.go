package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// OIDC logins (docs/superpowers/specs/2026-12-29-oidc-login-design.md): which
// providers the operator configured, which identities belong to which user, and
// the login keys made valid through them. One store and one file, because a
// login key is valid only while its link and its provider exist: a change of
// either and its effect on the keys are one write.

const (
	loginTTLDefault = 7 * 24 * time.Hour
	loginTTLMin     = 5 * time.Minute
	inviteTTL       = 24 * time.Hour

	maxOIDCProviders = 8
	maxLinksPerUser  = 8
	maxLoginsPerUser = 16
)

var (
	ErrNoProvider     = errors.New("no provider has that name")
	ErrIssuerTaken    = errors.New("another provider has that issuer")
	ErrNotLinked      = errors.New("no user is linked to this identity")
	ErrInviteInvalid  = errors.New("the invitation is used, replaced or expired")
	ErrLinkedToOther  = errors.New("this identity belongs to another user")
	ErrTooManyLogins  = fmt.Errorf("the user has %d logins already; end one first (harness-cli user logins lists them; the operator can too)", maxLoginsPerUser)
	ErrNoLogin        = errors.New("no such login")
	ErrNoLink         = errors.New("the user has no link to that issuer")
	oidcProviderName  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	defaultOIDCScopes = []string{"openid", "email"}
)

// OIDCProvider is one configured identity provider.
type OIDCProvider struct {
	Name         string   `json:"name"`
	Issuer       string   `json:"issuer"`
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"`
	Scopes       []string `json:"scopes"`
	// Revision changes with every write. A login in progress carries the one it
	// began under, so it cannot finish under another configuration.
	Revision uint64 `json:"revision"`
}

// oidcLink says an identity is a user's.
type oidcLink struct {
	User     string    `json:"user"` // 32-hex id of the user's row
	Issuer   string    `json:"issuer"`
	Subject  string    `json:"subject"`
	Email    string    `json:"email,omitempty"` // a label; decides nothing
	LinkedAt time.Time `json:"linked_at"`
}

// oidcLogin is a key a client generated, valid as the user's until ExpiresAt.
type oidcLogin struct {
	Key       string                 `json:"key"` // hex Ed25519 public key
	User      string                 `json:"user"`
	Issuer    string                 `json:"issuer"`
	Subject   string                 `json:"subject"`
	Surface   protocol.ClientSurface `json:"surface"`
	CreatedAt time.Time              `json:"created_at"`
	ExpiresAt time.Time              `json:"expires_at"`
}

type oidcInvite struct {
	User      string    `json:"user"`
	Hash      string    `json:"hash"` // hex SHA-256 of the secret
	ExpiresAt time.Time `json:"expires_at"`
}

type oidcState struct {
	PublicURL    string         `json:"public_url,omitempty"`
	LoginTTLSec  int64          `json:"login_ttl_sec,omitempty"` // 0 = loginTTLDefault
	NextRevision uint64         `json:"next_revision,omitempty"`
	Providers    []OIDCProvider `json:"providers"`
	Links        []oidcLink     `json:"links"`
	Logins       []oidcLogin    `json:"logins"`
	Invites      []oidcInvite   `json:"invites,omitempty"`
}

func (s oidcState) clone() oidcState {
	s.Providers = slices.Clone(s.Providers)
	s.Links = slices.Clone(s.Links)
	s.Logins = slices.Clone(s.Logins)
	s.Invites = slices.Clone(s.Invites)
	return s
}

func (s *oidcState) ttl() time.Duration {
	if s.LoginTTLSec == 0 {
		return loginTTLDefault
	}
	return time.Duration(s.LoginTTLSec) * time.Second
}

func (s *oidcState) hasIssuer(issuer string) bool {
	return slices.ContainsFunc(s.Providers, func(p OIDCProvider) bool { return p.Issuer == issuer })
}

func (s *oidcState) linkOf(issuer, subject string) *oidcLink {
	i := slices.IndexFunc(s.Links, func(l oidcLink) bool { return l.Issuer == issuer && l.Subject == subject })
	if i < 0 {
		return nil
	}
	return &s.Links[i]
}

// valid: the login has not expired, and its provider and link still exist.
func (s *oidcState) valid(l oidcLogin, now time.Time) bool {
	if !l.ExpiresAt.After(now) || !s.hasIssuer(l.Issuer) {
		return false
	}
	link := s.linkOf(l.Issuer, l.Subject)
	return link != nil && link.User == l.User
}

// OIDCStore is the state above, persisted as <data-dir>/oidc.json.
type OIDCStore struct {
	mu   sync.Mutex
	path string // "" = memory only
	st   oidcState
	// OnChange runs after every write, outside the lock. Set before the store
	// is shared.
	OnChange func()
	// watched is the logins that worked when TakeEnded last ran, and those
	// recorded since, key → user.
	watched map[string]string
}

// LoadOIDCStore reads path (absent = empty). A file that does not parse is an
// error: starting empty would drop every link, silently.
func LoadOIDCStore(path string) (*OIDCStore, error) {
	st := &OIDCStore{path: path}
	if path == "" {
		return st, nil
	}
	data, err := datadir.At(path).ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("oidc %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &st.st); err != nil {
		// Not the decoder's text: it can quote the file, which holds secrets.
		return nil, fmt.Errorf("oidc %s: not valid JSON for this server", path)
	}
	return st, nil
}

// update applies f to a copy and keeps the copy only once it is saved, so
// memory never holds what the file does not.
func (o *OIDCStore) update(f func(*oidcState) error) error {
	o.mu.Lock()
	next := o.st.clone()
	err := f(&next)
	if err == nil {
		err = o.save(next)
	}
	if err == nil {
		o.st = next
		// Before TakeEnded next runs, a login may be made, used and ended.
		for _, l := range next.Logins {
			if o.watched == nil {
				o.watched = map[string]string{}
			}
			o.watched[l.Key] = l.User
		}
	}
	o.mu.Unlock()
	if err == nil && o.OnChange != nil {
		o.OnChange()
	}
	return err
}

func (o *OIDCStore) save(s oidcState) error {
	if o.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(o.path, append(data, '\n')); err != nil {
		return fmt.Errorf("oidc: %w", err)
	}
	return nil
}

func (o *OIDCStore) snapshot() oidcState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.st.clone()
}

// httpsOrLoopback is a URL a browser or this server may be sent to with a
// secret in it: https, or plain http to this machine.
func httpsOrLoopback(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("want https://HOST[:PORT][/PATH]")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("must be https (http is accepted for a loopback host only)")
	}
	return u, nil
}

// normalizePublicURL is the origin browsers reach the server at. A path is
// refused: the WebUI and /oidc/ are served from the root.
func normalizePublicURL(raw string) (string, error) {
	u, err := httpsOrLoopback(raw)
	if err != nil {
		return "", fmt.Errorf("public URL: %w", err)
	}
	if strings.Trim(u.Path, "/") != "" {
		return "", errors.New("public URL: no path is allowed")
	}
	host := strings.ToLower(u.Host)
	if strings.ContainsFunc(host, func(r rune) bool { return r > 0x7e }) {
		return "", errors.New("public URL: write the host name as browsers send it, in punycode (xn--…)")
	}
	// A login compares it with the Origin header, which names no default port.
	if port := map[string]string{"https": ":443", "http": ":80"}[u.Scheme]; strings.HasSuffix(host, port) {
		host = strings.TrimSuffix(host, port)
	}
	return u.Scheme + "://" + strings.TrimSuffix(host, ":"), nil
}

// SetServer writes the public URL and the login lifetime; nil keeps one. A
// shorter lifetime cuts the logins that exist, a longer one extends none.
func (o *OIDCStore) SetServer(publicURL *string, ttl *time.Duration) error {
	var origin string
	if publicURL != nil && *publicURL != "" {
		var err error
		if origin, err = normalizePublicURL(*publicURL); err != nil {
			return err
		}
	}
	if ttl != nil && (*ttl < loginTTLMin || *ttl > CredentialMaxTTL) {
		return fmt.Errorf("login TTL: %s to %s, got %s", loginTTLMin, CredentialMaxTTL, *ttl)
	}
	return o.update(func(s *oidcState) error {
		if publicURL != nil {
			s.PublicURL = origin
		}
		if ttl != nil {
			s.LoginTTLSec = int64(*ttl / time.Second)
			for i := range s.Logins {
				if limit := s.Logins[i].CreatedAt.Add(s.ttl()); limit.Before(s.Logins[i].ExpiresAt) {
					s.Logins[i].ExpiresAt = limit
				}
			}
		}
		return nil
	})
}

// A provider is configured by one datagram (OIDCProviderSetRequest).
const (
	oidcFieldMax  = 255
	oidcScopesMax = 128
)

// secretChange says what SetProvider does with the client secret. The zero
// value keeps the stored one.
type secretChange struct {
	replace bool
	value   string // "" with replace removes it
}

// checkProvider is p with its defaults, or why it cannot be stored.
func checkProvider(p OIDCProvider) (OIDCProvider, error) {
	if !oidcProviderName.MatchString(p.Name) {
		return p, errors.New("a provider's name is 1 to 32 characters: a-z first, then a-z, 0-9 or -")
	}
	if _, err := httpsOrLoopback(p.Issuer); err != nil {
		return p, fmt.Errorf("issuer: %w", err)
	}
	if p.ClientID == "" {
		return p, errors.New("a client id is required")
	}
	if len(p.Issuer) > oidcFieldMax || len(p.ClientID) > oidcFieldMax || len(strings.Join(p.Scopes, " ")) > oidcScopesMax {
		return p, fmt.Errorf("an issuer and a client id are at most %d bytes, the scopes %d", oidcFieldMax, oidcScopesMax)
	}
	if len(p.Scopes) == 0 {
		p.Scopes = slices.Clone(defaultOIDCScopes)
	}
	if !slices.Contains(p.Scopes, "openid") {
		return p, errors.New(`scopes must include "openid"`)
	}
	return p, nil
}

// SetProvider creates or replaces the provider p.Name. drop, when set, is asked
// before an issuer change drops the one it had.
func (o *OIDCStore) SetProvider(p OIDCProvider, secret secretChange, drop dropGuard) error {
	p, err := checkProvider(p)
	if err != nil {
		return err
	}
	if len(secret.value) > oidcFieldMax {
		return fmt.Errorf("a client secret is at most %d bytes", oidcFieldMax)
	}
	return o.update(func(s *oidcState) error {
		at := -1
		for i, cur := range s.Providers {
			if cur.Name == p.Name {
				at = i
			} else if cur.Issuer == p.Issuer {
				return ErrIssuerTaken
			}
		}
		if at >= 0 && s.Providers[at].Issuer != p.Issuer {
			old := s.Providers[at].Issuer
			if drop != nil {
				if err := drop(s, old); err != nil {
					return err
				}
			}
			s.endIssuer(old)
		}
		p.ClientSecret = ""
		switch {
		case secret.replace:
			p.ClientSecret = secret.value
		case at >= 0 && s.Providers[at].Issuer == p.Issuer:
			// Kept for the same issuer only: a secret is never sent to one it
			// was not given for.
			p.ClientSecret = s.Providers[at].ClientSecret
		}
		s.NextRevision++
		p.Revision = s.NextRevision
		if at >= 0 {
			s.Providers[at] = p
			return nil
		}
		if len(s.Providers) >= maxOIDCProviders {
			return fmt.Errorf("at most %d providers", maxOIDCProviders)
		}
		s.Providers = append(s.Providers, p)
		return nil
	})
}

// RemoveProvider ends the logins made through the provider, by valid. Links
// stay, so putting the provider back makes them usable again; the logins are
// deleted, so it revives none. drop, when set, may refuse.
func (o *OIDCStore) RemoveProvider(name string, drop dropGuard) error {
	return o.update(func(s *oidcState) error {
		i := slices.IndexFunc(s.Providers, func(p OIDCProvider) bool { return p.Name == name })
		if i < 0 {
			return ErrNoProvider
		}
		issuer := s.Providers[i].Issuer
		if drop != nil {
			if err := drop(s, issuer); err != nil {
				return err
			}
		}
		s.Providers = slices.Delete(s.Providers, i, i+1)
		s.endIssuer(issuer)
		return nil
	})
}

// endIssuer deletes the logins made through an issuer that is no longer
// configured. Not only by valid: configuring it again would revive them.
func (s *oidcState) endIssuer(issuer string) {
	s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return l.Issuer == issuer })
}

func hashSecret(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// newSecret is 128 random bits as URL-safe text.
func newSecret() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Invite makes the one unused invitation of user, replacing an earlier one.
// Only its hash is stored.
func (o *OIDCStore) Invite(user string, now time.Time) (secret string, expiresAt time.Time, err error) {
	if secret, err = newSecret(); err != nil {
		return "", time.Time{}, err
	}
	expiresAt = now.Round(0).Add(inviteTTL)
	err = o.update(func(s *oidcState) error {
		s.Invites = slices.DeleteFunc(s.Invites, func(i oidcInvite) bool { return i.User == user || !i.ExpiresAt.After(now) })
		s.Invites = append(s.Invites, oidcInvite{User: user, Hash: hashSecret(secret), ExpiresAt: expiresAt})
		return nil
	})
	return secret, expiresAt, err
}

// Identify is the user a verified identity belongs to. With an invitation it is
// linked to the invited user first, and the invitation is used up; one that is
// refused links nothing and stays usable.
func (o *OIDCStore) Identify(issuer, subject, email, invite string, now time.Time) (user string, err error) {
	err = o.update(func(s *oidcState) (err error) {
		user, err = s.identify(issuer, subject, email, invite, now)
		return err
	})
	return user, err
}

// WouldIdentify is Identify's answer, with nothing linked or used up.
func (o *OIDCStore) WouldIdentify(issuer, subject, email, invite string, now time.Time) (string, error) {
	s := o.snapshot()
	return s.identify(issuer, subject, email, invite, now)
}

func (s *oidcState) identify(issuer, subject, email, invite string, now time.Time) (user string, err error) {
	if issuer == "" || subject == "" {
		return "", ErrNotLinked
	}
	link := s.linkOf(issuer, subject)
	if invite == "" {
		if link == nil {
			return "", ErrNotLinked
		}
		link.Email, user = email, link.User
		return user, nil
	}
	hash := hashSecret(invite)
	at := slices.IndexFunc(s.Invites, func(i oidcInvite) bool { return i.Hash == hash && i.ExpiresAt.After(now) })
	if at < 0 {
		return "", ErrInviteInvalid
	}
	user = s.Invites[at].User
	if link != nil {
		if link.User != user {
			return "", ErrLinkedToOther
		}
		link.Email = email
	} else {
		held := 0
		for _, l := range s.Links {
			if l.User == user {
				held++
			}
		}
		if held >= maxLinksPerUser {
			return "", fmt.Errorf("the user has %d links already", maxLinksPerUser)
		}
		s.Links = append(s.Links, oidcLink{User: user, Issuer: issuer, Subject: subject, Email: email, LinkedAt: now})
	}
	s.Invites = slices.Delete(s.Invites, at, at+1)
	return user, nil
}

// AddLogin makes pub valid as the user's until the login lifetime has passed.
// The link and the provider's revision are read again here: both may have
// changed since the identity was verified.
func (o *OIDCStore) AddLogin(user string, provider string, revision uint64, subject string, pub [32]byte, surface protocol.ClientSurface, now time.Time) (time.Time, error) {
	var expiresAt time.Time
	err := o.update(func(s *oidcState) (err error) {
		expiresAt, err = s.addLogin(user, provider, revision, subject, pub, surface, now)
		return err
	})
	return expiresAt, err
}

// LogIn is Identify and AddLogin as one change: a login that is refused uses up
// no invitation and links nothing. user is who WouldIdentify said it is.
func (o *OIDCStore) LogIn(user string, c oidcCode, now time.Time) (time.Time, error) {
	var expiresAt time.Time
	err := o.update(func(s *oidcState) error {
		got, err := s.identify(c.issuer, c.subject, c.email, c.invite, now)
		if err != nil {
			return err
		}
		if got != user {
			return ErrNotLinked
		}
		expiresAt, err = s.addLogin(user, c.provider, c.revision, c.subject, c.pub, c.surface, now)
		return err
	})
	return expiresAt, err
}

func (s *oidcState) addLogin(user string, provider string, revision uint64, subject string, pub [32]byte, surface protocol.ClientSurface, now time.Time) (expiresAt time.Time, err error) {
	if !credentialKeyUsable(pub) {
		return expiresAt, errors.New("not a usable Ed25519 public key")
	}
	// Without the monotonic reading, which stands still while the host is
	// suspended: a login ends by the clock on the wall.
	now = now.Round(0)
	i := slices.IndexFunc(s.Providers, func(p OIDCProvider) bool { return p.Name == provider && p.Revision == revision })
	if i < 0 {
		return expiresAt, ErrNoProvider
	}
	issuer := s.Providers[i].Issuer
	if link := s.linkOf(issuer, subject); link == nil || link.User != user {
		return expiresAt, ErrNotLinked
	}
	s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return !s.valid(l, now) })
	key, held := hex.EncodeToString(pub[:]), 0
	for _, l := range s.Logins {
		if l.Key == key {
			return expiresAt, errors.New("the key is in use already")
		}
		if l.User == user {
			held++
		}
	}
	if held >= maxLoginsPerUser {
		return expiresAt, ErrTooManyLogins
	}
	expiresAt = now.Add(s.ttl())
	s.Logins = append(s.Logins, oidcLogin{Key: key, User: user, Issuer: issuer, Subject: subject, Surface: surface, CreatedAt: now, ExpiresAt: expiresAt})
	return expiresAt, nil
}

// LoginValid reports whether pub is a login key of user that works at now. That
// the user is live is TaskStore's to say.
func (o *OIDCStore) LoginValid(user string, pub [32]byte, now time.Time) bool {
	key := hex.EncodeToString(pub[:])
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, l := range o.st.Logins {
		if l.Key == key && l.User == user {
			return o.st.valid(l, now)
		}
	}
	return false
}

// LoginKeys is the keys LoginValid accepts for user.
func (o *OIDCStore) LoginKeys(user string, now time.Time) [][32]byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out [][32]byte
	for _, l := range o.st.Logins {
		if l.User != user || !o.st.valid(l, now) {
			continue
		}
		var k [32]byte
		if raw, err := hex.DecodeString(l.Key); err == nil && len(raw) == len(k) {
			copy(k[:], raw)
			out = append(out, k)
		}
	}
	return out
}

// EndLogin ends the login of user whose key starts with keyPrefix.
func (o *OIDCStore) EndLogin(user, keyPrefix string) error {
	return o.update(func(s *oidcState) error {
		at := -1
		for i, l := range s.Logins {
			if l.User != user || !strings.HasPrefix(l.Key, keyPrefix) {
				continue
			}
			if at >= 0 {
				return errors.New("more than one login has that prefix")
			}
			at = i
		}
		if at < 0 || len(keyPrefix) < 8 {
			return ErrNoLogin
		}
		s.Logins = slices.Delete(s.Logins, at, at+1)
		return nil
	})
}

// EndLogins ends every login of user and its unused invitation, and keeps the
// links: what `user disable` does.
func (o *OIDCStore) EndLogins(user string) error {
	return o.update(func(s *oidcState) error {
		s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return l.User == user })
		s.Invites = slices.DeleteFunc(s.Invites, func(i oidcInvite) bool { return i.User == user })
		return nil
	})
}

// EndLoginKeys ends every login of user and nothing else.
func (o *OIDCStore) EndLoginKeys(user string) error {
	return o.update(func(s *oidcState) error {
		s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return l.User == user })
		return nil
	})
}

// Unlink removes user's links to issuer with the logins made through them.
func (o *OIDCStore) Unlink(user, issuer string) error {
	return o.update(func(s *oidcState) error {
		before := len(s.Links)
		s.Links = slices.DeleteFunc(s.Links, func(l oidcLink) bool { return l.User == user && l.Issuer == issuer })
		if len(s.Links) == before {
			return ErrNoLink
		}
		s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return l.User == user && l.Issuer == issuer })
		return nil
	})
}

// Users is every user something is recorded for.
func (o *OIDCStore) Users() []string {
	s := o.snapshot()
	var out []string
	for _, l := range s.Links {
		out = append(out, l.User)
	}
	for _, l := range s.Logins {
		out = append(out, l.User)
	}
	for _, i := range s.Invites {
		out = append(out, i.User)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ForgetUser removes everything recorded for a user whose row is gone.
func (o *OIDCStore) ForgetUser(user string) error {
	return o.update(func(s *oidcState) error {
		s.Links = slices.DeleteFunc(s.Links, func(l oidcLink) bool { return l.User == user })
		s.Logins = slices.DeleteFunc(s.Logins, func(l oidcLogin) bool { return l.User == user })
		s.Invites = slices.DeleteFunc(s.Invites, func(i oidcInvite) bool { return i.User == user })
		return nil
	})
}

// NextExpiry is the earliest expiry after now, zero with none.
func (o *OIDCStore) NextExpiry(now time.Time) time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	var next time.Time
	for _, l := range o.st.Logins {
		if l.ExpiresAt.After(now) && (next.IsZero() || l.ExpiresAt.Before(next)) {
			next = l.ExpiresAt
		}
	}
	return next
}

// TakeEnded is the users one of whose logins has stopped working since the last
// call, for whatever reason, the expiry included.
func (o *OIDCStore) TakeEnded(now time.Time) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	live := make(map[string]string, len(o.st.Logins))
	for _, l := range o.st.Logins {
		if o.st.valid(l, now) {
			live[l.Key] = l.User
		}
	}
	var ended []string
	for key, user := range o.watched {
		if live[key] != user && !slices.Contains(ended, user) {
			ended = append(ended, user)
		}
	}
	o.watched = live
	return ended
}
