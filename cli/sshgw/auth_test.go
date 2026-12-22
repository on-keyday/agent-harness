//go:build !js

package sshgw

import (
	"bytes"
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestLoadOrCreateHostKey_CreatesThenReuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_host_ed25519_key")

	first, err := LoadOrCreateHostKey(path)
	if err != nil {
		t.Fatalf("first LoadOrCreateHostKey: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 && runtime.GOOS != "windows" { // Windows keeps no mode bits
		t.Errorf("host key mode = %o, want 600", got)
	}

	// A regenerated host key makes every subsequent ssh refuse to connect with
	// a host-key-changed warning, so stability across runs is the property.
	second, err := LoadOrCreateHostKey(path)
	if err != nil {
		t.Fatalf("second LoadOrCreateHostKey: %v", err)
	}
	if string(first.PublicKey().Marshal()) != string(second.PublicKey().Marshal()) {
		t.Error("host key changed between runs; known_hosts would break")
	}
}

func TestLoadOrCreateHostKey_UnreadableIsAnErrorNotARegeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hk")
	if err := os.WriteFile(path, []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateHostKey(path); err == nil {
		t.Error("want an error for an unparseable host key — silently replacing it would break every known_hosts entry")
	}
}

func TestLoadOrCreateHostKey_CreatesMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "hk")
	if _, err := LoadOrCreateHostKey(path); err != nil {
		t.Fatalf("LoadOrCreateHostKey into a missing dir: %v", err)
	}
}

func TestLoadAuthorizedKeys(t *testing.T) {
	want := testPublicKey(t)
	line := string(ssh.MarshalAuthorizedKey(want))

	path := writeKeys(t, "# a comment\n\n"+line)

	keys, err := LoadAuthorizedKeys(path)
	if err != nil {
		t.Fatalf("LoadAuthorizedKeys: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("got %d keys, want 1 (comments and blank lines are skipped)", len(keys))
	}
	if string(keys[0].Marshal()) != string(want.Marshal()) {
		t.Error("loaded a different key from the one on the line")
	}
}

// The gateway enforces no authorized_keys option, so a key loaded from a line
// that has one would get shell, exec and direct-tcpip as the operator whatever
// the option said. Each subtest first loads the same file without the option
// line — the control that says the refusal comes from the option and not from
// the file — then with it.
func TestLoadAuthorizedKeys_LineWithOptionsIsRefused(t *testing.T) {
	plain := string(ssh.MarshalAuthorizedKey(testPublicKey(t)))
	restricted := string(ssh.MarshalAuthorizedKey(testPublicKey(t)))

	cases := []struct {
		name    string
		options string
		names   string // as the refusal must list them
	}{
		{"restrict", `restrict`, "restrict"},
		{"from", `from="192.0.2.1"`, "from"},
		{"command", `command="/bin/false"`, "command"},
		{"no-port-forwarding", `no-port-forwarding`, "no-port-forwarding"},
		{"no-pty", `no-pty`, "no-pty"},
		{"no-agent-forwarding", `no-agent-forwarding`, "no-agent-forwarding"},
		{"no-X11-forwarding", `no-X11-forwarding`, "no-X11-forwarding"},
		{"no-user-rc", `no-user-rc`, "no-user-rc"},
		{"cert-authority", `cert-authority`, "cert-authority"},
		{"principals", `principals="alice"`, "principals"},
		{"permitopen", `permitopen="127.0.0.1:22"`, "permitopen"},
		{"permitlisten", `permitlisten="127.0.0.1:1"`, "permitlisten"},
		{"environment", `environment="A=B"`, "environment"},
		{"expiry-time", `expiry-time="20990101"`, "expiry-time"},
		{"tunnel", `tunnel="0"`, "tunnel"},
		// An option that GRANTS (re-enables what restrict took away) is refused
		// too: the rule is "the gateway does not read options", not a list of
		// restrictive ones.
		{"port-forwarding", `port-forwarding`, "port-forwarding"},
		// The issue's reproduction line.
		{"issue line", `restrict,from="192.0.2.1",no-port-forwarding,command="/bin/false"`,
			"restrict, from, no-port-forwarding, command"},
		// The shape kvm-runner's relay adds to a HOST's ~/.ssh/authorized_keys:
		// passing that file here must not hand the tunnel key operator authority.
		{"kvm-runner relay line", `restrict,port-forwarding,command="false",permitopen="127.0.0.1:2222",permitlisten="127.0.0.1:1"`,
			"restrict, port-forwarding, command, permitopen, permitlisten"},
		// A quoted value with a space and a comma inside is one option.
		{"quoted space and comma", `command="echo a, b"`, "command"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if keys, err := LoadAuthorizedKeys(writeKeys(t, plain)); err != nil || len(keys) != 1 {
				t.Fatalf("control: the file without the option line: %d keys, err %v; want 1 key", len(keys), err)
			}

			keys, err := LoadAuthorizedKeys(writeKeys(t, plain+tc.options+" "+restricted))
			if err == nil {
				t.Fatalf("loaded %d keys from a file with %s on line 2; want a refusal", len(keys), tc.options)
			}
			if keys != nil {
				t.Errorf("a refusal returned %d keys alongside the error", len(keys))
			}
			if want := "line 2 (" + tc.names + ")"; !strings.Contains(err.Error(), want) {
				t.Errorf("refusal %q does not name %q", err, want)
			}
		})
	}
}

// Every offending line is named in one refusal, so fixing a file takes one
// round, and the numbers are the editor's line numbers: comments, blank lines
// and CRLF endings count as the editor counts them.
func TestLoadAuthorizedKeys_RefusalNamesEveryOptionLine(t *testing.T) {
	k := func() string {
		return string(bytes.TrimSuffix(ssh.MarshalAuthorizedKey(testPublicKey(t)), []byte("\n")))
	}
	content := strings.Join([]string{
		"# deploy keys",                   // 1
		k(),                               // 2
		"restrict " + k(),                 // 3
		"",                                // 4
		`from="10.0.0.0/8",no-pty ` + k(), // 5
		k(),                               // 6
	}, "\r\n") + "\r\n"

	_, err := LoadAuthorizedKeys(writeKeys(t, content))
	if err == nil {
		t.Fatal("want a refusal")
	}
	for _, want := range []string{"line 3 (restrict)", "line 5 (from, no-pty)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %q", err, want)
		}
	}
	// The value is not echoed: the name and the line locate it.
	if strings.Contains(err.Error(), "10.0.0.0/8") {
		t.Errorf("refusal %q repeats an option's value", err)
	}
}

// An option standing where the key type belongs — `restrict AAAA…` with the
// type token missing — must not load the blob as an unrestricted key. That
// rests on ssh.ParseAuthorizedKey checking the declared type against the
// blob's (older x/crypto did not); the line then parses as nothing and is
// skipped, so only the plain line's key is accepted.
func TestLoadAuthorizedKeys_OptionInTheKeyTypePositionIsNotLoaded(t *testing.T) {
	plain := testPublicKey(t)
	restricted := testPublicKey(t)
	blob := strings.Fields(string(ssh.MarshalAuthorizedKey(restricted)))[1]

	keys, err := LoadAuthorizedKeys(writeKeys(t,
		string(ssh.MarshalAuthorizedKey(plain))+"restrict "+blob+"\n"))
	if err != nil {
		t.Fatalf("LoadAuthorizedKeys: %v", err)
	}
	for _, k := range keys {
		if string(k.Marshal()) == string(restricted.Marshal()) {
			t.Fatal("the key on the `restrict <blob>` line was loaded without its option")
		}
	}
	if len(keys) != 1 {
		t.Errorf("got %d keys, want 1 (the plain line's)", len(keys))
	}
}

// The refusal happens where the gateway starts, before anything binds: a
// listener that came up and then refused would already have been reachable.
// Listen reads the keys before it touches the client, so a nil one is never
// dereferenced on this path.
func TestListen_OptionLineRefusedBeforeBind(t *testing.T) {
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()

	keys := writeKeys(t, "restrict "+string(ssh.MarshalAuthorizedKey(testPublicKey(t))))
	gw, err := Listen(nil, Options{
		Listen:             addr,
		HostKeyPath:        filepath.Join(t.TempDir(), "hk"),
		AuthorizedKeysPath: keys,
	})
	if err == nil {
		gw.Close()
		t.Fatal("Listen started with an options line in --authorized-keys")
	}
	if !strings.Contains(err.Error(), "line 1 (restrict)") {
		t.Errorf("Listen error %q does not name the line", err)
	}
	probe, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the refused gateway left %s bound: %v", addr, err)
	}
	probe.Close()
}

func writeKeys(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadAuthorizedKeys_MultipleKeys(t *testing.T) {
	a := ssh.MarshalAuthorizedKey(testPublicKey(t))
	b := ssh.MarshalAuthorizedKey(testPublicKey(t))
	path := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(path, append(a, b...), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := LoadAuthorizedKeys(path)
	if err != nil {
		t.Fatalf("LoadAuthorizedKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Errorf("got %d keys, want 2", len(keys))
	}
}

func TestLoadAuthorizedKeys_MissingFileIsAnError(t *testing.T) {
	if _, err := LoadAuthorizedKeys(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("want an error for a missing file, not an empty allow-list")
	}
}

func TestLoadAuthorizedKeys_KeylessFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys")
	if err := os.WriteFile(path, []byte("# nothing but a comment\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAuthorizedKeys(path); err == nil {
		t.Error("want an error for a file with no usable key")
	}
}

func TestIsLoopbackBind(t *testing.T) {
	// The unspecified forms are NOT loopback: they accept from every
	// interface. Reading them as local is the bind-addr/dial-addr confusion.
	yes := []string{"127.0.0.1:2222", "127.0.0.53:2222", "[::1]:2222", "localhost:2222"}
	no := []string{"0.0.0.0:2222", ":2222", "192.168.1.10:2222", "[::]:2222", "example.test:2222", "garbage"}
	for _, a := range yes {
		if !IsLoopbackBind(a) {
			t.Errorf("IsLoopbackBind(%q) = false, want true", a)
		}
	}
	for _, a := range no {
		if IsLoopbackBind(a) {
			t.Errorf("IsLoopbackBind(%q) = true, want false", a)
		}
	}
}

func TestBuildServerConfig_LoopbackWithoutKeysServesUnauthenticated(t *testing.T) {
	cfg, err := BuildServerConfig(testHostKey(t), nil, "127.0.0.1:2222")
	if err != nil {
		t.Fatalf("loopback with no keys must start: %v", err)
	}
	if !cfg.NoClientAuth {
		t.Error("loopback with no keys should serve without auth")
	}
}

func TestBuildServerConfig_NonLoopbackWithoutKeysIsRefused(t *testing.T) {
	if _, err := BuildServerConfig(testHostKey(t), nil, "0.0.0.0:2222"); err == nil {
		t.Error("a non-loopback bind with no keys must be refused at startup, not served open")
	}
}

func TestBuildServerConfig_KeysGateEveryConnection(t *testing.T) {
	allowed := testPublicKey(t)
	cfg, err := BuildServerConfig(testHostKey(t), []ssh.PublicKey{allowed}, "0.0.0.0:2222")
	if err != nil {
		t.Fatalf("non-loopback with keys must start: %v", err)
	}
	if cfg.NoClientAuth {
		t.Error("a configuration with keys must not also accept unauthenticated clients")
	}
	if cfg.PublicKeyCallback == nil {
		t.Fatal("want a PublicKeyCallback when keys are configured")
	}
	if _, err := cfg.PublicKeyCallback(nil, allowed); err != nil {
		t.Errorf("configured key rejected: %v", err)
	}
	if _, err := cfg.PublicKeyCallback(nil, testPublicKey(t)); err == nil {
		t.Error("an unconfigured key was accepted")
	}
}

// Keys on a loopback bind are honoured too: passing them is a request to
// authenticate, not merely a thing that becomes mandatory off loopback.
func TestBuildServerConfig_KeysOnLoopbackStillGate(t *testing.T) {
	cfg, err := BuildServerConfig(testHostKey(t), []ssh.PublicKey{testPublicKey(t)}, "127.0.0.1:2222")
	if err != nil {
		t.Fatalf("BuildServerConfig: %v", err)
	}
	if cfg.NoClientAuth {
		t.Error("keys were supplied on a loopback bind and then ignored")
	}
}

func testHostKey(t *testing.T) ssh.Signer {
	t.Helper()
	signer, err := LoadOrCreateHostKey(filepath.Join(t.TempDir(), "hk"))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func testPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return sshPub
}
