package tui

import (
	"encoding/hex"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Maintenance operations on the runners table (maintenance-operations spec
// §4.7): u on a runner row or the server row lists what that machine offers.
// A restarting operation asks once, listing the tasks that end, and sends
// force; one that does not restart runs on choice.

// MaintModal is the list of one machine's operations.
type MaintModal struct {
	open   bool
	server bool
	ref    string // the runner's identity, hex; "" for the server
	label  string
	ops    []cli.MaintOpView
	tasks  []string // the machine's live tasks, 8-hex
	cursor int
}

// IsOpen reports whether the list is up.
func (m *MaintModal) IsOpen() bool { return m.open }

// Close takes the list down.
func (m *MaintModal) Close() { m.open = false }

func (m *MaintModal) openFor(server bool, ref, label string, ops []cli.MaintOpView, tasks []string) {
	*m = MaintModal{open: true, server: server, ref: ref, label: label, ops: ops, tasks: tasks}
}

// effect is what choosing op does to tasks, as a line of the list says it.
// The server's tasks are held and re-adopted, so they pause; a runner
// machine's end.
func maintEffect(op cli.MaintOpView, tasks []string, server bool) string {
	if !op.Restarts {
		return "no restart"
	}
	one, many := "1 task ends", "%d tasks end"
	if server {
		one, many = "1 task pauses", "%d tasks pause"
	}
	switch len(tasks) {
	case 0:
		return "restarts — no task runs"
	case 1:
		return "restarts — " + one
	}
	return "restarts — " + fmt.Sprintf(many, len(tasks))
}

// View draws the list. Its width follows the names, within a fixed frame.
func (m *MaintModal) View() string {
	var sb strings.Builder
	sb.WriteString(HeaderStyle.Render(m.label+": maintenance") + "\n\n")
	for i, op := range m.ops {
		line := fmt.Sprintf("%-16s %s", op.Name, maintEffect(op, m.tasks, m.server))
		if i == m.cursor {
			sb.WriteString(CursorStyle.Render("▸ "+line) + "\n")
		} else {
			sb.WriteString("  " + line + "\n")
		}
	}
	sb.WriteString("\n" + MutedStyle.Render("j/k move  Enter run  Esc close"))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62")).
		Padding(1, 2).Width(56).Render(sb.String())
}

// maintQuestion is a pending restarting operation: one y/n that already
// listed the tasks that end, so y sends it forced.
type maintQuestion struct {
	server    bool
	ref, name string
	prompt    string
}

// machineTasks is the live tasks a restart of the machine ends, 8-hex: for the
// server every runner's; for a runner machine those of every runner of r's
// key and of the runners reached through one of them (the server counts the
// same, runner_update_handler.go).
func machineTasks(server bool, r *protocol.RunnerInfo, rows []protocol.RunnerInfo) []string {
	var out []string
	add := func(x protocol.RunnerInfo) {
		for _, t := range x.ActiveTasks {
			out = append(out, hex.EncodeToString(t.TaskId.Id[:])[:8])
		}
	}
	if server {
		for _, x := range rows {
			add(x)
		}
		return out
	}
	machine := map[protocol.RunnerID]bool{}
	for _, x := range rows {
		if x.Key == r.Key {
			machine[x.Id] = true
		}
	}
	for grew := true; grew; { // a relay chain may be several hops long
		grew = false
		for _, x := range rows {
			if relay, relayed := cli.RunnerRelay(x); relayed && machine[relay] && !machine[x.Id] {
				machine[x.Id], grew = true, true
			}
		}
	}
	for _, x := range rows {
		if machine[x.Id] {
			add(x)
		}
	}
	return out
}

func maintOpsOf(info *protocol.MaintenanceInfo) []cli.MaintOpView {
	if info == nil {
		return nil
	}
	out := make([]cli.MaintOpView, 0, len(info.Ops))
	for _, o := range info.Ops {
		out = append(out, cli.MaintOpView{Name: string(o.Name.Name), Restarts: o.Restarts()})
	}
	return out
}

// startMaint is u: the server's operations (server, r nil) or those of r's
// machine, rows being the table's runners. None offered: a runner machine
// asks the server what it offers (the table can be stale); the server's
// broken maintenance.json is said and nothing is sent. One: straight to it.
// More: the list.
func (a *App) startMaint(server bool, r *protocol.RunnerInfo, rows []protocol.RunnerInfo) tea.Cmd {
	verb, ref, label := "server maint", "", "server"
	info := a.serverMaint
	if !server {
		ref = hex.EncodeToString(r.Id.Id[:])
		verb, label = "runner maint "+ref[:8], string(r.Hostname)
		info = r.Maintenance()
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render(verb + ": not connected"))
		return nil
	}
	ops := maintOpsOf(info)
	if len(ops) == 0 {
		if e := cli.MaintErrorStr(info); e != "" {
			a.cmdresult.Append(ErrorStyle.Render(verb + ": " + e))
			return nil
		}
		a.cmdresult.Append(WarnStyle.Render(verb + ": none offered (maint=none); asking the server"))
		return maintCmd(a.client, server, ref, "", false)
	}
	tasks := machineTasks(server, r, rows)
	if len(ops) == 1 {
		return a.chooseMaint(server, ref, label, ops[0], tasks)
	}
	a.maintModal.openFor(server, ref, label, ops, tasks)
	return nil
}

// chooseMaint runs op, or, when it restarts, asks first.
func (a *App) chooseMaint(server bool, ref, label string, op cli.MaintOpView, tasks []string) tea.Cmd {
	if !op.Restarts {
		a.cmdresult.Append(fmt.Sprintf("%s %s on %s: no restart; sent", map[bool]string{true: "server maint", false: "runner maint"}[server], op.Name, label))
		return maintCmd(a.client, server, ref, op.Name, false)
	}
	end := "no task runs there"
	if len(tasks) > 0 {
		end = "these tasks end: " + strings.Join(tasks, " ")
		if server {
			end = "these tasks pause (held, then re-adopted): " + strings.Join(tasks, " ")
		}
	}
	what := "the machine of runner " + label
	if server {
		what = "the server"
	}
	a.maintAsk = &maintQuestion{server: server, ref: ref, name: op.Name,
		prompt: fmt.Sprintf("run %s on %s? it restarts; %s (y/n)", op.Name, what, end)}
	a.cmdresult.Append(WarnStyle.Render(a.maintAsk.prompt))
	return nil
}

// inMaintModal is a key on the list. A fast jj arrives as one KeyRunes
// message, so every rune of it moves.
func (a *App) inMaintModal(msg tea.KeyMsg) tea.Cmd {
	m := &a.maintModal
	switch msg.Type {
	case tea.KeyEsc:
		m.Close()
		return nil
	case tea.KeyEnter:
		op := m.ops[m.cursor]
		m.Close()
		return a.chooseMaint(m.server, m.ref, m.label, op, m.tasks)
	case tea.KeyDown:
		m.cursor = min(m.cursor+1, len(m.ops)-1)
		return nil
	case tea.KeyUp:
		m.cursor = max(m.cursor-1, 0)
		return nil
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			switch r {
			case 'j':
				m.cursor = min(m.cursor+1, len(m.ops)-1)
			case 'k':
				m.cursor = max(m.cursor-1, 0)
			case 'q':
				m.Close()
				return nil
			}
		}
	}
	return nil
}

// inMaintConfirm is the y/n of a restarting operation: y sends it forced (the
// question already listed the tasks), anything else drops it.
func (a *App) inMaintConfirm(msg tea.KeyMsg) tea.Cmd {
	q := a.maintAsk
	a.maintAsk = nil
	if msg.String() != modalKeys.ConfirmYes && msg.String() != modalKeys.ConfirmYesUpper {
		a.cmdresult.Append(fmt.Sprintf("%s: cancelled; nothing sent", q.name))
		return nil
	}
	if a.client == nil {
		a.cmdresult.Append(WarnStyle.Render("maint: not connected"))
		return nil
	}
	return maintCmd(a.client, q.server, q.ref, q.name, true)
}

// formatMaintDetail is a machine's maintenance lines in a detail popup:
// what it offers and how each operation last ended.
func formatMaintDetail(sb *strings.Builder, info *protocol.MaintenanceInfo, server bool) {
	fmt.Fprintf(sb, "maint:         %s\n", cli.MaintOpsStr(info))
	if e := cli.MaintErrorStr(info); e != "" {
		fmt.Fprintf(sb, "maint error:   %s\n", e)
	}
	if info == nil || len(info.Records) == 0 {
		fmt.Fprintf(sb, "last:          none since the server started\n")
		return
	}
	for _, rec := range info.Records {
		fmt.Fprintf(sb, "%-15s%s\n", "last "+string(rec.Name.Name)+":", cli.MaintRecordStr(rec, server))
	}
}
