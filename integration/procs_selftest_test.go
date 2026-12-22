package integration

import (
	"net"
	"testing"

	"github.com/on-keyday/agent-harness/server"
)

// A server that cannot bind its first choice of ports gets another one.
func TestBringUpServerChoosesPortsAgain(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			var taken string
			if network == "tcp" {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
				taken = ln.Addr().String()
			} else {
				c, err := net.ListenPacket("udp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				taken = c.LocalAddr().String()
			}
			choices := 0
			bringUpServerOnFreePorts(t, func() server.Config {
				choices++
				cfg := server.Config{RunnerKeys: testRunnerKeys(), Addr: freePort(t), UDPAddr: freeUDPPort(t), DataDir: t.TempDir()}
				if choices == 1 && network == "tcp" {
					cfg.Addr = taken
				} else if choices == 1 {
					cfg.UDPAddr = taken
				}
				return cfg
			})
			if choices != 2 {
				t.Errorf("ports chosen %d times, want 2", choices)
			}
		})
	}
}
