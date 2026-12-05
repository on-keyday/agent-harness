package sandboxvm

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	for typ := FrameManifest; typ <= FrameLog; typ++ {
		var buf bytes.Buffer
		payload := []byte{byte(typ), 0, 0xff}
		if err := WriteFrame(&buf, typ, payload); err != nil {
			t.Fatal(err)
		}
		got, p, err := ReadFrame(&buf)
		if err != nil || got != typ || !bytes.Equal(p, payload) {
			t.Fatalf("type %d: got %d %v %v", typ, got, p, err)
		}
	}
}

func TestFrameRefusesOversize(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, FrameStdout, make([]byte, MaxFramePayload+1)); err == nil {
		t.Fatal("WriteFrame took an oversized payload")
	}
	// A header claiming more than the limit is refused before anything is
	// allocated: the guest is not trusted.
	hdr := []byte{byte(FrameStdout), 0xff, 0xff, 0xff, 0xff}
	if _, _, err := ReadFrame(bytes.NewReader(hdr)); err == nil {
		t.Fatal("ReadFrame accepted a 4 GiB length")
	}
	if _, _, err := ReadFrame(bytes.NewReader([]byte{0, 0, 0, 0, 0})); err == nil {
		t.Fatal("ReadFrame accepted frame type 0")
	}
}

func TestSyncFilePayloadRoundTrip(t *testing.T) {
	in := SyncFile{Path: "dir with space/ファイル.txt", Mode: 0o755, Offset: 1 << 33, Total: 1<<33 + 3, Data: []byte("abc")}
	b, err := in.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var out SyncFile
	if err := out.Decode(b); err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("got %+v, %v", out, err)
	}
	for _, v := range []interface {
		Encode() ([]byte, error)
	}{SyncSymlink{Path: "l", Target: "sub/t"}, SyncDir{Path: "d", Mode: 0o700}, SyncDelete{Path: "x"}, Winsize{Rows: 30, Cols: 100}, Exit{Code: -1}} {
		if _, err := v.Encode(); err != nil {
			t.Fatalf("%T: %v", v, err)
		}
	}
	var w Winsize
	b, _ = Winsize{Rows: 30, Cols: 100}.Encode()
	if err := w.Decode(b); err != nil || w.Rows != 30 || w.Cols != 100 {
		t.Fatalf("winsize %+v %v", w, err)
	}
	var e Exit
	b, _ = Exit{Code: -7}.Encode()
	if err := e.Decode(b); err != nil || e.Code != -7 {
		t.Fatalf("exit %+v %v", e, err)
	}
}

func TestManifestJSONRoundTrip(t *testing.T) {
	m := Manifest{UID: 1000, GID: 1000, Home: "/home/u", Cwd: "/w", Env: []string{"A=1"}, Argv: []string{"/bin/bash"},
		TTY: true, Rows: 24, Cols: 80, Mounts: []Mount{{Device: "/dev/vdb", Path: "/w", ReadOnly: false}},
		Addr: "172.16.0.2/30", Gateway: "172.16.0.1", Worktree: "/w",
		Record: Record{"a": {Path: "a", Mode: 0o644, Size: 1, MtimeNs: 1e9, SHA256: "00"}}, Writable: []string{"src"}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out Manifest
	if err := json.Unmarshal(b, &out); err != nil || !reflect.DeepEqual(m, out) {
		t.Fatalf("got %+v, %v", out, err)
	}
}
