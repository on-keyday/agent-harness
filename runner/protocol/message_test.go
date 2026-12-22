package protocol

import (
	"bytes"
	"testing"
)

func TestRunnerHelloRoundTrip(t *testing.T) {
	const wantVersion = uint8(42)
	wantHostname := []byte("build-runner-01")
	const wantMaxTasks = uint16(4)
	wantRoots := []AllowedRoot{}
	root1 := AllowedRoot{}
	if !root1.SetPath([]byte("/home/runner/repos/myproject")) {
		t.Fatal("SetPath returned false unexpectedly")
	}
	wantRoots = append(wantRoots, root1)

	orig := RunnerHello{
		Version:  wantVersion,
		MaxTasks: wantMaxTasks,
	}
	if !orig.SetHostname(wantHostname) {
		t.Fatal("SetHostname returned false unexpectedly")
	}
	if !orig.SetAllowedRoots(wantRoots) {
		t.Fatal("SetAllowedRoots returned false unexpectedly")
	}
	// version >= 2 carries a build; one with none set does not encode.
	if _, err := orig.Append(nil); err == nil {
		t.Fatal("a version-2+ hello with no build encoded")
	}
	var wantBuild RunnerBuild
	wantBuild.SetRevision([]byte("0123456789abcdef0123456789abcdef01234567"))
	wantBuild.SetDirty(true)
	if !orig.SetBuild(wantBuild) {
		t.Fatal("SetBuild returned false unexpectedly")
	}
	// version >= 3 carries features, which encode as their bits.
	var wantFeatures RunnerFeatures
	wantFeatures.SetTranscriptMessages(true)
	if !orig.SetFeatures(wantFeatures) {
		t.Fatal("SetFeatures returned false unexpectedly")
	}

	// version >= 4 carries a build order; one with none set does not encode.
	if _, err := orig.Append(nil); err == nil {
		t.Fatal("a version-4+ hello with no build order encoded")
	}
	wantOrder := testBuildOrder(3974, true)
	if !orig.SetBuildOrder(wantOrder) {
		t.Fatal("SetBuildOrder returned false unexpectedly")
	}

	buf := orig.MustAppend(nil)

	var decoded RunnerHello
	remain, err := decoded.Decode(buf)
	if err != nil {
		t.Fatalf("Decode returned error: %v", err)
	}
	if len(remain) != 0 {
		t.Fatalf("expected no remaining bytes after Decode, got %d", len(remain))
	}

	if decoded.Version != wantVersion {
		t.Errorf("Version: got %d, want %d", decoded.Version, wantVersion)
	}
	if !bytes.Equal(decoded.Hostname, wantHostname) {
		t.Errorf("Hostname: got %q, want %q", decoded.Hostname, wantHostname)
	}
	if decoded.HostnameLen != uint8(len(wantHostname)) {
		t.Errorf("HostnameLen: got %d, want %d", decoded.HostnameLen, len(wantHostname))
	}
	if decoded.MaxTasks != wantMaxTasks {
		t.Errorf("MaxTasks: got %d, want %d", decoded.MaxTasks, wantMaxTasks)
	}
	if decoded.AllowedRootsLen != uint8(len(wantRoots)) {
		t.Errorf("AllowedRootsLen: got %d, want %d", decoded.AllowedRootsLen, len(wantRoots))
	}
	if len(decoded.AllowedRoots) != 1 {
		t.Fatalf("AllowedRoots: got %d entries, want 1", len(decoded.AllowedRoots))
	}
	if !bytes.Equal(decoded.AllowedRoots[0].Path, root1.Path) {
		t.Errorf("AllowedRoots[0].Path: got %q, want %q", decoded.AllowedRoots[0].Path, root1.Path)
	}
	if b := decoded.Build(); b == nil || !bytes.Equal(b.Revision, wantBuild.Revision) || !b.Dirty() {
		t.Errorf("Build: got %+v, want %+v", b, wantBuild)
	}
	if f := decoded.Features(); f == nil || !f.TranscriptMessages() {
		t.Errorf("Features: got %+v, want transcript_messages", f)
	}
	if o := decoded.BuildOrder(); o == nil || *o != wantOrder {
		t.Errorf("BuildOrder: got %+v, want %+v", o, wantOrder)
	}
}

func TestTaskInfoRoundTrip(t *testing.T) {
	wantRepoPath := []byte("/srv/repos/agent-harness")
	wantWorktreeDir := []byte("/srv/worktrees/task-001")
	wantPrompt := []byte("Implement the feature described in issue #42.")
	const wantStatus = TaskStatus_Running
	const wantCreatedAt = uint64(1234567890)
	const wantStartedAt = uint64(1700000001)
	const wantEndedAt = uint64(1700000099)
	const wantExitCode = int32(-1)

	var wantID TaskID
	wantID.Id[0] = 0xAB
	wantID.Id[1] = 0xCD
	wantID.Id[15] = 0xEF

	// A runner identity, 16 opaque bytes. It used to need a populated IPv4
	// address here because the zero value tripped an encoder assertion; a zero
	// RunnerID encodes fine now, so this only needs to be recognisable.
	assignedTo := RunnerID{Id: [16]byte{0xA5}}

	orig := TaskInfo{
		Id:         wantID,
		Status:     wantStatus,
		CreatedAt:  wantCreatedAt,
		StartedAt:  wantStartedAt,
		EndedAt:    wantEndedAt,
		ExitCode:   wantExitCode,
		AssignedTo: assignedTo,
	}
	if !orig.SetRepoPath(wantRepoPath) {
		t.Fatal("SetRepoPath returned false unexpectedly")
	}
	if !orig.SetWorktreeDir(wantWorktreeDir) {
		t.Fatal("SetWorktreeDir returned false unexpectedly")
	}
	if !orig.SetPrompt(wantPrompt) {
		t.Fatal("SetPrompt returned false unexpectedly")
	}

	buf := orig.MustAppend(nil)

	var decoded TaskInfo
	remain, err := decoded.Decode(buf)
	if err != nil {
		t.Fatalf("Decode returned error: %v", err)
	}
	if len(remain) != 0 {
		t.Fatalf("expected no remaining bytes after Decode, got %d", len(remain))
	}

	// Verify Id (the whole array must match)
	if decoded.Id != wantID {
		t.Errorf("Id: got %v, want %v", decoded.Id, wantID)
	}

	if decoded.Status != wantStatus {
		t.Errorf("Status: got %d, want %d", decoded.Status, wantStatus)
	}

	if !bytes.Equal(decoded.RepoPath, wantRepoPath) {
		t.Errorf("RepoPath: got %q, want %q", decoded.RepoPath, wantRepoPath)
	}
	if decoded.RepoPathLen != uint16(len(wantRepoPath)) {
		t.Errorf("RepoPathLen: got %d, want %d", decoded.RepoPathLen, len(wantRepoPath))
	}
	if !bytes.Equal(decoded.WorktreeDir, wantWorktreeDir) {
		t.Errorf("WorktreeDir: got %q, want %q", decoded.WorktreeDir, wantWorktreeDir)
	}
	if decoded.WorktreeDirLen != uint16(len(wantWorktreeDir)) {
		t.Errorf("WorktreeDirLen: got %d, want %d", decoded.WorktreeDirLen, len(wantWorktreeDir))
	}
	if !bytes.Equal(decoded.Prompt, wantPrompt) {
		t.Errorf("Prompt: got %q, want %q", decoded.Prompt, wantPrompt)
	}
	if decoded.PromptLen != uint32(len(wantPrompt)) {
		t.Errorf("PromptLen: got %d, want %d", decoded.PromptLen, len(wantPrompt))
	}

	if decoded.CreatedAt != wantCreatedAt {
		t.Errorf("CreatedAt: got %d, want %d", decoded.CreatedAt, wantCreatedAt)
	}
	if decoded.StartedAt != wantStartedAt {
		t.Errorf("StartedAt: got %d, want %d", decoded.StartedAt, wantStartedAt)
	}
	if decoded.EndedAt != wantEndedAt {
		t.Errorf("EndedAt: got %d, want %d", decoded.EndedAt, wantEndedAt)
	}
	if decoded.ExitCode != wantExitCode {
		t.Errorf("ExitCode: got %d, want %d", decoded.ExitCode, wantExitCode)
	}

	if decoded.AssignedTo != assignedTo {
		t.Errorf("AssignedTo: got %s, want %s", decoded.AssignedTo.Hex(), assignedTo.Hex())
	}
}
