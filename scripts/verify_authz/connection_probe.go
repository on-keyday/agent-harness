// connection_probe holds one authenticated client across live grant changes.
// It is a verification executable, not part of the shipped CLI. Each stdin
// line is a JSON array: ["exec", task, command, ...] runs an exec;
// ["rows", task] lists task's row through the full list and through the
// one-task list, which no CLI verb asks for another task.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

func main() {
	cid, err := objproto.ParseConnectionID(os.Args[1], objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := cli.Dial(ctx, cid, protocol.ClientSurface_Cli)
	if err != nil {
		panic(err)
	}
	defer c.Close()
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var args []string
		if err := json.Unmarshal(scan.Bytes(), &args); err != nil || len(args) < 2 {
			panic("expected [exec, task, command, ...] or [rows, task]")
		}
		if args[0] == "rows" {
			if err := json.NewEncoder(os.Stdout).Encode(rows(ctx, c, args[1])); err != nil {
				panic(err)
			}
			continue
		}
		if args[0] != "exec" || len(args) < 3 {
			panic("expected [exec, task, command, ...]")
		}
		var out, stderr bytes.Buffer
		res, err := c.ExecRun(ctx, args[1], args[2:], cli.ExecRunOpts{Stdout: &out, Stderr: &stderr})
		code := int32(0)
		if err != nil {
			code = 1
			fmt.Fprintln(&stderr, err)
		} else if res.Kind != protocol.ExecEventKind_Exited {
			code = 1
		} else {
			code = res.ExitCode
		}
		if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"code": code, "out": out.String(), "err": stderr.String()}); err != nil {
			panic(err)
		}
	}
}

// rows answers ["rows", task]: the task's row from the full list and from
// the one-task list, each encoded with the fields that move with the clock
// zeroed (idle/age/remaining, ring size), or "" when the list carried none.
func rows(ctx context.Context, c *cli.Client, taskHex string) map[string]any {
	var id protocol.TaskID
	raw, err := hex.DecodeString(taskHex)
	if err != nil || len(raw) != len(id.Id) {
		panic("rows: task id")
	}
	copy(id.Id[:], raw)
	encode := func(t protocol.TaskInfo) string {
		t.LastOutputAt, t.OutputIdleMs, t.RingBufferBytes = 0, 0, 0
		t.ProgressAgeMs, t.LifecycleAgeMs, t.AuthorityAgeMs, t.DeadlineRemainingMs = 0, 0, 0, 0
		b, err := t.EncodeCopy(nil)
		if err != nil {
			panic(err)
		}
		return hex.EncodeToString(b)
	}
	out := map[string]any{"code": 0, "full": "", "one": "", "out": "", "err": ""}
	body, err := c.Snapshot(ctx)
	if err != nil {
		out["code"], out["err"] = 1, err.Error()
		return out
	}
	for _, t := range body.Tasks {
		if t.Id == id {
			out["full"] = encode(t)
		}
	}
	row, ok, err := c.SnapshotTask(ctx, id)
	if err != nil {
		out["code"], out["err"] = 1, err.Error()
		return out
	}
	if ok {
		out["one"] = encode(row)
	}
	return out
}
