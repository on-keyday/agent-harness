package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// Maintenance operations (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md):
// the client's requests, their answers and how a machine's operations and
// records read on every surface.

// MaintOpView is one operation a machine offers.
type MaintOpView struct {
	Name     string `json:"name"`
	Restarts bool   `json:"restarts"`
}

// MaintResult is a maintenance request's answer body: for a runner machine,
// the runner named, its updater(s) and the strings that resolve to no key;
// for both, the live tasks in the way and what the machine offers. Error is
// the server's maintenance.json problem (not_configured).
type MaintResult struct {
	Runner     RunnerKeyUser
	Tasks      []protocol.TaskID // those the caller sees
	Hidden     int               // the live tasks in the way it does not see
	Updaters   []RunnerKeyUser   // empty when the caller may not be told
	Unresolved []string
	Offered    []MaintOpView
	Error      string
}

func maintOpViews(ops []protocol.MaintenanceOp) []MaintOpView {
	out := make([]MaintOpView, 0, len(ops))
	for _, o := range ops {
		out = append(out, MaintOpView{Name: string(o.Name.Name), Restarts: o.Restarts()})
	}
	return out
}

// RunnerMaintWith asks for the operation name of the machine of the runner
// prefix names; name "" asks for nothing to run and reads what it offers.
func RunnerMaintWith(ctx context.Context, c *Client, prefix, name string, force bool) (protocol.MaintStatus, MaintResult, error) {
	r := protocol.RunnerMaintRequest{}
	if !r.SetPrefix([]byte(prefix)) || !r.Name.SetName([]byte(name)) {
		return 0, MaintResult{}, fmt.Errorf("runner maint: id prefix or name too long")
	}
	r.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerMaint}}
	req.SetRunnerMaint(r)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, MaintResult{}, err
	}
	m := resp.RunnerMaint()
	if resp.Kind != protocol.TaskControlKind_RunnerMaint || m == nil {
		return 0, MaintResult{}, fmt.Errorf("runner maint: unexpected response kind=%v", resp.Kind)
	}
	if m.StreamId == 0 {
		return m.Status, MaintResult{}, nil
	}
	var body protocol.RunnerMaintBody
	if err := ReadResponseBody(ctx, c.Transport(), m.StreamId, &body); err != nil {
		return m.Status, MaintResult{}, fmt.Errorf("runner maint: %w", err)
	}
	res := MaintResult{Runner: RunnerKeyUser{ID: body.Runner.Id, Hostname: string(body.Runner.Hostname)},
		Tasks: body.Tasks, Hidden: int(body.HiddenTasks), Offered: maintOpViews(body.Offered)}
	for _, x := range body.Updaters {
		res.Updaters = append(res.Updaters, RunnerKeyUser{ID: x.Id, Hostname: string(x.Hostname)})
	}
	for _, s := range body.Unresolved {
		res.Unresolved = append(res.Unresolved, string(s.Name))
	}
	return m.Status, res, nil
}

// ServerMaintWith asks for the server's operation name; name "" reads what
// it offers.
func ServerMaintWith(ctx context.Context, c *Client, name string, force bool) (protocol.MaintStatus, MaintResult, error) {
	r := protocol.ServerMaintRequest{}
	if !r.Name.SetName([]byte(name)) {
		return 0, MaintResult{}, fmt.Errorf("server maint: name too long")
	}
	r.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_ServerMaint}}
	req.SetServerMaint(r)
	resp, err := c.RoundTripTaskControl(ctx, req)
	if err != nil {
		return 0, MaintResult{}, err
	}
	m := resp.ServerMaint()
	if resp.Kind != protocol.TaskControlKind_ServerMaint || m == nil {
		return 0, MaintResult{}, fmt.Errorf("server maint: unexpected response kind=%v", resp.Kind)
	}
	if m.StreamId == 0 {
		return m.Status, MaintResult{}, nil
	}
	var body protocol.ServerMaintBody
	if err := ReadResponseBody(ctx, c.Transport(), m.StreamId, &body); err != nil {
		return m.Status, MaintResult{}, fmt.Errorf("server maint: %w", err)
	}
	return m.Status, MaintResult{Tasks: body.Tasks, Offered: maintOpViews(body.Offered), Error: string(body.Error)}, nil
}

// RunnerMaint and ServerMaint are the short-lived forms for the harness-cli
// binary: dial, ask, close.
func RunnerMaint(ctx context.Context, server objproto.ConnectionID, prefix, name string, force bool) (protocol.MaintStatus, MaintResult, error) {
	c, err := Dial(ctx, server, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, MaintResult{}, fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	return RunnerMaintWith(ctx, c, prefix, name, force)
}

func ServerMaint(ctx context.Context, server objproto.ConnectionID, name string, force bool) (protocol.MaintStatus, MaintResult, error) {
	c, err := Dial(ctx, server, protocol.ClientSurface_Cli)
	if err != nil {
		return 0, MaintResult{}, fmt.Errorf("dial server: %w", err)
	}
	defer c.Close()
	return ServerMaintWith(ctx, c, name, force)
}

// MaintOpsList is "update (restarts), helpers": what a machine offers, a
// restarting one marked.
func MaintOpsList(ops []MaintOpView) string {
	parts := make([]string, len(ops))
	for i, o := range ops {
		parts[i] = o.Name
		if o.Restarts {
			parts[i] += " (restarts)"
		}
	}
	return strings.Join(parts, ", ")
}

// updaterNames is who runs a machine's operation, as an answer names it.
func updaterNames(us []RunnerKeyUser) string {
	if len(us) == 0 {
		return "a runner you may not see (your runner_view does not show it)"
	}
	parts := make([]string, len(us))
	for i, u := range us {
		parts[i] = shortRunner(u.ID) + " " + u.Hostname
	}
	return strings.Join(parts, ", ")
}

// ambiguousUpdaterNames is updaterNames for an answer that means more than one:
// it says so when the caller was told fewer.
func ambiguousUpdaterNames(us []RunnerKeyUser) string {
	if len(us) == 1 {
		return updaterNames(us) + ", and at least one you may not see (your runner_view does not show it)"
	}
	return updaterNames(us)
}

// hiddenTasksText is the live tasks an answer counts without naming; seen is
// how many it named.
func hiddenTasksText(seen, hidden int) string {
	if seen == 0 {
		return fmt.Sprintf("%d task(s) you may not see", hidden)
	}
	return fmt.Sprintf("and %d task(s) you may not see", hidden)
}

// liveTaskIDs is the tasks a restart ends, 8 hex each, with the number of
// those the caller does not see.
func liveTaskIDs(ids []protocol.TaskID, hidden int) string {
	out := make([]string, len(ids))
	for i, t := range ids {
		out[i] = hex.EncodeToString(t.Id[:])[:8]
	}
	if hidden > 0 {
		out = append(out, hiddenTasksText(len(ids), hidden))
	}
	return strings.Join(out, " ")
}

func admittedOps(ops []MaintOpView) string {
	if len(ops) == 0 {
		return "none that is offered"
	}
	return MaintOpsList(ops)
}

// FormatMaint renders a maintenance answer for the runner machine
// (server=false) or the server; ok is false for a refusal. A name of ""
// asked for nothing: unknown_operation is then the list of what it offers.
func FormatMaint(server bool, name string, st protocol.MaintStatus, res MaintResult) (string, bool) {
	verb := "server maint"
	who := "the server"
	if !server {
		who = shortRunner(res.Runner.ID) + " " + res.Runner.Hostname
		verb = "runner maint " + who
	}
	ids := func() string { return liveTaskIDs(res.Tasks, res.Hidden) }
	switch st {
	case protocol.MaintStatus_Started:
		where := "on the server's host"
		if !server {
			where = "on " + updaterNames(res.Updaters)
		}
		msg := fmt.Sprintf("%s %s: started %s", verb, name, where)
		restarts := true
		for _, o := range res.Offered {
			if o.Name == name {
				restarts = o.Restarts
			}
		}
		switch {
		case !restarts:
			msg += "; it does not restart, so no task ends"
		case len(res.Tasks) > 0 && server:
			msg += "; these tasks pause and are re-adopted when it restarts: " + ids()
		case len(res.Tasks)+res.Hidden > 0:
			msg += "; these tasks end when its runners restart: " + ids()
		}
		return msg + ". How it ends shows on its row (ls: last_" + name + "; the TUI detail; the WebUI card)", true
	case protocol.MaintStatus_InUse:
		var sb strings.Builder
		what := "its machine"
		if server {
			what = "the server"
		}
		fmt.Fprintf(&sb, "refused: %s %s restarts %s, which has live tasks (pass --force to run it anyway):\n", verb, name, what)
		for _, t := range res.Tasks {
			fmt.Fprintf(&sb, "  %s\n", hex.EncodeToString(t.Id[:]))
		}
		if res.Hidden > 0 {
			fmt.Fprintf(&sb, "  %s\n", hiddenTasksText(len(res.Tasks), res.Hidden))
		}
		return strings.TrimSuffix(sb.String(), "\n"), false
	case protocol.MaintStatus_UnknownOperation:
		if name == "" {
			return fmt.Sprintf("%s offers: %s", verb, MaintOpsList(res.Offered)), true
		}
		return fmt.Sprintf("%s %s: no such operation; it offers: %s", verb, name, MaintOpsList(res.Offered)), false
	case protocol.MaintStatus_NotConfigured:
		return "server maint: not configured: " + res.Error, false
	case protocol.MaintStatus_NoUpdater:
		msg := fmt.Sprintf("%s: no connected runner names its machine in the update entries of its roots file", verb)
		if len(res.Unresolved) > 0 {
			msg += "; entries that name no enrolled key: " + strings.Join(res.Unresolved, ", ")
		}
		return msg, false
	case protocol.MaintStatus_AmbiguousUpdater:
		return fmt.Sprintf("%s: more than one runner offers its machine's operations (%s); keep the machine's entries in one roots file",
			verb, ambiguousUpdaterNames(res.Updaters)), false
	case protocol.MaintStatus_OutsideCondition:
		return fmt.Sprintf("%s %s: refused: outside your runner_maint condition, which admits on this runner: %s (see whoami)",
			verb, name, admittedOps(res.Offered)), false
	case protocol.MaintStatus_AlreadyRunning:
		return fmt.Sprintf("%s: an operation of its machine is already running", verb), false
	case protocol.MaintStatus_NotFound:
		return "runner maint: no registered runner in your runner_maint reach has that id prefix (8-32 hex of the id= column)", false
	case protocol.MaintStatus_AmbiguousPrefix:
		return "runner maint: more than one runner has that id prefix; give more of it", false
	}
	return fmt.Sprintf("%s: %v", verb, st), false
}

// MaintOffer is a maintenance answer for a screen that may repeat it with
// force: NeedsForce on in_use, with the tasks in the way.
func MaintOffer(server bool, name string, st protocol.MaintStatus, res MaintResult) ForceOffer {
	text, ok := FormatMaint(server, name, st, res)
	o := ForceOffer{Text: text, OK: ok, InTheWay: []string{}}
	if st == protocol.MaintStatus_InUse {
		o.NeedsForce = true
		for _, id := range res.Tasks {
			o.InTheWay = append(o.InTheWay, hex.EncodeToString(id.Id[:]))
		}
		if res.Hidden > 0 {
			o.InTheWay = append(o.InTheWay, hiddenTasksText(len(res.Tasks), res.Hidden))
		}
	}
	return o
}

// MaintRecordStr is one operation's record as every surface shows it: when
// it started, the command's outcome and, for a restarting one, whether the
// daemon came back. server words the endings for the server.
func MaintRecordStr(rec protocol.MaintenanceRecord, server bool) string {
	at := time.UnixMilli(int64(rec.StartedMs)).Local().Format("01-02 15:04")
	var cmd string
	switch rec.Command {
	case protocol.UpdateCommandState_Pending:
		cmd = "running"
		// A restarting operation's exit is often never seen: the daemon
		// restarted under it, which is how it worked (spec §4.6).
		if rec.Restarts() && rec.Returned == protocol.UpdateReturnState_Back {
			cmd = "restarted before it exited"
		}
	case protocol.UpdateCommandState_Exited:
		cmd = fmt.Sprintf("exit %d", rec.ExitCode)
	case protocol.UpdateCommandState_NotConfigured:
		cmd = "not configured on the updater"
	case protocol.UpdateCommandState_Lost:
		cmd = "lost (the updater went away before it ended)"
		if server {
			cmd = "lost (the server restarted before it ended)"
		}
	default:
		cmd = "could not start"
	}
	if !rec.Restarts() {
		return at + " " + cmd
	}
	var ret string
	switch rec.Returned {
	case protocol.UpdateReturnState_Back:
		rev := string(rec.Rev)
		if len(rev) > 8 {
			rev = rev[:8]
		}
		if rev == "" {
			rev = "an unknown build"
		}
		ret = "back on " + rev
		if rec.SameBuild() {
			ret += " (the same build)"
		}
	case protocol.UpdateReturnState_NotBack:
		ret = "not back after 30m"
		if server {
			ret = "not restarted"
		}
	default:
		ret = "not back yet"
	}
	return at + " " + cmd + ", " + ret
}

// MaintOpsStr is a row's maint= value: "update,helpers@<updater host>" for a
// runner machine, "update,logs" for the server, "none" when nothing is
// offered. Never empty: no operation is a reading, not an absence.
func MaintOpsStr(info *protocol.MaintenanceInfo) string {
	if info == nil || len(info.Ops) == 0 {
		return "none"
	}
	names := make([]string, len(info.Ops))
	for i, o := range info.Ops {
		names[i] = string(o.Name.Name)
	}
	s := strings.Join(names, ",")
	if u := info.Updater(); u != nil {
		s += "@" + string(u.Hostname)
	}
	return s
}

// RunnerMaintOps is the names of the operations a runner's machine offers.
func RunnerMaintOps(r protocol.RunnerInfo) []string {
	info := r.Maintenance()
	if info == nil {
		return nil
	}
	names := make([]string, len(info.Ops))
	for i, o := range info.Ops {
		names[i] = string(o.Name.Name)
	}
	return names
}

// MaintErrorStr is why the server's maintenance.json offers nothing, "" when
// it reads.
func MaintErrorStr(info *protocol.MaintenanceInfo) string {
	if info == nil {
		return ""
	}
	if e := info.Error(); e != nil {
		return string(*e)
	}
	return ""
}

// maintRowSuffix is a row's maintenance fields: maint=, the file error when
// there is one, and last_<name>= per record.
func maintRowSuffix(info *protocol.MaintenanceInfo, server bool) string {
	s := "  maint=" + MaintOpsStr(info)
	if e := MaintErrorStr(info); e != "" {
		s += fmt.Sprintf(" maintenance_error=%q", e)
	}
	if info != nil {
		for _, rec := range info.Records {
			s += fmt.Sprintf("  last_%s=%q", string(rec.Name.Name), MaintRecordStr(rec, server))
		}
	}
	return s
}

type maintRecordJSON struct {
	Name      string `json:"name"`
	Restarts  bool   `json:"restarts"`
	StartedMs uint64 `json:"started_ms"`
	Command   string `json:"command"`
	ExitCode  int32  `json:"exit_code"`
	Returned  string `json:"returned"`
	Rev       string `json:"rev"`
	SameBuild bool   `json:"same_build"`
	Text      string `json:"text"`
}

type maintJSON struct {
	UpdaterID   string            `json:"updater_id"`
	UpdaterHost string            `json:"updater_host"`
	Ops         []MaintOpView     `json:"ops"`
	Last        []maintRecordJSON `json:"last"`
	Error       string            `json:"error"`
}

// maintenanceJSON is a row's maintenance object; nil when the row carries
// none (the key stays, null).
func maintenanceJSON(info *protocol.MaintenanceInfo, server bool) *maintJSON {
	if info == nil {
		return nil
	}
	m := &maintJSON{Ops: maintOpViews(info.Ops), Last: []maintRecordJSON{}, Error: MaintErrorStr(info)}
	if u := info.Updater(); u != nil {
		m.UpdaterID, m.UpdaterHost = u.Id.Hex(), string(u.Hostname)
	}
	for _, rec := range info.Records {
		m.Last = append(m.Last, maintRecordJSON{Name: string(rec.Name.Name), Restarts: rec.Restarts(), StartedMs: rec.StartedMs,
			Command: EnumWireName(rec.Command.String()), ExitCode: rec.ExitCode, Returned: EnumWireName(rec.Returned.String()),
			Rev: string(rec.Rev), SameBuild: rec.SameBuild(), Text: MaintRecordStr(rec, server)})
	}
	return m
}
