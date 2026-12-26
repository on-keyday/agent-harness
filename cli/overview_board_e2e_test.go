//go:build !js

package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/connauth"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/tui"
)

// Looking at the overview asks for nothing: a caller without board_observe
// gets every section but the board, which says what it needs, and the
// operator's list of waiting caps requests does not grow. The operator and a
// holder of the bit read the board as before.
func TestOverviewWithoutBoardObserveFilesNoCapsRequest(t *testing.T) {
	s, cid := startCredentialServer(t, "operator-secret")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The verb's declared kinds, as the command line puts them on the
	// context: a request overview does not declare fails here too.
	sp, ok := verb.Lookup("overview")
	if !ok {
		t.Fatal("overview has no declaration")
	}
	octx := cli.WithExpectedKinds(ctx, "overview", sp.Sends)

	dial := func(ctx context.Context, secret string) *cli.Client {
		t.Helper()
		t.Setenv(connauth.CredentialEnv, secret)
		c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	overview := func(secret string) cli.Overview {
		t.Helper()
		o, err := dial(octx, secret).OverviewWith(octx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return o
	}

	operator := dial(ctx, "")
	if _, err := operator.BoardSend(ctx, cli.BoardSendParams{Topic: "ov.topic"}, []byte("hello board")); err != nil {
		t.Fatal(err)
	}
	pending := func() int {
		t.Helper()
		rows, _, err := operator.CapsRequestList(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}

	plain := newCredential(t, s, authority.Grant{Caps: protocol.Capability_ScheduleRun}).Secret()
	o := overview(plain)
	if !o.BoardWithheld || o.BoardErr != "" || len(o.Topics) != 0 {
		t.Errorf("without board_observe: withheld=%v err=%q topics=%v, want withheld and no error", o.BoardWithheld, o.BoardErr, o.Topics)
	}
	// The TUI's overlay reads the board through its own fetch.
	m, ok := tui.DoOverviewFetch(dial(ctx, plain), 1)().(tui.OverviewFetchMsg)
	if !ok || !m.TopicsWithheld || m.TopicsErr != nil {
		t.Errorf("TUI fetch without board_observe: %+v, want withheld and no error", m)
	}
	if n := pending(); n != 0 {
		t.Errorf("the overview filed %d caps requests, want 0", n)
	}
	// Control: the refusal the overview avoids is one this server records.
	if _, err := dial(ctx, plain).BoardTopics(ctx); err == nil {
		t.Error("control: board topics passed without board_observe")
	}
	if n := pending(); n != 1 {
		t.Errorf("control: a refused board topics left %d caps requests, want 1", n)
	}

	holder := newCredential(t, s, authority.Grant{Caps: protocol.Capability_BoardObserve}).Secret()
	for who, secret := range map[string]string{"operator": "", "board_observe": holder} {
		o := overview(secret)
		if o.BoardWithheld || o.BoardErr != "" || o.TopicCount != 1 || o.MsgTotal != 1 ||
			len(o.Topics) != 1 || o.Topics[0].Name != "ov.topic" || o.Topics[0].Head != "hello board" {
			t.Errorf("%s: withheld=%v err=%q count=%d msgs=%d topics=%+v, want ov.topic with its head",
				who, o.BoardWithheld, o.BoardErr, o.TopicCount, o.MsgTotal, o.Topics)
		}
	}
	if n := pending(); n != 1 {
		t.Errorf("after the permitted overviews: %d caps requests, want still 1", n)
	}
}

// A board not read is not a board with zero topics, in the text and in --json.
func TestOverviewBoardWithheldIsNotZero(t *testing.T) {
	now := time.Now()
	for _, withheld := range []bool{false, true} {
		o := cli.BuildOverview(cli.OverviewInput{TopicsWithheld: withheld}, now)
		var b bytes.Buffer
		cli.WriteOverview(&b, o, now)
		if got := strings.Contains(b.String(), "board: "+cli.BoardWithheldNote+"\n"); got != withheld {
			t.Errorf("withheld=%v:\n%s", withheld, b.String())
		}
		if got := strings.Contains(b.String(), "board: 0 topics"); got == withheld {
			t.Errorf("withheld=%v, zero count shown=%v:\n%s", withheld, got, b.String())
		}
		blob, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(blob, &m); err != nil {
			t.Fatal(err)
		}
		if m["board_withheld"] != withheld {
			t.Errorf("withheld=%v: json board_withheld=%v", withheld, m["board_withheld"])
		}
	}
}
