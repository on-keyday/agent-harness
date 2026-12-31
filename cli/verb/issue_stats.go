package verb

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// `issue stats` (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// Amendment 10): its bucket size and --since grammar. The counting is
// cli.ComputeIssueStats; the CLI, the TUI's S summary, the WebUI's 統計 view
// and MCP all reach it through this action.

// IssueStatsBucket is one bucket size --bucket offers. Each divides a day, so a
// bucket starts on a local clock boundary (00:00, 03:00, … for 3h; midnight for
// 1d) whatever the window. The zero value is 3h, --bucket's default: the
// generated build converts a flag only when it is given.
type IssueStatsBucket uint8

const (
	IssueStatsBucket3h IssueStatsBucket = iota
	IssueStatsBucket1h
	IssueStatsBucket1d
)

// issueStatsBucketWords are the words, in IssueStatsBucket order.
var issueStatsBucketWords = []string{"3h", "1h", "1d"}

// IssueStatsBucketNames are --bucket's words, shortest first: the order the
// help and the WebUI's select offer them.
var IssueStatsBucketNames = []string{"1h", "3h", "1d"}

// IssueStatsDefaultBuckets is how many buckets the window holds when --since
// names none: 24 hours of 1h, 3 days of 3h, 24 days of 1d.
const IssueStatsDefaultBuckets = 24

// IssueStatsMaxBuckets bounds the window: a --since that would cover more
// buckets is refused rather than printing thousands of rows.
const IssueStatsMaxBuckets = 1000

func (b IssueStatsBucket) String() string {
	if int(b) < len(issueStatsBucketWords) {
		return issueStatsBucketWords[b]
	}
	return fmt.Sprintf("IssueStatsBucket(%d)", uint8(b))
}

// Hours is the bucket's length in clock hours (24 for 1d).
func (b IssueStatsBucket) Hours() int {
	switch b {
	case IssueStatsBucket1h:
		return 1
	case IssueStatsBucket3h:
		return 3
	}
	return 24
}

// Duration is the bucket's nominal length; a 1d bucket across a DST change is
// a calendar day, not this.
func (b IssueStatsBucket) Duration() time.Duration { return time.Duration(b.Hours()) * time.Hour }

// ParseIssueStatsBucket reads --bucket: 1h, 3h or 1d.
func ParseIssueStatsBucket(s string) (IssueStatsBucket, error) {
	for i, n := range issueStatsBucketWords {
		if s == n {
			return IssueStatsBucket(i), nil
		}
	}
	return 0, fmt.Errorf("--bucket %q: one of %s", s, strings.Join(IssueStatsBucketNames, ", "))
}

func parseIssueStatsBucketFlag(s string) (IssueStatsBucket, error) { return ParseIssueStatsBucket(s) }

// ParseIssueStatsSince reads --since: a Go duration or one with a `d` (24h)
// unit (36h, 7d, 1d12h); "" is the default window (IssueStatsDefaultBuckets).
func ParseIssueStatsSince(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := parseDaysDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--since %q: a positive duration such as 12h, 7d or 1d12h", s)
	}
	return d, nil
}

func parseIssueStatsSinceFlag(s string) (time.Duration, error) { return ParseIssueStatsSince(s) }

// issueStatsValidate refuses a window wider than IssueStatsMaxBuckets.
func issueStatsValidate(b Bound) error {
	bucket, err := ParseIssueStatsBucket(b.Str("bucket"))
	if err != nil {
		return err
	}
	since, err := ParseIssueStatsSince(b.Str("since"))
	if err != nil {
		return err
	}
	// The window is --since rounded down to a bucket start, plus the bucket
	// holding now: at most since/bucket + 2 buckets.
	if n := int64(since/bucket.Duration()) + 2; n > IssueStatsMaxBuckets {
		return fmt.Errorf("issue stats: --since %s with --bucket %s is up to %d buckets, at most %d", b.Str("since"), bucket, n, IssueStatsMaxBuckets)
	}
	return nil
}

// Admits reports whether a counts an issue filed for repo with key: its repo
// word is a.Repo (any when none is named), its key matches one of a.KeyPrefixes
// (any when none is named) and none of a.ExcludeKeyPrefixes.
func (a IssueStatsAction) Admits(repo, key string) bool {
	if a.Repo != "" && IssueRepoWord(repo) != a.Repo {
		return false
	}
	return (len(a.KeyPrefixes) == 0 || issueKeyMatches(key, a.KeyPrefixes)) && !issueKeyMatches(key, a.ExcludeKeyPrefixes)
}

// issueKeyMatches reports whether key starts with one of prefixes, IssueRepoNone
// standing for a key with no kind, as the heading of that group does.
func issueKeyMatches(key string, prefixes []string) bool {
	for _, p := range prefixes {
		if p == IssueRepoNone {
			if IssueKeyPrefix(key) == "" {
				return true
			}
		} else if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// issueLandedValidate: --task is a task id and --commit a hash, as the server
// takes them.
func issueLandedValidate(b Bound) error {
	if task := b.Str("task"); task != "" {
		if raw, err := hex.DecodeString(task); err != nil || len(raw) != 16 {
			return fmt.Errorf("issue landed: --task %q: a task id is 32 hex", task)
		}
	}
	if c := b.Str("commit"); c != "" {
		if len(c) > 64 || strings.Trim(c, "0123456789abcdef") != "" {
			return fmt.Errorf("issue landed: --commit %q: a commit is at most 64 lowercase hex digits", c)
		}
	}
	return nil
}
