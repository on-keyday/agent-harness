package cli

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Every field of GrantOpts that is a pointer names exactly one part of the
// GrantBlock, with its value; a field added to the struct and not to block
// fails here.
func TestGrantOptsNameEachPart(t *testing.T) {
	if g := (GrantOpts{}).block(); g.Named() || (GrantOpts{}).named() {
		t.Fatalf("the zero GrantOpts names a part: %+v", g)
	}
	typ := reflect.TypeFor[GrantOpts]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.Pointer {
			continue
		}
		var o GrantOpts
		reflect.ValueOf(&o).Elem().Field(i).Set(reflect.New(f.Type.Elem())) // a named zero
		g := o.block()
		if !o.named() || !presence(t, &g, f.Name) || countNamed(&g) != 1 {
			t.Errorf("GrantOpts.%s: named=%v, %d parts on the wire: %+v", f.Name, o.named(), countNamed(&g), g)
		}
	}
	g := GrantOpts{conditionsStream: 9}.block()
	if id := g.GrantConditionsStreamId(); id == nil || *id != 9 {
		t.Errorf("conditions stream = %v, want 9", id)
	}
}

// The same for RunOpts. Worktree and Inject share the layout part, and Rows /
// Cols are gated by SizeSet.
func TestRunOptsNameEachPart(t *testing.T) {
	if r := (RunOpts{Rows: 3, Cols: 4}).block(); r.Named() || (RunOpts{Rows: 3, Cols: 4}).named() {
		t.Fatalf("a RunOpts that names nothing names a part: %+v", r)
	}
	part := map[string]string{"SizeSet": "Size", "Worktree": "Layout", "Inject": "Layout"}
	typ := reflect.TypeFor[RunOpts]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		var o RunOpts
		v := reflect.ValueOf(&o).Elem().Field(i)
		switch {
		case f.Name == "SizeSet":
			v.SetBool(true)
		case f.Name == "Rows" || f.Name == "Cols":
			continue
		case f.Type.Kind() == reflect.Pointer:
			v.Set(reflect.New(f.Type.Elem()))
		default:
			t.Errorf("RunOpts.%s is neither a pointer nor the size: this test does not know how to name it", f.Name)
			continue
		}
		name := part[f.Name]
		if name == "" {
			name = f.Name
		}
		r := o.block()
		if !o.named() || !presence(t, &r, name) || countNamed(&r) != 1 {
			t.Errorf("RunOpts.%s: named=%v, %d parts on the wire: %+v", f.Name, o.named(), countNamed(&r), r)
		}
	}
	r := RunOpts{Deadline: new(90 * time.Second), Worktree: new(false), SizeSet: true, Rows: 24, Cols: 80}.block()
	if *r.DeadlineMs() != 90000 || !r.Layout().WorktreeSet() || r.Layout().Worktree() || r.Layout().InjectSet() || *r.InitialRows() != 24 || *r.InitialCols() != 80 {
		t.Errorf("values: %+v", r)
	}
}

// presence calls block's <name>Present or <name>Set.
func presence(t *testing.T, block any, name string) bool {
	t.Helper()
	v := reflect.ValueOf(block)
	for _, m := range []string{name + "Present", name + "Set"} {
		if f := v.MethodByName(m); f.IsValid() {
			return f.Call(nil)[0].Bool()
		}
	}
	t.Fatalf("%T has no presence bit for %s", block, name)
	return false
}

// countNamed is how many parts of block are named.
func countNamed(block any) (n int) {
	v := reflect.ValueOf(block)
	for i := range v.NumMethod() {
		m := v.Type().Method(i)
		if strings.HasPrefix(m.Name, "Set") || m.Type.NumIn() != 1 || !(strings.HasSuffix(m.Name, "Present") || strings.HasSuffix(m.Name, "Set")) {
			continue
		}
		if v.Method(i).Call(nil)[0].Bool() {
			n++
		}
	}
	return n
}

// Grant conditions without their scope half are refused before anything is
// sent, on every request that takes them.
func TestGrantConditionsNeedTheScopePart(t *testing.T) {
	o := GrantOpts{GrantConditions: []protocol.GrantCondition{{Caps: protocol.Capability_ForwardLocal}}}
	if _, _, err := o.withConditionsBody(); err == nil || !strings.Contains(err.Error(), "--scope-for") {
		t.Fatalf("err = %v, want it to name --scope-for", err)
	}
}
