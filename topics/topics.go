package topics

import "fmt"

func RunnersStatus() string           { return "runners.status" }
func TasksStatus() string             { return "tasks.status" }
func TaskStatus(taskID string) string { return fmt.Sprintf("task.%s.status", taskID) }
func Notifications() string           { return "notifications" }
func ConnsStatus() string             { return "conns.status" }

// IssuesStatus carries IssueStatusEvent: an issue was filed, changed, started,
// closed or removed. Filtered per publish to the subscribers whose `issue ls`
// would show the issue.
func IssuesStatus() string { return "issues.status" }

// CapsRequestsStatus carries CapsRequestStatusEvent: a task's caps-request
// entries changed. Filtered per publish to the subscribers whose
// caps_request_list would show that task's entries.
func CapsRequestsStatus() string { return "caps_requests.status" }

// ForwardsStatus carries ForwardStatusEvent: a forward joined the registry,
// left it, or its counters moved. The third is why this topic exists at all —
// a listing without it goes stale in place while bytes cross.
func ForwardsStatus() string { return "forwards.status" }

// ExecsStatus carries ExecStatusEvent: started, stats and ended, the same three
// kinds forwards.status carries.
func ExecsStatus() string { return "execs.status" }
