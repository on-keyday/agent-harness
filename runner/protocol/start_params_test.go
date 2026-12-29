package protocol

import (
	"bytes"
	"reflect"
	"testing"
)

// putConditions names the non-zero conditions of c on r.
func putConditions(r *RunOptions, c BackgroundConditions) {
	for _, f := range []struct {
		ms  uint64
		put func(uint64)
	}{{c.DeadlineMs, r.PutDeadlineMs}, {c.QuietMs, r.PutQuietMs}, {c.BlockedMs, r.PutBlockedMs}, {c.QueueTimeoutMs, r.PutQueueTimeoutMs}} {
		if f.ms != 0 {
			f.put(f.ms)
		}
	}
	if c.TurnEnd != TurnEndSignal_Unset {
		r.PutTurnEnd(c.TurnEnd)
	}
}

type grantPart struct {
	put, zero func(*GrantBlock)
	named     func(*GrantBlock) bool
}

func grantBlockParts() map[string]grantPart {
	scope := TaskScope{Base: ScopeBase_None}
	scope.SetIds([]TaskID{{Id: [16]byte{7}}})
	ov := []ScopeOverride{{Caps: Capability_Cancel, Base: ScopeBase_Global}}
	return map[string]grantPart{
		"caps": {func(g *GrantBlock) { g.PutCaps(Capability_Spawn) }, func(g *GrantBlock) { g.PutCaps(0) },
			(*GrantBlock).CapsPresent},
		"scope": {func(g *GrantBlock) { g.PutScope(scope, ov) }, func(g *GrantBlock) { g.PutScope(TaskScope{}, nil) },
			(*GrantBlock).ScopePresent},
		"delegate caps": {func(g *GrantBlock) { g.PutDelegateCaps(Capability_FileRead) }, func(g *GrantBlock) { g.PutDelegateCaps(0) },
			(*GrantBlock).DelegateCapsPresent},
		"delegate scope": {func(g *GrantBlock) { g.PutDelegateScope(scope) }, func(g *GrantBlock) { g.PutDelegateScope(TaskScope{}) },
			(*GrantBlock).DelegateScopePresent},
		"spawn depth": {func(g *GrantBlock) { g.PutSpawnDepth(limitN(2)) }, func(g *GrantBlock) { g.PutSpawnDepth(SpawnLimit{}) },
			(*GrantBlock).SpawnDepthPresent},
		"max descendants": {func(g *GrantBlock) { g.PutMaxDescendants(limitN(0)) }, func(g *GrantBlock) { g.PutMaxDescendants(SpawnLimit{}) },
			(*GrantBlock).MaxDescendantsPresent},
		// Id 0 is no stream: it has no named zero.
		"conditions stream": {func(g *GrantBlock) { g.PutConditionsStream(77) }, nil,
			(*GrantBlock).ConditionsStreamPresent},
	}
}

// Each part alone, as a value and as a named zero, and all together: the part
// arrives with its value, and no other part reads as named.
func TestGrantBlockRoundTrip(t *testing.T) {
	parts := grantBlockParts()
	trip := func(t *testing.T, in GrantBlock) GrantBlock {
		var out GrantBlock
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil {
			t.Fatal(err)
		}
		return out
	}
	var all GrantBlock
	for name, p := range parts {
		p.put(&all)
		for how, put := range map[string]func(*GrantBlock){"value": p.put, "named zero": p.zero} {
			if put == nil {
				continue
			}
			var in GrantBlock
			put(&in)
			out := trip(t, in)
			if !out.Named() || !bytes.Equal(out.MustAppend(nil), in.MustAppend(nil)) {
				t.Errorf("%s (%s): got %+v", name, how, out)
			}
			for other, q := range parts {
				if q.named(&out) != (other == name) {
					t.Errorf("%s (%s): %s named = %v", name, how, other, q.named(&out))
				}
			}
		}
	}
	out := trip(t, all)
	for name, p := range parts {
		if !p.named(&out) {
			t.Errorf("all together: %s is not named", name)
		}
	}
	if !bytes.Equal(out.MustAppend(nil), all.MustAppend(nil)) {
		t.Errorf("all together: %+v, want %+v", out, all)
	}
	none := trip(t, GrantBlock{})
	if none.Named() || len(none.MustAppend(nil)) != 1 {
		t.Errorf("an empty block: named=%v, %d bytes, want one flag byte", none.Named(), len(none.MustAppend(nil)))
	}
}

type runPart struct {
	put, zero func(*RunOptions)
	named     func(*RunOptions) bool
	value     func(*RunOptions) any
	condition bool
}

func runOptionsParts() map[string]runPart {
	layout := func(on bool) OpenLayout {
		var l OpenLayout
		l.SetWorktreeSet(true)
		l.SetWorktree(on)
		return l
	}
	ms := func(put func(*RunOptions, uint64), named func(*RunOptions) bool, get func(*RunOptions) *uint64) runPart {
		return runPart{func(r *RunOptions) { put(r, 5000) }, func(r *RunOptions) { put(r, 0) }, named, func(r *RunOptions) any { return get(r) }, true}
	}
	return map[string]runPart{
		"kind": {func(r *RunOptions) { r.PutKind(TaskKind_Stream) }, func(r *RunOptions) { r.PutKind(0) },
			(*RunOptions).KindPresent, func(r *RunOptions) any { return r.Kind() }, false},
		"size": {func(r *RunOptions) { r.PutSize(24, 80) }, func(r *RunOptions) { r.PutSize(0, 0) },
			(*RunOptions).SizePresent, func(r *RunOptions) any { return []any{r.InitialRows(), r.InitialCols()} }, false},
		"record": {func(r *RunOptions) { r.PutRecord(true) }, func(r *RunOptions) { r.PutRecord(false) },
			(*RunOptions).RecordSet, func(r *RunOptions) any { return r.Record() }, false},
		"pty": {func(r *RunOptions) { r.PutPty(true) }, func(r *RunOptions) { r.PutPty(false) },
			(*RunOptions).PtySet, func(r *RunOptions) any { return r.Pty() }, false},
		"layout": {func(r *RunOptions) { r.PutLayout(layout(true)) }, func(r *RunOptions) { r.PutLayout(layout(false)) },
			(*RunOptions).LayoutPresent, func(r *RunOptions) any { return r.Layout() }, false},
		"deadline": ms((*RunOptions).PutDeadlineMs, (*RunOptions).DeadlinePresent, (*RunOptions).DeadlineMs),
		"quiet":    ms((*RunOptions).PutQuietMs, (*RunOptions).QuietPresent, (*RunOptions).QuietMs),
		"blocked":  ms((*RunOptions).PutBlockedMs, (*RunOptions).BlockedPresent, (*RunOptions).BlockedMs),
		"queue":    ms((*RunOptions).PutQueueTimeoutMs, (*RunOptions).QueueTimeoutPresent, (*RunOptions).QueueTimeoutMs),
		"turn end": {func(r *RunOptions) { r.PutTurnEnd(TurnEndSignal_Quiet) }, func(r *RunOptions) { r.PutTurnEnd(TurnEndSignal_Unset) },
			(*RunOptions).TurnEndPresent, func(r *RunOptions) any { return r.TurnEnd() }, true},
	}
}

func TestRunOptionsRoundTrip(t *testing.T) {
	parts := runOptionsParts()
	trip := func(t *testing.T, in RunOptions) RunOptions {
		var out RunOptions
		if err := out.DecodeExact(in.MustAppend(nil)); err != nil {
			t.Fatal(err)
		}
		return out
	}
	var all RunOptions
	for name, p := range parts {
		p.put(&all)
		for how, put := range map[string]func(*RunOptions){"value": p.put, "named zero": p.zero} {
			var in RunOptions
			put(&in)
			out := trip(t, in)
			if !out.Named() || out.ConditionsNamed() != p.condition || !reflect.DeepEqual(p.value(&out), p.value(&in)) {
				t.Errorf("%s (%s): got %+v", name, how, out)
			}
			for other, q := range parts {
				if q.named(&out) != (other == name) {
					t.Errorf("%s (%s): %s named = %v", name, how, other, q.named(&out))
				}
			}
		}
	}
	out := trip(t, all)
	for name, p := range parts {
		if !p.named(&out) || !reflect.DeepEqual(p.value(&out), p.value(&all)) {
			t.Errorf("all together: %s = %+v, want %+v", name, p.value(&out), p.value(&all))
		}
	}
	if none := trip(t, RunOptions{}); none.Named() || none.ConditionsNamed() {
		t.Errorf("an empty block reads as named: %+v", none)
	}
}
