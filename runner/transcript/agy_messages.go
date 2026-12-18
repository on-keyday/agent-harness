package transcript

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// agy keeps a conversation as steps (conversations/<id>.db, table steps): a
// step_type and a protobuf step_payload whose schema agy does not publish.
// What is read here was found by decoding real conversations (agy 1.5.x,
// 2026-12-14) and holds over every step of the 30 most recent conversations
// on the host it was measured on:
//
//	type 14   a user turn          19.2  the text
//	type 15   the agent's response 20.1  text to the user
//	                               20.3  its reasoning summary
//	                               20.7  each tool call: 1 id, 2 name, 3 arguments (JSON)
//	type 132  a tool's result      140.2.1  the output as shown
//	every step                     5.1   when: 1 seconds, 2 nanoseconds
//
// Other step types (101 system reminders, 23 a compaction summary) are not
// turns. A result step's payload names no tool, so its entry has no name.
// When agy changes these numbers the entries go missing, not wrong: a field
// that is not where it was reads as absent.
//
// The step's metadata (field 5) has more times, each {1 seconds, 2 nanos}
// (agy 1.6.0, 2026-12-19, over the 7004 results of 241 conversations on a
// runner host):
//
//	5.1  the step was created: a user turn when sent; a response when its
//	     request started; a result when the model emitted the call
//	5.6  a response's output began; a result's call started
//	5.8  the step ended: a response's output ended; a result's call ended
//	     (`sleep 7` read 7.12 s from the response's 5.8 to the result's)
//	5.4  on a result, its call: 1 the call id (20.7.1 of the response), 2 name
//
// So a user turn is stamped 5.1, a response's entries 5.8 and a result 5.8,
// paired with its call by 5.4.1. A result with no 5.8 (4 of the 7004: its
// call did not end) has no time and is not paired, so its call counts as
// open. A result's call started (5.6) before its response's 5.8 in a third of
// them, by a median of 2 ms (once 4 s): that time counts as the model's.
const (
	agyStepUser     = 14
	agyStepResponse = 15
	agyStepResult   = 132
)

// EachMessage reads the conversation's steps in order.
func (s *agyStore) EachMessage(dir, id string, emit func(Message)) error {
	if err := s.find(dir, id); err != nil {
		return err
	}
	rel := "conversations/" + id + ".db"
	if _, ok := lstatRegular(s.root, rel); !ok {
		return nil
	}
	db := filepath.Join(s.root, filepath.FromSlash(rel))
	ctx, cancel := context.WithTimeout(context.Background(), agyIndexTimeout)
	defer cancel()
	cmd := hostcmd.CommandContext(ctx, sqlite3Bin, "-readonly", "-noheader", "-list", db,
		"SELECT step_type, hex(step_payload) FROM steps ORDER BY idx")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("sqlite3 %s: %v", db, err)
	}
	br := bufio.NewReaderSize(pipe, 64<<10)
	var rerr error
	for {
		line, skip, err := readLineBounded(br, jsonLineMax)
		if len(line) > 0 && !skip {
			agyStep(string(line), emit)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				rerr = err
			}
			break
		}
	}
	if werr := cmd.Wait(); werr != nil || rerr != nil {
		return fmt.Errorf("sqlite3 %s: %v: %s", db, errors.Join(werr, rerr), strings.TrimSpace(stderr.String()))
	}
	return nil
}

// agyStep turns one `type|hex` row into its entries.
func agyStep(row string, emit func(Message)) {
	typ, hx, ok := strings.Cut(row, "|")
	if !ok {
		return
	}
	n, err := strconv.Atoi(typ)
	if err != nil {
		return
	}
	b, err := hex.DecodeString(hx)
	if err != nil {
		return
	}
	meta := pbField(b, 5)
	created, ended := agyStepTime(pbField(meta, 1)), agyStepTime(pbField(meta, 8))
	switch n {
	case agyStepUser:
		emit(Message{Role: RoleUser, Text: string(pbField(pbField(b, 19), 2)), Time: created})
	case agyStepResponse:
		at := ended
		if at.IsZero() {
			at = created
		}
		r := pbField(b, 20)
		emit(Message{Role: RoleThinking, Text: string(pbField(r, 3)), Time: at})
		emit(Message{Role: RoleAssistant, Text: string(pbField(r, 1)), Time: at})
		for _, call := range pbFields(r, 7) {
			emit(Message{Role: RoleToolUse, Name: string(pbField(call, 2)), Text: string(pbField(call, 3)), Time: at, ID: string(pbField(call, 1))})
		}
	case agyStepResult:
		m := Message{Role: RoleToolResult, Text: string(pbField(pbField(pbField(b, 140), 2), 1)), Time: ended}
		if !m.Time.IsZero() {
			m.ID = string(pbField(pbField(meta, 4), 1))
		}
		emit(m)
	}
}

// agyStepTime reads a {1 seconds, 2 nanoseconds} time; zero when absent.
func agyStepTime(ts []byte) time.Time {
	sec, ok := pbVarint(ts, 1)
	if !ok {
		return time.Time{}
	}
	nsec, _ := pbVarint(ts, 2)
	return time.Unix(int64(sec), int64(nsec)).UTC()
}

// pbFields returns every length-delimited field num of the protobuf message
// b, in order. A b that is not a well-formed message yields what was read
// before the fault: the reader never panics and never reads past b.
func pbFields(b []byte, num uint64) [][]byte {
	var out [][]byte
	pbWalk(b, func(f, wire uint64, v uint64, data []byte) {
		if f == num && wire == 2 {
			out = append(out, data)
		}
	})
	return out
}

// pbField is the first length-delimited field num of b, nil when none.
func pbField(b []byte, num uint64) []byte {
	if fs := pbFields(b, num); len(fs) > 0 {
		return fs[0]
	}
	return nil
}

// pbVarint is the first varint field num of b.
func pbVarint(b []byte, num uint64) (uint64, bool) {
	var out uint64
	found := false
	pbWalk(b, func(f, wire uint64, v uint64, _ []byte) {
		if !found && f == num && wire == 0 {
			out, found = v, true
		}
	})
	return out, found
}

func pbWalk(b []byte, visit func(field, wire, v uint64, data []byte)) {
	for i := 0; i < len(b); {
		key, n := pbUvarint(b[i:])
		if n <= 0 {
			return
		}
		i += n
		field, wire := key>>3, key&7
		switch wire {
		case 0:
			v, n := pbUvarint(b[i:])
			if n <= 0 {
				return
			}
			i += n
			visit(field, wire, v, nil)
		case 1:
			if i+8 > len(b) {
				return
			}
			i += 8
		case 5:
			if i+4 > len(b) {
				return
			}
			i += 4
		case 2:
			l, n := pbUvarint(b[i:])
			if n <= 0 || l > uint64(len(b)-i-n) {
				return
			}
			i += n
			visit(field, wire, 0, b[i:i+int(l)])
			i += int(l)
		default:
			return
		}
	}
}

func pbUvarint(b []byte) (uint64, int) {
	var x uint64
	for i, c := range b {
		if i == 10 {
			return 0, -1
		}
		x |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}
