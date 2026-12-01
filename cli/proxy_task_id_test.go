package cli

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestProxyTaskIDFallsBackToTheCredential(t *testing.T) {
	const task = "0123456789abcdef0123456789abcdef"
	t.Setenv("HARNESS_TASK_ID", "")
	t.Setenv("HARNESS_CREDENTIAL_FILE", "")
	t.Setenv("HARNESS_CREDENTIAL", task+":"+strings.Repeat("11", 32))
	got, err := proxyTaskID()
	if err != nil {
		t.Fatalf("proxyTaskID: %v", err)
	}
	if hex.EncodeToString(got.Id[:]) != task {
		t.Fatalf("proxyTaskID = %x; want the credential's task %s", got.Id, task)
	}
}

func TestProxyTaskIDPrefersHarnessTaskID(t *testing.T) {
	const task = "fedcba9876543210fedcba9876543210"
	t.Setenv("HARNESS_TASK_ID", task)
	t.Setenv("HARNESS_CREDENTIAL_FILE", "")
	t.Setenv("HARNESS_CREDENTIAL", "")
	got, err := proxyTaskID()
	if err != nil || hex.EncodeToString(got.Id[:]) != task {
		t.Fatalf("proxyTaskID = %x, %v; want %s", got.Id, err, task)
	}
}

func TestProxyTaskIDWithNoIdentityFails(t *testing.T) {
	t.Setenv("HARNESS_TASK_ID", "")
	t.Setenv("HARNESS_CREDENTIAL_FILE", "")
	t.Setenv("HARNESS_CREDENTIAL", "")
	if _, err := proxyTaskID(); err == nil {
		t.Fatal("proxyTaskID with neither HARNESS_TASK_ID nor a credential returned no error")
	}
}
