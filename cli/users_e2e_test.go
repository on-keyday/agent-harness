//go:build !js

package cli_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The user verbs against a server, from the words an operator types to the
// login the new user gets: add, whoami, ls and ls --user, disable, re-key by
// name and by id, rm.
func TestUserVerbsEndToEnd(t *testing.T) {
	s, cid := startCredentialServer(t, "operator-secret")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	op, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Close()
	issue := func(sub string, args ...string) cli.CredentialHandover {
		t.Helper()
		parse := verb.ParseCmdUserAdd
		if sub == "rekey" {
			parse = verb.ParseCmdUserRekey
		}
		a, err := parse(verb.CLI, args, nil)
		if err != nil {
			t.Fatal(err)
		}
		h, err := cli.IssueCredential(ctx, op, a)
		if err != nil {
			t.Fatalf("user %s %v: %v", sub, args, err)
		}
		if h.User != "alice" || !strings.HasPrefix(cli.UserIssuedLine(a, h), "user alice: ") {
			t.Errorf("user %s %v answers %q", sub, args, cli.UserIssuedLine(a, h))
		}
		return h
	}
	login := func(h cli.CredentialHandover) (*cli.Client, error) {
		t.Setenv(connauth.CredentialEnv, h.Cred.Secret())
		defer t.Setenv(connauth.CredentialEnv, "")
		return cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	}
	h := issue("add", "alice")
	id := hex.EncodeToString(h.TaskID.Id[:])
	al, err := login(h)
	if err != nil {
		t.Fatal(err)
	}
	defer al.Close()
	me, err := cli.WhoAmIWith(ctx, al)
	if err != nil {
		t.Fatal(err)
	}
	if me.PrincipalTaskId != h.TaskID || me.Capabilities != authority.UserDefaultCaps {
		t.Errorf("alice is %x holding %s", me.PrincipalTaskId.Id, cli.CapsLabel(me.Capabilities))
	}

	mk := func(creator protocol.TaskID) string {
		return s.Tasks().Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), creator, "",
			protocol.RunnerSelector{}, nil, authority.Grant{}, "")
	}
	hers, theirs := mk(h.TaskID), mk(protocol.TaskID{})
	ls := func(c *cli.Client, user string) string {
		t.Helper()
		c.OnlyUser(user)
		defer c.OnlyUser("")
		var b bytes.Buffer
		if err := cli.UserLsWith(ctx, op, true, &b); err != nil {
			t.Fatal(err)
		}
		var rows []struct {
			Name, Status string
			Tasks        int
		}
		if err := json.Unmarshal(b.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Name != "alice" || rows[0].Tasks != 1 {
			t.Errorf("user ls --json: %v %s", err, b.String())
		}
		b.Reset()
		if err := c.List(ctx, &b, verb.FinishedAll); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if out := ls(op, "alice"); !strings.Contains(out, hers) || strings.Contains(out, theirs) || !strings.Contains(out, "user=alice") {
		t.Errorf("ls --user alice:\n%s", out)
	}
	if out := ls(op, "operator"); strings.Contains(out, hers) || !strings.Contains(out, theirs) {
		t.Errorf("ls --user operator:\n%s", out)
	}
	if out := ls(al, ""); !strings.Contains(out, hers) || strings.Contains(out, theirs) {
		t.Errorf("alice's own ls:\n%s", out)
	}

	// A user administers no user, herself included.
	if a, _ := verb.ParseCmdUserAdd(verb.CLI, []string{"carol"}, nil); true {
		if _, err := cli.IssueCredential(ctx, al, a); err == nil {
			t.Error("alice added a user")
		}
	}
	if _, err := cli.UserDisable(ctx, al, "alice", false); err == nil {
		t.Error("alice disabled herself")
	}

	res, err := cli.UserDisable(ctx, op, "alice", true)
	if err != nil || res.Live != 1 || res.Cancelled != 1 {
		t.Fatalf("disable: %+v %v", res, err)
	}
	if e, _ := s.Tasks().Get(theirs); e.Status != protocol.TaskStatus_Queued {
		t.Errorf("the operator's task is %v", e.Status)
	}
	if c, err := login(h); err == nil {
		c.Close()
		t.Error("a disabled user logged in")
	}
	for _, by := range []string{"alice", id} {
		h2 := issue("rekey", by)
		if h2.TaskID != h.TaskID {
			t.Errorf("re-key by %s made another user", by)
		}
		c, err := login(h2)
		if err != nil {
			t.Fatalf("after a re-key by %s: %v", by, err)
		}
		c.Close()
		if c, err := login(h); err == nil {
			c.Close()
			t.Error("the old key still logs in")
		}
	}

	// rm: refused while a task is hers.
	if _, err := cli.UserDisable(ctx, op, "alice", true); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cli.UserRmWith(ctx, op, "alice", &out); err == nil {
		t.Errorf("rm of a user with a task: %s", out.String())
	}
	if n, _, _ := s.Tasks().PruneByIDs(nil, []string{hers}); n != 1 {
		t.Fatal("prune")
	}
	if err := cli.UserRmWith(ctx, op, "alice", &out); err != nil {
		t.Errorf("rm: %v", err)
	}
	if _, ok := s.Tasks().Get(id); ok {
		t.Error("her row is still there")
	}
}

// Each verb that asks for the task list to name a user does it within the
// kinds it declares, as the command line runs it: an undeclared one is refused
// before it is sent.
func TestVerbsThatNameUsersDeclareTheListing(t *testing.T) {
	s, cid := startCredentialServer(t, "operator-secret")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	as := func(path string) (context.Context, *cli.Client) {
		t.Helper()
		sp, ok := verb.Lookup(strings.Fields(path)...)
		if !ok {
			t.Fatalf("%s has no declaration", path)
		}
		vctx := cli.WithExpectedKinds(ctx, path, sp.Sends)
		c, err := cli.Dial(vctx, cid, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return vctx, c
	}
	k := [32]byte{7}
	owner, err := s.Tasks().CreateUser(protocol.OperatorOn(protocol.ClientSurface_Cli), authority.Grant{Caps: authority.UserDefaultCaps}, k, time.Time{}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	vctx, c := as("runner enroll")
	if st, err := cli.RunnerEnrollWith(vctx, c, k[:], "lab", nil, []string{"alice"}); err != nil || st != protocol.RunnerKeyStatus_Ok {
		t.Errorf("runner enroll --serves: %v %v", st, err)
	}
	vctx, c = as("runner serves")
	if st, _, err := cli.RunnerServesWith(vctx, c, hex.EncodeToString(k[:]), []string{"operator", "alice"}); err != nil || st != protocol.RunnerKeyStatus_Ok {
		t.Errorf("runner serves: %v %v", st, err)
	}
	vctx, c = as("runner keys")
	rows, err := cli.RunnerKeysWith(vctx, c)
	if err != nil || len(rows) != 1 || strings.Join(rows[0].Serves, ",") != "operator,alice" {
		t.Errorf("runner keys: %+v %v", rows, err)
	}
	vctx, c = as("schedule ls")
	raw, _ := hex.DecodeString(owner)
	var id protocol.TaskID
	copy(id.Id[:], raw)
	if got := c.ScheduleOwnerNames(vctx, []protocol.ScheduleRow{{Owner: id}}).Label(id); got != "alice" {
		t.Errorf("schedule ls names its owner %q", got)
	}
}
