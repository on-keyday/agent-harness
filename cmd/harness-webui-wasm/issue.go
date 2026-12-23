//go:build js

package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strconv"
	"syscall/js"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The server-kept issue list on the WebUI
// (docs/superpowers/specs/2026-12-09-issue-tracker-design.md). Every call goes
// through cli's own functions (IssueNewWith, IssueDecideWith, …) and renderers,
// so an issue filed or decided from the dialog, the command line or
// `harness-cli` is the same request and reads the same words.
//
// issueNew / issueEdit / issuePropose / issueDecide take the verb's own
// argument line (the tokens after `issue <verb>`): the command line passes what
// was typed and the dialog serializes its fields to the same grammar
// (issueDecideRequest), so the parser stays in Go. The line is parsed BEFORE
// the client is asked for, so a malformed one is refused with the grammar's
// words whether or not a server is up.

// issuePromise is schedulePromise for the issue verbs, whose cli errors
// already read `issue <verb>: <status>: <message>`.
func issuePromise(fn func(c *cli.Client) (any, error)) any {
	return schedulePromise(func(c *cli.Client) (any, error) { return fn(c) })
}

func issueTokens(args []js.Value) []string {
	if len(args) > 0 {
		return commandFields(args[0])
	}
	return nil
}

// issueParsedPromise parses first, then asks for the client and runs.
func issueParsedPromise[A any](tokens []string, name string,
	parse func(verb.Surface, []string, map[string]string) (A, error),
	run func(c *cli.Client, a A, out *bytes.Buffer) error) any {
	a, perr := parse(verb.WebUI, tokens, nil)
	return issuePromise(func(c *cli.Client) (any, error) {
		if perr != nil {
			return nil, fmt.Errorf("%s: %w", name, perr)
		}
		var out bytes.Buffer
		if err := run(c, a, &out); err != nil {
			return nil, err
		}
		return out.String(), nil
	})
}

// harnessIssueNew(tokens) → Promise<string>: `issue new <tokens>`.
func harnessIssueNew(this js.Value, args []js.Value) any {
	return issueParsedPromise(issueTokens(args), "issue new", verb.ParseCmdIssueNew,
		func(c *cli.Client, a verb.IssueNewAction, out *bytes.Buffer) error {
			return cli.IssueNewWith(rootCtx, c, a, out)
		})
}

// harnessIssueEdit(tokens) → Promise<string>: `issue edit <tokens>` (the id first).
func harnessIssueEdit(this js.Value, args []js.Value) any {
	return issueParsedPromise(issueTokens(args), "issue edit", verb.ParseCmdIssueEdit,
		func(c *cli.Client, a verb.IssueEditAction, out *bytes.Buffer) error {
			return cli.IssueEditWith(rootCtx, c, a, out)
		})
}

// harnessIssuePropose(tokens) → Promise<string>: `issue propose <tokens>`.
func harnessIssuePropose(this js.Value, args []js.Value) any {
	return issueParsedPromise(issueTokens(args), "issue propose", verb.ParseCmdIssuePropose,
		func(c *cli.Client, a verb.IssueProposeAction, out *bytes.Buffer) error {
			return cli.IssueProposeWith(rootCtx, c, a, out)
		})
}

// harnessIssueDecide(tokens) → Promise<string>: `issue decide <tokens>`. This
// STARTS a task; the line it resolves to names it.
func harnessIssueDecide(this js.Value, args []js.Value) any {
	return issueParsedPromise(issueTokens(args), "issue decide", verb.ParseCmdIssueDecide,
		func(c *cli.Client, a verb.IssueDecideAction, out *bytes.Buffer) error {
			return cli.IssueDecideWith(rootCtx, c, a, out)
		})
}

// harnessIssueClose / Reopen / Rm (id) → Promise<string>: the line the verb prints.
func harnessIssueClose(this js.Value, args []js.Value) any {
	return issueIDPromise(argString(args, 0), verb.SubClose)
}

func harnessIssueReopen(this js.Value, args []js.Value) any {
	return issueIDPromise(argString(args, 0), verb.SubReopen)
}

func harnessIssueRm(this js.Value, args []js.Value) any {
	return issueIDPromise(argString(args, 0), verb.SubRm)
}

// harnessIssueArchive / Unarchive (id) → Promise<string>: the line the verb prints.
func harnessIssueArchive(this js.Value, args []js.Value) any {
	return issueIDPromise(argString(args, 0), verb.SubArchive)
}

func harnessIssueUnarchive(this js.Value, args []js.Value) any {
	return issueIDPromise(argString(args, 0), verb.SubUnarchive)
}

func issueIDPromise(id, sub string) any {
	return issuePromise(func(c *cli.Client) (any, error) {
		var out bytes.Buffer
		if err := cli.IssueIDWith(rootCtx, c, verb.IssueIDAction{ID: id, Sub: sub}, &out); err != nil {
			return nil, err
		}
		return out.String(), nil
	})
}

// issueRowJS is one `issue ls` row as the dialog reads it. state is cli's word
// (IssueStateWord: closed carries its reason), stateKind the three-way split
// the buttons key on, line ScheduleRowLine's counterpart (what the command line
// prints).
func issueRowJS(r protocol.IssueRow, now time.Time) map[string]any {
	kind := "open"
	switch r.IssueState {
	case protocol.IssueState_Running:
		kind = "running"
	case protocol.IssueState_Closed:
		kind = "closed"
	}
	return map[string]any{
		"id":        hex.EncodeToString(r.Id.Id[:]),
		"state":     cli.IssueStateWord(r.IssueState, r.CloseReason),
		"stateKind": kind,
		"title":     string(r.Title),
		"repo":      string(r.Repo),
		"key":       string(r.Key),
		"proposals": float64(r.ProposalCount),
		"tasks":     float64(r.TaskCount),
		"filed":     cli.IssueAgo(r.CreatedAt, now),
		"line":      cli.IssueRowLine(r, now),
		// a string: unix nanoseconds do not fit a JS number
		"editedAtNs": strconv.FormatUint(r.EditedAt, 10),
	}
}

// harnessIssueList({json, state, repo, keyPrefix, group, query, archived}) →
// Promise<{rows, text, chips, repoChips, groups, total}>.
// state is `issue ls --state`'s word (verb.ParseIssueStateFilter; "" = all),
// repo one `--repo` word or an array of them (verb.IssueRepoWord: the
// registered string, "-" for none; "" or [] = every repo), keyPrefix
// `--key-prefix`'s, group the `--group` word (verb.ParseIssueGroupBy; "" =
// none), query the search box's words (cli.IssueRowMatches; "" = every row).
// text is what `issue ls` prints with those flags (or --json); rows are the
// rows all of them admit.
// chips is one {state, count} per verb.IssueStateChoices, counted over the
// rows the query, the key prefix and the repo admit; repoChips one {repo, label, count}, all
// first (repo "") then one per repo the list holds (verb.IssueRepoChoices),
// counted over the rows the query, the key prefix and the state admit: a chip's count is the
// rows that chip would show. groups, with group, is one {word, heading, rows}
// per verb.GroupIssueRows of rows. total is the whole list answer.
// archived true lists the archive (`issue ls --archived`) instead of the live list.
func harnessIssueList(this js.Value, args []js.Value) any {
	var opts js.Value
	if len(args) > 0 && args[0].Type() == js.TypeObject {
		opts = args[0]
	}
	str := func(k string) string {
		if opts.IsUndefined() || opts.Get(k).Type() != js.TypeString {
			return ""
		}
		return opts.Get(k).String()
	}
	truthy := func(k string) bool { return !opts.IsUndefined() && opts.Get(k).Truthy() }
	a := verb.IssueLsAction{JSON: truthy("json"), Archived: truthy("archived"), KeyPrefix: str("keyPrefix")}
	if !opts.IsUndefined() && opts.Get("repo").Type() == js.TypeObject {
		a.Repos = jsStringArray(opts.Get("repo"))
	} else if r := str("repo"); r != "" {
		a.Repos = []string{r}
	}
	query := str("query")
	return issuePromise(func(c *cli.Client) (any, error) {
		if w := str("state"); w != "" {
			f, err := verb.ParseIssueStateFilter(w)
			if err != nil {
				return nil, fmt.Errorf("issue ls: --state: %w", err)
			}
			a.State = f
		}
		if w := str("group"); w != "" {
			g, err := verb.ParseIssueGroupBy(w)
			if err != nil {
				return nil, fmt.Errorf("issue ls: %w", err)
			}
			a.Group = g
		}
		rows, err := c.IssueListArchivedOr(rootCtx, a.Archived)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		var text bytes.Buffer
		if err := cli.IssueLsRender(&text, rows, a, now); err != nil {
			return nil, err
		}
		matched := make([]protocol.IssueRow, 0, len(rows))
		for _, r := range (verb.IssueLsAction{KeyPrefix: a.KeyPrefix}).Filter(rows) {
			if cli.IssueRowMatches(r, query) {
				matched = append(matched, r)
			}
		}
		byRepo := verb.IssueLsAction{Repos: a.Repos}.Filter(matched)
		chips := make([]any, 0, 4)
		for _, ch := range verb.IssueStateChoices() {
			chips = append(chips, map[string]any{"state": ch.String(), "count": float64(len(verb.FilterIssueRows(byRepo, ch)))})
		}
		byState := verb.FilterIssueRows(matched, a.State)
		repoChips := []any{map[string]any{"repo": "", "label": verb.IssueStateAll, "count": float64(len(byState))}}
		for _, w := range verb.IssueRepoChoices(rows) {
			n := len(verb.IssueLsAction{Repos: []string{w}}.Filter(byState))
			repoChips = append(repoChips, map[string]any{"repo": w, "label": cli.IssueOneLine(w), "count": float64(n)})
		}
		shown := a.Filter(matched)
		out := make([]any, 0, len(shown))
		for _, r := range shown {
			out = append(out, issueRowJS(r, now))
		}
		res := map[string]any{"rows": out, "text": text.String(), "chips": chips, "repoChips": repoChips, "total": float64(len(rows))}
		if a.Group != verb.IssueGroupNone {
			groups := make([]any, 0)
			for _, g := range verb.GroupIssueRows(shown, a.Group) {
				gr := make([]any, 0, len(g.Rows))
				for _, r := range g.Rows {
					gr = append(gr, issueRowJS(r, now))
				}
				groups = append(groups, map[string]any{"word": g.Word(), "heading": cli.IssueOneLine(g.Word()), "rows": gr})
			}
			res["groups"] = groups
		}
		return res, nil
	})
}

// harnessIssueShow(id, {json}) → Promise<detail>: text is `issue show`'s output;
// body is the filer's words (data, shown under a label that says so), proposals
// the numbered choices a decision picks from.
func harnessIssueShow(this js.Value, args []js.Value) any {
	id := argString(args, 0)
	asJSON := len(args) > 1 && args[1].Type() == js.TypeObject && args[1].Get("json").Truthy()
	return issuePromise(func(c *cli.Client) (any, error) {
		d, err := c.IssueShow(rootCtx, id)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		props := make([]any, 0, len(d.Proposals))
		for i, p := range d.Proposals {
			props = append(props, map[string]any{"n": float64(i), "text": string(p.Text), "by": cli.IssueProposalBy(p)})
		}
		tasks := make([]any, 0, len(d.TaskIds))
		for _, t := range d.TaskIds {
			tasks = append(tasks, hex.EncodeToString(t.Id[:]))
		}
		agentArgs := make([]any, 0, len(d.AgentArgs.Args))
		for _, a := range d.AgentArgs.AsStrings() {
			agentArgs = append(agentArgs, a)
		}
		hist := make([]any, 0, len(d.History))
		for _, l := range cli.IssueHistoryLines(d, now) {
			hist = append(hist, l)
		}
		var text bytes.Buffer
		if asJSON {
			if err := cli.IssueDetailJSON(&text, d, now); err != nil {
				return nil, err
			}
		} else {
			text.WriteString(cli.IssueDetailText(d, now))
		}
		return map[string]any{
			"id":        hex.EncodeToString(d.Row.Id.Id[:]),
			"row":       issueRowJS(d.Row, now),
			"agent":     string(d.Agent),
			"agentArgs": agentArgs, // the issue's own, raw: an edit form fills from them
			"archived":  d.Archived(),
			"body":      string(d.Body),
			"proposals": props,
			"decision":  cli.IssueDecisionLine(d, now),
			"tasks":     tasks,
			"history":   hist,
			"text":      text.String(),
		}, nil
	})
}
