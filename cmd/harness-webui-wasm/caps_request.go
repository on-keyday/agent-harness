//go:build js

package main

import (
	"bytes"
	"encoding/hex"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The caps-request list on the WebUI
// (docs/superpowers/specs/2026-12-10-caps-request-design.md). Every call goes
// through cli's own functions and renderers, so a decision from the dialog,
// the command line or `harness-cli` is the same request and reads the same
// words. The page speaks as the operator, so it lists and decides; `caps
// request` itself is a task's verb (CLI only).

// capsRequestRowJS is one row as the dialog reads it.
func capsRequestRowJS(r protocol.CapsRequestRow, now time.Time) map[string]any {
	kind := ""
	if r.FromDenial() {
		kind = cli.EnumWireName(r.LastKind.String())
	}
	return map[string]any{
		"task":    hex.EncodeToString(r.TaskId.Id[:]),
		"bit":     cli.CapsLabel(r.Bit),
		"state":   cli.EnumWireName(r.EntryState.String()),
		"source":  cli.CapsRequestSource(r),
		"count":   float64(r.Count),
		"refused": kind,
		"last":    cli.IssueAgo(r.LastAt, now),
		"dropped": float64(r.TaskDropped),
		// the task's words: the dialog shows them under a label that says so
		"reason": string(r.Reason),
		"line":   cli.CapsRequestRowLine(r, now),
	}
}

// harnessCapsRequestList({json}) → Promise<{rows, text, pending, dropped}>:
// text is what `caps requests` (or --json) prints; rows the same list, in the
// order it prints them, for the dialog.
func harnessCapsRequestList(this js.Value, args []js.Value) any {
	asJSON := len(args) > 0 && args[0].Type() == js.TypeObject && args[0].Get("json").Truthy()
	return issuePromise(func(c *cli.Client) (any, error) {
		rows, dropped, err := c.CapsRequestList(rootCtx)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		out := make([]any, 0, len(rows))
		for _, g := range cli.CapsRequestsByTask(rows) {
			for _, r := range g.Rows {
				out = append(out, capsRequestRowJS(r, now))
			}
		}
		var text bytes.Buffer
		if asJSON {
			if err := cli.CapsRequestListJSON(&text, rows, dropped); err != nil {
				return nil, err
			}
		} else {
			text.WriteString(cli.CapsRequestListText(rows, dropped, now))
		}
		return map[string]any{"rows": out, "text": text.String(),
			"pending": float64(cli.CapsRequestPendingCount(rows)), "dropped": float64(dropped)}, nil
	})
}

// harnessCapsRequestDecide(tokens, approve) → Promise<string>: `caps approve
// <tokens>` or `caps reject <tokens>` (the task id first, then --caps). The
// dialog serializes a row to the same grammar, so the parser stays in Go.
func harnessCapsRequestDecide(this js.Value, args []js.Value) any {
	approve := len(args) > 1 && args[1].Truthy()
	parse, name := verb.ParseCmdCapsReject, "caps reject"
	if approve {
		parse, name = verb.ParseCmdCapsApprove, "caps approve"
	}
	return issueParsedPromise(issueTokens(args), name, parse,
		func(c *cli.Client, a verb.CapsDecideAction, out *bytes.Buffer) error {
			return cli.CapsDecideWith(rootCtx, c, a, out)
		})
}
