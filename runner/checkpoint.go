package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// A checkpoint is the state of a task's working tree — tracked edits AND
// untracked files — taken just before the agent starts, on every run and every
// resume. It is a commit whose tree is that state and whose parent is the HEAD
// of the moment, stored at
//
//	refs/harness/checkpoints/<task-id-hex>/<seq>
//
// outside refs/heads, so no branch history changes and nothing is checked out.
// The operator reads it through the existing git query by naming the ref as
// base_rev: `git diff <task> --base refs/harness/checkpoints/<task>/<seq>`
// is "what this run changed so far", and two checkpoints as base and
// target_rev are "what run <seq> changed". Restoring one is not offered.
const checkpointRefPrefix = "refs/harness/checkpoints/"

// checkpointKeep is how many checkpoints one task keeps. Older ones are
// deleted after each new one. Their objects are then unreachable and go with
// git's own gc.
const checkpointKeep = 20

// checkpointTimeout bounds taking one checkpoint at task start. It delays the
// agent's start by its duration, so a wedged git must not hold the task.
const checkpointTimeout = 60 * time.Second

// checkpointMaxUntrackedBytes: an untracked file larger than this is left out
// of the snapshot (and named in the checkpoint commit's message). Hashing it
// would copy it into the object store on every run — a dataset or a build
// output that nobody ignored would otherwise grow .git by its size per run.
// Tracked files are always included: they are in the object store already.
const checkpointMaxUntrackedBytes = 16 << 20

// checkpointSkippedListMax caps how many skipped paths the commit message
// names; the count is always given.
const checkpointSkippedListMax = 50

// checkpointRevRE matches the spellings of a checkpoint ref that the git query
// treats specially (see snapshotTargetForCheckpointBase). `refs/` may be left
// off because git resolves refs/<name> itself. Anything with a suffix such as
// ~1 is deliberately not matched: that names an ordinary commit.
var checkpointRevRE = regexp.MustCompile(`^(refs/)?harness/checkpoints/[0-9a-f]+/[0-9]+$`)

func isCheckpointRev(rev string) bool { return checkpointRevRE.MatchString(rev) }

func checkpointTaskPrefix(taskIDHex string) string {
	return checkpointRefPrefix + taskIDHex + "/"
}

// snapshotGit runs one git command for a snapshot. extraEnv is appended to the
// runner's environment; stdin may be nil.
func snapshotGit(ctx context.Context, dir string, extraEnv []string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := hostcmd.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdin = stdin
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", args[0], err, strings.TrimSpace(errBuf.String()))
	}
	return out, nil
}

// snapshotTree writes the working tree at dir — tracked files as they are on
// disk, plus untracked files that .gitignore does not exclude — as a tree
// object, and returns its id with the untracked paths it left out for size.
//
// It works on a throwaway copy of the index (GIT_INDEX_FILE), so the real
// index, HEAD and every ref are untouched; the only lasting effect is new
// objects in the object store. Copying the real index rather than starting
// empty keeps its stat cache, so unchanged files are not re-hashed.
//
// Pathspecs are literal (GIT_LITERAL_PATHSPECS): an untracked file named `*`
// must add that file, not everything.
func snapshotTree(ctx context.Context, dir string) (tree string, skipped []string, err error) {
	tmp, err := os.MkdirTemp("", "harness-checkpoint-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	idx := filepath.Join(tmp, "index")

	// Relative to dir unless git chose an absolute path (--path-format needs
	// git 2.31; the runner assumes 2.30).
	out, err := snapshotGit(ctx, dir, nil, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", nil, err
	}
	realIdx := strings.TrimSpace(string(out))
	if !filepath.IsAbs(realIdx) {
		realIdx = filepath.Join(dir, realIdx)
	}
	if b, rerr := os.ReadFile(realIdx); rerr == nil {
		if werr := os.WriteFile(idx, b, 0o600); werr != nil {
			return "", nil, werr
		}
	} else if !os.IsNotExist(rerr) {
		return "", nil, rerr
	}
	env := []string{"GIT_INDEX_FILE=" + idx, "GIT_LITERAL_PATHSPECS=1"}

	// Tracked: modifications and deletions.
	if _, err := snapshotGit(ctx, dir, env, nil, "add", "--update"); err != nil {
		return "", nil, err
	}

	// Untracked: listed first so the large ones can be left out.
	out, err = snapshotGit(ctx, dir, env, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", nil, err
	}
	var keep bytes.Buffer
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" {
			continue
		}
		// Lstat: a symlink is stored as its target string, never followed. A
		// nested repository is listed as "dir/" and becomes a gitlink.
		if st, serr := os.Lstat(filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(p, "/")))); serr == nil &&
			st.Mode().IsRegular() && st.Size() > checkpointMaxUntrackedBytes {
			skipped = append(skipped, p)
			continue
		}
		keep.WriteString(p)
		keep.WriteByte(0)
	}
	if keep.Len() > 0 {
		if _, err := snapshotGit(ctx, dir, env, &keep,
			"-c", "advice.addEmbeddedRepo=false",
			"add", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return "", nil, err
		}
	}

	out, err = snapshotGit(ctx, dir, env, nil, "write-tree")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(string(out)), skipped, nil
}

// checkpointSeqs returns the sequence numbers of taskIDHex's checkpoints,
// ascending. A ref whose last component is not a number is ignored: nothing
// here wrote it.
func checkpointSeqs(ctx context.Context, dir, taskIDHex string) ([]uint64, error) {
	prefix := checkpointTaskPrefix(taskIDHex)
	out, err := snapshotGit(ctx, dir, nil, nil, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return nil, err
	}
	var seqs []uint64
	for _, line := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
		if !ok {
			continue
		}
		if n, perr := strconv.ParseUint(rest, 10, 64); perr == nil {
			seqs = append(seqs, n)
		}
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	return seqs, nil
}

// takeCheckpoint snapshots dir and records it as the next checkpoint of
// taskIDHex, then drops the oldest beyond checkpointKeep. It returns the new
// ref. dir is the task's working tree (or the repository itself for a
// worktree-less task); refs live in the repository's common ref store, so a
// checkpoint taken in a linked worktree is visible from the main repository
// after the worktree is gone.
//
// The sequence is one past the highest existing one, so numbers keep rising
// across pruning and a run's number is never reused.
func takeCheckpoint(ctx context.Context, dir, taskIDHex string) (string, error) {
	tree, skipped, err := snapshotTree(ctx, dir)
	if err != nil {
		return "", err
	}
	seqs, err := checkpointSeqs(ctx, dir, taskIDHex)
	if err != nil {
		return "", err
	}
	var seq uint64 = 1
	if len(seqs) > 0 {
		seq = seqs[len(seqs)-1] + 1
	}
	ref := checkpointTaskPrefix(taskIDHex) + strconv.FormatUint(seq, 10)

	msg := fmt.Sprintf("harness checkpoint: task %s, run %d\n\nThe task's working tree before the agent started, untracked files included.\n", taskIDHex, seq)
	if len(skipped) > 0 {
		msg += fmt.Sprintf("\n%d untracked file(s) over %d MiB left out:\n", len(skipped), checkpointMaxUntrackedBytes>>20)
		for i, p := range skipped {
			if i == checkpointSkippedListMax {
				msg += fmt.Sprintf("  ... and %d more\n", len(skipped)-i)
				break
			}
			msg += "  " + p + "\n"
		}
	}
	args := []string{"commit-tree", tree, "-F", "-"}
	if out, perr := snapshotGit(ctx, dir, nil, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); perr == nil {
		args = append(args, "-p", strings.TrimSpace(string(out)))
	}
	// A fixed identity: the runner host may have none configured, and the
	// commit is the harness's, not the operator's.
	ident := []string{
		"GIT_AUTHOR_NAME=harness-runner", "GIT_AUTHOR_EMAIL=harness-runner@localhost",
		"GIT_COMMITTER_NAME=harness-runner", "GIT_COMMITTER_EMAIL=harness-runner@localhost",
	}
	out, err := snapshotGit(ctx, dir, ident, strings.NewReader(msg), args...)
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(out))

	// `create` fails if the ref already exists, so two racing opens of one
	// task cannot overwrite each other's checkpoint.
	var stdin strings.Builder
	fmt.Fprintf(&stdin, "create %s %s\n", ref, commit)
	if _, err := snapshotGit(ctx, dir, nil, strings.NewReader(stdin.String()), "update-ref", "--stdin"); err != nil {
		return "", err
	}

	if over := len(seqs) + 1 - checkpointKeep; over > 0 {
		var del strings.Builder
		for _, n := range seqs[:over] {
			fmt.Fprintf(&del, "delete %s%d\n", checkpointTaskPrefix(taskIDHex), n)
		}
		if _, err := snapshotGit(ctx, dir, nil, strings.NewReader(del.String()), "update-ref", "--stdin"); err != nil {
			// The new checkpoint exists; failing to prune is not its failure.
			return ref, fmt.Errorf("checkpoint %s written, pruning older ones failed: %w", ref, err)
		}
	}
	return ref, nil
}
