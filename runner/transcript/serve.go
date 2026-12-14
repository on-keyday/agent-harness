package transcript

import (
	"archive/tar"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// Serve answers the one request on in, writing the answer to out: the helper
// side of transcriptproto, run by cmd/harness-transcript. getenv is the
// environment the stores resolve through (B-D5): the helper's own, which is
// the runner's, which is the agents'.
//
// A request that is not the protocol is answered bad_request rather than
// refused by an exit status, so the runner can say why. The error returned is
// a failure to write: once the answer's line is out, a short body is the only
// way left to report one, and the runner treats it as a failed transfer.
func Serve(in io.Reader, out io.Writer, getenv func(string) string) error {
	var resp transcriptproto.Response
	var body io.ReadCloser
	if req, err := readRequest(in); err != nil {
		resp = fail(transcriptproto.StatusBadRequest, err.Error())
	} else {
		resp, body = answer(req, getenv)
	}
	resp.V = transcriptproto.Version
	line, err := json.Marshal(resp)
	if err != nil {
		if body != nil {
			body.Close()
		}
		return err
	}
	if _, err := out.Write(append(line, '\n')); err != nil {
		if body != nil {
			body.Close()
		}
		return err
	}
	if body == nil {
		return nil
	}
	defer body.Close()
	n, err := io.CopyBuffer(out, body, make([]byte, 64<<10))
	if err == nil && n != resp.Size {
		err = fmt.Errorf("sent %d bytes, announced %d", n, resp.Size)
	}
	return err
}

// readRequest reads the request line. A last line without its newline is
// still the request.
func readRequest(in io.Reader) (req transcriptproto.Request, err error) {
	line, err := bufio.NewReaderSize(io.LimitReader(in, transcriptproto.MaxLine), 64<<10).ReadBytes('\n')
	if err != nil && (err != io.EOF || len(bytes.TrimSpace(line)) == 0) {
		return req, fmt.Errorf("reading the request: %w", err)
	}
	if err := json.Unmarshal(line, &req); err != nil {
		return req, fmt.Errorf("the request is not JSON: %w", err)
	}
	return req, nil
}

func fail(st transcriptproto.Status, msg string) transcriptproto.Response {
	return transcriptproto.Response{Status: st, Message: msg}
}

// answer resolves every store the request names and answers it (B-D1, B-D8).
func answer(req transcriptproto.Request, getenv func(string) string) (transcriptproto.Response, io.ReadCloser) {
	if req.V != transcriptproto.Version {
		return fail(transcriptproto.StatusBadRequest,
			fmt.Sprintf("protocol version %d asked, this helper speaks %d", req.V, transcriptproto.Version)), nil
	}
	switch req.Op {
	case transcriptproto.OpKinds:
		return transcriptproto.Response{Status: transcriptproto.StatusOK, Kinds: slices.Clone(Kinds)}, nil
	case transcriptproto.OpSessions, transcriptproto.OpFiles, transcriptproto.OpGet:
	default:
		return fail(transcriptproto.StatusBadRequest, fmt.Sprintf("unknown op %q", req.Op)), nil
	}

	// A kind this helper does not know is skipped, as a runner skipped it
	// when the stores were its own: agent-runner warns about it at startup
	// (OpKinds), and no request names it.
	var stores []Store
	var failures []string
	for _, s := range req.Stores {
		if !slices.Contains(Kinds, s.Kind) {
			continue
		}
		st, err := New(s.Kind, getenv, agentBin(s.Kind, s.Bins))
		if err != nil {
			failures = append(failures, s.Kind+": "+err.Error())
			continue
		}
		stores = append(stores, st)
	}
	if len(stores) == 0 && len(failures) == 0 {
		return fail(transcriptproto.StatusNoStore, "no store this helper knows is named"), nil
	}

	dir, session, file := req.Dir, req.Session, req.File
	if req.Op == transcriptproto.OpSessions {
		return listSessions(stores, failures, dir), nil
	}
	// The store that recorded this session in dir; ids are the agents' own,
	// so the first store that knows it answers.
	var owner Store
	var files []File
	for _, st := range stores {
		fs, err := st.Files(dir, session)
		if errors.Is(err, ErrNoSession) {
			continue
		}
		if err != nil {
			failures = append(failures, st.Agent()+": "+err.Error())
			continue
		}
		owner, files = st, fs
		break
	}
	if owner == nil {
		// Not in any store that answered. A store that could not be read (one
		// not built, a missing binary) does not turn that into store_error: it
		// is named, and the answer stays "no such session".
		msg := "no session " + session + " in this task's directory"
		if len(failures) > 0 {
			msg += " (unavailable: " + strings.Join(failures, "; ") + ")"
		}
		return fail(transcriptproto.StatusNoSuchSession, msg), nil
	}
	if req.Op == transcriptproto.OpFiles {
		rows := make([]transcriptproto.File, 0, len(files))
		for _, f := range files {
			rows = append(rows, transcriptproto.File{Name: f.Name, Size: f.Size, SizeKnown: f.SizeKnown})
		}
		return transcriptproto.Response{Status: transcriptproto.StatusOK, Files: rows}, nil
	}
	var body io.ReadCloser
	var size int64
	var err error
	if file == "" {
		body, size, err = tarSession(owner, dir, session, files)
	} else {
		body, size, err = openSized(owner, dir, session, file)
	}
	if errors.Is(err, ErrNoFile) {
		return fail(transcriptproto.StatusNoSuchFile, "no file "+file+" in session "+session), nil
	}
	if err != nil {
		return fail(transcriptproto.StatusStoreError, err.Error()), nil
	}
	return transcriptproto.Response{Status: transcriptproto.StatusOK, Size: size}, body
}

// agentBin picks, for a store read through its agent's own CLI (CLIName),
// the first of bins whose file is that CLI (modulo a Windows extension): the
// exact binary that profile's agent runs. "" when none is — a store read from
// files, or a runner whose only such profile is a wrapper (sandbox-opencode
// runs opencode-in-podman.sh, which cannot list sessions) — and the store then
// runs the CLI's name from PATH.
func agentBin(kind string, bins []string) string {
	name := CLIName(kind)
	if name == "" {
		return ""
	}
	for _, b := range bins {
		if protocol.EqualAgentProfileName(filepath.Base(b), name) {
			return b
		}
	}
	return ""
}

func listSessions(stores []Store, failures []string, dir string) transcriptproto.Response {
	var rows []transcriptproto.Session
	answered := 0
	for _, st := range stores {
		ss, err := st.Sessions(dir)
		if err != nil {
			failures = append(failures, st.Agent()+": "+err.Error())
			continue
		}
		answered++
		for _, x := range ss {
			rows = append(rows, transcriptproto.Session{
				Agent: x.Agent, ID: x.ID,
				CreatedNs: x.Created.UnixNano(), UpdatedNs: x.Updated.UnixNano(),
				Size: x.Size, SizeKnown: x.SizeKnown,
			})
		}
	}
	// Ordered as the wire's u64 orders them, so a store with no creation
	// time (agy: the zero time, negative here) sorts where it always did.
	sort.SliceStable(rows, func(i, j int) bool { return uint64(rows[i].CreatedNs) < uint64(rows[j].CreatedNs) })
	// store_error only when no store answered at all; otherwise the rows
	// stand and the message names the agents that could not be read.
	status := transcriptproto.StatusOK
	if answered == 0 {
		status = transcriptproto.StatusStoreError
	}
	return transcriptproto.Response{Status: status, Message: strings.Join(failures, "; "), Sessions: rows}
}

// openSized opens one file of the session with the size that will be sent.
// A file is sent as it was when opened — sized by Stat, read no further — so
// a live session growing meanwhile still matches its header. That covers a
// file the store produced on read (opencode's export, already complete in a
// spool when Open returns). Any other reader is spooled first: its size is
// known only then, and a failure surfaces here, before any ok.
func openSized(st Store, dir, id, name string) (io.ReadCloser, int64, error) {
	rc, err := st.Open(dir, id, name)
	if err != nil {
		return nil, 0, err
	}
	if f, ok := rc.(interface{ Stat() (os.FileInfo, error) }); ok {
		fi, err := f.Stat()
		if err != nil {
			rc.Close()
			return nil, 0, err
		}
		return limitedFile{io.LimitReader(rc, fi.Size()), rc}, fi.Size(), nil
	}
	defer rc.Close()
	return spool(rc)
}

type limitedFile struct {
	io.Reader
	c io.Closer
}

func (l limitedFile) Close() error { return l.c.Close() }

// spool copies r to a Spool and returns it rewound, with its size.
func spool(r io.Reader) (io.ReadCloser, int64, error) {
	t, err := NewSpool()
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(t, r)
	if err == nil {
		_, err = t.Seek(0, io.SeekStart)
	}
	if err != nil {
		t.Close()
		return nil, 0, err
	}
	return t, n, nil
}

// tarEntry is one file of a whole-session tar, opened and sized up front.
type tarEntry struct {
	name string
	body io.ReadCloser
	size int64
}

func (e tarEntry) header() *tar.Header {
	return &tar.Header{Name: e.name, Mode: 0o644, Size: e.size}
}

// tarSession streams the session's files as a tar whose length is known
// before the first byte: every file is opened and sized first (openSized),
// the length is a dry run of the same tar writer over a counter, and the tar
// itself is then written straight from the files — nothing is staged, so a
// large session never sits in a temp dir that may be RAM (review of Tasks
// 2–4, I3). A file that cannot be opened fails the get before any ok.
func tarSession(st Store, dir, id string, files []File) (io.ReadCloser, int64, error) {
	var entries []tarEntry
	closeAll := func() {
		for _, e := range entries {
			e.body.Close()
		}
	}
	for _, f := range files {
		body, size, err := openSized(st, dir, id, f.Name)
		if err != nil {
			closeAll()
			return nil, 0, err
		}
		entries = append(entries, tarEntry{f.Name, body, size})
	}
	var count countingWriter
	tw := tar.NewWriter(&count)
	for _, e := range entries {
		if err := tw.WriteHeader(e.header()); err != nil {
			closeAll()
			return nil, 0, err
		}
		if _, err := io.CopyN(tw, zeroReader{}, e.size); err != nil {
			closeAll()
			return nil, 0, err
		}
	}
	if err := tw.Close(); err != nil {
		closeAll()
		return nil, 0, err
	}
	pr, pw := io.Pipe()
	go func() {
		defer closeAll()
		tw := tar.NewWriter(pw)
		for _, e := range entries {
			if err := tw.WriteHeader(e.header()); err != nil {
				pw.CloseWithError(err)
				return
			}
			if _, err := io.CopyN(tw, e.body, e.size); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(tw.Close())
	}()
	return pr, int64(count), nil
}

type countingWriter int64

func (c *countingWriter) Write(p []byte) (int, error) {
	*c += countingWriter(len(p))
	return len(p), nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
