package cli

import "github.com/on-keyday/agent-harness/runner/protocol"

// IssueDecideRequestForTest exposes the decide request builder to cli_test.
func IssueDecideRequestForTest(id protocol.IssueID, o IssueOpts) *protocol.TaskControlRequest {
	return issueDecideRequest(id, o, 0)
}

// IssueEditRequestForTest exposes the edit request builder to cli_test.
func IssueEditRequestForTest(id protocol.IssueID, o IssueOpts) *protocol.TaskControlRequest {
	return issueEditRequest(id, o, 0)
}
