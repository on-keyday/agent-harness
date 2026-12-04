package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/on-keyday/agent-harness/peer"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// A runner control message that does not fit one datagram sends its lists on
// a stream instead (docs/superpowers/specs/2026-12-04-runner-control-bodies-streamed-design.md
// §5.2): over udp every control message is one datagram, and one that does
// not fit the path is dropped with no error at either end.

// controlSink is where one connection's control messages go, and what decides
// whether one fits.
type controlSink struct {
	Send             func([]byte) error
	CreateSendStream func() trsf.SendStream // nil: cannot stream
	Transport        string                 // "udp", "ws", ...
	Budget           func() int             // MaxDatagramSize now
	Log              *slog.Logger           // nil: slog.Default()
}

// sinkFor is pc's sink. cfg.ControlBudgetOverride makes it check as udp with
// that budget, so a loopback test reaches the streamed path.
func sinkFor(pc *peer.Conn, cfg Config) controlSink {
	s := controlSink{
		Send: func(b []byte) error {
			_, _, err := pc.Connection().SendMessage(b)
			return err
		},
		CreateSendStream: func() trsf.SendStream { return pc.Transport().CreateSendStream() },
		Transport:        pc.Connection().ConnectionID().Transport,
		Budget:           pc.MaxDatagramSize,
		Log:              cfg.Logger,
	}
	return withBudgetOverride(s, cfg.ControlBudgetOverride)
}

// withBudgetOverride checks s as udp with budget n, when n > 0.
func withBudgetOverride(s controlSink, n int) controlSink {
	if n > 0 {
		s.Transport = "udp"
		s.Budget = func() int { return n }
	}
	return s
}

// controlBodyWriteTimeout bounds writing one body after its message went out.
const controlBodyWriteTimeout = 10 * time.Second

// sendControlStreamable is sendInlineOrStreamed for a message the runner
// sends on its own (the hold ack, a RunnerConfig), with a bounded write.
func sendControlStreamable(sink controlSink, peerReads bool, inline, body []byte, streamed func(streamID uint64) ([]byte, error)) error {
	ctx, cancel := context.WithTimeout(context.Background(), controlBodyWriteTimeout)
	defer cancel()
	_, err := sendInlineOrStreamed(ctx, sink, inline, body, streamed, peerReads)
	return err
}

// sendInlineOrStreamed sends inline when it fits the sink's datagram budget.
// Otherwise, when the peer reads streamed bodies, it opens a send stream,
// sends the message streamed builds for that stream's id, then writes body to
// the stream and finishes it: the message goes first so the reader is there
// before the body, as cli's payload streams do. When the peer does not read
// them, nothing is sent and the size error is returned for the caller to log:
// the message would have been dropped on the path anyway (§5.2 step 4).
// It reports whether it streamed.
func sendInlineOrStreamed(ctx context.Context, s controlSink, inline []byte, body []byte, streamed func(streamID uint64) ([]byte, error), peerReads bool) (bool, error) {
	budget := 0
	if s.Budget != nil {
		budget = s.Budget()
	}
	sizeErr := protocol.CheckControlMessage(s.Transport, budget, len(inline))
	if sizeErr == nil {
		return false, s.Send(inline)
	}
	if !peerReads {
		return false, sizeErr
	}
	if s.CreateSendStream == nil {
		return false, fmt.Errorf("%w (and this connection cannot open a stream)", sizeErr)
	}
	st := s.CreateSendStream()
	if st == nil {
		return false, errors.New("could not open a body stream")
	}
	msg, err := streamed(uint64(st.ID()))
	if err == nil {
		err = protocol.CheckControlMessage(s.Transport, budget, len(msg))
	}
	if err == nil {
		err = s.Send(msg)
	}
	if err != nil {
		_ = st.Close() // the message naming it never went out
		return false, err
	}
	// AppendDataContext, not AppendData: the latter ignores ctx.
	err = st.AppendDataContext(ctx, false, body)
	if err == nil {
		err = st.AppendDataContext(ctx, true)
	}
	if err != nil {
		_ = st.Close()
		return true, fmt.Errorf("body stream %d: %w", st.ID(), err)
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	log.Info("control message streamed: it does not fit one datagram",
		"inline_bytes", len(inline), "budget", budget, "body_bytes", len(body), "stream", st.ID())
	return true, nil
}
