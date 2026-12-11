package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/on-keyday/agent-harness/cli/verb"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// WriteCapsAudit renders the audit rows as text: one line per bit with its
// tier, holder count and holders. With focus set, only that bit, one holder
// per line, each followed by the line that would take the bit away from it
// (AuditHolder.Revoke: `--caps` alone keeps the scope).
func WriteCapsAudit(w io.Writer, rows []AuditRow, focus protocol.Capability) error {
	if focus != 0 {
		return writeCapsAuditFocus(w, rows, focus)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "no task or schedule holds a capability (use --all to include ended tasks)")
		return err
	}
	for _, r := range rows {
		holders := make([]string, len(r.Holders))
		for i, h := range r.Holders {
			holders[i] = auditHolderText(h)
		}
		line := fmt.Sprintf("%-15s %s  %d  %s", r.Cap.String(), r.Tier.Label(), len(r.Holders), strings.Join(holders, "  "))
		if note := impliedNote(r.ImpliedBy); note != "" {
			line += "  " + note
		}
		if _, err := fmt.Fprintln(w, strings.TrimRight(line, " ")); err != nil {
			return err
		}
	}
	return nil
}

func writeCapsAuditFocus(w io.Writer, rows []AuditRow, focus protocol.Capability) error {
	for _, r := range rows {
		if r.Cap != focus {
			continue
		}
		head := fmt.Sprintf("%s %s  %d holder(s)", r.Cap.String(), r.Tier.Label(), len(r.Holders))
		if note := impliedNote(r.ImpliedBy); note != "" {
			head += "  " + note
		}
		fmt.Fprintln(w, head)
		for _, h := range r.Holders {
			fmt.Fprintf(w, "  %s  parent=%s\n", auditHolderText(h), h.Parent)
			fmt.Fprintf(w, "    revoke: harness-cli %s\n", h.Revoke)
		}
		return nil
	}
	_, err := fmt.Fprintf(w, "no task or schedule holds %s (use --all to include ended tasks)\n", focus.String())
	return err
}

func auditHolderText(h AuditHolder) string {
	s := h.Label + "[" + auditScopeText(h) + "]"
	if !h.Live {
		s += "(ended)"
	}
	if h.Delegates {
		s += " deleg"
	}
	s += " granter=" + h.Authority
	if h.Writes != "" {
		s += " (" + h.Writes + ")"
	}
	if m := OverwriteMarker(h); m != "" {
		s += " (" + m + ")"
	}
	return s
}

func auditScopeText(h AuditHolder) string {
	if h.ScopeKind == verb.ScopeNone {
		return UnboundedScopeLabel
	}
	s := h.Scope
	if h.Override {
		s += "*"
	}
	if h.Condition != "" {
		s += " if " + h.Condition
	}
	return s
}

func impliedNote(by []protocol.Capability) string {
	if len(by) == 0 {
		return ""
	}
	names := make([]string, len(by))
	for i, c := range by {
		names[i] = c.String()
	}
	return "(also: " + strings.Join(names, ", ") + ")"
}

// AuditRowJSON is one row as the CLI's --json and the WebUI bridge carry it.
type AuditRowJSON struct {
	Cap       string            `json:"cap"`
	Tier      string            `json:"tier"`
	ImpliedBy []string          `json:"implied_by"`
	Holders   []AuditHolderJSON `json:"holders"`
}

// AuditHolderJSON is one holder in AuditRowJSON.
type AuditHolderJSON struct {
	TaskID    string `json:"task_id"`
	Label     string `json:"label"`
	Parent    string `json:"parent"`
	Live      bool   `json:"live"`
	ScopeKind string `json:"scope_kind"` // "own" | "none"
	ScopeText string `json:"scope_text"` // the scope cell as every surface prints it
	Scope     string `json:"scope"`
	Breadth   string `json:"breadth"` // "global" | "subtree" | "narrow" | "" for scope_kind none
	Override  bool   `json:"override"`
	Condition string `json:"condition"` // the bit's grant condition; "" = unconditioned
	TaskScope string `json:"task_scope"`
	Authority string `json:"authority"`
	Delegates bool   `json:"delegates"`
	// schedule: a schedule's stored grant holds the bit (its id); task_id is
	// then the bound task, "" before the first firing creates it, and writes
	// says what the firings do with the grant. "" on a task holder.
	Schedule string `json:"schedule"`
	Writes   string `json:"writes"`
	// overwritten_by: the schedule this task is bound to stores other caps,
	// which its next firing writes over the task's; marker is that sentence.
	OverwrittenBy string `json:"overwritten_by"`
	Marker        string `json:"marker"`
	// revoke: the command line (no program name) that takes this row's bit
	// away from this holder.
	Revoke string `json:"revoke"`
}

// AuditRowsJSON converts rows to their JSON form.
func AuditRowsJSON(rows []AuditRow) []AuditRowJSON {
	out := make([]AuditRowJSON, len(rows))
	for i, r := range rows {
		j := AuditRowJSON{Cap: r.Cap.String(), Tier: r.Tier.Label(), ImpliedBy: []string{}, Holders: []AuditHolderJSON{}}
		for _, c := range r.ImpliedBy {
			j.ImpliedBy = append(j.ImpliedBy, c.String())
		}
		for _, h := range r.Holders {
			hj := AuditHolderJSON{TaskID: h.TaskID, Label: h.Label, Parent: h.Parent, Live: h.Live,
				ScopeKind: "own", ScopeText: auditScopeText(h), Scope: h.Scope, Override: h.Override, Condition: h.Condition, TaskScope: h.TaskScope, Authority: h.Authority, Delegates: h.Delegates,
				Schedule: h.Schedule, Writes: h.Writes, OverwrittenBy: h.OverwrittenBy, Marker: OverwriteMarker(h), Revoke: h.Revoke}
			if h.ScopeKind == verb.ScopeNone {
				hj.ScopeKind = "none"
			} else {
				hj.Breadth = [...]string{"global", "subtree", "narrow"}[h.Breadth]
			}
			j.Holders = append(j.Holders, hj)
		}
		out[i] = j
	}
	return out
}

// WriteCapsAuditJSON writes one JSON object per row (JSON Lines), the form
// the other listing verbs use.
func WriteCapsAuditJSON(w io.Writer, rows []AuditRow) error {
	enc := json.NewEncoder(w)
	for _, r := range AuditRowsJSON(rows) {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}

// WriteCapsAuditReport is `caps audit` over a task listing and the readable
// schedules' details (Client.AuditSchedules), as every surface that prints it
// does: focus (when non-zero) brings in unheld bits so a bit nobody holds
// still answers, and narrows the JSON form to that bit too.
func WriteCapsAuditReport(w io.Writer, tasks []protocol.TaskInfo, schedules []protocol.ScheduleDetail, includeEnded, includeEmpty bool, focus protocol.Capability, asJSON bool) error {
	rows := CapsAudit(tasks, schedules, includeEnded, includeEmpty || focus != 0)
	if !asJSON {
		return WriteCapsAudit(w, rows, focus)
	}
	if focus != 0 {
		var only []AuditRow
		for _, r := range rows {
			if r.Cap == focus {
				only = append(only, r)
			}
		}
		rows = only
	}
	return WriteCapsAuditJSON(w, rows)
}
