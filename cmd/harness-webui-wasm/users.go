//go:build js

package main

import (
	"bytes"
	"encoding/hex"
	"strings"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Users on the WebUI (docs/superpowers/specs/2026-12-29-users-design.md):
// credential.go's rules hold here too — the verb's own argument line, parsed in
// Go, and a generated secret in `secret` alone, never in `text`.

// ownerJS is an owner's name, "" for the operator.
func ownerJS(owner protocol.TaskID, names cli.UserNames) string {
	if owner.Id == ([16]byte{}) {
		return ""
	}
	return names.Label(owner)
}

// harnessUserAdd(tokens) → Promise<{id, name, text, secret?, login?}>:
// `user add <tokens>`. login is what goes after the page's address to log in
// as the user; it holds the secret.
func harnessUserAdd(this js.Value, args []js.Value) any { return userIssuePromise(args, false) }

// harnessUserRekey(tokens) → the same, for `user rekey <tokens>`.
func harnessUserRekey(this js.Value, args []js.Value) any { return userIssuePromise(args, true) }

func userIssuePromise(args []js.Value, rekey bool) any {
	var tokens []string
	if len(args) > 0 {
		tokens = commandFields(args[0])
	}
	parse := verb.ParseCmdUserAdd
	if rekey {
		parse = verb.ParseCmdUserRekey
	}
	return credentialPromise(func() (any, error) {
		a, err := parse(verb.WebUI, tokens, nil)
		if err != nil {
			return nil, err
		}
		return a, nil
	}, func(c *cli.Client, parsed any) (any, error) {
		a := parsed.(verb.CredentialIssueAction)
		h, err := cli.IssueCredential(rootCtx, c, a)
		if err != nil {
			return nil, err
		}
		id := hex.EncodeToString(h.TaskID.Id[:])
		text := cli.UserIssuedLine(a, h)
		res := map[string]any{"id": id, "name": h.User}
		if h.Invite != nil {
			res["invite"] = h.Invite.URL
			res["inviteExpires"] = h.Invite.ExpiresAt.Local().Format("2006-01-02 15:04")
		} else if h.Cred != nil {
			res["secret"] = h.Cred.Secret()
			res["login"] = cli.UserLoginFragment(h.Cred)
		} else {
			text += "\n" + cli.CredentialBindHint(id)
		}
		res["text"] = text
		return res, nil
	})
}

// harnessUserList({json}) → Promise<{rows, text}>.
func harnessUserList(this js.Value, args []js.Value) any {
	asJSON := len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Get("json").Truthy()
	return credentialPromise(func() (any, error) { return nil, nil }, func(c *cli.Client, _ any) (any, error) {
		users, err := c.SnapshotUsers(rootCtx)
		if err != nil {
			return nil, err
		}
		rows := make([]any, 0)
		for _, u := range users {
			row := map[string]any{
				"id": u.ID, "name": u.Name, "status": u.Status(), "live": u.Live,
				"tasks": u.Owned, "liveTasks": u.LiveRuns, "runners": u.Runners,
				"lastUsed": cli.CredentialLastUsedLabel(&u.Task),
				"caps":     cli.CapsLabel(u.Task.Capabilities),
				"scope":    cli.ScopeLabel(u.Task.Scope),
			}
			if ns := u.Task.CredentialExpiresAt; ns != 0 {
				row["expires"] = time.Unix(0, int64(ns)).Local().Format("2006-01-02 15:04")
			}
			if u.Access != nil {
				row["access"] = userAccessJS(u.Access)
			}
			rows = append(rows, row)
		}
		var text bytes.Buffer
		if asJSON {
			if err := cli.UserListJSON(&text, users); err != nil {
				return nil, err
			}
		} else {
			cli.UserListText(&text, users)
		}
		return map[string]any{"rows": rows, "text": strings.TrimRight(text.String(), "\n")}, nil
	})
}

// userAccessJS is how a user logs in; times are the browser's local ones.
func userAccessJS(a *protocol.UserLoginsRow) map[string]any {
	at := func(ms uint64) string {
		if ms == 0 {
			return ""
		}
		return time.UnixMilli(int64(ms)).Local().Format("2006-01-02 15:04")
	}
	links, logins := []any{}, []any{}
	for _, l := range a.Links {
		links = append(links, map[string]any{"provider": string(l.Provider), "issuer": string(l.Issuer),
			"subject": string(l.Subject), "email": string(l.Email), "linkedAt": at(l.LinkedAtUnixMs)})
	}
	for i := range a.Logins {
		l := &a.Logins[i]
		logins = append(logins, map[string]any{"id": cli.LoginID(l), "provider": string(l.Provider),
			"surface": cli.EnumWireName(l.Surface.String()), "createdAt": at(l.CreatedAtUnixMs), "expiresAt": at(l.ExpiresAtUnixMs)})
	}
	return map[string]any{"hasKey": a.HasKey(), "noWayIn": a.NoWayIn(), "inviteExpires": at(a.InviteExpiresAtUnixMs),
		"links": links, "logins": logins}
}

// harnessUserDisable(user, cancelTasks) → Promise<string>: the line `user
// disable` prints.
func harnessUserDisable(this js.Value, args []js.Value) any {
	a := verb.UserDisableAction{User: argString(args, 0), CancelTasks: len(args) > 1 && args[1].Truthy()}
	return userTextPromise(func(c *cli.Client, out *bytes.Buffer) error { return cli.UserDisableWith(rootCtx, c, a, out) })
}

// harnessUserRm(user) → Promise<string>.
func harnessUserRm(this js.Value, args []js.Value) any {
	user := argString(args, 0)
	return userTextPromise(func(c *cli.Client, out *bytes.Buffer) error { return cli.UserRmWith(rootCtx, c, user, out) })
}

func userTextPromise(fn func(c *cli.Client, out *bytes.Buffer) error) any {
	return credentialPromise(func() (any, error) { return nil, nil }, func(c *cli.Client, _ any) (any, error) {
		var out bytes.Buffer
		if err := fn(c, &out); err != nil {
			return nil, err
		}
		return strings.TrimRight(out.String(), "\n"), nil
	})
}

// harnessRunnerServes(keyPrefix, owners) → Promise<{text, ok}>: `runner
// serves`; owners is its comma-separated list.
func harnessRunnerServes(this js.Value, args []js.Value) any {
	prefix, owners := argString(args, 0), argString(args, 1)
	return runnerKeyPromise(func(c *cli.Client) (string, bool, error) {
		serves, err := verb.ParseServes(owners)
		if err != nil {
			return "", false, err
		}
		st, key, err := cli.RunnerServesWith(rootCtx, c, prefix, serves)
		if err != nil {
			return "", false, err
		}
		text, ok := cli.FormatRunnerServes(st, key, serves)
		return text, ok, nil
	})
}
