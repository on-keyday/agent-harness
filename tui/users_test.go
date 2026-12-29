package tui

import (
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

func userTask(b byte, name string) protocol.TaskInfo {
	t := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{b}}, Kind: protocol.TaskKind_Credential, Status: protocol.TaskStatus_Active}
	t.Owner = t.Id
	t.SetIsUser(true)
	t.SetName([]byte(name))
	return t
}

func ownedTask(b, owner byte) protocol.TaskInfo {
	t := protocol.TaskInfo{Id: protocol.TaskID{Id: [16]byte{b}}, Kind: protocol.TaskKind_Interactive, Status: protocol.TaskStatus_Running}
	if owner != 0 {
		t.Owner = protocol.TaskID{Id: [16]byte{owner}}
	}
	return t
}

func usersApp(t *testing.T) (*App, []protocol.TaskInfo) {
	t.Helper()
	a := New(Config{})
	a.width, a.height = 140, 40
	tasks := []protocol.TaskInfo{userTask(1, "alice"), userTask(2, "bob"), ownedTask(3, 1), ownedTask(4, 2), ownedTask(5, 0)}
	a.tasksByID = map[string]protocol.TaskInfo{}
	for _, x := range tasks {
		a.tasksByID[FormatTaskID(x.Id)] = x
	}
	return a, tasks
}

func keys(s string) []tea.KeyMsg {
	var out []tea.KeyMsg
	for _, r := range s {
		out = append(out, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return out
}

var enterKey = tea.KeyMsg{Type: tea.KeyEnter}

func TestUsersScreenListsAndAsksBeforeItActs(t *testing.T) {
	a, tasks := usersApp(t)
	a.users.SetSize(140, 40)
	a.users.Open()
	a.users.setUsers(cli.UserRows(&protocol.ListResultBody{Tasks: tasks}))
	v := a.users.View()
	for _, want := range []string{"Users", "(2)", "alice", "bob", "live", "tasks=1 live=1", "runners=0"} {
		if !strings.Contains(v, want) {
			t.Errorf("screen lacks %q:\n%s", want, v)
		}
	}
	press := func(s string) {
		for _, k := range keys(s) {
			a.inUsers(k)
		}
	}
	press("x")
	if v := a.users.View(); !strings.Contains(v, "disable alice?") || !strings.Contains(v, "cancel them too") {
		t.Errorf("x asks nothing:\n%s", v)
	}
	press("q") // not an answer: back to the list, nothing sent
	if a.users.mode != usersList {
		t.Error("another key does not leave the question")
	}
	press("D")
	if v := a.users.View(); !strings.Contains(v, "forget alice?") {
		t.Errorf("D asks nothing:\n%s", v)
	}
	press("n")
}

func TestUsersFormMakesTheTypedVerb(t *testing.T) {
	a, tasks := usersApp(t)
	a.users.Open()
	a.users.setUsers(cli.UserRows(&protocol.ListResultBody{Tasks: tasks}))
	a.users.openForm(usersAdd)
	for range 3 {
		a.users.updateForm(enterKey)
	}
	if w := a.users.updateForm(enterKey); w != nil || !a.users.bad {
		t.Fatalf("a form without a name sent %v", w)
	}
	a.users.openForm(usersAdd)
	for _, k := range keys("carol") {
		a.users.updateForm(k)
	}
	a.users.updateForm(enterKey)
	for _, k := range keys("0a") {
		a.users.updateForm(k)
	}
	a.users.updateForm(enterKey)
	a.users.updateForm(enterKey)
	if w := a.users.updateForm(enterKey); !slices.Equal(w, []string{"add", "carol", "--pubkey", "0a"}) {
		t.Fatalf("add form: %v", w)
	}
	// The invitation's box takes the key's row away and sends --invite.
	a.users.openForm(usersAdd)
	for _, k := range keys("dave") {
		a.users.updateForm(k)
	}
	a.users.updateForm(enterKey)
	a.users.updateForm(enterKey)
	a.users.updateForm(keys(" ")[0])
	if v := a.users.View(); strings.Contains(v, "public key") {
		t.Errorf("an invitation still asks for a key:\n%s", v)
	}
	a.users.updateForm(enterKey)
	if w := a.users.updateForm(enterKey); !slices.Equal(w, []string{"add", "dave", "--invite"}) {
		t.Fatalf("add form with an invitation: %v", w)
	}
	a.users.openForm(usersRekey)
	a.users.updateForm(enterKey)
	alice := hex.EncodeToString(tasks[0].Id.Id[:])
	if w := a.users.updateForm(enterKey); !slices.Equal(w, []string{"rekey", alice}) {
		t.Fatalf("re-key form: %v", w)
	}
}

// The screen covers the results pane, so an answer is repeated on it; one with
// a secret is not, and the screen gets out of its way.
func TestUsersScreenClosesOnASecret(t *testing.T) {
	a, _ := usersApp(t)
	a.users.Open()
	a.usersAnswered(RecordResultMsg{Verb: "user disable", Text: "user alice (01000000): disabled"})
	if !a.users.IsOpen() || !strings.Contains(a.users.View(), "disabled") {
		t.Error("an answer is not shown on the open screen")
	}
	a.usersAnswered(RecordResultMsg{Verb: "user add", Text: "user carol: added\nsecret: 01:02"})
	if a.users.IsOpen() || strings.Contains(a.users.status, "01:02") {
		t.Error("the screen kept a secret")
	}
	a.users.Open()
	a.usersAnswered(RecordResultMsg{Verb: "user invite", Text: "user carol: invited\ninvitation: https://h.example/#invite=zz"})
	if a.users.IsOpen() || strings.Contains(a.users.status, "zz") {
		t.Error("the screen kept an invitation")
	}
}

func TestUserFilterStepsThroughTheOwners(t *testing.T) {
	a, _ := usersApp(t)
	var got []string
	for range 4 {
		a.onUserFilter(tea.KeyMsg{})
		on, _ := a.tasks.UserFilter()
		if !on {
			got = append(got, "all")
			continue
		}
		got = append(got, a.tasks.userName)
	}
	if !slices.Equal(got, []string{"operator", "alice", "bob", "all"}) {
		t.Errorf("%% steps %v", got)
	}
}

func TestATaskRowNamesItsUser(t *testing.T) {
	a, tasks := usersApp(t)
	a.tasks.SetRows(tasks, nil)
	about := func(id protocol.TaskID) string {
		for i, row := range a.tasks.table.Rows() {
			if a.tasks.rowIDs[i] == hex.EncodeToString(id.Id[:]) {
				return row[len(row)-1]
			}
		}
		t.Fatalf("no row for %x", id.Id)
		return ""
	}
	if got := about(tasks[2].Id); !strings.HasPrefix(got, "alice: ") {
		t.Errorf("alice's task: %q", got)
	}
	if got := about(tasks[4].Id); strings.Contains(got, ": ") {
		t.Errorf("the operator's task: %q", got)
	}
}

func TestTheHeaderNamesTheUser(t *testing.T) {
	a, _ := usersApp(t)
	a.principal = "credential 01000000"
	if got := a.principalLabel(); got != "user alice" {
		t.Errorf("header %q", got)
	}
	a.principal = "credential 09000000" // an ordinary credential
	if got := a.principalLabel(); got != a.principal {
		t.Errorf("header %q", got)
	}
}

// A user the snapshot does not hold keeps a checked row of its own: sending the
// list back must not drop it unseen.
func TestServesPickerKeepsAnOwnerItCannotName(t *testing.T) {
	a, tasks := usersApp(t)
	gone := strings.Repeat("9", 32)
	alice := hex.EncodeToString(tasks[0].Id.Id[:])
	a.openServes(strings.Repeat("0a", 32), "host", []string{alice, gone})
	on := map[string]bool{}
	for _, r := range a.serves.rows {
		on[r.word] = r.on
	}
	if len(on) != 4 || on["operator"] || !on[alice] || !on[gone] {
		t.Fatalf("rows %v", a.serves.rows)
	}
	for i := range a.serves.rows {
		a.serves.rows[i].on = false
	}
	if a.inServes(enterKey); !a.serves.IsOpen() || a.serves.bad == "" {
		t.Error("an empty list was sent")
	}
}
