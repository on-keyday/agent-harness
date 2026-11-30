// connection_probe holds one authenticated client across live grant changes.
// It is a verification executable, not part of the shipped CLI.
package main

import (
	"bufio"
	"bytes"
	"context"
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
	c, err := cli.Dial(ctx, cid, protocol.ClientKind_Cli)
	if err != nil {
		panic(err)
	}
	defer c.Close()
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var args []string
		if err := json.Unmarshal(scan.Bytes(), &args); err != nil || len(args) < 3 || args[0] != "exec" {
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
