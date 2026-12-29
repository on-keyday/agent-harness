//go:build js

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"syscall/js"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Login through an identity provider on the WebUI
// (docs/superpowers/specs/2026-12-29-oidc-login-design.md): the server's
// configuration, a user's links and logins, and the page's own login key.

// verbTextPromise runs a verb given as its own argument line and answers what
// it prints.
func verbTextPromise[A any](args []js.Value, parse func(verb.Surface, []string, map[string]string) (A, error),
	run func(ctx context.Context, c *cli.Client, a A, out *bytes.Buffer) error) any {
	var tokens []string
	if len(args) > 0 {
		tokens = commandFields(args[0])
	}
	return credentialPromise(func() (any, error) { return parse(verb.WebUI, tokens, nil) }, func(c *cli.Client, parsed any) (any, error) {
		var out bytes.Buffer
		if err := run(rootCtx, c, parsed.(A), &out); err != nil {
			return nil, err
		}
		return strings.TrimRight(out.String(), "\n"), nil
	})
}

// harnessLoginKey() → {cred, pubkey}, hex: a key pair for a login. cred is the
// private half and stays in the page.
func harnessLoginKey(this js.Value, args []js.Value) any {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}
	return js.ValueOf(map[string]any{"cred": hex.EncodeToString(priv.Seed()), "pubkey": hex.EncodeToString(pub)})
}

// harnessLoginSign(cred, code) → the signature POST /oidc/finish wants, hex; ""
// when cred is no key.
func harnessLoginSign(this js.Value, args []js.Value) any {
	seed, err := hex.DecodeString(argString(args, 0))
	if err != nil || len(seed) != ed25519.SeedSize {
		return ""
	}
	return hex.EncodeToString(connauth.SignLoginFinish(ed25519.NewKeyFromSeed(seed), argString(args, 1)))
}

// harnessLogout() → Promise<string>: `logout`. The page forgets the key.
func harnessLogout(this js.Value, args []js.Value) any {
	return userTextPromise(func(c *cli.Client, out *bytes.Buffer) error { return cli.LogoutWith(rootCtx, c, out) })
}

// harnessUserInvite(user) → Promise<{id, name, text, invite}>. The link is in
// invite alone: whoever has it becomes the user.
func harnessUserInvite(this js.Value, args []js.Value) any {
	user := argString(args, 0)
	return credentialPromise(func() (any, error) { return nil, nil }, func(c *cli.Client, _ any) (any, error) {
		inv, name, err := cli.UserInvite(rootCtx, c, user)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": "", "name": name, "text": "user " + name + ": invited", "invite": inv.URL,
			"inviteExpires": inv.ExpiresAt.Local().Format("2006-01-02 15:04")}, nil
	})
}

func harnessUserEnable(this js.Value, args []js.Value) any {
	return verbTextPromise(args, verb.ParseCmdUserEnable, func(ctx context.Context, c *cli.Client, a verb.UserEnableAction, out *bytes.Buffer) error {
		return cli.UserEnableWith(ctx, c, a.User, out)
	})
}

func harnessUserExpiry(this js.Value, args []js.Value) any {
	return verbTextPromise(args, verb.ParseCmdUserExpiry, func(ctx context.Context, c *cli.Client, a verb.UserExpiryAction, out *bytes.Buffer) error {
		return cli.UserExpiryWith(ctx, c, a, out)
	})
}

func harnessUserUnlink(this js.Value, args []js.Value) any {
	return verbTextPromise(args, verb.ParseCmdUserUnlink, func(ctx context.Context, c *cli.Client, a verb.UserUnlinkAction, out *bytes.Buffer) error {
		return cli.UserUnlinkWith(ctx, c, a, out)
	})
}

func harnessUserLogins(this js.Value, args []js.Value) any {
	return verbTextPromise(args, verb.ParseCmdUserLogins, func(ctx context.Context, c *cli.Client, a verb.UserLoginsAction, out *bytes.Buffer) error {
		return cli.UserLoginsWith(ctx, c, a, out)
	})
}

// harnessOidcList({json}) → Promise<{conf, text}>: `oidc ls`.
func harnessOidcList(this js.Value, args []js.Value) any {
	asJSON := len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Get("json").Truthy()
	return credentialPromise(func() (any, error) { return nil, nil }, func(c *cli.Client, _ any) (any, error) {
		b, err := c.OIDCShow(rootCtx)
		if err != nil {
			return nil, err
		}
		var text bytes.Buffer
		if asJSON {
			if err := cli.OIDCConfigJSON(&text, b); err != nil {
				return nil, err
			}
		} else {
			cli.OIDCConfigText(&text, b)
		}
		return map[string]any{"conf": oidcConfJS(b), "text": strings.TrimRight(text.String(), "\n")}, nil
	})
}

func oidcConfJS(b *protocol.OIDCConfigBody) map[string]any {
	rows := []any{}
	for i := range b.Providers {
		p := &b.Providers[i]
		users := []any{}
		for _, u := range p.Users {
			users = append(users, map[string]any{"name": string(u.Name), "logins": int(u.Logins)})
		}
		rows = append(rows, map[string]any{
			"name": string(p.Name), "issuer": string(p.Issuer), "clientId": string(p.ClientId),
			"scopes": strings.ReplaceAll(string(p.Scopes), " ", ","), "confidential": p.HasClientSecret(), "users": users,
		})
	}
	return map[string]any{"publicUrl": string(b.PublicUrl), "redirectUri": string(b.RedirectUri),
		"loginTtl": cli.LoginTTLText(b.LoginTtlMs), "providers": rows}
}

func harnessOidcSet(this js.Value, args []js.Value) any {
	return verbTextPromise(args, verb.ParseCmdOidcSet, func(ctx context.Context, c *cli.Client, a verb.OIDCSetAction, out *bytes.Buffer) error {
		return cli.OIDCSetWith(ctx, c, a, out)
	})
}

// harnessOidcProviderSet(tokens, clientSecret?) → Promise<{text} | {affected}>.
// affected are the users the change would log out, in words; nothing changed.
// The client secret is a form's: it is never a word of the verb.
func harnessOidcProviderSet(this js.Value, args []js.Value) any {
	var secret *string
	if s := argString(args, 1); s != "" {
		secret = &s
	}
	return oidcChange(args, verb.ParseCmdOidcProviderSet, func(ctx context.Context, c *cli.Client, a verb.OIDCProviderSetAction, out *bytes.Buffer) error {
		return cli.OIDCProviderSetWith(ctx, c, a, secret, out)
	})
}

// harnessOidcProviderRm(tokens) → the same for `oidc provider rm`.
func harnessOidcProviderRm(this js.Value, args []js.Value) any {
	return oidcChange(args, verb.ParseCmdOidcProviderRm, func(ctx context.Context, c *cli.Client, a verb.OIDCProviderRmAction, out *bytes.Buffer) error {
		return cli.OIDCProviderRmWith(ctx, c, a, out)
	})
}

func oidcChange[A any](args []js.Value, parse func(verb.Surface, []string, map[string]string) (A, error),
	run func(ctx context.Context, c *cli.Client, a A, out *bytes.Buffer) error) any {
	var tokens []string
	if len(args) > 0 {
		tokens = commandFields(args[0])
	}
	return credentialPromise(func() (any, error) { return parse(verb.WebUI, tokens, nil) }, func(c *cli.Client, parsed any) (any, error) {
		var out bytes.Buffer
		err := run(rootCtx, c, parsed.(A), &out)
		var hit *cli.OIDCAffected
		if errors.As(err, &hit) {
			return map[string]any{"affected": hit.List(), "text": hit.Error()}, nil
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"text": strings.TrimRight(out.String(), "\n")}, nil
	})
}
