package workspace

import (
	"strings"
	"testing"
)

const formTaskA = "3f2a9c00000000000000000000000001"
const formTaskB = "3f2a9c00000000000000000000000002"

func sampleForm() Form {
	return Form{
		Name: "dev", ServerCID: "ws:host:8539-*", Repo: "/work/repo",
		Grid: "--under " + formTaskA, GridSet: true,
		SSHGateway: "127.0.0.1:2222", SSHGatewaySet: true,
		Tasks: []FormTask{
			{ID: formTaskA, Resume: "continue", Runner: "any", ResumePrompt: "Check git status, then continue",
				Forwards: []string{"-L 3000:127.0.0.1:3000", "-R 8080:127.0.0.1:9090"}},
			{ID: formTaskB, Resume: "no", Runner: "assigned"},
		},
	}
}

// The form is a view of the file's own grammar: text out, form back, same form.
func TestFormTextRoundTrip(t *testing.T) {
	want := sampleForm()
	text, err := want.Text()
	if err != nil {
		t.Fatalf("Text() = %v", err)
	}
	got, err := FormOfText("dev", text)
	if err != nil {
		t.Fatalf("FormOfText() = %v\n%s", err, text)
	}
	again, err := got.Text()
	if err != nil || again != text {
		t.Fatalf("second render differs (err %v):\n%s\n---\n%s", err, text, again)
	}
	if len(got.Tasks) != 2 || got.Tasks[0].ResumePrompt != want.Tasks[0].ResumePrompt ||
		len(got.Tasks[0].Forwards) != 2 || got.Tasks[1].Resume != "no" || !got.GridSet || !got.SSHGatewaySet {
		t.Errorf("round trip lost a field: %+v", got)
	}
	// Exactly what `workspace push` would send, so a copy edited here and one
	// pushed from a file are the same bytes.
	ws, err := want.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	if text != string(Block(stripped(ws))) {
		t.Errorf("Text() is not the Block a push sends:\n%s", text)
	}
}

// An absent grid/ssh-gateway key and an empty one differ in the file; the form
// keeps both apart (`grid =` opens the unnarrowed grid).
func TestFormKeepsAbsentApartFromEmpty(t *testing.T) {
	f := sampleForm()
	f.Grid, f.GridSet = "", false
	f.SSHGateway, f.SSHGatewaySet = "", false
	text, err := f.Text()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "grid") || strings.Contains(text, "ssh-gateway") {
		t.Errorf("absent keys were written:\n%s", text)
	}
	f.GridSet, f.SSHGatewaySet = true, true
	text, err = f.Text()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "grid") || !strings.Contains(text, "ssh-gateway") {
		t.Errorf("empty-but-present keys were dropped:\n%s", text)
	}
}

// Each refusal sits beside the form that passes (sampleForm), so a refusal can
// only be the one field changed.
func TestFormRefusals(t *testing.T) {
	if _, err := sampleForm().Text(); err != nil {
		t.Fatalf("control: %v", err)
	}
	cases := []struct {
		name string
		edit func(*Form)
		want string
	}{
		{"bad name", func(f *Form) { f.Name = "has space" }, "whitespace"},
		{"empty name", func(f *Form) { f.Name = "" }, "name is required"},
		{"task id not hex", func(f *Form) { f.Tasks[0].ID = "not-an-id" }, "32 hex"},
		{"task listed twice", func(f *Form) { f.Tasks[1].ID = formTaskA }, "listed twice"},
		{"unknown resume", func(f *Form) { f.Tasks[0].Resume = "always" }, "resume"},
		{"unknown runner", func(f *Form) { f.Tasks[0].Runner = "nearest" }, "runner"},
		{"forward -W", func(f *Form) { f.Tasks[0].Forwards = []string{"-W host:22"} }, "only -L and -R"},
		{"forward not a spec", func(f *Form) { f.Tasks[0].Forwards = []string{"-L nonsense"} }, "forward"},
		{"resume-prompt with a newline", func(f *Form) { f.Tasks[0].ResumePrompt = "a\nb" }, "control character"},
		{"ssh-gateway without a port", func(f *Form) { f.SSHGateway = "localhost" }, "host:port"},
	}
	for _, c := range cases {
		f := sampleForm()
		c.edit(&f)
		_, err := f.Text()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Text() = %v, want an error containing %q", c.name, err, c.want)
		}
	}
}

// Blank forward rows (an "add row" the operator left empty) are dropped, not
// refused; an upper-case task id is the file's lower case.
func TestFormNormalises(t *testing.T) {
	f := sampleForm()
	f.Tasks[0].Forwards = append(f.Tasks[0].Forwards, "  ", "")
	f.Tasks[1].ID = strings.ToUpper(formTaskB)
	ws, err := f.Workspace()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.Tasks[0].Forwards) != 2 || ws.Tasks[1].ID != formTaskB {
		t.Errorf("not normalised: %+v", ws.Tasks)
	}
}

// A stored copy this client could not apply is refused when opened, the way
// `workspace pull` refuses it, rather than shown as an editable form.
func TestFormOfTextRefusesWhatPullRefuses(t *testing.T) {
	good, err := sampleForm().Text()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FormOfText("dev", good); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, text := range map[string]string{
		"wrong name":   strings.ReplaceAll(good, "dev", "other"),
		"server-rev":   strings.Replace(good, "[workspace dev]\n", "[workspace dev]\nserver-rev = 3\n", 1),
		"bad forward":  strings.Replace(good, "-L 3000:127.0.0.1:3000", "-L nonsense", 1),
		"not a config": "hello",
	} {
		if _, err := FormOfText("dev", text); err == nil {
			t.Errorf("%s: FormOfText succeeded", name)
		}
	}
}
