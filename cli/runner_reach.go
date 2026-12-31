package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/on-keyday/agent-harness/directpath"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Which routes reach a runner
// (docs/superpowers/specs/2026-12-31-direct-route-nat-traversal-design.md §4):
// what a listing knows without trying, and `runner reach`, which tries.

const (
	routeOK       = "ok"
	routeRefused  = "refused"   // by its file_and_forward_routes
	routeOldBuild = "old-build" // its build does not know the route
	routeUntried  = "untried"
	routeBrowser  = "not-from-a-browser"
)

// routeWord is one route of a runner: a word, and why in a sentence ("" with ok).
type routeWord struct{ word, why string }

// runnerRoutes is what a row says without trying; browser is for a reader that
// has no udp.
func runnerRoutes(r protocol.RunnerInfo, browser bool) (splice, forwarded, direct routeWord) {
	p, known := r.DataRoutes()
	splice, forwarded, direct = routeWord{word: routeOK}, routeWord{word: routeOK}, routeWord{word: routeUntried, why: "nobody tried since the server started"}
	if p.RefuseSplice {
		splice = routeWord{routeRefused, "its file_and_forward_routes is " + p.String()}
	}
	if !known {
		forwarded = routeWord{routeOldBuild, "its build takes it for files only, not for port forwards"}
	}
	switch d := r.Direct; {
	case browser:
		direct = routeWord{routeBrowser, "a browser has no udp"}
	case p.RefuseDirect:
		direct = routeWord{routeRefused, "its file_and_forward_routes is " + p.String()}
	case !d.HasSocket() && d.Relayed():
		direct = routeWord{routeOldBuild, "its build cannot be reached directly behind another runner; update it"}
	case !d.HasSocket():
		direct = routeWord{routeOldBuild, "its build does not look for a path: a transfer gets through only where the server sees both ends over udp at addresses they can use; update it"}
	}
	return splice, forwarded, direct
}

// lastDirect is the last outcome of the direct route as a listing prints it,
// "ok(9ms, 3m ago)"; "" for none.
func lastDirect(r protocol.RunnerInfo) string {
	o := r.Direct.Outcome()
	if !r.Direct.OutcomePresent() || o == nil {
		return ""
	}
	age := AgeStr(uint64(lastDirectAge(r).Milliseconds()))
	from := ""
	if !r.Direct.SameHost() {
		from = ", from another host"
		if h := r.Direct.FromHost(); h != nil && len(*h) > 0 {
			from = ", from " + string(*h)
		}
	}
	if w, open := strings.CutSuffix(o.Word(), ")"); open {
		return w + ", " + age + from + ")"
	}
	return o.Word() + "(" + age + from + ")"
}

func lastDirectAge(r protocol.RunnerInfo) time.Duration {
	if ms := r.Direct.OutcomeAgeMs(); ms != nil {
		return time.Duration(*ms) * time.Millisecond
	}
	return 0
}

// RunnerRoutesStr is a row's routes= value. The last outcome stands in for
// `untried` only: a setting that refuses direct now is newer than it.
func RunnerRoutesStr(r protocol.RunnerInfo) string {
	return routesStr(r, runtime.GOOS == "js")
}

func routesStr(r protocol.RunnerInfo, browser bool) string {
	s, f, d := runnerRoutes(r, browser)
	if last := lastDirect(r); last != "" && d.word == routeUntried {
		d.word = last
	}
	return "splice=" + s.word + ",forwarded=" + f.word + ",direct=" + d.word
}

// RunnerRoutesLines is the same for a detail view, one line per route with the
// reason, and what another reader got where this one cannot try.
func RunnerRoutesLines(r protocol.RunnerInfo) []string {
	return routesLines(r, runtime.GOOS == "js")
}

func routesLines(r protocol.RunnerInfo, browser bool) []string {
	s, f, d := runnerRoutes(r, browser)
	line := func(name string, w routeWord) string {
		if w.why == "" {
			return name + ": " + w.word
		}
		return name + ": " + w.word + " — " + w.why
	}
	out := []string{line("splice", s), line("forwarded", f)}
	last := lastDirect(r)
	switch {
	case last == "":
		out = append(out, line("direct", d))
	case d.word == routeUntried:
		out = append(out, "direct: "+last+lastDirectHow(r))
	default:
		out = append(out, line("direct", d), "direct, last tried: "+last+lastDirectHow(r))
	}
	if o := RunnerObserver(r); o != "" {
		out = append(out, "observer: "+o+" — it tells others the address it sees them at")
	}
	return out
}

func lastDirectHow(r protocol.RunnerInfo) string {
	o := r.Direct.Outcome()
	switch {
	case o == nil:
		return ""
	case o.Result == protocol.DirectResult_Ok:
		return " — " + kindMeaning(o.Kind)
	case o.Result == protocol.DirectResult_NoPath:
		return fmt.Sprintf(" — no path: %d addresses of the client x %d of the runner", o.Ours, o.Theirs)
	}
	return " — a path answered, and the connection on it did not come up"
}

// RunnerObserver is the address the runner offers itself at as an observer.
func RunnerObserver(r protocol.RunnerInfo) string { return string(r.Direct.Observer) }

func kindMeaning(k protocol.CandidateKind) string {
	switch k {
	case protocol.CandidateKind_Local:
		return "local (the runner's own address, no NAT in front of it)"
	case protocol.CandidateKind_Observed:
		return "observed (the runner's address as seen from outside)"
	case protocol.CandidateKind_Learned:
		return "learned (from the runner's own packets)"
	}
	return k.String()
}

type runnerRoutesJSON struct {
	Splice    string           `json:"splice"`
	Forwarded string           `json:"forwarded"`
	Direct    string           `json:"direct"`
	Last      *directTriedJSON `json:"direct_last"`
	Observer  string           `json:"observer"`
}

// directTriedJSON is the last outcome: from this host, or the newest from
// another.
type directTriedJSON struct {
	Result   string   `json:"result"`
	Kind     string   `json:"kind,omitempty"`
	RTTMs    *float64 `json:"rtt_ms"`
	AgeMs    int64    `json:"age_ms"`
	SameHost bool     `json:"same_host"`
	FromHost string   `json:"from_host,omitempty"`
	Ours     uint8    `json:"client_addresses"`
	Theirs   uint8    `json:"runner_addresses"`
}

func routesJSON(r protocol.RunnerInfo) runnerRoutesJSON {
	s, f, d := runnerRoutes(r, runtime.GOOS == "js")
	if o := r.Direct.Outcome(); r.Direct.OutcomePresent() && o != nil && d.word == routeUntried {
		d.word, _, _ = strings.Cut(o.Word(), "(")
	}
	j := runnerRoutesJSON{Splice: s.word, Forwarded: f.word, Direct: d.word, Observer: RunnerObserver(r)}
	if o := r.Direct.Outcome(); r.Direct.OutcomePresent() && o != nil {
		j.Last = &directTriedJSON{Result: o.Result.String(), AgeMs: lastDirectAge(r).Milliseconds(), SameHost: r.Direct.SameHost(), Ours: o.Ours, Theirs: o.Theirs}
		if h := r.Direct.FromHost(); h != nil {
			j.Last.FromHost = string(*h)
		}
		if o.Result == protocol.DirectResult_Ok {
			j.Last.Kind, j.Last.RTTMs = o.Kind.String(), msOf(o.RTT())
		}
	}
	return j
}

func msOf(d time.Duration) *float64 {
	v := float64(d.Microseconds()) / 1000
	return &v
}

// reachAtOnce bounds the attempts of one `runner reach` in flight; the server
// remembers at most 64 of one connection.
const reachAtOnce = 16

// RunnerReach is what trying the routes to one runner gave.
type RunnerReach struct {
	ID   protocol.RunnerID
	Name string // its host name; "" when the listing does not show it
	// Splice, Forwarded and Direct are ok, refused (by its setting), old-build,
	// none (nothing answered), failed (not tried to the end; Note says why),
	// offline or not-found.
	Splice, Forwarded, Direct string
	ForwardedRTT              time.Duration // 0 = not measured
	Path                      directpath.Path
	Note                      string
	Ours, Theirs              protocol.PathEnd
	Pairs                     []directpath.Pair
}

// ReachRunnersWith tries the direct route to each runner names names, or to every
// one in reach, and carries nothing. A name is 8-32 hex of its identity, or the
// label of its key.
func (c *Client) ReachRunnersWith(ctx context.Context, names []string) ([]RunnerReach, error) {
	if runtime.GOOS == "js" {
		return nil, errors.New("runner reach: a browser has no udp and cannot check a path; run it with harness-cli or the TUI")
	}
	snap, err := c.SnapshotFinished(ctx, 0)
	if err != nil {
		return nil, fmt.Errorf("runner reach: %w", err)
	}
	rows, err := reachTargets(snap.Runners, names)
	if err != nil {
		switch {
		case snap.RunnersWithheld():
			err = fmt.Errorf("%w; the runners are %s, so name one by its whole id", err, RunnersWithheldNote)
		case snap.RunnersLimited():
			err = fmt.Errorf("%w; only the runners your runner_view names are looked through, so name another by its whole id", err)
		}
		return nil, fmt.Errorf("runner reach: %w", err)
	}
	if len(rows) == 0 && snap.RunnersWithheld() {
		return nil, errors.New("runner reach: the runners are " + RunnersWithheldNote + "; name one by its whole id")
	}
	errs := make([]error, len(rows))
	places := make(chan struct{}, reachAtOnce)
	var wg sync.WaitGroup
	for i := range rows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			places <- struct{}{}
			defer func() { <-places }()
			errs[i] = c.reachOne(ctx, &rows[i])
		}()
	}
	wg.Wait()
	failed := 0
	for i, e := range errs {
		if e != nil {
			failed++
			rows[i].Splice, rows[i].Forwarded, rows[i].Direct, rows[i].Note = "failed", "failed", "failed", e.Error()
		}
	}
	if failed > 0 && failed == len(rows) {
		return nil, fmt.Errorf("runner reach: %w", errs[0])
	}
	return rows, nil
}

func reachTargets(runners []protocol.RunnerInfo, names []string) ([]RunnerReach, error) {
	row := func(r protocol.RunnerInfo) RunnerReach {
		// The attempt does not say this of an old build; the listing does.
		_, f, _ := runnerRoutes(r, false)
		return RunnerReach{ID: r.Id, Name: string(r.Hostname), Forwarded: f.word}
	}
	var out []RunnerReach
	if len(names) == 0 {
		for _, r := range runners {
			out = append(out, row(r))
		}
		return out, nil
	}
	seen := map[protocol.RunnerID]bool{}
	for _, name := range names {
		var hit []RunnerReach
		p := strings.ToLower(name)
		for _, r := range runners {
			if len(p) >= 8 && strings.HasPrefix(r.Id.Hex(), p) || name != "" && string(r.KeyLabel) == name {
				hit = append(hit, row(r))
			}
		}
		if b, err := hex.DecodeString(p); len(hit) == 0 && err == nil && len(b) == 16 {
			// Its row may be withheld from this caller; the server decides.
			var id protocol.RunnerID
			copy(id.Id[:], b)
			hit = append(hit, RunnerReach{ID: id})
		}
		switch len(hit) {
		case 0:
			return nil, fmt.Errorf("no connected runner %q (8-32 hex of its identity, or its key's label)", name)
		case 1:
		default:
			return nil, fmt.Errorf("%q names %d runners; give more hex digits of one's identity", name, len(hit))
		}
		if !seen[hit[0].ID] {
			seen[hit[0].ID] = true
			out = append(out, hit[0])
		}
	}
	return out, nil
}

func (c *Client) reachOne(ctx context.Context, r *RunnerReach) error {
	a, p, here, err := c.prepareDirect(ctx, protocol.PrepareDirectRequest{RunnerId: r.ID})
	if err != nil {
		return err
	}
	if p.Status == protocol.PrepareDirectStatus_NotFound {
		r.Splice, r.Forwarded, r.Direct = "not-found", "not-found", "not-found"
		r.Note = "no such runner, or no task there that you may transfer files or forward ports with"
		return nil
	}
	if p.Status == protocol.PrepareDirectStatus_RunnerOffline {
		r.Splice, r.Forwarded, r.Direct = "offline", "offline", "offline"
		return nil
	}
	r.Splice = routeOK
	if r.Forwarded == "" { // not in the listing
		r.Forwarded = routeOK
	}
	if there := time.Duration(p.RunnerRttUs) * time.Microsecond; there > 0 {
		r.ForwardedRTT = here + there
	}
	var notes []string
	if p.RefuseSplice() {
		r.Splice = routeRefused
		notes = append(notes, "its file_and_forward_routes refuses splice")
	}
	switch p.Status {
	case protocol.PrepareDirectStatus_Setting:
		r.Direct = routeRefused
		notes = append(notes, "its file_and_forward_routes refuses direct")
	case protocol.PrepareDirectStatus_TooManyAttempts:
		r.Direct = "failed"
		notes = append(notes, "too many attempts of this connection within a minute; try again later")
	case protocol.PrepareDirectStatus_Build:
		r.Direct = routeOldBuild
		notes = append(notes, "its build does not look for a path; update it")
	default:
		notes = append(notes, c.reachDirect(ctx, a, r))
	}
	r.Note = strings.Join(notes, "; ")
	return nil
}

// reachDirect checks the paths of an attempt and returns what to say of it.
func (c *Client) reachDirect(ctx context.Context, a *directAttempt, r *RunnerReach) (note string) {
	var outErr error
	defer func() { a.finish(outErr, 0) }()
	r.Ours = a.ours
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerReach}}
	req.SetRunnerReach(protocol.RunnerReachRequest{Offer: a.offer()})
	rctx, cancel := context.WithDeadline(ctx, a.start.Add(directAttemptMax))
	defer cancel()
	resp, err := c.RoundTripTaskControl(rctx, req)
	if err != nil {
		outErr, r.Direct = err, "failed"
		return "the runner did not answer: " + err.Error()
	}
	got := resp.RunnerReach()
	switch {
	case got == nil:
		r.Direct = "failed"
		return fmt.Sprintf("unexpected response kind %v", resp.Kind)
	case got.Status == protocol.RunnerReachStatus_Refused:
		r.Direct = routeRefused
		return string(got.Detail)
	case got.Status == protocol.RunnerReachStatus_Failed:
		r.Direct = "failed"
		return string(got.Detail)
	case got.Status == protocol.RunnerReachStatus_RunnerOffline:
		r.Direct = "offline"
		return "the runner did not answer in time"
	case got.Status != protocol.RunnerReachStatus_Ok:
		r.Direct = "failed"
		return "the server no longer knew the attempt; try again"
	}
	outErr = a.find(ctx, &got.Direct)
	r.Theirs, r.Pairs = a.theirs, a.checks.Pairs()
	if ctx.Err() != nil && !a.found {
		r.Direct = "failed"
		return "given up before the checks were over"
	}
	if !a.found {
		r.Direct = "none"
		return directpath.Explain(a.ours, a.theirs)
	}
	r.Direct, r.Path = routeOK, a.path
	return kindMeaning(a.path.Kind) + directpath.Ports(a.ours, a.theirs)
}

// WriteRunnerReach prints one line per runner.
func WriteRunnerReach(w io.Writer, rows []RunnerReach) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "(no runners)")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUNNER\tID\tsplice\tforwarded\tdirect\t")
	for _, r := range rows {
		name, fwd, dir := r.Name, r.Forwarded, r.Direct
		if name == "" {
			name = "?"
		}
		if r.ForwardedRTT > 0 {
			fwd += " " + protocol.PathRTT(r.ForwardedRTT)
		}
		if r.Direct == routeOK {
			dir += " " + protocol.PathRTT(r.Path.RTT)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", name, r.ID.Hex()[:8], r.Splice, fwd, dir, r.Note)
	}
	tw.Flush() //nolint:errcheck // w's error, if any, is the caller's
}

// WriteReachAddresses prints which addresses an attempt had to go on: this
// end's, and the runner's with what a check to each gave. Nothing for a row
// whose addresses were not exchanged.
func WriteReachAddresses(w io.Writer, r RunnerReach) {
	if r.Pairs == nil {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range r.Ours.Usable() {
		fmt.Fprintf(tw, "this end\t%s\t%s\n", c.AddrPort(), c.Kind)
	}
	for _, p := range r.Pairs {
		answer := "no answer"
		if p.Answered {
			answer = "answered in " + protocol.PathRTT(p.RTT)
		}
		fmt.Fprintf(tw, "runner\t%s\t%s\t%s\n", p.Addr, p.Kind, answer)
	}
	tw.Flush() //nolint:errcheck // w's error, if any, is the caller's
}

type reachAddrJSON struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

type reachPairJSON struct {
	reachAddrJSON
	RTTMs *float64 `json:"rtt_ms"` // null: no check to it was answered
}

type reachEndJSON struct {
	ObserversAsked    uint8           `json:"observers_asked"`
	ObserversAnswered uint8           `json:"observers_answered"`
	Ports             string          `json:"ports"`
	Addresses         []reachAddrJSON `json:"addresses"`
}

type runnerReachJSON struct {
	ID        string `json:"id"`
	Host      string `json:"hostname"`
	Splice    string `json:"splice"`
	Forwarded string `json:"forwarded"`
	Direct    string `json:"direct"`
	Note      string `json:"note"`
	// ForwardedRTTMs is null where it was not measured, DirectRTTMs without a path.
	ForwardedRTTMs *float64 `json:"forwarded_rtt_ms"`
	DirectRTTMs    *float64 `json:"direct_rtt_ms"`
	DirectKind     string   `json:"direct_kind,omitempty"`
	// The two ends' addresses, null when they were not exchanged; and every
	// address of the runner that was tried from this end's one socket.
	Client *reachEndJSON   `json:"client"`
	Runner *reachEndJSON   `json:"runner"`
	Pairs  []reachPairJSON `json:"pairs"`
}

func reachEnd(e protocol.PathEnd) *reachEndJSON {
	j := &reachEndJSON{ObserversAsked: e.ObserversAsked, ObserversAnswered: e.ObserversAnswered, Ports: e.Ports.String(), Addresses: []reachAddrJSON{}}
	for _, c := range e.Usable() {
		j.Addresses = append(j.Addresses, reachAddrJSON{c.AddrPort().String(), c.Kind.String()})
	}
	return j
}

// WriteRunnerReachJSON prints one JSON object per runner.
func WriteRunnerReachJSON(w io.Writer, rows []RunnerReach) error {
	enc := json.NewEncoder(w)
	for _, r := range rows {
		j := runnerReachJSON{ID: r.ID.Hex(), Host: r.Name, Splice: r.Splice, Forwarded: r.Forwarded, Direct: r.Direct, Note: r.Note, Pairs: []reachPairJSON{}}
		if r.ForwardedRTT > 0 {
			j.ForwardedRTTMs = msOf(r.ForwardedRTT)
		}
		if r.Direct == routeOK {
			j.DirectRTTMs, j.DirectKind = msOf(r.Path.RTT), r.Path.Kind.String()
		}
		if r.Pairs != nil {
			j.Client, j.Runner = reachEnd(r.Ours), reachEnd(r.Theirs)
		}
		for _, p := range r.Pairs {
			pj := reachPairJSON{reachAddrJSON: reachAddrJSON{p.Addr.String(), p.Kind.String()}}
			if p.Answered {
				pj.RTTMs = msOf(p.RTT)
			}
			j.Pairs = append(j.Pairs, pj)
		}
		if err := enc.Encode(j); err != nil {
			return err
		}
	}
	return nil
}
