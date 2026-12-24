package cli

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// InfluenceLink is the capabilities one task reaches another through for one
// reason and under one condition.
type InfluenceLink struct {
	Via  authority.Via
	Caps protocol.Capability
	// Condition is in --grant-condition's spelling, "" when unconditioned.
	Condition string
}

// Text is "cancel,resume (parent)", with " if <condition>" when there is one.
func (l InfluenceLink) Text() string {
	s := CapsLabel(l.Caps) + " (" + string(l.Via) + ")"
	if l.Condition != "" {
		s += " if " + l.Condition
	}
	return s
}

// InfluencePeer is one task at the far end.
type InfluencePeer struct {
	ID, Label string
}

// InfluenceGroup is the tasks sharing the same links. A task that has not
// finished is always a group of its own; finished ones with equal links are
// one group, so a parent of many old children stays readable. A group of one is
// drawn as the task itself: more than one peer means all of them finished.
type InfluenceGroup struct {
	Links []InfluenceLink
	Peers []InfluencePeer
}

// LinksText joins the links: one task may reach another for several reasons.
func (g InfluenceGroup) LinksText() string {
	var parts []string
	for _, l := range g.Links {
		parts = append(parts, l.Text())
	}
	return strings.Join(parts, "; ")
}

// InfluenceSide is one direction: the tasks an action crosses to or from, and
// the ones that only see or are only seen, which carry no action.
type InfluenceSide struct {
	Groups  []InfluenceGroup
	SeeOnly []InfluencePeer
}

// Count is the number of tasks in the groups.
func (s InfluenceSide) Count() int {
	n := 0
	for _, g := range s.Groups {
		n += len(g.Peers)
	}
	return n
}

// Influence is `caps reach --around`: one task in the middle, the tasks that
// reach it (By) and the tasks it reaches (On). Every surface draws this value.
//
// It covers what CAPABILITIES carry. What needs none (a message between a
// parent and its child, an operator) is not in it.
type Influence struct {
	TaskID, Label, Granter string
	By, On                 InfluenceSide
	// Untargeted are held bits that name no task (spawn, notify, …).
	Untargeted protocol.Capability
	// Complete is false over a listing that lacks tasks the caller cannot
	// see: By is then only the holders it can.
	Complete bool
}

// PartialNote is what every surface prints when an Influence is not Complete.
const PartialNote = "your listing is partial: a task you cannot see may reach this one too"

func buildInfluence(tasks []protocol.TaskInfo, view []authority.Task, id string, focus protocol.Capability) (by, on InfluenceSide) {
	infos := make(map[string]protocol.TaskInfo, len(tasks))
	for _, t := range tasks {
		infos[hex.EncodeToString(t.Id.Id[:])] = t
	}
	conds := map[string]map[string]string{}
	condOf := func(holder string, bit protocol.Capability) string {
		if conds[holder] == nil {
			t := infos[holder]
			conds[holder] = ConditionsByCap(t.Capabilities, t.Overrides, t.GrantConditions)
		}
		return conds[holder][bit.String()]
	}
	side := func(ins []authority.Influence, holderOf func(authority.Influence) string) InfluenceSide {
		// Newest first; a finished group sits where its newest member does,
		// after every task that has not finished.
		sort.SliceStable(ins, func(i, j int) bool {
			a, b := infos[ins[i].Other], infos[ins[j].Other]
			if fa, fb := protocol.FinishedStatus(a.Status), protocol.FinishedStatus(b.Status); fa != fb {
				return fb
			}
			return a.CreatedAt > b.CreatedAt
		})
		var s InfluenceSide
		groupAt := map[string]int{}
		for _, in := range ins {
			t := infos[in.Other]
			peer := InfluencePeer{ID: in.Other, Label: AuditLabel(t)}
			links := influenceLinks(in, focus, func(bit protocol.Capability) string { return condOf(holderOf(in), bit) })
			if len(links) == 0 {
				if in.Sees && focus == 0 {
					s.SeeOnly = append(s.SeeOnly, peer)
				}
				continue
			}
			g := InfluenceGroup{Links: links, Peers: []InfluencePeer{peer}}
			if protocol.FinishedStatus(t.Status) {
				key := g.LinksText()
				if at, ok := groupAt[key]; ok {
					s.Groups[at].Peers = append(s.Groups[at].Peers, peer)
					continue
				}
				groupAt[key] = len(s.Groups)
			}
			s.Groups = append(s.Groups, g)
		}
		return s
	}
	insBy, insOn := authority.InfluenceOf(view, id)
	by = side(insBy, func(in authority.Influence) string { return in.Other })
	on = side(insOn, func(authority.Influence) string { return id })
	return by, on
}

// influenceLinks folds an Influence's bits into links, strongest bit first,
// leaving out the bits that name no task (ReachBits).
func influenceLinks(in authority.Influence, focus protocol.Capability, cond func(protocol.Capability) string) []InfluenceLink {
	via := map[protocol.Capability]authority.Via{}
	var held protocol.Capability
	for _, b := range in.Bits {
		via[b.Bit] = b.Via
		held |= b.Bit
	}
	var links []InfluenceLink
	for _, bit := range ReachBits(held) {
		v, ok := via[bit]
		if !ok || focus != 0 && bit != focus {
			continue
		}
		c, at := cond(bit), -1
		for i, l := range links {
			if l.Via == v && l.Condition == c {
				at = i
			}
		}
		if at < 0 {
			links = append(links, InfluenceLink{Via: v, Condition: c})
			at = len(links) - 1
		}
		links[at].Caps |= bit
	}
	return links
}

// BuildInfluence reads the picture for id off the caller's listing. focus,
// when non-zero, keeps one capability. complete is BuildReachReport's.
func BuildInfluence(tasks []protocol.TaskInfo, id string, focus protocol.Capability, complete bool) (Influence, error) {
	r, err := BuildReachReport(tasks, id, focus, complete)
	if err != nil {
		return Influence{}, err
	}
	return r.Influence(), nil
}

// Influence is the report's own task seen from both sides.
func (r ReachReport) Influence() Influence {
	out := Influence{TaskID: r.TaskID, Granter: r.Granter, Untargeted: r.Untargeted, Complete: r.WiderComputed}
	for _, t := range r.listing {
		if hex.EncodeToString(t.Id.Id[:]) == r.TaskID {
			out.Label = AuditLabel(t)
		}
	}
	out.By, out.On = buildInfluence(r.listing, AuthorityTasks(r.listing), r.TaskID, r.focus)
	return out
}

// writeInfluence is `caps reach --around`.
func writeInfluence(b *strings.Builder, in Influence) {
	side := func(s InfluenceSide, seeOnly string) {
		for _, g := range s.Groups {
			if len(g.Peers) == 1 {
				fmt.Fprintf(b, "  %s  %s\n", g.Peers[0].Label, g.LinksText())
				continue
			}
			var ids []string
			for _, p := range g.Peers {
				ids = append(ids, p.ID)
			}
			fmt.Fprintf(b, "  %d finished:%s  %s\n", len(ids), idList(ids), g.LinksText())
		}
		if len(s.Groups) == 0 {
			b.WriteString("  (none)\n")
		}
		if len(s.SeeOnly) > 0 {
			var ids []string
			for _, p := range s.SeeOnly {
				ids = append(ids, p.ID)
			}
			fmt.Fprintf(b, "  + %d %s:%s\n", len(ids), seeOnly, idList(ids))
		}
	}
	fmt.Fprintf(b, "acts on this task: %d\n", in.By.Count())
	side(in.By, "only see it")
	if !in.Complete {
		b.WriteString("  (" + PartialNote + ")\n")
	}
	fmt.Fprintf(b, "      ▼\n★ %s  granter=%s\n", in.Label, in.Granter)
	if in.Untargeted != 0 {
		b.WriteString("  also holds (no per-task reach): " + CapsLabel(in.Untargeted) + "\n")
	}
	fmt.Fprintf(b, "      ▼\nthis task acts on: %d\n", in.On.Count())
	side(in.On, "only seen")
}

type influenceJSON struct {
	Task    string              `json:"task"`
	SeeOnly bool                `json:"see_only"`
	Links   []influenceLinkJSON `json:"links"`
}

type influenceLinkJSON struct {
	Caps      string `json:"caps"`
	Via       string `json:"via"`
	Condition string `json:"condition"`
}

// actedOnByJSON is `caps reach --json`'s acted_on_by: one row per task that
// reaches this one, ids full, finished tasks not grouped.
func actedOnByJSON(s InfluenceSide) []influenceJSON {
	out := []influenceJSON{}
	for _, g := range s.Groups {
		links := []influenceLinkJSON{}
		for _, l := range g.Links {
			links = append(links, influenceLinkJSON{Caps: CapsLabel(l.Caps), Via: string(l.Via), Condition: l.Condition})
		}
		for _, p := range g.Peers {
			out = append(out, influenceJSON{Task: p.ID, Links: links})
		}
	}
	for _, p := range s.SeeOnly {
		out = append(out, influenceJSON{Task: p.ID, SeeOnly: true, Links: []influenceLinkJSON{}})
	}
	return out
}
