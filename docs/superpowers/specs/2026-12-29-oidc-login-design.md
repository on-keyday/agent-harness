# OIDC login for users — Design

Date: 2026-12-29. Builds on `2026-12-29-users-design.md` (stage 1, `4441c66d`).

Status: agreed and implemented 2026-12-29. Not yet checked: Google and Cloudflare
Access (§10, item 9).

## 1. Problem

A user logs in with an Ed25519 key they hold in a file or in a `#cred=` link.
Somebody has to make that key, move it to each device, and replace it when it
leaks. The operator asked for an optional login in which the harness checks the
identity an OpenID Connect provider (IdP) asserts, and in which the IdP can be
replaced.

After this change:

- the operator can configure one or more IdPs, by standard OIDC settings only;
- a user the operator added can log in through one of them, from the WebUI, the
  CLI and the TUI, with no key file to carry;
- a server with no IdP configured behaves as it does today.

### Non-goals

- Self-registration. An identity no user is linked to is refused.
- Operator login through an IdP. The operator keeps the operator PSK, so an
  IdP's compromise never yields the operator.
- Taking capabilities, groups or runner assignments from token claims.
- OAuth without OIDC. A GitHub user login returns no ID token; it needs an OIDC
  provider in between that offers GitHub as an upstream, such as Dex or
  Keycloak.
- Ending harness logins when the IdP ends its session (back-channel logout).
  The login's lifetime bounds this (§5).
- IdP login for runners or agents.

### Anti-goals

This fails, even with a green suite, when:

- code names a particular IdP, or an IdP needs a code change to work although it
  meets §4;
- replacing the IdP locks a user out who had no other way in;
- following a link somebody else sent gives that person the reader's login;
- a login outlives its expiry, its user's disabling, or its IdP's removal from
  the configuration.

## 2. Facts the design rests on

The standards:

- Discovery gives every endpoint and the signing keys from the issuer URL.
- `sub` is unique and never reassigned within one issuer. Email and user names
  must not be used as identifiers (Core §5.7). With pairwise subjects, `sub`
  can also differ between clients of one issuer (Core §8).
- An ID token must carry the `nonce` of the authorization request unchanged.
- The device flow (RFC 8628) defines no `nonce`, so its token cannot be bound to
  a key the client chose. Google's page for it documents no ID token.
- An authorization-code client that is a server can hold a `client_secret`;
  a page in a browser and a distributed binary cannot.

The code:

- `buildEndpoint` creates an `http.ServeMux` for `--listen`, on which the WebUI
  is served. A server with only UDP or vsock has none.
- `CredentialAuth` carries a task id and a signature. The gate looks up the one
  key of that task (`CredentialLive`), and `LiveRecord` compares it again on
  each request.
- A user is live only while `CredentialPubKey` is non-zero (`ownerLiveLocked`),
  so a user without a key counts as disabled today.
- Clients do not verify the TLS certificate of `wss://`; the handshake proves
  the server's own key instead.

## 3. Decisions

| # | Decision | Decided by |
| --- | --- | --- |
| O1 | OIDC is optional, and the harness is the verifying side | operator |
| O2 | The IdP is replaceable by configuration | operator |
| O3 | Several IdPs may be configured at once, so a replacement can overlap | this spec |
| O4 | The server is the OIDC client: it holds the secret, receives the redirect and exchanges the code. No client talks to the IdP | this spec |
| O5 | One flow for every client: authorization code. No device flow, no loopback listener | this spec |
| O6 | A successful login makes a key the client generated valid for a limited time. The handshake is unchanged | this spec |
| O7 | An identity is (`iss`, `sub`), linked to a user by a one-time invitation from the operator | operator (the invitation); this spec (the identity) |
| O8 | A CLI login completes with a code the user carries from the browser to the terminal | this spec |
| O9 | A login lasts 7 days by default; `login_ttl` changes it, up to 90 days | operator (the default, that it can change); this spec (the bound) |
| O10 | Tokens are verified with `github.com/coreos/go-oidc/v3`, a new dependency | operator |
| O11 | Cloudflare Access is used as an IdP (Access for SaaS). Reading the header it adds to proxied requests is left for later | operator |
| O12 | The configuration changes while the server runs, from every client, by the operator only | operator (no restart); this spec (operator only) |
| O13 | Every login, the browser's included, is completed by a one-time code signed with the client's key. Nothing is linked before that | this spec, after review |

### Alternatives not taken

- **Device flow for the CLI.** No binding to the client's key, and support
  differs between IdPs, which works against O2.
- **PKCE in the browser with no server part.** Fails with every IdP that wants a
  secret at the token endpoint, and needs that endpoint to allow the page's
  origin.
- **A loopback listener in the CLI** (RFC 8252). Fails when the browser is on
  another machine than the terminal, the usual case over SSH, and needs a second
  client registration at the IdP.
- **An authenticating proxy in front of the server.** Nothing to build here, but
  it covers the browser only, and the harness would have to trust a header.
- **Sending the ID token in the harness handshake.** Changes a format runners
  share, and the token would have to be stored and refreshed by each client.
- **Verifying Cloudflare Access's `Cf-Access-Jwt-Assertion` header** (deferred,
  O11). It stops unauthenticated requests before they reach the server, but a
  CLI or TUI has no way through Access to `/ws` yet. It would replace §6's
  exchange with the IdP and leave links and login keys as they are.
- **Verifying JWTs with the standard library.** No dependency, but signature
  algorithm choice and key rotation are where such code goes wrong.

## 4. Configuration

The server holds the configuration and changes it on request, as it does the
actions. Every change applies at once; none needs a restart.

```
harness-cli oidc set --public-url https://harness.example.com --login-ttl 168h
harness-cli oidc provider set home --issuer https://id.example.com/realms/main \
    --client-id harness --client-secret-file ./home.secret
harness-cli oidc ls
harness-cli oidc provider rm home
```

It is kept in `<data-dir>/oidc.json`, mode 0600, written by the server only.
Until a public URL and one provider are set, `/oidc/*` answers 404.

Only the operator reads or changes it. Whoever can add a provider can assert any
identity, and so become any user; no capability grants that.

- The public URL is where browsers reach the server. The redirect URI registered
  at the IdP is `<public-url>/oidc/callback`, which `oidc ls` prints. It must be
  `https`, except for a loopback host. TLS may end at a proxy or tunnel. It is
  never taken from the request's `Host` header. It is stored as a browser writes
  it in `Origin`: no default port, and a non-ASCII host is refused in favour of its
  punycode.
- The client secret is optional. It is written, never read back: `oidc ls` says
  only whether one is set. The CLI reads it from a file or standard input, not
  from an argument. `provider set` keeps every value it does not name, this one
  included, and `--no-client-secret` removes it. A changed issuer drops it, so that a secret is
  never sent to an issuer it was not given for.
- The login TTL is a duration from `5m` to `2160h` (90 days, the bound a
  credential has), `168h` until set. "Never expires" cannot be expressed. A
  shorter one also cuts existing logins to at most that long after they were
  made; a longer one applies to new logins only.
- Scopes default to `openid email`. Email is a label only.
- `provider set` runs discovery and refuses a provider whose document is missing
  or names another issuer; `--no-check` stores it anyway. Later, an unreachable
  IdP stops new logins through it and nothing else.
- A login in progress when its provider or the public URL changes is refused with
  that reason, and is started again. An invitation link names the public URL it was
  made with, so a change of that needs new invitations.

An IdP works if it has a discovery document whose `issuer` equals the configured
one, the authorization code flow, `nonce`, and an asymmetric signing algorithm.
There is no per-provider code. PKCE is sent when the discovery document lists
`S256`.

The browser must reach both the IdP and the harness, and the harness must reach
the IdP. The IdP need not reach the harness, though an IdP may restrict which
redirect hosts it accepts.

### Replacing an IdP

`sub` does not carry over, so each user is linked again:

1. Add the new provider beside the old one.
2. `user invite` each user. They log in once through the new provider.
3. When `user ls` shows every user linked to it, remove the old provider.

A login or link whose issuer is not configured is not valid. Removing a provider
therefore ends its logins at once, and so does changing its issuer. Both are
refused with the list of users who have a login through it or would be left with
no way in, until `--force`; the TUI and the WebUI show the list and ask. `user ls`
marks a user with no way in.
Links are kept, so putting the provider back restores them. The logins are
deleted, so it revives none. Changing `client_id` at an IdP with pairwise subjects
needs the same steps.

## 5. Identities and logins

Two new records per user, stored in `<data-dir>/oidc.json` with the
configuration, so that a change of either and its effect on the logins are one
write:

- **Link**: issuer, `sub`, the email seen last, and when it was made. At most 8
  per user. One identity belongs to one user.
- **Login key**: public key, issuer, surface, created, expiry. At most 16 per
  user; a login past that is refused with the list to end one from.

A signature by any valid login key logs the user in, exactly as their main key
does. A login key is valid while it has not expired, its user is live, its
issuer is configured and its link exists. `CredentialFor` and `LiveRecord` read
this, so an open connection loses its authority on its next request, and the
deadline watcher closes it.

A user may now have no main key. `ownerLiveLocked` must stop reading "no key" as
"disabled" for a user, while `CredentialLive` must keep refusing the all-zero
key, under which forged signatures verify.

Disabling a user deletes their login keys and keeps their links. `user enable`
is new: it makes a disabled user live again without a new key, which `rekey`
cannot do for a user who has none. `rekey` also ends the user's logins and keeps
the links.

`logout` ends the login whose key the connection proved, not whatever the file or
the browser's storage holds by then. A lifetime is wall-clock time, so it also runs
while the server's host is suspended. Removing a user drops their links; the
server repeats that at startup, for a stop between the two writes.

An IdP account that is closed keeps its existing harness login until the expiry.
That is what `login_ttl` trades against logging in more often. `user disable`
ends it at once.

### Invitation

`user invite alice` prints `<public_url>/#invite=<128-bit secret>`, valid once, for
24 hours. It opens the WebUI; `harness-cli login -` asks for the same link, so that
it is in no argument list and no shell history. The identity that completes a
login through it is linked to alice and logged in. The server stores the secret's
hash. A new invitation replaces an unused one. `user invite` and `user add
--invite` are refused until a public URL and a provider are configured.

`sub` cannot be known in advance, which is why the operator does not type it. A
list of refused identities to pick from was rejected: on the internet, anybody
with an account at the IdP could fill it. A failed login therefore shows the
person only that no user is linked, and logs issuer and `sub` for the operator.

Whoever uses the link first becomes that user, as with a key file today. A user
who finds their invitation already used tells the operator, who runs `user
unlink` and invites again.

## 6. Flow

### Browser part, the same for every client

1. The login page sends `POST /oidc/start` with the client's public key, the
   provider's name, the mode (`page` or `code`) and the invitation, if any. The
   request must be same-origin.
2. The server answers with the IdP's authorization URL and sets a cookie holding
   `state`, `nonce`, the PKCE verifier and the request. The cookie is encrypted
   and authenticated with a key made at startup, `HttpOnly`, `SameSite=Lax`,
   `Secure` (except on loopback), limited to `/oidc/`, valid for 10 minutes. Its
   name ends in `state`, so several logins can be under way in one browser. The
   server keeps nothing for an unfinished login, so starting many costs it no
   memory.
3. The IdP redirects to `/oidc/callback`. The server checks `state` against the
   cookie, exchanges the code and verifies the ID token: signature with an
   algorithm from the discovery document that is not `none` or symmetric, `iss`,
   `aud`, `azp` when present, `exp`, and `nonce`. go-oidc leaves `nonce` and
   `azp` to its caller.
4. The server looks up the identity's user, or the invitation's, and makes a
   one-time 128-bit code, valid for 10 minutes. Access and refresh tokens are
   discarded. A callback is accepted once.
5. The client that started the login sends the code to `POST /oidc/finish`, signed
   with its key (over `agent-harness login-finish v1\0` and the code). Only now is
   the identity linked, the invitation used up and the key made valid, in one
   write: a refused login uses up no invitation. Provider, user and invitation are
   checked again.

The code and the signature carry the security of the flow, not the cookie. The
cookie proves that the server made the attempt, not that this browser asked for
it: a page on the same host, on another port or a sibling name, can set it. An
attacker who plants the cookie of a login they started gets no code, and the
victim's page has no key the code accepts.

### WebUI

The page generates the key pair, keeps the seed in `sessionStorage` during the
redirect, and starts in mode `page`. The callback redirects to `/#login=<code>`;
the page takes the code out of the address, finishes, and connects as that user.
The credential then stays in `localStorage` (`harness.login`) until it expires or
the user logs out. It never enters the URL, which `#cred=` cannot avoid. A link
that names `#cred=` or `#psk=` wins over it.

The login screen is on the new page (`/static/next/`). The old page forwards
there: an invitation, a login coming back, and a refused connection that no link
named a credential for.

### CLI and TUI

```
$ harness-cli login https://harness.example.com
Open in any browser:  https://harness.example.com/oidc/login#key=…
Key check: 7K2M-Q9XD
Code from the page: _
```

1. The CLI generates a key pair and prints the URL and a short fingerprint of
   the public key (the first 5 bytes of its SHA-256 in base32).
2. The page shows the same fingerprint and starts in mode `code`.
3. The callback shows the code.
4. The user pastes the code into the terminal, and the CLI finishes with it. The
   answer names the user's id and the expiry.

The code is what stops a sent link from working: an attacker who sends a victim
a URL with the attacker's key still needs the victim to hand the code back. The
page says to paste it only into a terminal the reader started themselves.

The login is written to `~/.config/harness/login/<host>.cred`, mode 0600, in the
format `--credential-file` already reads, and the command prints how to use it.
It is not picked up by default: an agent outside a sandbox runs as the same OS
user, and would otherwise act as the user without anybody naming the file.

`harness-tui --login URL` runs the same exchange before the screen starts.
Unlike `wss://`, these requests verify the TLS certificate.

## 7. Surfaces

| | CLI | TUI | WebUI |
| --- | --- | --- | --- |
| Configure providers, public URL and TTL | `oidc set / ls`, `oidc provider set / rm` | `P` in the Users screen, with forms | ログイン(IdP) view under Manage, with forms |
| Log in | `login URL [--out FILE]`; the provider is chosen in the browser | `--login URL` | a button per provider when the page has no credential |
| Log out (ends the login key on the server) | `logout` | command line `logout` | the connection pill |
| Add a user with no key | `user add NAME --invite` | Users form | Users form |
| Invite, unlink, enable | `user invite`, `user unlink NAME ISSUER`, `user enable` | Users screen | Users view |
| Links and logins of a user | `user ls`, `user logins NAME [--end ID\|all]` | `L` in the Users screen | a section of the user's row that opens |

The old WebUI page has no form for these. Its command line takes the same verbs.

A user may list and end their own logins. The other verbs are the operator's.

## 8. Limits on unauthenticated requests

- `/oidc/*` accepts bodies up to 8 KiB, and 10 starts, 10 callbacks and 10
  finishes a minute per address, 60 of each in total. A callback is limited because
  each makes the server ask the IdP with its client secret.
- A code or an invitation is compared by hash and deleted at first use. A wrong
  `finish` signature deletes the code.
- At most 64 unredeemed codes exist, and only a linked or invited identity gets
  one.
- Requests to the IdP time out after 10 seconds.
- Codes, secrets, cookies and tokens are never logged.

Behind a proxy every request has the proxy's address, so the limit per address
holds for everybody together: 10 logins a minute. Somebody can use it up, by starts
or by finishes, which need no cookie, and block new logins; existing logins and key
logins are unaffected.

## 9. Stored data and version skew

- No format of the handshake and none a runner decodes changes. The server and
  the clients need a restart; runners do not.
- An older server ignores the new records. A user with no main key cannot log in
  there. The downgrade steps of the users design still apply.

## 10. Tests that decide whether this works

1. **Two IdPs, one code path.** A login succeeds against two local test
   providers that differ in secret, algorithm, PKCE support and issuer path.
2. **Each token check alone.** A token wrong only in signature, algorithm,
   `iss`, `aud`, `azp`, `exp` or `nonce` is refused. The same token uncorrupted
   is accepted.
3. **Sent link, planted cookie.** A victim's browser completes a login started
   with an attacker's key, in both modes, without and with the attacker's cookie.
   The attacker's key is not valid afterwards and nothing is linked.
4. **Replacement.** The steps of §4 with two users: neither is locked out while
   both providers are configured, and old logins end when one is removed.
5. **End of a login.** Expiry, `logout`, `user disable`, `user unlink` and
   removing the provider each stop an already open connection.
6. **User without a main key.** Is live, starts tasks and schedules, and a
   signature under the all-zero key is refused.
7. **Not configured.** `/oidc/*` answers 404, and the existing suite passes
   unchanged.
8. **Change while running.** Without a restart: a provider added can be logged
   in through, a shorter TTL ends an older login that is still connected, and a
   longer one extends none. A user and a user's task are refused every `oidc`
   request, and no answer contains a client secret.
9. **Live.** A dummy harness with a real IdP implementation (Dex or Keycloak),
   through the CLI, the TUI and the WebUI. Two providers need an account and are
   checked by hand. Google: its rules for redirect hosts, and for PKCE with a web
   client, were not settled from its documentation. Cloudflare Access for SaaS:
   that the issuer in its discovery document equals the configured one, and
   whether `sub` survives removing and re-adding a person.
