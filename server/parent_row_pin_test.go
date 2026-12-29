package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The parent row a confined caller gets for its direct creator (the one
// upward hop of listVisibleToCaller) is pinned here byte for byte, so that
// replacing the clear-list redaction with an explicit projection (authz gate
// spec §5.6, B3) cannot change today's output.

// parentRowClearListReference is redactParentTaskInfo, the clear-list
// redaction, as it stood before parentRow's projection replaced it: the reference the projection's output is compared
// with. It is test-only and must not change.
func parentRowClearListReference(info *protocol.TaskInfo) {
	info.SetRepoPath(nil)
	info.SetWorktreeDir(nil)
	info.SetPrompt(nil)
	info.SetErrorMessage(nil)
	info.SetAgentProfile(nil)
	info.ExtraArgs = protocol.AgentArgs{}
	info.SetSkillsInjected(false)
	info.AssignedTo = protocol.RunnerID{}
	info.SetProgress(nil)
	info.ProgressAt = 0
	info.ProgressAgeMs = 0
	info.SetTitle(nil)
	// The selector a lacks_root wait names is where the parent runs (B3).
	info.SetWaitSelector(protocol.RunnerSelector{})
	// Who moved the creator's own parent link is another task's stored fact:
	// left out, like the progress line. (Added with the reparent bit; the
	// hidden flag stays, as authority_actor_hidden does, and the reserved
	// bits beside it are never carried.)
	info.ParentChangedBy = protocol.TaskID{}
	info.ParentChangedAt = 0
	info.ParentChangedAgeMs = 0
	info.SetReservedParentChanged(0)
	// Where an exec through exec_run runs says how the parent was launched
	// (sandboxed or not): withheld, like its agent profile, and said to be
	// withheld — unknown would claim the runner reported nothing. (Added
	// with the field, exec-place spec P10.)
	info.ExecRunPlace = protocol.ExecRunPlace_Withheld
	// What the creator used is not its child's to know; said to be withheld,
	// for the same reason. (Added with the field, issue 4da8d0ab.)
	info.Usage = protocol.TaskUsageInfo{Status: protocol.TaskUsageStatus_Withheld}
}

// populatedParentRow is a TaskInfo with every field and every bit set,
// reserved bits and the optional schedule id included, and no value that
// depends on the clock: the redaction under test sees everything a row can
// carry.
func populatedParentRow(t *testing.T) protocol.TaskInfo {
	t.Helper()
	info := toTaskInfo(populatedTaskEntry(time.Unix(1_800_000_000, 0)), nil)
	// Server-computed ages are relative to the wall clock; fixed here.
	info.ProgressAgeMs = 1001
	info.LifecycleAgeMs = 1002
	info.AuthorityAgeMs = 1003
	info.ParentChangedAgeMs = 1006
	info.DeadlineRemainingMs = 1004
	// What handleList fills after toTaskInfo: schedule binding, descendant
	// count, wait reason and the live-session reads.
	info.SetSchedulePresent(true)
	info.SetScheduleId(protocol.ScheduleID{Id: [16]byte{0x5c, 1}})
	info.SetIssuePresent(true)
	info.SetIssueId(protocol.IssueID{Id: [16]byte{0x15, 2}})
	info.Descendants = 7
	info.WaitReason = protocol.WaitReason_LacksRoot
	waitSel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_ByHostname}
	waitSel.SetHostname(protocol.Hostname{NameLen: uint8(len("parent-host")), Name: []byte("parent-host")})
	info.SetWaitSelector(waitSel)
	info.LastOutputAt = 1_800_000_000_000_000_000
	info.OutputIdleMs = 1005
	info.Viewers = 2
	info.Cowriters = 3
	info.ExecCount = 4
	info.SetTitle([]byte("window title"))
	info.ProgramState = protocol.ProgramState_Blocked
	info.ProgramKind = protocol.ProgramKind_Permission
	info.SetProgramMsg([]byte("program says"))
	// Every bit of both flag bytes, reserved bits included: is_attached,
	// skills_injected and no_pty come from the entry.
	info.SetLiveTerminal(true)
	info.SetAuthorityActorHidden(true)
	info.SetCancelledByHidden(true)
	info.SetRecording(true)
	info.SetReservedOneshot(true)
	info.SetReserved(0x3f)
	info.SetParentChangedByHidden(true)
	info.SetReservedParentChanged(0x7f)
	info.SetReservedUser(0x7f)

	assertNoZeroFields(t, info, map[string]string{})
	for name, on := range map[string]bool{
		"is_attached": info.IsAttached(), "skills_injected": info.SkillsInjected(),
		"live_terminal": info.LiveTerminal(), "authority_actor_hidden": info.AuthorityActorHidden(),
		"cancelled_by_hidden": info.CancelledByHidden(), "recording": info.Recording(),
		"reserved_oneshot": info.ReservedOneshot(), "no_pty": info.NoPty(),
		"schedule_present": info.SchedulePresent(), "issue_present": info.IssuePresent(), "reserved=0x3f": info.Reserved() == 0x3f,
	} {
		if !on {
			t.Fatalf("fixture leaves %s unset", name)
		}
	}
	return info
}

func encodeTaskInfo(t *testing.T, info protocol.TaskInfo) []byte {
	t.Helper()
	b, err := info.EncodeCopy(nil)
	if err != nil {
		t.Fatalf("encode TaskInfo: %v", err)
	}
	return b
}

// parentRowPinSHA256 is the sha256 of the encoded reference parent row of
// populatedParentRow. It changes only when the fixture or the TaskInfo
// encoding changes, never when the redaction is reimplemented.
const parentRowPinSHA256 = "ae32efed7e51c7fdcc340073d664d4db4605cba5fd8d5f0867d1f0d39e792566"

// TestParentRowMatchesClearListReference: the parent row the list handler
// emits is the reference's, byte for byte, on a row with everything set.
func TestParentRowMatchesClearListReference(t *testing.T) {
	want := populatedParentRow(t)
	parentRowClearListReference(&want)
	wantBytes := encodeTaskInfo(t, want)
	if sum := sha256.Sum256(wantBytes); hex.EncodeToString(sum[:]) != parentRowPinSHA256 {
		t.Errorf("reference parent row sha256 = %x, pinned %s: the fixture, the TaskInfo encoding or the reference changed",
			sum, parentRowPinSHA256)
	}

	got := populatedParentRow(t)
	got = parentRow(got)
	if gotBytes := encodeTaskInfo(t, got); string(gotBytes) != string(wantBytes) {
		t.Errorf("parent row differs from the clear-list reference:\n%s", taskInfoFieldDiff(got, want))
	}
}

// pointee is what an interface or pointer field holds, so a generated
// variant prints its value rather than its address.
func pointee(v reflect.Value) reflect.Value {
	for (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) && !v.IsNil() {
		v = v.Elem()
	}
	return v
}

// taskInfoFieldDiff names the TaskInfo struct fields that differ. Unexported
// generated fields (bit bytes, variants) cannot be Interface()d and are
// compared printed, through pointee.
func taskInfoFieldDiff(got, want protocol.TaskInfo) string {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	out := ""
	for i := 0; i < gv.NumField(); i++ {
		f := gv.Type().Field(i)
		g, w := fmt.Sprintf("%+v", pointee(gv.Field(i))), fmt.Sprintf("%+v", pointee(wv.Field(i)))
		same := g == w
		if f.IsExported() {
			same = reflect.DeepEqual(gv.Field(i).Interface(), wv.Field(i).Interface())
		}
		if !same {
			out += fmt.Sprintf("  %s: got %s, want %s\n", f.Name, g, w)
		}
	}
	return out
}

// parentRowLeftOut is every TaskInfo field the parent row leaves out (B3:
// where the parent runs and what it was told). A field added to TaskInfo
// later is left out too, until parentRow names it; this test then names it,
// so the choice is made here rather than by default.
var parentRowLeftOut = map[string]bool{
	"RepoPathLen": true, "RepoPath": true, "WorktreeDirLen": true, "WorktreeDir": true,
	"PromptLen": true, "Prompt": true, "ErrorLen": true, "ErrorMessage": true,
	"AgentProfileLen": true, "AgentProfile": true, "ExtraArgs": true, "AssignedTo": true,
	"ProgressLen": true, "Progress": true, "ProgressAt": true, "ProgressAgeMs": true,
	"TitleLen": true, "Title": true,
	"ParentChangedAt": true, "ParentChangedAgeMs": true, "ParentChangedBy": true,
}

func TestParentRowLeavesOutExactlyTheListedFields(t *testing.T) {
	row := parentRow(populatedParentRow(t))
	rv := reflect.ValueOf(row)
	for i := 0; i < rv.NumField(); i++ {
		name := rv.Type().Field(i).Name
		switch zero := rv.Field(i).IsZero(); {
		case zero && !parentRowLeftOut[name]:
			t.Errorf("TaskInfo.%s is absent from the parent row: a field parentRow does not name is left out (B3). "+
				"Name it in parentRow if a confined caller may see it of its creator, or list it in parentRowLeftOut", name)
		case !zero && parentRowLeftOut[name]:
			t.Errorf("TaskInfo.%s is listed as left out but the parent row carries it", name)
		}
	}
	// The bit packed beside the kept ones.
	if row.SkillsInjected() {
		t.Error("the parent row carries skills_injected")
	}
}

// parentRow starts from the zero TaskInfo and reads full only field by
// field: a wholesale copy (row = full, a reflect copy, an encode/decode round
// trip) would carry every future field by default.
func TestParentRowIsBuiltFieldByField(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "task_handler.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "parentRow" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("parentRow not found in task_handler.go")
	}
	for _, problem := range wholesaleCopies(fn) {
		t.Errorf("parentRow: %s", problem)
	}
}

// wholesaleCopies reports each use of parentRow's parameter other than a
// single field or accessor read, and any encoding or reflection.
func wholesaleCopies(fn *ast.FuncDecl) []string {
	param := fn.Type.Params.List[0].Names[0].Name
	selected := map[*ast.Ident]bool{}
	var problems []string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if id, ok := n.X.(*ast.Ident); ok {
				if id.Name == param {
					selected[id] = true
					switch n.Sel.Name {
					case "Write", "EncodeSlice", "Append", "EncodeCopy", "MustAppend", "Encode":
						problems = append(problems, "encodes "+param)
					}
				}
				if id.Name == "reflect" || id.Name == "unsafe" {
					problems = append(problems, "uses "+id.Name)
				}
			}
		case *ast.Ident:
			if n.Name == param && !selected[n] {
				problems = append(problems, "uses "+param+" whole")
			}
		}
		return true
	})
	return problems
}

// The scan catches a wholesale copy (negative control on a synthetic body).
func TestWholesaleCopyScanCatchesACopy(t *testing.T) {
	for _, src := range []string{
		"package p\nfunc parentRow(full T) T { row := full; return row }",
		"package p\nfunc parentRow(full T) T { var row T; b, _ := full.EncodeCopy(nil); row.Read(b); return row }",
		"package p\nfunc parentRow(full T) T { var row T; reflect.ValueOf(&row).Elem().Set(reflect.ValueOf(full)); return row }",
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(wholesaleCopies(f.Decls[0].(*ast.FuncDecl))) == 0 {
			t.Errorf("not caught: %s", src)
		}
	}
}
