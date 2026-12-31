package verb

import (
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// Verbs is the declaration: one entry per verb path, and the single place a
// verb's grammar is written down. The CLI builds its FlagSet from an entry,
// the TUI parses through one, and the WebUI reaches one across the wasm
// bridge -- so a flag added here reaches three surfaces, and a flag added to
// only one surface is a drift the completeness tests refuse.
//
// Migration is by verb family. prune is first because it exercises every
// mechanism exactly once: it is on all three surfaces, is the smallest family,
// has a real alias (--force/-f), takes no free-form trailing text, and is the
// one family whose TUI parser had no arity check at all.
var Verbs = []VerbSpec{
	{
		Path: []string{"prune"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_PruneTasks},
		WebUIDispatch: WebUIDispatch{Fn: "prune"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"forget terminal tasks older than DUR"}, TUI: {"ask the server to forget tasks (ids, or --before; active tasks need --force)"}},
		Notes: []string{
			"ask the server to forget tasks",
			"no ids: terminal tasks older than --before",
			"with ids: only those; an active task is never forgotten (cancel it first)",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Action:          "PruneAction",
		// The widest form has to be ASKED for. A bare `prune` forgot every
		// terminal task older than the default, and the server deletes the
		// TaskEntry -- after which `session new --resume <id>` answers
		// resume_not_found, because the resume path's first precondition is
		// that the entry still exists. Naming neither ids nor a cutoff is the
		// `board purge --seq` shape one step earlier: there the value was
		// dropped, here it was never typed.
		AtLeastOne: []Rule{{Flags: []string{"task-id", "before"},
			Reason: "a bare prune forgets every terminal task older than the default; say which"}},
		Args: []Arg{
			// Variadic and optional: no ids means time mode, which is the
			// difference between "forget old terminal tasks" and "forget
			// exactly these".
			{Name: "task-id", Type: ArgTaskID, Variadic: true, Field: "TaskIDs", WidensIfUnset: true},
		},
		Flags: []Flag{
			{
				Name: "before", Type: FlagDuration, Default: 7 * 24 * time.Hour, Field: "Before",
				Help: "forget terminal tasks older than this (ignored when TASK_IDs are passed)",
			},
		},
		Examples: []string{
			// No bare `prune` here any more: the widest form is the one that
			// has to be typed out.
			"prune --before 24h",
			"prune aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	// --- file ---
	//
	// Seven sub-verbs, and the family where per-surface narrowing first bites:
	// a browser has no local path, so `file push` names two positionals there
	// and three everywhere else. Declared with Arg.CmdlineSurfaces rather than as a
	// separate verb, because it is one operation reached from three places.
	{
		Path: []string{"file", "push"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OpenFileTransfer},
		WebUIDispatch: WebUIDispatch{Fn: "filePushBytes"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"upload a local file (file picker opens)"}, TUI: {"copy a local file/dir into the worktree (-r tar, -f overwrite, -p mkdir parents)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/filepicker.go:FilePickerModel"},
		},
		Notes: []string{
			"copy a local file (or directory tree with -r) into the worktree",
			"default: O_EXCL refuses to overwrite; -f permits replacement",
		},
		Action:          "FilePushAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{
				Name: "local-src", Type: ArgString, Field: "LocalSrc",
				CmdlineSurfaces: CLI | TUI,
				SurfaceReason:   "a browser has no local path to name; the WebUI supplies the bytes from a file picker",
			},
			{Name: "worktree-rel-dst", Type: ArgString, Field: "RemoteDst"},
		},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
			{Name: "recursive", Aliases: []string{"r"}, Type: FlagBool, Default: false, Field: "Recursive",
				Help: "transfer a directory tree"},
			{Name: "force", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Force",
				Help: "overwrite existing destination"},
			{Name: "parents", Aliases: []string{"p"}, Type: FlagBool, Default: false, Field: "Parents",
				Help: "create missing parent directories of the destination (mkdir -p)"},
		},
		Validate: validateRoute,
		Examples: []string{
			"file push aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ./local.txt docs/local.txt",
			"file push -r -f aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ./dir docs/dir",
		},
	},
	{
		Path: []string{"file", "pull"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OpenFileTransfer},
		WebUIDispatch: WebUIDispatch{Fn: "filePullBytes"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"download a remote file, or -r for a directory as a .tar"}, TUI: {"copy from the worktree to a local path"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/filepicker.go:FilePickerModel"},
		},
		Notes: []string{
			"copy a worktree file (or directory tree with -r) to a local path",
			"default: O_EXCL refuses to overwrite local; -f permits replacement",
		},
		Action: "FilePullAction",
		// A directory pull is a generated tar, whose byte offsets are not a
		// stable thing to index into.
		Exclusive:       []Rule{{Flags: []string{"recursive", "offset"}}, {Flags: []string{"recursive", "length"}}},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "worktree-rel-src", Type: ArgString, Field: "RemoteSrc"},
			{
				Name: "local-dst", Type: ArgString, Field: "LocalDst",
				CmdlineSurfaces: CLI | TUI,
				SurfaceReason:   "a browser downloads the file rather than writing it to a path it names",
			},
		},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
			{Name: "recursive", Aliases: []string{"r"}, Type: FlagBool, Default: false, Field: "Recursive",
				Help: "transfer a directory tree"},
			{Name: "force", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Force",
				CmdlineSurfaces: CLI | TUI,
				SurfaceReason:   "a browser hands the bytes to its save dialog; there is no destination here to overwrite",
				Help:            "overwrite existing destination"},
			// -o / -n existed only in the TUI before the migration. Adding them
			// to the other surfaces widens what parses and never narrows it.
			{Name: "offset", Aliases: []string{"o"}, Type: FlagUint64, Default: uint64(0), Field: "Offset",
				Help: "first byte to pull (single-file pull only)"},
			{Name: "length", Aliases: []string{"n"}, Type: FlagUint64, Default: uint64(0), Field: "Length",
				Help: "max bytes to pull; 0 = to end of file"},
		},
		Validate: validateRoute,
		Examples: []string{
			"file pull aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs/x.txt ./x.txt",
			"file pull -r aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs ./docs",
		},
	},
	{
		Path: []string{"file", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ListFiles},
		WebUIDispatch: WebUIDispatch{Fn: "fileLs"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list a worktree directory"}, TUI: {"list a directory in the task's worktree (root if rel omitted)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/filepicker.go:FilePickerModel"},
		},
		Notes: []string{
			"list a single directory under the worktree (default: worktree root)",
		},
		Action:          "FileLsAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			// Optional, not a list: MaxCount 1 makes it a single value the
			// generator writes as a string rather than a slice nobody indexes
			// past [0].
			{Name: "worktree-rel-dir", Type: ArgString, Variadic: true, MaxCount: 1, Field: "RelPath"},
		},
		Examples: []string{
			"file ls aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"file ls aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs",
		},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
		},
		Validate: validateRoute,
	},
	{
		Path: []string{"file", "mkdir"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OpenFileTransfer},
		WebUIDispatch: WebUIDispatch{Fn: "fileMkdir"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"create a worktree directory (-p: parents, idempotent)"}, TUI: {"create a directory in the worktree (-p: mkdir -p)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/filepicker.go:FilePickerModel"},
		},
		Notes: []string{
			"create a directory in the worktree",
		},
		Action:          "FileMkdirAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "worktree-rel-dir", Type: ArgString, Field: "RelPath"},
		},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
			{Name: "parents", Aliases: []string{"p"}, Type: FlagBool, Default: false, Field: "Parents",
				Help: "create missing parent directories (mkdir -p); also makes an existing directory a success"},
		},
		Validate: validateRoute,
		Examples: []string{"file mkdir -p aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs/sub"},
	},
	{
		Path: []string{"file", "delete"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OpenFileTransfer},
		WebUIDispatch: WebUIDispatch{Fn: "fileDelete"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"remove a file (no -r) or directory (-r [-f])"}, TUI: {"remove a file (no -r) or directory (-r empty / -r -f recursive)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/filepicker.go:FilePickerModel"},
		},
		Notes: []string{
			"remove a file; -r a directory (dir_delete), -r -f a non-empty directory (RemoveAll); without -r a directory is refused",
		},
		Action:          "FileDeleteAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "worktree-rel-path", Type: ArgString, Field: "RelPath"},
		},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
			{Name: "recursive", Aliases: []string{"r"}, Type: FlagBool, Default: false, Field: "Recursive",
				Help: "target a directory tree instead of a single file (uses dir_delete)"},
			// Without -r this flag is ignored, so its absence never widens: -r
			// alone refuses a non-empty directory rather than emptying it.
			{Name: "force", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Force",
				Help: "with -r: delete non-empty directory contents recursively (RemoveAll). Ignored without -r"},
		},
		Validate: validateRoute,
		Examples: []string{
			"file delete aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs/x.txt",
			"file delete -r -f aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs",
		},
	},
	{
		Path:          []string{"file", "edit"},
		MCPNotATool:   "it runs $EDITOR on this process's terminal; inside the MCP server stdin and stdout are the JSON-RPC stream",
		WebUIDispatch: WebUIDispatch{Fn: "fileEditLoad"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"pull a text file into the browser editor and push it back"}, TUI: {"open a text file in the editor popup and push it back (ctrl+j save, ctrl+o $EDITOR)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/fileedit.go:FileEditModel"},
			{Surface: WebUI, At: "webui/index.html#file-editor-modal"},
		},
		Notes: []string{
			"open the file in $EDITOR and write it back",
		},
		Action:          "FileEditAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "worktree-rel-path", Type: ArgString, Field: "RelPath"},
		},
		Examples: []string{"file edit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs/x.txt"},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
		},
		Validate: validateRoute,
	},
	{
		Path:          []string{"file", "new"},
		MCPNotATool:   "it runs $EDITOR on this process's terminal; inside the MCP server stdin and stdout are the JSON-RPC stream",
		WebUIDispatch: WebUIDispatch{Fn: "filePushBytes"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"write a new text file in a browser editor and upload it"}, TUI: {"write a new text file in the editor popup and push it"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/fileedit.go:FileEditModel"},
		},
		Notes: []string{
			"create an empty file (refused when it exists)",
		},
		Action:          "FileNewAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "worktree-rel-path", Type: ArgString, Field: "RelPath"},
		},
		Examples: []string{"file new aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa docs/new.txt"},
		Flags: []Flag{
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				Help: "which path carries the bytes: splice (the server terminates both legs and reads them), forwarded (the server forwards packets and cannot read them; slower, by up to half the rate where the server is far), direct (this end and the runner look for a udp path between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is refused, never silently replaced"},
		},
		Validate: validateRoute,
	},
	// --- git ---
	//
	// `git <sub> <task-id>`, the same shape as `file ls <task-id>`. It used to
	// be `git <task-id> <sub>` -- the only family in the table whose id came
	// before its sub-verb -- which meant no prefix of the line was the path,
	// so all three surfaces peeled the id by hand against a literal "git" and
	// each carried its own copy of the sub-verb list to report a bad one. The
	// design doc that fixed the order gave no reason for it, while the same
	// doc's stated principle is that a hand which knows git should not have to
	// learn a new noun -- and real git puts the sub-verb first.
	//
	// Sub-verbs differ in how many revisions they take, which is why each is
	// its own entry rather than one `git` verb with a mode flag.
	//
	// --max-bytes was missing from the TUI before the migration, so a large
	// diff could not be capped there; declaring it once gives it to every
	// surface. The WebUI accepted it and threw it away, which was worse than
	// refusing it.
	{
		Path: []string{"git", "log"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		Notes:         []string{"the task's commits"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"also reachable from the Git tab"}, TUI: {"the task's commits (also: tasks-pane G)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "log"},
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}, {Name: "revision", Type: ArgString, Variadic: true, MaxCount: 1, Field: "BaseRev"}},
		Flags: []Flag{
			{Name: "max", Type: FlagUint, Default: uint(0), Field: "Max", FieldType: "uint32", Help: "maximum commits (0 = 100, capped at 1000)"},
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "run the query inside this worktree-relative nested repo"},
		},
		Examples: []string{"git log aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "git log aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --max 20"},
	},
	{
		Path: []string{"git", "diff"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"revisions counted as git counts them: none=unstaged, one=<base> vs working tree, two=commit vs commit"}, TUI: {"revisions counted as git counts them: none=unstaged, one=<base> vs working tree, two=commit vs commit"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		Notes: []string{
			"counts revisions the way git does: none = unstaged, one = that revision",
			"against the working tree, two = commit against commit",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "diff"},
		ExtraFields:     map[string]string{"TaskID": "string"},
		// Counted the way git counts them: none = unstaged, one = that revision
		// against the working tree, two = commit against commit. Two Optional
		// positionals rather than a slice a Build interprets, so the mapping
		// is generated like every other verb's.
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "base", Type: ArgString, Optional: true, Field: "BaseRev"},
			{Name: "target", Type: ArgString, Optional: true, Field: "TargetRev"},
		},
		Flags: []Flag{
			// A long-to-long alias: --cached is git's own spelling of --staged,
			// bound to one variable, unlike session send's --enter and -e.
			{Name: "staged", Aliases: []string{"cached"}, Type: FlagBool, Default: false, Field: "Staged",
				Help: "diff the index instead of the working tree"},
			{Name: "submodule", Type: FlagBool, Default: false, Field: "Submodule",
				Help: "inline a submodule's own file-level changes (the output is then not an applyable patch)"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxBytes", FieldType: "uint32", Help: "maximum diff bytes (0 = 2MiB, capped at 8MiB)"},
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "run the query inside this worktree-relative nested repo"},
		},
		Examples: []string{"git diff aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "git diff aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --staged", "git diff aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa HEAD~1 HEAD"},
		// The revisions are counted the way git counts them -- none = unstaged,
		// one = that revision against the working tree, two = commit against
		// commit -- which is an interpretation of the positionals, not a
		// mapping, so this one keeps a Build. The arity cap and the --staged
		// conflict are declared.
		Validate: func(b Bound) error {
			// Args[0] is the task id, so the revisions are what follows it.
			// Named rather than counted from the whole slice: the count was
			// written against a grammar where the id was not a positional at
			// all, and every such check went off by one when it became one.
			if len(b.Args) > 0 && len(b.Args[1:]) == 2 && b.Bool("staged") {
				return fmt.Errorf("git diff: --staged names the index as the right-hand side, so a second revision has nowhere to go")
			}
			return nil
		},
	},
	{
		Path: []string{"git", "show"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		Notes: []string{
			"one commit and its diff",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "show"},
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}, {Name: "revision", Type: ArgString, Variadic: true, MaxCount: 1, Field: "BaseRev"}},
		Flags: []Flag{
			{Name: "submodule", Type: FlagBool, Default: false, Field: "Submodule", Help: "inline a submodule's own file-level changes"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxBytes", FieldType: "uint32", Help: "maximum bytes (0 = 2MiB, capped at 8MiB)"},
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "run the query inside this worktree-relative nested repo"},
		},
		Examples: []string{"git show aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "git show aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa HEAD"},
	},
	{
		Path: []string{"git", "status"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		Notes:         []string{"uncommitted and untracked paths (untracked appear in no diff)"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"also reachable from the Git tab"}, TUI: {"uncommitted and untracked paths (untracked appear in no diff)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "status"},
		Flags: []Flag{
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "run the query inside this worktree-relative nested repo"},
		},
		Examples: []string{"git status aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"git", "subrepos"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list git repos nested inside the worktree"}, TUI: {"git repos nested inside the worktree ([REPO] rows; Enter descends, u goes up)"}},
		ModalSurfaces: []ModalSurface{
			// Enter on a [REPO] row re-roots the git modal into that repository.
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Notes: []string{
			"list the nested repositories under the worktree",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "subrepos"},
		Flags: []Flag{
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "list nested repos under this worktree-relative directory"},
		},
		Examples: []string{"git subrepos aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"git", "file"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_GitQuery},
		WebUIDispatch: WebUIDispatch{Fn: "gitQuery"},
		Notes:         []string{"one file's whole content"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"also: click a file header in a diff"}, TUI: {"one file's whole content (also: o in the modal, from the diff you are reading)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/gitmodal.go:GitModal"},
			{Surface: WebUI, At: "webui/index.html#git-repo"},
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Pathspec:        true,
		PathspecField:   "Path",
		Action:          "GitAction",
		Const:           map[string]string{"Sub": "file"},
		// The path may arrive as a positional OR after `--`, never both and
		// never neither -- so one lifted out of a diff header works either
		// way. Neither an arity nor an exclusion: it is a choice between two
		// DIFFERENT carriers, which no attribute expresses.
		Validate: func(b Bound) error {
			// Args[0] is the task id; the path is what may follow it.
			paths := b.Args
			if len(paths) > 0 {
				paths = paths[1:]
			}
			switch {
			case len(paths) == 1 && b.Pathspec != "":
				return fmt.Errorf("git file: path given twice — once as an argument and once after `--`")
			case len(paths) == 0 && b.Pathspec == "":
				return fmt.Errorf("git file: a path is required, as an argument or after `--`")
			}
			return nil
		},
		// Both carriers write the same field, and Validate above refuses the
		// two cases where that would be ambiguous. The pathspec assignment
		// runs after the positional one, so `-- <path>` wins when it is the
		// only one given -- and it cannot be given alongside the other.
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}, {Name: "path", Type: ArgString, Optional: true, Field: "Path"}},
		Flags: []Flag{
			{Name: "staged", Type: FlagBool, Default: false, Field: "Staged", Help: "read the indexed copy"},
			{Name: "rev", Type: FlagString, Default: "", Field: "TargetRev", Help: "read the copy at this revision"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxBytes", FieldType: "uint32", Help: "maximum bytes (0 = 2MiB, capped at 8MiB)"},
			{Name: "subrepo", Type: FlagString, Default: "", Field: "Subrepo", Help: "run the query inside this worktree-relative nested repo"},
		},
		Examples: []string{"git file aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa README.md", "git file aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --rev HEAD~1 README.md"},
	},
	// --- exec (exec_run, exec_host) ---
	{
		Path:          []string{"exec"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#action-run-modal"}, {Surface: TUI, At: "tui/action_run_form.go:ActionRunFormModel"}},
		MCPNotATool:   "it splices this process's stdin and stdout to the command until it exits, then exits with its code",
		WebUIDispatch: WebUIDispatch{Fn: "execRun"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"run a command in the task's worktree as its own process, NOT in the session's shell (stdout 1| / stderr 2|)"}, TUI: {"run a command in the task's worktree as its own process, NOT in the session's shell (stdout 1| / stderr 2|). --shell hands it to the runner's own shell so pipes and redirects mean something; --sshd-parent gives the line a parent named sshd for a client that checks its ancestry (Windows only; needs --shell)"}},
		Notes: []string{
			"run a command in the task's WORKTREE as its own process:",
			"stdout and stderr stay separate, and the command's own exit code becomes ours",
			"it runs where the task's AGENT runs (exec_run): inside the sandbox of a sandboxed task; only while the task runs",
			"(`ls` shows which per task: exec_run=sandbox|host|refused|unknown);",
			"--host runs it on the runner's host as the runner's user instead (exec_host)",
			"--host works on a FINISHED task too, as long as its worktree is still there \u2014",
			"a task that ended with uncommitted work keeps one",
			"dies with this process; for something to leave running, start a detached session (session new -d) instead",
			"NOT `session exec`, which types into the session's foreground shell",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Action:          "ExecRunAction",
		Const:           map[string]string{"Sub": "run"},
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// The argv follows a literal `--` and stays a LIST: the runner needs
		// the word boundaries. --shell is the one case that joins, and it does
		// so because the operator asked for shell interpretation -- which is
		// why this verb keeps a Build.
		Trailing: &Trailing{
			Name: "command", List: true, AfterSeparator: true, Required: true, UnlessFlag: "action", FieldArgs: "Argv", JoinWhen: "shell",
			Reason: "everything after `--` is the argv verbatim; re-scanning it for flags is how a command whose own first word is --shell gets eaten",
		},
		Flags: []Flag{
			{Name: "shell", Type: FlagBool, Default: false, Field: "Shell",
				Help: "hand it to the RUNNER's shell as one line (sh -c / cmd /c by its platform)"},
			{Name: "sshd-parent", Type: FlagBool, Default: false, Field: "SshdParent",
				Help: "run under the task's sshd parent process"},
			{Name: "t", Type: FlagBool, Default: false, Field: "Tty",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI and WebUI run an exec with no stdin path, so a terminal has nothing to read from",
				Help:            "run it under a terminal: this terminal goes raw and becomes the child's (Ctrl+] ends the exec)"},
			// Where it runs (exec-place spec P1). Applies to an action too:
			// `exec_host=actions:<id>` is how the host is opened to named
			// actions only.
			{Name: "host", Type: FlagBool, Default: false, Field: "Host",
				Help: "run it on the runner's HOST as the runner's user (needs exec_host), not where the task's agent runs (exec_run): the two differ on a sandboxed task"},
			// A server-defined action instead of a command (grant conditions
			// spec C8): what an ActionSet-conditioned exec_run may run.
			{Name: "action", Type: FlagString, Default: "", Field: "Action",
				Help: "run this server-defined action (name or id, from `action ls`) instead of a command after --"},
			{Name: "value", Type: FlagString, Custom: repeatedValue, Field: "Values",
				FieldType: "map[string]string", Convert: "ParseActionValues",
				Help: "a value for one of the action's params, NAME=VALUE, repeatable (each value is one whole argument)"},
		},
		// What it renames IS the shell, so it cannot rename an argv.
		Requires: []Requirement{{Flags: []string{"sshd-parent"}, Needs: "shell"}},
		Validate: func(b Bound) error {
			// `exec --shell kill 3` used to parse as "run `3` on a task named
			// kill". ls, kill and tap are sub-verbs, and the run flags do not apply
			// to them, so naming one here is a mistake rather than a task id.
			if sub := b.Args[0]; sub == "ls" || sub == "kill" || sub == "tap" {
				return fmt.Errorf("exec: %q is a sub-verb; --shell / --sshd-parent / -t / --host do not apply to it", sub)
			}
			// An action is the whole command, and runs with no shell, terminal
			// or stdin whatever is asked (C17): naming those beside it is a
			// mistake, not a request the server would honour.
			if b.Str("action") != "" {
				if len(b.TrailArgs) > 0 {
					return fmt.Errorf("exec: --action is the whole command; drop the words after --")
				}
				for _, f := range []string{"shell", "sshd-parent", "t"} {
					if b.Set[f] {
						return fmt.Errorf("exec: --%s does not apply to --action (an action runs with no shell, terminal or stdin)", f)
					}
				}
			} else if b.Set["value"] {
				return fmt.Errorf("exec: --value needs --action")
			}
			return nil
		},
		Examples: []string{"exec aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -- ls -la", "exec --action deploy --value env=prod aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "exec --host aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -- podman ps"},
	},
	{
		Path: []string{"exec", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ExecRunList},
		WebUIDispatch: WebUIDispatch{Fn: "execRunList"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list the running execs / stop one (the task row shows execs=N)"}, TUI: {"list the running execs (Obs column shows Nx while any run)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/execsmodal.go:ExecsModal"},
			{Surface: WebUI, At: "webui/index.html#exec-list"},
		},
		Notes: []string{
			"list running execs; --task filters, --json emits JSON lines",
		},
		Action:          "ExecRunAction",
		Const:           map[string]string{"Sub": "ls"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "TaskFilter", Help: "only execs against this task id"},
			// --json was CLI-only before the migration; declaring it once gives
			// it to the surfaces that silently lacked it.
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI | WebUI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per exec"},
		},
		Examples: []string{"exec ls", "exec ls --json"},
	},
	{
		Path: []string{"exec", "kill"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ExecRunKill},
		WebUIDispatch: WebUIDispatch{Fn: "execRunKill"},
		SurfaceNotes:  map[Surface][]string{TUI: {"stop one running exec"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/execsmodal.go:ExecsModal"},
			// Each row of the exec list carries its own kill button.
			{Surface: WebUI, At: "webui/index.html#exec-list"},
		},
		Notes: []string{
			"stop one or more running execs by id (from `exec ls`)",
		},
		// At least one id: `forward kill` with none is a mistyped line, not a
		// request to kill nothing.
		MinArgs:         1,
		Action:          "ExecRunAction",
		Const:           map[string]string{"Sub": "kill"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "exec-id", Type: ArgUint, Variadic: true, Field: "ExecIDs"}},
		Examples:        []string{"exec kill 3"},
	},
	{
		Path:        []string{"exec", "tap"},
		MCPNotATool: "it streams until interrupted; a tool is one request and one reply",
		Notes: []string{
			"stream the payload crossing one running exec: stdin, stdout and stderr, live",
			"a tap sees only what crosses AFTER it opens; nothing is recorded server-side",
			"needs the exec_tap capability; the reader shows up as taps=N on `exec ls`",
			"--raw writes payload bytes with no headers, so it needs one --chan: three channels on one stdout is not a stream any decoder can read",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		WebUIDispatch:   WebUIDispatch{Cache: "lastExecs", Stale: "one snapshot poll"},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"stream an exec's stdin/stdout/stderr, live (t on the execs modal); nothing is recorded server-side"},
			WebUI: {"show an exec's stdin/stdout/stderr, live, in a panel under its row (needs the exec_tap capability; nothing is recorded — a tap sees only what crosses after it opens)"},
		},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/tapview.go:TapView"}},
		Action:        "ExecTapAction",
		Args:          []Arg{{Name: "exec-id", Type: ArgUint, Field: "ExecID"}},
		Modes:         &Modes{Field: "Mode", Names: []string{"hex", "text", "raw", "json"}, Default: "hex"},
		Flags: []Flag{
			{Name: "chan", Type: FlagString, Default: "all", Field: "Chan",
				OneOf: []string{"all", "stdin", "stdout", "stderr"},
				Help:  "stdin, stdout, stderr or all"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxRecordBytes", FieldType: "uint32",
				Help: "cut each record's payload to this many bytes (0 = whole payload)"},
			{Name: "hex", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "hexdump body (default)"},
			{Name: "text", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "printable body, no offset column"},
			{Name: "raw", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI, SurfaceReason: "the TUI view and the browser panel are lines; payload bytes with no framing are a stdout stream",
				Help: "payload bytes only; requires one --chan"},
			{Name: "json", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "one JSON object per record"},
		},
		Validate: func(b Bound) error {
			if mb := uintOf(b.Flags["max-bytes"]); uint64(mb) > math.MaxUint32 {
				return fmt.Errorf("exec tap: --max-bytes %d is out of range", mb)
			}
			if b.Bool("raw") && b.Str("chan") == "all" {
				return fmt.Errorf("exec tap: --raw needs one --chan (stdin, stdout or stderr); " +
					"three channels on one stdout is not a stream any decoder can read")
			}
			return nil
		},
		Examples: []string{"exec tap 4", "exec tap 4 --chan stdin --text"},
	},

	// --- forward ---
	//
	// Opening a forward is CLI-only: the TUI opens one from its port-forward
	// pane and a browser cannot bind a local listener at all. ls / kill / tap
	// are on all three.
	{
		// Opening a forward. CLI-only: the TUI opens one from its port-forward
		// pane and a browser cannot bind a local listener. The id used to be
		// read before the FlagSet was built, which meant the positional had to
		// come FIRST -- the inverse of what ParsePermuted guarantees
		// everywhere else. Declaring it removes that constraint.
		Path:        []string{"forward"},
		MCPNotATool: "it serves until interrupted: it holds the forwards open until they are killed, so there is no single answer to return",
		ModalSurfaces: []ModalSurface{
			// The counterpart of -W, not of -L/-R: RawConnectModal is the raw
			// stdio endpoint with a pane for the peer's output, and it builds
			// the same one-shot HTTP request through cli.BuildHTTPRequest that
			// --http-path does. Named after reading it, having first left this
			// row empty for want of evidence.
			{Surface: TUI, At: "tui/rawforward.go:RawConnectModal"},
			// -L / -R: p / b on the tasks pane prompt for one spec.
			{Surface: TUI, At: "tui/portforward.go:PortForwardModal"},
			// --ip / --ip-peer: L on the tasks pane, the same modal in link mode.
			{Surface: TUI, At: "tui/portforward.go:DoStartIPLink"},
		},
		Notes: []string{
			"-L: forward a local port through the runner to remote host:port (ssh -L)",
			"-R: runner listens, connections dial back to a client-side host:port (ssh -R)",
			"both repeatable; Ctrl-C to stop",
			"the runner's end is where the task's AGENT runs: inside the sandbox of a sandboxed task, whose loopback is its own;",
			"--host puts it on the runner's host instead (forward_local_host / forward_remote_host). `forward ls` shows place=task|host",
			"-W: raw stdio forward (ssh -W): no local listener, this process's stdin/stdout is the client endpoint",
			"with -W and --http-path: send one built HTTP request and stream the response (stdin is not spliced)",
			"-W is mutually exclusive with -L / -R; not repeatable; exits with its peer",
			"--ip/--ip-peer: a tun device at each end carrying whole IP packets (Linux only, needs forward_link; the MTU starts at 1100 and follows the path); " +
				"one link per invocation, alone; exits non-zero when the link is closed",
		},
		CmdlineSurfaces: CLI,
		Action:          "ForwardOpenAction",
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// -W owns the foreground and exits with its peer, while -L/-R are
		// long-lived listeners. ssh makes the same pair exclusive, for the
		// same reason: one invocation, one lifetime. Two pairs rather than one
		// group of three, because -L WITH -R is the ordinary case.
		Exclusive: []Rule{
			{Flags: []string{"W", "L"}, Reason: "-W owns the foreground and exits with its peer; -L is a long-lived listener"},
			{Flags: []string{"W", "R"}, Reason: "-W owns the foreground and exits with its peer; -R is a long-lived listener"},
			// A refused link must not leave other forwards behind it running:
			// the two have different lifetimes on failure.
			{Flags: []string{"ip", "L"}, Reason: "a refused link must not leave other forwards running"},
			{Flags: []string{"ip", "R"}, Reason: "a refused link must not leave other forwards running"},
			{Flags: []string{"ip", "W"}, Reason: "a refused link must not leave other forwards running"},
			{Flags: []string{"ip", "host"}, Reason: "a link is always on the runner's host, under forward_link"},
		},
		AtLeastOne: []Rule{{Flags: []string{"L", "R", "W", "ip"}, Reason: "a forward with no direction opens nothing"}},
		Requires: []Requirement{
			{Flags: []string{"http-path"}, Needs: "W", Reason: "an HTTP request needs a target to send it to"},
			{Flags: []string{"ip"}, Needs: "ip-peer", Reason: "a link needs the runner's address"},
			{Flags: []string{"ip-peer"}, Needs: "ip", Reason: "a link needs this client's address and prefix"},
		},
		Flags: []Flag{
			{Name: "L", Type: FlagString, Custom: argListValue, Field: "L",
				Help: "local forward port | [bind:]localport:remotehost:remoteport (repeatable; a bare port means port:127.0.0.1:port)"},
			{Name: "R", Type: FlagString, Custom: argListValue, Field: "R",
				Help: "remote forward port | [bind:]runnerport:dialhost:dialport (repeatable; a bare port means port:127.0.0.1:port)"},
			{Name: "W", Type: FlagString, Default: "", Field: "W",
				Help: "raw stdio forward host:port (mutually exclusive with -L / -R)"},
			// Where the runner's end is (forward-place spec F1).
			{Name: "host", Type: FlagBool, Default: false, Field: "Host",
				Help: "put the runner's end of every -L / -R / -W here on the runner's HOST (needs forward_local_host / forward_remote_host), not where the task's agent runs (forward_local / forward_remote): the two differ on a sandboxed task"},
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				OneOf: []string{"splice", "forwarded", "direct"},
				Help:  "how the bytes of every -L / -R / -W, or of the --ip link, travel: splice (through the server, which can read them), forwarded (through the server, encrypted end to end) or direct (over a udp path that this end and the runner look for between them, through NATs where that can be done; each learns the other's addresses, local ones included, and so does the server). A route that cannot be taken is an error, never replaced; on forwarded and direct the server knows no traffic and cannot tap"},
			{Name: "ip", Type: FlagString, Default: "", Field: "IP",
				Help: "ip link: this client's tun address with the shared prefix, e.g. 10.200.0.1/30 (Linux; needs forward_link)"},
			{Name: "ip-peer", Type: FlagString, Default: "", Field: "IPPeer",
				Help: "ip link: the runner's tun address, inside --ip's prefix, e.g. 10.200.0.2"},
			{Name: "http-method", Type: FlagString, Default: "GET", Field: "HTTPMethod",
				Help: "with -W --http-path: HTTP method"},
			{Name: "http-path", Type: FlagString, Default: "", Field: "HTTPPath",
				Help: "with -W: send this HTTP request path instead of splicing stdin"},
			{Name: "http-body", Type: FlagString, Default: "", Field: "HTTPBody",
				Help: "with --http-path: request body (literal, @file, or - for stdin)"},
			{Name: "http-header", Type: FlagString, Custom: argListValue, Field: "HTTPHeaders",
				Help: `with --http-path: "Name: value" (repeatable)`},
		},
		Examples: []string{"forward aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -L 8080:localhost:80",
			"forward aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -L 8080:localhost:80 --host",
			"forward aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -L 8080:localhost:80 --route direct",
			"forward aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --ip 10.200.0.1/30 --ip-peer 10.200.0.2"},
	},
	{
		Path: []string{"forward", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ListPortForwards},
		// Page-owned, the way conns is, because the PAGE decides which of two
		// answers this is: the bare form reads the snapshot it already polls,
		// and --drops is a live call. A Cache declaration said only the first
		// and made the second a flag that parsed and did nothing.
		WebUIDispatch: WebUIDispatch{Fn: "forwardLsView", Local: true},
		SurfaceNotes: map[Surface][]string{
			WebUI: {
				"list registered port forwards (from the last snapshot poll)",
				"--drops is the exception: it reads live, because the snapshot does not ask the endpoints and putting that round trip on a 5s timer would be load rather than diagnosis",
			},
			TUI: {"list every port forward visible to this operator (also: f key, kill: x then y/n)"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/portforward.go:ForwardsModal"},
			{Surface: WebUI, At: "webui/index.html#forward-list"},
		},
		Notes: []string{
			"list registered port forwards; --task filters, --json emits JSON lines",
			"a udp row's drop counts are the SERVER RELAY's own unless --drops is given: " +
				"a datagram an endpoint refused never reached the server, so it cannot be counted there",
		},
		Action:          "ForwardLsAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "TaskFilter", Help: "only forwards for this task id"},
			{Name: "drops", Type: FlagBool, Default: false, Field: "Drops",
				Help: "also ask each endpoint what IT dropped, reported per hop (client/relay/runner). " +
					"Costs a round trip to the client and the runner per udp forward; an endpoint that " +
					"does not answer is reported as absent, never as zero"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI | WebUI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per forward"},
		},
		Examples: []string{"forward ls", "forward ls --json", "forward ls --drops"},
	},
	{
		Path: []string{"forward", "kill"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_KillPortForward},
		WebUIDispatch: WebUIDispatch{Fn: "forwardKill"},
		SurfaceNotes:  map[Surface][]string{TUI: {"close one registered forward by id (also: tasks-pane P/B on the owning task)"}},
		ModalSurfaces: []ModalSurface{
			// The f pane: x on a row, then y/n.
			{Surface: TUI, At: "tui/portforward.go:ForwardsModal"},
			// P / B on the tasks pane stop this TUI's own forward for the selected
			// task; with several, ForwardPicker asks which.
			{Surface: TUI, At: "tui/actions.go:onForwardStop"},
			{Surface: TUI, At: "tui/portforward.go:ForwardPicker"},
			// Each row of the forward list carries its own kill button.
			{Surface: WebUI, At: "webui/index.html#forward-list"},
		},
		Notes: []string{
			"kill one or more registered forwards by id (from `forward ls`)",
		},
		// At least one id: `forward kill` with none is a mistyped line, not a
		// request to kill nothing.
		MinArgs:         1,
		Action:          "ForwardKillAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "forward-id", Type: ArgUint, Variadic: true, Field: "ForwardIDs"}},
		Examples:        []string{"forward kill 7"},
	},
	{
		Path:          []string{"forward", "tap"},
		MCPNotATool:   "it streams until interrupted; a tool is one request and one reply",
		WebUIDispatch: WebUIDispatch{Cache: "lastForwards", Stale: "one snapshot poll"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"show the bytes crossing a forward, live, in a panel under its row (needs the forward_tap capability; nothing is recorded — a tap sees only what crosses after it opens)"}, TUI: {"stream the bytes crossing a forward, live; nothing is recorded server-side, so a tap sees only what crosses after it opens"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/tapview.go:TapView"},
		},
		Notes: []string{
			"stream the bytes crossing one forward. A tap sees only what crosses AFTER it opens; nothing is recorded server-side",
			"--raw writes payload bytes with no headers, so it needs an explicit --dir: two directions on one stdout is not a stream any decoder can read",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Action:          "ForwardTapAction",
		Args:            []Arg{{Name: "forward-id", Type: ArgUint, Field: "ForwardID"}},
		// The four render modes are one choice, not four bools.
		// They were CLI-only before -- the TUI took only --dir/--max-bytes.
		Modes: &Modes{Field: "Mode", Names: []string{"hex", "text", "raw", "json"}, Default: "hex"},
		// The four render modes shape a byte STREAM on stdout. The WebUI's tap
		// is a scrolling panel with its own rendering and no stdout to shape,
		// so all four parsed there and were discarded -- declared away rather
		// than silently ignored. --dir and --max-bytes are honoured on all
		// three: they decide what is captured, not how it is printed.
		Flags: []Flag{
			{Name: "dir", Type: FlagString, Default: "both", Field: "Dir",
				OneOf: []string{"to-target", "from-target", "both"},
				Help:  "to-target, from-target or both"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxRecordBytes", FieldType: "uint32",
				Help: "cut each record's payload to this many bytes (0 = whole payload)"},
			{Name: "hex", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "hexdump body (default)"},
			{Name: "text", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "printable body, no offset column"},
			{Name: "raw", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "payload bytes only; requires an explicit --dir"},
			{Name: "json", Type: FlagBool, Default: false, FieldReason: "the mode group carries it",
				CmdlineSurfaces: CLI | TUI, SurfaceReason: "a browser tap is a panel, not a stream on stdout",
				Help: "one JSON object per record"},
		},
		// --raw writes payloads with no headers, so two directions
		// concatenated onto one stdout interleave two conversations into a
		// byte soup no decoder can read. No attribute says "this VALUE of one
		// flag forbids that value of another", so it stays code.
		Validate: func(b Bound) error {
			// The field is uint32 on the wire, so a larger number silently
			// became a small cut: 4294967297 read as 1 byte.
			if mb := uintOf(b.Flags["max-bytes"]); uint64(mb) > math.MaxUint32 {
				return fmt.Errorf("forward tap: --max-bytes %d is out of range", mb)
			}
			if b.Bool("raw") && b.Str("dir") == "both" {
				return fmt.Errorf("forward tap: --raw needs an explicit --dir (to-target or from-target); " +
					"both directions on one stdout is not a stream any decoder can read")
			}
			return nil
		},
		Examples: []string{"forward tap 7", "forward tap 7 --dir to-target --text"},
	},

	// --- server ---
	{
		Path:          []string{"server", "dial-runner"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_DialRunner},
		WebUIDispatch: WebUIDispatch{Fn: "serverDialRunner"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"ask the server to reverse-dial a Listen-mode runner; --via routes through a registered relay-runner"}, TUI: {"ask the server to reverse-dial a runner that is listening instead of dialing out — for a runner an outbound ACL blocks"}},
		Notes: []string{
			"ask the server to reverse-dial RUNNER_CID",
			"RUNNER_CID is an ADDRESS: the target is not registered yet, so there",
			"is no identity to resolve — copy the cid= column of `harness-cli ls`",
			"without --via the server dials the target itself; with it, the named",
			"runner relays and the target never has to be reachable from here",
			"--via takes that runner's IDENTITY (the id= column): the server",
			"resolves it, so it keeps working after that proxy reconnects",
			"(the runner must be running in --listen / --udp-listen mode)",
			"prints the DialRunnerStatus and exits non-zero on non-Ok",
		},
		Action:          "ServerDialRunnerAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-cid", Type: ArgString, Field: "RunnerCID"}},
		Flags: []Flag{
			{Name: "via", Type: FlagString, Default: "", Field: "Via",
				Help: "relay through this registered runner, by its 32-hex identity (the id= column of `harness-cli ls`)"},
		},
		Examples: []string{"server dial-runner ws:127.0.0.1:9000-abcd"},
	},
	{
		Path:          []string{"server", "log"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#host-log-modal"}, {Surface: TUI, At: "tui/host_log_modal.go:HostLogModal"}},
		MCP:           &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_HostLog},
		WebUIDispatch: WebUIDispatch{Fn: "serverLog"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"read the server's process log as a tail or byte range (needs host_log)"}, TUI: {"read the server's process log as a tail or byte range (needs host_log)"}},
		Notes: []string{
			"read a tail (default) or byte-range snapshot of the server's process log",
			"reads --log-file when configured, otherwise the 1 MiB in-process ring buffer",
			"needs host_log (no scope)",
		},
		Action:          "ServerLogAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "offset", Type: FlagUint64, Default: uint64(0), Field: "Offset", PresenceField: "HasOffset",
				Help: "start byte offset for a range read (omitted = tail from end)"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxBytes", FieldType: "uint32",
				Help: "maximum bytes to return (0 = 64 KiB, capped at 4 MiB)"},
		},
		Validate: func(b Bound) error {
			if mb := uintOf(b.Flags["max-bytes"]); uint64(mb) > math.MaxUint32 {
				return fmt.Errorf("server log: --max-bytes %d is out of range", mb)
			}
			return nil
		},
		Examples: []string{"server log", "server log --max-bytes 16384", "server log --offset 0 --max-bytes 4096"},
	},

	// --- server-defined actions (2026-11-26-grant-conditions-and-bound-enrollment-design.md, C8, C13) ---
	{
		Path:          []string{"action", "new"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#actions-modal"}, {Surface: TUI, At: "tui/actions_modal.go:ActionsModal"}},
		WebUIDispatch: WebUIDispatch{Fn: "actionPut"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"define a server-defined action (the command an ActionSet grant may run)"}, TUI: {"define a server-defined action (the command an ActionSet grant may run)"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ActionPut},
		Notes: []string{
			"define a named command the server keeps; a grant can then name it with",
			"--grant-condition exec_run=actions:<id>, and its holder runs only that command (exec --action)",
			"the program (the first word) is always literal; a param value is always one whole argument",
			"needs action_admin",
		},
		Action:          "ActionPutAction",
		Const:           map[string]string{"Sub": "new"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags:           actionPutFlags(true, ""),
		Trailing: &Trailing{Name: "template", List: true, AfterSeparator: true, Required: true, FieldArgs: "Template",
			Reason: actionTemplateHelp},
		Examples: []string{
			"action new --name deploy --param env=choice:staging,prod --param ref=token -- ./deploy.sh --env {env} --ref {ref}",
		},
	},
	{
		Path:          []string{"action", "edit"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#actions-modal"}, {Surface: TUI, At: "tui/actions_modal.go:ActionsModal"}},
		WebUIDispatch: WebUIDispatch{Fn: "actionPut"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"replace an action's definition; refused unless you could re-grant every holder"}, TUI: {"replace an action's definition; refused unless you could re-grant every holder"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ActionList, protocol.TaskControlKind_ActionPut},
		Notes: []string{
			"replace an action's definition: the params and the command are given whole, as on new;",
			"--name and --description keep the current ones when omitted",
			"--revision is the one you read (`action ls`): an edit of an older one is refused",
			"every task and schedule whose grant names the action runs the new command, so the edit",
			"is refused unless you could re-grant each of them (as caps set would need), and when",
			"your own grant names it; the operator may always edit",
			"needs action_admin",
		},
		Action:          "ActionPutAction",
		Const:           map[string]string{"Sub": "edit"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "action", Type: ArgString, Field: "Ref"}},
		Flags: append(actionPutFlags(false, " (default: keep the current name)"),
			Flag{Name: "revision", Type: FlagUint, Default: uint(0), Field: "Revision", FieldType: "uint32", Required: true,
				Help: "the revision being edited, from `action ls`"}),
		Trailing: &Trailing{Name: "template", List: true, AfterSeparator: true, Required: true, FieldArgs: "Template",
			Reason: actionTemplateHelp},
		Examples: []string{"action edit --revision 1 --param env=choice:staging,prod deploy -- ./deploy.sh --env {env}"},
	},
	{
		Path:          []string{"action", "rm"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#actions-modal"}, {Surface: TUI, At: "tui/actions_modal.go:ActionsModal"}},
		WebUIDispatch: WebUIDispatch{Fn: "actionRemove"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"delete a server-defined action"}, TUI: {"delete a server-defined action"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ActionList, protocol.TaskControlKind_ActionRemove},
		Notes: []string{
			"delete an action, by name or id; a grant naming it then runs nothing",
			"needs action_admin",
		},
		Action:          "ActionRemoveAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "action", Type: ArgString, Field: "Ref"}},
		Examples:        []string{"action rm deploy"},
	},
	{
		Path:          []string{"action", "ls"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#actions-modal"}, {Surface: TUI, At: "tui/actions_modal.go:ActionsModal"}},
		WebUIDispatch: WebUIDispatch{Fn: "actionList"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list the server's actions: full id, name, revision, command, params"}, TUI: {"list the server's actions: full id, name, revision, command, params"}},
		MCP:           &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ActionList},
		Notes: []string{
			"list the server's actions: full id (the form --grant-condition takes), name, revision,",
			"the command each runs and its params; then the number of actions",
			"needs action_admin or exec_run",
		},
		Action:          "ActionListAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI and WebUI answer into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per action"},
		},
		Examples: []string{"action ls", "action ls --json"},
	},

	// --- runner keys (2026-10-27-runner-enrollment-design.md) ---
	{
		Path:          []string{"runner", "enroll"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_RunnerEnroll},
		WebUIDispatch: WebUIDispatch{Fn: "runnerEnroll"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"enroll a runner's public key so a runner holding it may register"}, TUI: {"enroll a runner's public key so a runner holding it may register"}},
		Notes: []string{
			"enroll a runner's public key: a runner signing with it may register",
			"PUBKEY is 64 hex, printed by `agent-runner --print-pubkey` on the runner host",
			"one key serves every slot that reads the same key file (by default, every",
			"slot one user runs on one machine)",
			"an already enrolled key keeps its record; --label replaces its label",
			"--bind ID,... binds the key to those tasks: a runner with it takes only them,",
			"and no new foreground open or schedule not bound to one of them; fixed at enroll",
			"(unenroll + enroll to change it)",
			"needs runner_enroll: global for an unbound key, else over every --bind task",
		},
		Action:          "RunnerEnrollAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "pubkey", Type: ArgString, Field: "PubKey"}},
		Flags: []Flag{
			{Name: "label", Type: FlagString, Default: "", Field: "Label",
				Help: "a name for the key, shown by `runner keys` and on runner rows (empty keeps an enrolled key's label)"},
			{Name: "bind", Type: FlagString, Default: "", Field: "Bind",
				FieldType: "[]protocol.TaskID", Convert: "ParseBindFlag",
				Help: "the tasks a runner with this key may take, as ID[,ID...] (full 32-hex ids, at most 16); omitted = unbound, which needs runner_enroll global"},
			{Name: "serves", Type: FlagString, Default: "", Field: "Serves",
				FieldType: "[]string", Convert: "ParseServes",
				Help: "whose tasks it takes: operator and users' names or ids, comma-separated; omitted = the operator's for a new key, unchanged for an enrolled one; operator only"},
		},
		Examples: []string{
			"runner enroll 3f9c01ab7e2d4c5a9b8f6e1d0c2b3a4958675a4b3c2d1e0f9a8b7c6d5e4f3a2b --label host1",
			"runner enroll 3f9c01ab7e2d4c5a9b8f6e1d0c2b3a4958675a4b3c2d1e0f9a8b7c6d5e4f3a2b --label vm-T --bind 0123456789abcdef0123456789abcdef",
		},
	},
	{
		Path:          []string{"runner", "keys"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_RunnerKeys},
		WebUIDispatch: WebUIDispatch{Fn: "runnerKeys"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list enrolled runner keys and the runners on each"}, TUI: {"list enrolled runner keys and the runners on each"}},
		Notes: []string{
			"list enrolled runner keys: label, when and by whom each was enrolled,",
			"and the runners registered with it right now; then the number of keys",
			"needs runner_enroll",
		},
		Action:          "RunnerKeysAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI and WebUI answer into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per key"},
		},
		Examples: []string{"runner keys", "runner keys --json"},
	},
	{
		Path:          []string{"runner", "serves"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runners.js:RunnerCard"}, {Surface: TUI, At: "tui/users.go:ServesPicker"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_RunnerServes},
		WebUIDispatch: WebUIDispatch{Fn: "runnerServes"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"say whose tasks the runners on an enrolled key take"}, TUI: {"say whose tasks the runners on an enrolled key take"}},
		Notes: []string{
			"say whose tasks the runners on an enrolled key take: operator, and users by name or id, comma-separated. The list replaces the one it had, from the next task placed; what runs now goes on. Operator only",
			"a key is named by a unique prefix of at least 8 hex (runner keys). One with no list serves the operator only",
			"a user's agents can read what is on the machine they run on, so give a user a runner of their own",
		},
		Action:          "RunnerServesAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args: []Arg{{Name: "key-prefix", Type: ArgString, Field: "Prefix"},
			{Name: "owners", Type: ArgString, Field: "Serves"}},
		Validate: func(b Bound) error {
			if len(b.Args) > 1 {
				if _, err := ParseServes(b.Args[1]); err != nil {
					return fmt.Errorf("runner serves: %w", err)
				}
			}
			return nil
		},
		Examples: []string{"runner serves 3f9c01ab alice", "runner serves 3f9c01ab operator,alice"},
	},
	{
		Path:          []string{"runner", "unenroll"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerUnenroll},
		WebUIDispatch: WebUIDispatch{Fn: "runnerUnenroll"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"remove an enrolled runner key; --force if runners use it"}, TUI: {"remove an enrolled runner key; --force if runners use it"}},
		Notes: []string{
			"remove an enrolled key, named by a unique prefix of at least 8 hex",
			"refused while a runner uses it, listing those runners; --force closes",
			"them (their tasks end as on any runner death)",
			"prints the removed key in full and the `runner enroll` that restores it",
			"needs runner_enroll",
		},
		Action:          "RunnerUnenrollAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "key-prefix", Type: ArgString, Field: "Prefix"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "remove the key even though runners use it, closing their connections"},
		},
		Examples: []string{"runner unenroll 3f9c01ab", "runner unenroll 3f9c01ab --force"},
	},

	// --- dial records and kick (2026-11-04-persistent-reverse-dial-and-runner-kick-design.md) ---
	{
		Path:          []string{"runner", "dial", "add"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerDialAdd},
		WebUIDispatch: WebUIDispatch{Fn: "runnerDialAdd"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"have the server keep dialing a listening runner, across drops and its own restarts"}, TUI: {"have the server keep dialing a listening runner, across drops and its own restarts"}},
		Notes: []string{
			"store a dial record: the server dials the runner (agent-runner --listen)",
			"now, again whenever the connection ends, and after its own restart",
			"CANDIDATES is a comma-separated list tried in order on every attempt,",
			"as --server-cid is; a host name is re-resolved each time",
			"--key binds the record to an enrolled key: a runner on any other key is",
			"refused, and runner unenroll of the key removes the record",
			"a candidate may also be a URL, ws://host[:port]/path or wss://host[:port]/path,",
			"for a runner behind a front that routes by host name or path (a CDN edge,",
			"a virtual host, a path-routing proxy): the path is required, a query is not",
			"supported, and the URL is shown by runner dial ls and ls, so it must not",
			"carry a credential; URLs are for dial records only",
			"--via-record ID makes the record reach its runner through the runner of",
			"another dial record (ID, as runner dial ls prints it), so the runner",
			"stays registered across restarts of the relay, of the runner and of the",
			"server: the relay record may itself go through another record (a chain",
			"of any length), CANDIDATES must be literal host:port-* addresses the relay",
			"runner can reach, and the key must be the runner's own; while the relay",
			"record has no runner the record waits",
			"(waiting for relay record ID); runner dial rm of the relay record is",
			"refused while records depend on it, runner kick of its runner and",
			"runner unenroll remove them too",
			"needs runner_admin",
		},
		Action:          "RunnerDialAddAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "candidates", Type: ArgString, Field: "Candidates"}},
		Flags: []Flag{
			{Name: "key", Type: FlagString, Default: "", Field: "Key", Required: true,
				Help: "the enrolled key the runner signs with: a unique prefix of at least 8 hex (see runner keys)"},
			{Name: "label", Type: FlagString, Default: "", Field: "Label",
				Help: "a name for the record, shown by runner dial ls (at most 64 bytes)"},
			{Name: "via-record", Type: FlagString, Default: "", Field: "ViaRecord",
				Help: "reach the runner through the runner of this dial record (8 hex, see runner dial ls); without it the record dials its runner directly"},
		},
		Examples: []string{"runner dial add ws:runner.example:8540-* --key 3f9c01ab --label aws",
			"runner dial add wss://agent-1.example.com/ws --key 3f9c01ab --label edge-1",
			"runner dial add ws:192.0.2.5:7541-* --key 3f9c01ab --label guest --via-record 3fa9c012"},
	},
	{
		Path:          []string{"runner", "dial", "ls"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerDialList},
		WebUIDispatch: WebUIDispatch{Fn: "runnerDialList"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"list dial records: connected, dialing, waiting (when and why), or duplicate"}, TUI: {"list dial records: connected, dialing, waiting (when and why), or duplicate"}},
		Notes: []string{
			"list dial records: state, the runner connected through each, the",
			"candidate that answered, and for a waiting one the next attempt and",
			"the last error; then the number of records",
			"needs runner_admin",
		},
		Action:          "RunnerDialListAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI and WebUI answer into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per record"},
		},
		Examples: []string{"runner dial ls", "runner dial ls --json"},
	},
	{
		Path:          []string{"runner", "dial", "rm"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#runner-keys-modal"}, {Surface: TUI, At: "tui/runner_keys_modal.go:RunnerKeysModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerDialRemove},
		WebUIDispatch: WebUIDispatch{Fn: "runnerDialRemove"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"stop re-dialing a runner; its live connection stays"}, TUI: {"stop re-dialing a runner; its live connection stays"}},
		Notes: []string{
			"remove a dial record by its id (8 hex, from runner dial ls)",
			"stops re-dialing; the live connection stays — runner kick to disconnect",
			"refused while other records reach their runners through this one",
			"(--via-record; runner dial ls shows via_record=): remove those first",
			"needs runner_admin",
		},
		Action:          "RunnerDialRemoveAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "id", Type: ArgString, Field: "ID"}},
		Examples:        []string{"runner dial rm 3fa9c012"},
	},
	{
		Path:          []string{"runner", "kick"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/main.js:kickRunner"}, {Surface: TUI, At: "tui/actions.go:onRunnerKick"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerKick},
		WebUIDispatch: WebUIDispatch{Fn: "runnerKick"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"make one runner leave: it ends its tasks and exits"}, TUI: {"make one runner leave: it ends its tasks and exits"}},
		Notes: []string{
			"make one runner leave, named by 8-32 hex of its identity (the id= column):",
			"it ends its tasks and the process exits; a dial record that would bring",
			"it back is removed first, and so are the records that reach their runners",
			"through it (--via-record), which the end of its connection ends too: the",
			"tasks of those runners count as its own. Refused while any runs tasks unless --force",
			"the runner exits; it returns after its host restarts unless its key is unenrolled",
			"needs runner_enroll",
		},
		Action:          "RunnerKickAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-id", Type: ArgString, Field: "RunnerID"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "kick it even though it runs tasks, which end as on any runner death"},
		},
		Examples: []string{"runner kick 83e97d9c", "runner kick 83e97d9c --force"},
	},
	{
		Path:          []string{"runner", "drain"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runners.js:RunnerCard"}, {Surface: TUI, At: "tui/actions.go:onRunnerDrain"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerDrain},
		WebUIDispatch: WebUIDispatch{Fn: "runnerDrain"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"give one runner no new task, before a restart of it; what it runs goes on"}, TUI: {"give one runner no new task, before a restart of it; what it runs goes on"}},
		Notes: []string{
			"give one runner no new task, before a restart of it; what it runs goes on.",
			"runner-id is 8-32 hex of its identity (the id= column). The answer and its row in ls",
			"(Draining, tasks=) say how many tasks are left. An open or resume that names it, and one no other runner could take,",
			"is refused runner_draining; a --background one that names no runner waits",
			"(wait=runner_draining), as one already queued does.",
			"--off gives it tasks again; so does its restart, which makes it another runner. A",
			"dropped connection does not; a restart of the server does: drain it again then.",
			"Runners relayed through it are not drained with it.",
			"needs runner_enroll",
		},
		Action:          "RunnerDrainAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-id", Type: ArgString, Field: "RunnerID"}},
		Flags: []Flag{
			{Name: "off", Type: FlagBool, Default: false, Field: "Off",
				Help: "give it new tasks again"},
		},
		Examples: []string{"runner drain 83e97d9c", "runner drain 83e97d9c --off"},
	},
	{
		Path:          []string{"runner", "reach"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/runner_reach.go:onRunnerReach"}},
		// Not in the WebUI: a browser has no udp and cannot check a path. Its runner card shows the last outcome others got.
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_PrepareDirect, protocol.TaskControlKind_RunnerReach, protocol.TaskControlKind_DirectOutcome},
		SurfaceNotes: map[Surface][]string{TUI: {"try which routes reach a runner from this machine"}},
		Notes: []string{
			"try which routes (--route) reach the runners named, or all without a name; carries nothing",
			"splice, forwarded: ok unless the runner's setting refuses splice. forwarded's time is the round",
			"trip to the server plus the server's to the runner, left out while the server has none",
			"direct: the checks a --route direct transfer makes, at most 6 s. ok, with the round trip and the",
			"kind of address that answered; none: nothing answered; refused: by the runner's setting;",
			"old-build: update the runner first; failed: not tried to the end, the note says why",
			"each end and the server learn the other's addresses, local ones included",
			"ls keeps the last outcome per client address as the server sees it (routes=)",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label; without",
			"runner_view, all 32",
			"needs a capability that names a route (file_read, file_write, or a forward_* but forward_tap)",
			"over a task on that runner",
		},
		Action:          "RunnerReachAction",
		CmdlineSurfaces: CLI | TUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Variadic: true, Field: "Runners"}},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI answers into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per runner, with every address tried and its round trip"},
		},
		Examples: []string{"runner reach", "runner reach 83e97d9c gate-1", "runner reach --json"},
	},
	{
		Path:          []string{"runner", "update"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runners.js:RunnerCard"}, {Surface: TUI, At: "tui/maint_modal.go:MaintModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerUpdate},
		WebUIDispatch: WebUIDispatch{Fn: "runnerUpdate"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"update one runner's machine: the runner that can update it runs the command its roots file names"}, TUI: {"update one runner's machine: the runner that can update it runs the command its roots file names"}},
		Notes: []string{
			"update the machine of one runner, named by 8-32 hex of its identity (the id= column):",
			"the connected runner whose roots file has an update entry for that machine",
			"(update= in ls) runs the command the entry names; the server sends no command.",
			"Every runner of the machine's key restarts with it, so their tasks count:",
			"refused while any runs tasks unless --force. How it ends arrives as",
			"notifications: the command's exit, then the runner back on its new build",
			"needs runner_maint: global for a runner on an unbound key, or a runners: condition",
			"naming the runner with update",
		},
		Action:          "RunnerUpdateAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-id", Type: ArgString, Field: "RunnerID"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "update it even though runners of its machine run tasks, which end as on any runner restart"},
		},
		Examples: []string{"runner update 83e97d9c", "runner update 83e97d9c --force"},
	},
	{
		Path:          []string{"runner", "maint"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runners.js:MaintMenu"}, {Surface: TUI, At: "tui/maint_modal.go:MaintModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerMaint},
		WebUIDispatch: WebUIDispatch{Fn: "runnerMaint"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"run one of a runner machine's maintenance operations, from the list its updater's roots file offers"}, TUI: {"run one of a runner machine's maintenance operations, from the list its updater's roots file offers"}},
		Notes: []string{
			"run a named maintenance operation of one runner's machine, the runner named by",
			"8-32 hex of its identity (the id= column): the connected runner whose roots file",
			"has update entries for that machine (maint= in ls) runs the command the entry",
			"names; the server sends no command. Without a name: the operations it offers.",
			"Only an operation that restarts the machine's runners (restarts=true, the default)",
			"is refused while they run tasks unless --force. How it ends shows on the row",
			"(last_<name>= in ls). runner update is runner maint ... update. needs runner_maint:",
			"global for a runner on an unbound key, or a runners: condition naming the runner and",
			"the operation",
		},
		Action:          "RunnerMaintAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-id", Type: ArgString, Field: "RunnerID"}, {Name: "name", Type: ArgString, Field: "Name", Optional: true}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "run a restarting operation even though runners of its machine run tasks, which end as on any runner restart"},
		},
		Examples: []string{"runner maint 83e97d9c", "runner maint 83e97d9c helpers", "runner maint 83e97d9c update --force"},
	},
	{
		Path:          []string{"runner", "roots", "add"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runner_roots.js:RootsDialog"}, {Surface: TUI, At: "tui/roots_modal.go:RootsModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerRootsEdit},
		WebUIDispatch: WebUIDispatch{Fn: "runnerRootsAdd"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"add a repository to a runner's roots file; in use at once"}, TUI: {"add a repository to a runner's roots file; in use at once"}},
		Notes: []string{
			"add a repository to a runner: it is written into the runner's roots file and in use at once, no restart.",
			"<path> is an absolute path on the runner's machine: an existing directory not listed yet and, with worktree=on,",
			"the top of a git work tree or a bare repository with a commit.",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label when one key has it.",
			"Only a runner whose roots file says \"remote_edit\": true takes it (remote_edit= in ls); that key is",
			"written on its machine, after the runner is updated. Its update entries cannot be changed from here.",
			"needs runner_edit, global for a runner on an unbound key",
		},
		Action:          "RunnerRootsAddAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Field: "Runner"}, {Name: "path", Type: ArgString, Field: "Path"}},
		Flags: []Flag{
			{Name: "worktree", Type: FlagString, Default: "", Field: "Worktree", OneOf: []string{"on", "off"},
				Help: "on: a task there gets a git worktree of its own; off: it runs in the directory itself. Not named: on"},
			{Name: "inject", Type: FlagString, Default: "", Field: "Inject", OneOf: []string{"on", "off"},
				Help: "on: a task there gets the harness settings and skills. Not named: as worktree"},
		},
		Examples: []string{"runner roots add gate-1 /srv/repo", "runner roots add --worktree=off --inject=on 83e97d9c /srv/data"},
	},
	{
		Path:          []string{"runner", "roots", "set"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runner_roots.js:RootsDialog"}, {Surface: TUI, At: "tui/roots_modal.go:RootsModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerRootsEdit},
		WebUIDispatch: WebUIDispatch{Fn: "runnerRootsSet"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"change a listed root of a runner: worktree and injection"}, TUI: {"change a listed root of a runner: worktree and injection"}},
		Notes: []string{
			"change a listed root: whether its tasks get a git worktree, and the harness settings and skills.",
			"A switch that is not named keeps its value. A task that runs or resumes keeps the mode it was opened with.",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label when one key has it.",
			"Only a runner whose roots file says \"remote_edit\": true takes it (remote_edit= in ls); that key is",
			"written on its machine, after the runner is updated. Its update entries cannot be changed from here.",
			"needs runner_edit, global for a runner on an unbound key",
		},
		Action:          "RunnerRootsSetAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Field: "Runner"}, {Name: "path", Type: ArgString, Field: "Path"}},
		Flags: []Flag{
			{Name: "worktree", Type: FlagString, Default: "", Field: "Worktree", OneOf: []string{"on", "off"},
				Help: "on: a task there gets a git worktree of its own; off: it runs in the directory itself. Not named: as it is"},
			{Name: "inject", Type: FlagString, Default: "", Field: "Inject", OneOf: []string{"on", "off"},
				Help: "on: a task there gets the harness settings and skills. Not named: as it is"},
		},
		Examples: []string{"runner roots set --worktree=off gate-1 /srv/repo", "runner roots set --inject=off 83e97d9c /srv/data"},
	},
	{
		Path:          []string{"runner", "roots", "rm"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runner_roots.js:RootsDialog"}, {Surface: TUI, At: "tui/roots_modal.go:RootsModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerRootsEdit},
		WebUIDispatch: WebUIDispatch{Fn: "runnerRootsRemove"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"remove a root from a runner; its directory and running tasks stay"}, TUI: {"remove a root from a runner; its directory and running tasks stay"}},
		Notes: []string{
			"remove a root from a runner: no new task opens there, and the tasks that run there go on.",
			"The directory is not touched. The last root cannot be removed.",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label when one key has it.",
			"Only a runner whose roots file says \"remote_edit\": true takes it (remote_edit= in ls); that key is",
			"written on its machine, after the runner is updated. Its update entries cannot be changed from here.",
			"needs runner_edit, global for a runner on an unbound key",
		},
		Action:          "RunnerRootsRemoveAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Field: "Runner"}, {Name: "path", Type: ArgString, Field: "Path"}},
		Examples:        []string{"runner roots rm gate-1 /srv/repo"},
	},
	{
		Path:          []string{"runner", "max-tasks"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runner_roots.js:RootsDialog"}, {Surface: TUI, At: "tui/roots_modal.go:RootsModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerRootsEdit},
		WebUIDispatch: WebUIDispatch{Fn: "runnerMaxTasks"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"set how many tasks a runner runs at once"}, TUI: {"set how many tasks a runner runs at once"}},
		Notes: []string{
			"set how many tasks a runner runs at once (1-8192): max_tasks in its roots file, in use at once.",
			"Tasks above a lowered number go on; no new one starts until there is room.",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label when one key has it.",
			"Only a runner whose roots file says \"remote_edit\": true takes it (remote_edit= in ls); that key is",
			"written on its machine, after the runner is updated. Its update entries cannot be changed from here.",
			"needs runner_edit, global for a runner on an unbound key",
		},
		Action:          "RunnerMaxTasksAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Field: "Runner"}, {Name: "n", Type: ArgUint, Field: "N"}},
		Examples:        []string{"runner max-tasks gate-1 8"},
	},
	{
		Path:          []string{"runner", "file-and-forward-routes"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runner_roots.js:RootsDialog"}, {Surface: TUI, At: "tui/roots_modal.go:RootsModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RunnerRootsEdit},
		WebUIDispatch: WebUIDispatch{Fn: "runnerDataRoutes"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"set which routes a runner takes for file transfers and port forwards"}, TUI: {"set which routes a runner takes for file transfers and port forwards"}},
		Notes: []string{
			"set which routes the runner takes for file transfers and port forwards (their --route), and for nothing else:",
			"terminals, exec and git still pass through the server, which can read them, whatever this says.",
			"any (the default) refuses none; no-direct refuses direct, so it takes no client's own connection;",
			"no-splice refuses splice, so the server cannot read them (a browser's file view, preview and pane use splice).",
			"It is file_and_forward_routes in the runner's roots file, and the runner itself refuses; in use at once. A standing",
			"forward it now refuses is ended; a transfer, and a connection through the server, already open runs to its end.",
			"A runner build from before this setting refuses the key and does not start: remove it before going back to one.",
			"<runner> is 8-32 hex of its identity (the id= column of ls), or its key's label when one key has it.",
			"Only a runner whose roots file says \"remote_edit\": true takes it (remote_edit= in ls); that key is",
			"written on its machine, after the runner is updated.",
			"needs runner_edit, global for a runner on an unbound key",
		},
		Action:          "RunnerDataRoutesAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner", Type: ArgString, Field: "Runner"}, {Name: "any|no-direct|no-splice", Type: ArgString, Field: "Routes"}},
		Examples:        []string{"runner file-and-forward-routes gate-1 no-splice"},
	},
	{
		Path:          []string{"server", "maint"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/next/manage/runners.js:MaintMenu"}, {Surface: TUI, At: "tui/maint_modal.go:MaintModal"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ServerMaint},
		WebUIDispatch: WebUIDispatch{Fn: "serverMaint"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"run one of the server's own maintenance operations (<data-dir>/maintenance.json)"}, TUI: {"run one of the server's own maintenance operations (<data-dir>/maintenance.json)"}},
		Notes: []string{
			"run one of the server's own maintenance operations: a command written in the",
			"server's <data-dir>/maintenance.json, on its host. Without a name: what it offers.",
			"One that restarts the server (restarts=true, the default) is refused while any task",
			"is live unless --force; a deliberate restart holds them for the next server to",
			"re-adopt. How it ends shows on the server line (last_<name>= in ls), written to the",
			"data dir so it survives the restart. needs server_maint",
		},
		Action:          "ServerMaintAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Field: "Name", Optional: true}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "run a restarting operation even though tasks are live (they are held and re-adopted)"},
		},
		Examples: []string{"server maint", "server maint update --force"},
	},
	{
		Path:          []string{"runner", "log"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#host-log-modal"}, {Surface: TUI, At: "tui/host_log_modal.go:HostLogModal"}},
		MCP:           &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_HostLog},
		WebUIDispatch: WebUIDispatch{Fn: "runnerLog"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"read a connected runner's process log as a tail or byte range (needs host_log)"}, TUI: {"read a connected runner's process log as a tail or byte range (needs host_log)"}},
		Notes: []string{
			"read a tail (default) or byte-range snapshot of one connected runner's process log",
			"RUNNER_ID is 8-32 hex of the runner's identity (the id= column of `harness-cli ls`)",
			"reads --log-file when configured on the runner, otherwise its 1 MiB in-process ring buffer",
			"needs host_log (no scope)",
		},
		Action:          "RunnerLogAction",
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "runner-id", Type: ArgString, Field: "RunnerID"}},
		Flags: []Flag{
			{Name: "offset", Type: FlagUint64, Default: uint64(0), Field: "Offset", PresenceField: "HasOffset",
				Help: "start byte offset for a range read (omitted = tail from end)"},
			{Name: "max-bytes", Type: FlagUint, Default: uint(0), Field: "MaxBytes", FieldType: "uint32",
				Help: "maximum bytes to return (0 = 64 KiB, capped at 4 MiB)"},
		},
		Validate: func(b Bound) error {
			if mb := uintOf(b.Flags["max-bytes"]); uint64(mb) > math.MaxUint32 {
				return fmt.Errorf("runner log: --max-bytes %d is out of range", mb)
			}
			return nil
		},
		Examples: []string{"runner log 83e97d9c", "runner log 83e97d9c --offset 0 --max-bytes 4096"},
	},

	// --- ssh-gateway ---
	//
	// Two shapes, not one: the CLI runs the gateway in the foreground with
	// flags, while the TUI starts and stops a background one. Declared as
	// separate paths because they are separate operations wearing one name.
	{
		Path:        []string{"ssh-gateway"},
		MCPNotATool: "it serves until interrupted: it serves ssh connections until stopped, so there is no single answer to return",
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/sshgateway.go:DoStartSSHGateway", Why: "the TUI starts and stops a background gateway (`ssh-gateway start` / `stop`); this verb runs the same gateway in the foreground"},
			{Surface: WebUI, Kind: Impossible, Why: "it listens on a TCP port of the machine it runs on, and a browser page can open no listening socket"},
		},
		Notes: []string{
			"serve ssh: `ssh -p 2222 <32-hex-task-id>@127.0.0.1` attaches to that session,",
			"so ssh config aliases, tmux and mosh reach a task with no harness binary there",
			"the user name picks the mode: bare = cowrite (evicts nobody), .control takes",
			"the seat and owns the PTY size, .view watches; .forward-host sends ssh -L / -W",
			"to the runner's host instead of where the task's agent runs",
			"Ctrl+] detaches. ssh's own ~. DISCONNECTS instead: the session survives either",
			"way, but a disconnect leaves your terminal's modes unreset (`reset` fixes it)",
			"no ssh auth on a loopback bind; --authorized-keys is REQUIRED off loopback",
			"ssh -L / -W tunnel through it: the RUNNER dials the target, and each",
			"forwarded connection is an ordinary `forward ls` row while it lasts",
			"no scp/sftp and no ssh -R: use `file push`/`file pull` and `forward -R`",
			"foreground; Ctrl-C stops it and every session it serves",
		},
		Action:          "SSHGatewayAction",
		CmdlineSurfaces: CLI,
		Flags: []Flag{
			{Name: "listen", Type: FlagString, Default: "127.0.0.1:2222", Field: "Listen",
				Help: "ssh listen host:port (no ssh auth on a loopback bind; --authorized-keys is required off loopback)"},
			{Name: "host-key", Type: FlagString, Default: "", Field: "HostKeyPath",
				Help: "ssh host key path (default: alongside the workspace config; generated on first run)"},
			{Name: "authorized-keys", Type: FlagString, Default: "", Field: "AuthorizedKeys",
				Help: "OpenSSH authorized_keys file; optional on a loopback bind, required otherwise; a line with options (restrict, from=, command=, …) is refused"},
			{Name: "low-bandwidth", Type: FlagBool, Default: false, Field: "LowBandwidth",
				Help: "every attach sends the current screen without the scrollback (for a slow link)"},
		},
		Examples: []string{"ssh-gateway", "ssh-gateway --listen 127.0.0.1:2223", "ssh-gateway --low-bandwidth"},
	},
	// The TUI's form is a different SHAPE, not the same verb with a narrower
	// flag set: the CLI runs the gateway in the foreground with flags, while
	// the TUI starts and stops a background one it hosts. Two paths, as the
	// design says -- and declared here rather than hand-parsed, which is what
	// they were: the last verb-shaped token walk in tui/cmdline.go.
	{
		Path:         []string{"ssh-gateway", "start"},
		SurfaceNotes: map[Surface][]string{TUI: {"serve ssh: `ssh -p 2222 <32-hex-task-id>@127.0.0.1` attaches; bare user = cowrite, .control takes the seat, .view watches"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/sshgateway.go:DoStartSSHGateway"},
		},
		Action:          "SSHGatewayAction",
		Const:           map[string]string{"Sub": "start"},
		CmdlineSurfaces: TUI,
		// The default is the CLI flag's, declared once: it lived here as a
		// fallback inside a hand-written parser and there as Flag.Default,
		// which is two places for one address.
		Args: []Arg{{Name: "bind-addr", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Listen",
			Default:         "127.0.0.1:2222",
			CmdlineSurfaces: TUI, SurfaceReason: "the CLI names the same address with --listen, in the foreground form"}},
		Examples: []string{"ssh-gateway start", "ssh-gateway start 127.0.0.1:2223"},
	},
	{
		// Bare `ssh-gateway` reports; declared as its own path so the family
		// answers with ONE type. It had a local type for the status form and
		// the declaration's for the other two, which is the shadowing footgun
		// exactly: two types with the same name, both satisfying Action, and a
		// `case SSHGatewayAction:` written by habit never matches.
		Path:            []string{"ssh-gateway", "status"},
		SurfaceNotes:    map[Surface][]string{TUI: {"whether it is running, and on what address"}},
		Action:          "SSHGatewayAction",
		Const:           map[string]string{"Sub": "status"},
		CmdlineSurfaces: TUI,
		Examples:        []string{"ssh-gateway status"},
	},
	{
		Path:            []string{"ssh-gateway", "stop"},
		SurfaceNotes:    map[Surface][]string{TUI: {"stop the gateway and every session it serves"}},
		Action:          "SSHGatewayAction",
		Const:           map[string]string{"Sub": "stop"},
		CmdlineSurfaces: TUI,
		Examples:        []string{"ssh-gateway stop"},
	},

	// --- workspace ---
	{
		Path: []string{"workspace", "save"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ListPortForwards},
		SurfaceNotes: map[Surface][]string{TUI: {"pick which tasks, their resume/runner/resume-prompt, their forwards and the grid (--all: no picker)"}},
		Notes: []string{
			"records every task the registry reports a forward for; --task narrows it to one.",
			"It MERGES: it ADDS forwards not yet declared and never removes one (drop one with",
			"`workspace forward rm`); task blocks it did not observe are kept, and an existing",
			"block's resume / runner / resume-prompt are never overwritten -- those are yours to hand-edit.",
			"--resume-prompt TEXT is the note an apply passes as the resumed session's initial",
			"prompt (like `session new --resume ID --prompt TEXT`), so an agent comes back and acts",
			"instead of waiting at its prompt. A profile whose resume template has no {prompt}",
			"(bash, cmd) refuses it: that task shows Failed once, then the next apply resumes it",
			"WITHOUT the text. Text is never typed into a shell.",
			"(in-process forwards -- a raw TUI pane, a WebUI preview pin -- have no local",
			"address to write down and are skipped, with a count)",
		},
		Action: "WorkspaceAction",
		Const:  map[string]string{"Sub": "save"},
		// A half-typed id would filter to nothing and record an empty
		// workspace, which reads as "this task has no forwards".
		Validate: func(b Bound) error {
			id := b.Str("task")
			if id == "" {
				return nil
			}
			if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
				return fmt.Errorf("workspace save: --task must be a 32-hex task id, got %q", id)
			}
			return nil
		},
		CmdlineSurfaces: CLI | TUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Field: "Name"}},
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "TaskID", CmdlineSurfaces: CLI,
				SurfaceReason: "the TUI picks the tasks in a picker instead of naming one on the line",
				Help:          "record only this task (32 hex); omitted = every task the registry reports a forward for"},
			{Name: "resume", Type: FlagString, Default: "continue", Field: "Resume", CmdlineSurfaces: CLI,
				SurfaceReason: "written through the TUI's picker rather than a flag",
				Help:          "no | continue | fresh — for a task block being written for the FIRST time"},
			{Name: "runner", Type: FlagString, Default: "assigned", Field: "Runner", CmdlineSurfaces: CLI,
				SurfaceReason: "written through the TUI's picker rather than a flag",
				Help:          "assigned | any — for a task block being written for the FIRST time"},
			{Name: "resume-prompt", Type: FlagString, Default: "", Field: "ResumePrompt", CmdlineSurfaces: CLI,
				SurfaceReason: "written per task in the TUI's picker (p), like --resume and --runner: the TUI line names no task for a typed value to land on",
				Help:          "one line of text an apply passes as the resumed task's initial prompt — for a task block being written for the FIRST time (bash/cmd tasks refuse it, fail once, then come back without it)"},
			{Name: "repo", Type: FlagString, Default: "", Field: "Repo", CmdlineSurfaces: CLI,
				SurfaceReason: "the TUI already knows its repo from the session",
				Help:          "repo identifier to record in the workspace"},
			{Name: "all", Type: FlagBool, Default: false, Field: "All", CmdlineSurfaces: TUI,
				SurfaceReason: "skips the TUI's task picker; the CLI has no picker to skip",
				Help:          "write every live session without opening the picker"},
		},
		Examples: []string{"workspace save dev"},
	},
	{
		Path: []string{"workspace", "rm"},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/next/manage/workspaces.js:WorkspacesView"},
		},
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspaceRm},
		SurfaceNotes: map[Surface][]string{TUI: {"delete one workspace from .harness/config"}},
		Notes: []string{
			"delete one workspace from .harness/config (other workspaces and comments kept)",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "rm"},
		CmdlineSurfaces: CLI | TUI,
		// A name is required, and there is no "the current one" shorthand:
		// deleting is the one verb here that cannot be undone by re-running it.
		Args: []Arg{{Name: "name", Type: ArgString, Field: "Name"}},
		Flags: []Flag{
			{Name: "server", Type: FlagBool, Default: false, Field: "Server",
				Help: "remove the server copy instead (needs workspace_edit); the local file is untouched"},
		},
		Examples: []string{"workspace rm dev", "workspace rm --server dev"},
	},
	{
		Path: []string{"workspace", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspaceList},
		SurfaceNotes: map[Surface][]string{TUI: {"list the workspaces in .harness/config; --server opens the copies screen (push / pull / rename / rm on a key)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/next/manage/workspaces.js:WorkspacesView"},
			{Surface: TUI, At: "tui/workspacepicker.go:WorkspacePickerModel"},
			{Surface: TUI, At: "tui/workspacecopies.go:WorkspaceCopiesModal"},
		},
		Notes: []string{
			"list the workspaces in .harness/config; --server lists the copies kept on the server",
			"(rev, task count, last update and by whom; needs workspace_view)",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "ls"},
		CmdlineSurfaces: CLI | TUI,
		Flags: []Flag{
			{Name: "server", Type: FlagBool, Default: false, Field: "Server",
				Help: "list the copies kept on the server instead (needs workspace_view)"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI,
				SurfaceReason: "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:          "with --server: the rows as a JSON array"},
		},
		Examples: []string{"workspace ls", "workspace ls --server"},
	},
	{
		Path: []string{"workspace", "show"},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/next/manage/workspaces.js:WorkspacesView"},
		},
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspacePull, protocol.TaskControlKind_WorkspaceList},
		SurfaceNotes: map[Surface][]string{TUI: {"print one workspace"}},
		Notes: []string{
			"print one workspace, or all of them when no name is given;",
			"--server prints the server copy (or every copy) instead, after a `# server copy:` line (needs workspace_view)",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "show"},
		CmdlineSurfaces: CLI | TUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Name"}},
		Flags: []Flag{
			{Name: "server", Type: FlagBool, Default: false, Field: "Server",
				Help: "print the server copy instead (needs workspace_view); writes nothing"},
		},
		Examples: []string{"workspace show", "workspace show dev", "workspace show --server dev"},
	},
	{
		Path:         []string{"workspace", "apply"},
		SurfaceNotes: map[Surface][]string{TUI: {"re-apply a workspace now (also runs on start and on every reconnect)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/workspacepicker.go:WorkspacePickerModel"},
		},
		Action: "WorkspaceAction",
		Const:  map[string]string{"Sub": "apply"},
		// TUI-only: applying establishes forwards and resumes tasks, and a
		// forward dies with the process that holds it -- so there is nothing
		// for a one-shot CLI invocation to apply. usage() says as much.
		CmdlineSurfaces: TUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Name"}},
		Examples:        []string{"workspace apply", "workspace apply dev"},
	},
	{
		Path:            []string{"workspace", "detach"},
		SurfaceNotes:    map[Surface][]string{TUI: {"stop re-applying on reconnect; --stop also stops its forwards and gateway"}},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "detach"},
		CmdlineSurfaces: TUI,
		// Takes no name on purpose: there is only ever one installed
		// workspace, and accepting a name would invite `detach other` to read
		// as "detach that one instead of mine".
		Flags: []Flag{
			{Name: "stop", Type: FlagBool, Default: false, Field: "Stop",
				Help: "also stop what the workspace started"},
		},
		Examples: []string{"workspace detach", "workspace detach --stop"},
	},
	// workspace push / pull / rename: the server-kept copies
	// (docs/superpowers/specs/2026-12-14-workspace-server-copy-design.md). The
	// local file stays the only thing a client applies; these move one
	// workspace's text between it and the server.
	{
		Path: []string{"workspace", "push"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspacePush},
		SurfaceNotes: map[Surface][]string{TUI: {"NAME defaults to the installed workspace"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/next/manage/workspaces.js:WorkspacesView"},
			{Surface: TUI, At: "tui/workspacecopies.go:WorkspaceCopiesModal"},
		},
		Notes: []string{
			"store one workspace from .harness/config on the server, so another PC can `workspace pull` it",
			"(needs workspace_edit). Refused when the server copy is not the rev this file last pulled or",
			"pushed (its server-rev key) -- another PC changed it; --force overwrites. NAME defaults to",
			"--workspace. Applying still reads only the local file.",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "push"},
		CmdlineSurfaces: CLI | TUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Name"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "overwrite the server copy even if another PC changed it since your last pull or push"},
		},
		Examples: []string{"workspace push dev", "workspace push --force dev"},
	},
	{
		Path: []string{"workspace", "pull"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspacePull},
		SurfaceNotes: map[Surface][]string{TUI: {"NAME defaults to the installed workspace; pulling it does not re-apply it (`workspace apply`)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/workspacecopies.go:WorkspaceCopiesModal"},
		},
		Notes: []string{
			"copy a workspace kept on the server into .harness/config (needs workspace_view) and record",
			"its rev as server-rev. Refused when a local workspace of that name has other content;",
			"--force replaces it, --as OTHER takes the copy under another name (not tracked: pushing",
			"OTHER stores OTHER). NAME defaults to --workspace.",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "pull"},
		CmdlineSurfaces: CLI | TUI,
		Args:            []Arg{{Name: "name", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Name"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force",
				Help: "replace a local workspace of the same name that differs"},
			{Name: "as", Type: FlagString, Default: "", Field: "As",
				Help: "write the copy under this local name instead"},
		},
		Examples: []string{"workspace pull dev", "workspace pull dev --as dev-old"},
	},
	{
		Path: []string{"workspace", "rename"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_WorkspaceRename},
		SurfaceNotes: map[Surface][]string{TUI: {"renaming the installed workspace keeps it installed under NEW"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/next/manage/workspaces.js:WorkspacesView"},
			{Surface: TUI, At: "tui/workspacecopies.go:WorkspaceCopiesModal"},
		},
		Notes: []string{
			"rename a workspace in .harness/config (every header follows; server-rev is dropped, since",
			"NEW was never pushed). --server renames the server copy instead (needs workspace_edit).",
			"Either is refused when NEW already exists there.",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "rename"},
		CmdlineSurfaces: CLI | TUI,
		Args: []Arg{{Name: "name", Type: ArgString, Field: "Name"},
			{Name: "new-name", Type: ArgString, Field: "NewName"}},
		Flags: []Flag{
			{Name: "server", Type: FlagBool, Default: false, Field: "Server",
				Help: "rename the server copy instead; the local file is untouched"},
		},
		Examples: []string{"workspace rename dev laptop", "workspace rename --server dev laptop"},
	},
	// workspace forward add/rm: one forward in or out of a workspace, without
	// re-saving the whole thing through the picker. File only, on both
	// surfaces, which is what gives the CLI a full implementation; the TUI's
	// `w` in the forwards pane is the same edit for a forward on screen.
	{
		Path: []string{"workspace", "forward", "add"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{},
		SurfaceNotes: map[Surface][]string{TUI: {"also adopts the matching running forward when <name> is the installed workspace"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/portforward.go:ForwardsModal"},
		},
		Notes: []string{
			"declare a forward for a task in .harness/config; starts nothing",
			"a missing task block is created with resume = continue, runner = assigned",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "forward-add"},
		CmdlineSurfaces: CLI | TUI,
		Args: []Arg{{Name: "name", Type: ArgString, Field: "Name"},
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		AtLeastOne: []Rule{{Flags: []string{"L", "R"}, Reason: "nothing to add or remove"}},
		Flags: []Flag{
			{Name: "L", Type: FlagString, Custom: argListValue, Field: "L",
				Help: "a -L spec to declare, as `forward` takes it (repeatable)"},
			{Name: "R", Type: FlagString, Custom: argListValue, Field: "R",
				Help: "a -R spec to declare, as `forward` takes it (repeatable)"},
			{Name: "host", Type: FlagBool, Default: false, Field: "Host",
				Help: "the forwards named here are on the runner's host (forward --host); without it, where the task's agent runs"},
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				OneOf: []string{"splice", "forwarded", "direct"},
				Help:  "the route of the forwards named here (forward --route)"},
		},
		Examples: []string{"workspace forward add dev aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -L 3000"},
	},
	{
		Path: []string{"workspace", "forward", "rm"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{},
		SurfaceNotes: map[Surface][]string{TUI: {"also releases the matching running forward when <name> is the installed workspace; it keeps running"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/portforward.go:ForwardsModal"},
		},
		Notes: []string{
			"drop a forward's declaration from .harness/config; stops nothing (the task block stays)",
		},
		Action:          "WorkspaceAction",
		Const:           map[string]string{"Sub": "forward-rm"},
		CmdlineSurfaces: CLI | TUI,
		Args: []Arg{{Name: "name", Type: ArgString, Field: "Name"},
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		AtLeastOne: []Rule{{Flags: []string{"L", "R"}, Reason: "nothing to add or remove"}},
		Flags: []Flag{
			{Name: "L", Type: FlagString, Custom: argListValue, Field: "L",
				Help: "a -L spec to drop, as `forward` takes it (repeatable)"},
			{Name: "R", Type: FlagString, Custom: argListValue, Field: "R",
				Help: "a -R spec to drop, as `forward` takes it (repeatable)"},
			{Name: "host", Type: FlagBool, Default: false, Field: "Host",
				Help: "the forwards named here are on the runner's host (forward --host); without it, where the task's agent runs"},
			{Name: "route", Type: FlagString, Default: "splice", Field: "Route",
				OneOf: []string{"splice", "forwarded", "direct"},
				Help:  "the route of the forwards named here (forward --route)"},
		},
		Examples: []string{"workspace forward rm dev aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa -L 3000"},
	},

	// --- board ---
	//
	// CLI-only: the TUI and WebUI reach the agentboard through dedicated
	// panes, not a command line. This is the family whose `purge <topic>
	// --seq N` destroyed two live messages, which is why --seq is marked as
	// widening when unset.
	{
		Path: []string{"board", "topics"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardTopics, protocol.TaskControlKind_BoardSubscribers},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-topics"},
		},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Notes: []string{
			"list every topic on the board with metadata (cap: board_observe)",
		},
		CmdlineSurfaces: CLI,
		Examples:        []string{"board topics"},
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "topics"},
	},
	{
		Path: []string{"board", "read"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardRead, protocol.TaskControlKind_BoardSubscribers, protocol.TaskControlKind_BoardArchiveRead, protocol.TaskControlKind_BoardArchives, protocol.TaskControlKind_BoardTopics},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-topics"},
		},
		Notes: []string{
			"print retained messages for <topic> (text: header + pretty payload;",
			"--json: JSON Lines, the same record shape as `agent inbox --json`; not found = exit 0)",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "read"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Optional: true, Field: "Topic"}},
		ExactlyOne:      []Rule{{Flags: []string{"topic", "archive"}}},
		Validate: func(b Bound) error {
			if b.Set["archive"] && b.Set["in-reply-to"] {
				return fmt.Errorf("board read: --in-reply-to filters a topic's ring; page an archive with --before / --limit")
			}
			// On a topic, --limit is what selects paging, so --before alone
			// would be read against the ring and ignored. An archive always
			// pages (64 unless --limit says otherwise).
			if b.Set["before"] && !b.Set["limit"] && !b.Set["archive"] {
				return fmt.Errorf("board read: --before needs --limit (--before pages, and a page has a size)")
			}
			return nil
		},
		Flags: []Flag{
			{Name: "archive", Type: FlagString, Default: "", Field: "Archive",
				Help: "read this archive (board archives lists them) instead of a topic; pages 64 at a time unless --limit"},
			{Name: "in-reply-to", Type: FlagUint64, Default: uint64(0), Field: "InReplyTo",
				Help: "only messages replying to this seq"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
			{Name: "raw", Type: FlagBool, Default: false, Field: "Raw",
				Help: "print the body bytes unescaped even on a terminal"},
			{Name: "limit", Type: FlagUint64, Default: uint64(0), Field: "Limit",
				Help: "page newest first, at most this many (max 65535); on a retained topic this reaches past the 64-message ring"},
			{Name: "before", Type: FlagUint64, Default: uint64(0), Field: "Before",
				Help: "with --limit: only messages with a seq below this one"},
		},
		Examples: []string{"board read chat.abcd1234", "board read chat.abcd1234 --json", "board read tree.<task-id>.design --limit 100 --before 4242", "board read --archive 0a1b2c3d4e5f"},
	},
	{
		Path: []string{"board", "thread"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardTopics, protocol.TaskControlKind_BoardRead},
		Notes: []string{
			"print retained messages arranged by reply chain, across topics (cap: board_observe).",
			"Roots in seq order; ORPHAN marks a reply whose parent is outside the visible set —",
			"shown at root, never hidden. Indent marks a FORK, not a reply: a message answered",
			"once keeps its parent's depth, and re=<seq> names the parent on every row.",
			"Each topic holds at most the last 64 messages, kept until 30 minutes after that",
			"topic's last publish (longer when retained: board retain).",
		},
		// Cmdline: CLI only, matching every other `board` sub-verb — neither the
		// TUI nor the WebUI has a `board` verb family to type into at all.
		CmdlineSurfaces: CLI,
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-chains-view"},
		},
		Action: "BoardAction",
		Const:  map[string]string{"Sub": "thread"},
		Flags: []Flag{
			{Name: "seq", Type: FlagUint64, Default: uint64(0), Field: "Seq",
				Help: "only the chain containing this seq; a seq outside the visible set is an error, not an empty result"},
			{Name: "task", Type: FlagString, Custom: argListValue, Field: "Tasks",
				Help: "keep chains involving ANY named task (repeatable, 32-hex id); a task matches what it sent and what landed on its chat.<id8> topic"},
			{Name: "conversation", Type: FlagString, Default: "", Field: "Conversation",
				Help: "only this conversation, by the key printed in each section header; COARSER than --seq, which is one chain of it"},
			{Name: "headers-only", Type: FlagBool, Default: false, Field: "HeadersOnly",
				Help: "print rows without bodies"},
			{Name: "raw", Type: FlagBool, Default: false, Field: "Raw",
				Help: "print the body bytes unescaped even on a terminal"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Examples: []string{"board thread", "board thread --seq 42", "board thread --task <taskid32hex> --task <taskid32hex>", "board thread --conversation 60542da9+70fbad4a"},
	},
	{
		Path: []string{"board", "subscribers"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardSubscribers},
		ModalSurfaces: []ModalSurface{
			// s inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
		},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Notes: []string{
			"list each task's subscriptions; with <topic>, only the tasks a publish there reaches (cap: board_observe)",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "subscribers"},
		// At most one, expressed as arity rather than as a check in Build:
		// MaxArgs is what the declaration already knows.
		Args:     []Arg{{Name: "topic", Type: ArgTopic, Variadic: true, MaxCount: 1, Field: "Topic"}},
		Examples: []string{"board subscribers", "board subscribers chat.abcd1234"},
	},
	{
		Path: []string{"board", "retract"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardRetract},
		ModalSurfaces: []ModalSurface{
			// w on a message inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
		},
		Notes: []string{
			"withdraw one message: gone from every agent path, still readable here until the topic ages out (cap: board_purge)",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "retract"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Field: "Topic"}},
		// Required is presence, and presence is not enough here: --seq 0 is
		// purge's "the whole topic", and withdrawing a topic-full of other
		// agents' messages on a mistyped flag is exactly the accident this
		// verb must not be able to have. There is no whole-topic retract.
		Validate: func(b Bound) error {
			if uint64Of(b.Flags["seq"]) == 0 {
				return fmt.Errorf("board retract: --seq must be non-zero (there is no whole-topic retract; `board read %s` lists the seqs)", b.Args[0])
			}
			return nil
		},
		Flags: []Flag{
			{Name: "seq", Type: FlagUint64, Default: uint64(0), Required: true, Field: "Seq",
				Help: "the message to withdraw; required — there is no whole-topic retract"},
		},
		Examples: []string{"board retract chat.abcd1234 --seq 42"},
	},
	{
		Path: []string{"board", "clear-contacts"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardContactsClear},
		ModalSurfaces: []ModalSurface{
			// x on a task or contact line in the board modal's subscribers view.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-subscribers"},
		},
		Notes: []string{
			"forget one contact of a task (--topic), or all of them; a forgotten route needs board_peer again until the task is addressed from it (cap: board_purge, scoped)",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "clear-contacts"},
		Args:            []Arg{{Name: "task", Type: ArgTaskID, Field: "Task"}},
		Flags: []Flag{
			{Name: "topic", Type: FlagString, Default: "", Field: "Topic",
				Help: "the one contact to forget; omitted forgets every contact the task holds"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON instead of text"},
		},
		Examples: []string{"board clear-contacts <taskid32hex> --topic chat.abcd1234", "board clear-contacts <taskid32hex>"},
	},
	{
		Path: []string{"board", "purge"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardPurge, protocol.TaskControlKind_BoardArchivePurge},
		ModalSurfaces: []ModalSurface{
			// x on a topic / X on a message inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-purge-topic-btn"},
		},
		Notes: []string{
			"drop the whole topic ring (seq=0) or one message by seq.",
			"Unlike retract this destroys the bytes, operator view included (cap: board_purge)",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "purge"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Optional: true, Field: "Topic"}},
		ExactlyOne:      []Rule{{Flags: []string{"topic", "archive"}}},
		Flags: []Flag{
			{Name: "archive", Type: FlagString, Default: "", Field: "Archive",
				Help: "purge from this archive instead of a topic: --seq one message, omitted the whole archive"},
			// THE flag this whole design is named after. `board purge <topic>
			// --seq N` -- the exact line the help text printed -- left --seq at
			// its zero value under stdlib parsing, which is the WHOLE-TOPIC
			// form, and destroyed two messages on a live board.
			{Name: "seq", Type: FlagUint64, Default: uint64(0), WidensIfUnset: true, Field: "Seq",
				Help: "drop one message by seq; omitted drops the whole topic ring"},
		},
		Examples: []string{"board purge chat.abcd1234", "board purge chat.abcd1234 --seq 42", "board purge --archive 0a1b2c3d4e5f --seq 42"},
	},
	{
		Path: []string{"board", "retain"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardRetain},
		ModalSurfaces: []ModalSurface{
			// t on a topic inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-retain-btn"},
		},
		Notes: []string{
			"keep <topic> past the board TTL and a server restart, on disk: --ttl <duration> counts from its last publish, --ttl forever never expires;",
			"--clear returns it to the default TTL and deletes the disk copy. chat.* topics cannot be retained.",
			"cap: board_persist; a task may retain only a topic it may publish to. board topics shows retain= by= disk=",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "retain"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Field: "Topic"}},
		AtLeastOne: []Rule{{Flags: []string{"ttl", "clear"},
			Reason: "say how long to keep it, or --clear to stop keeping it"}},
		Exclusive: []Rule{{Flags: []string{"ttl", "clear"}}},
		Flags: []Flag{
			{Name: "ttl", Type: FlagString, Default: "", Field: "TTL",
				Help: `how long to keep the topic after its last publish (a Go duration such as 72h), or "forever"`},
			{Name: "clear", Type: FlagBool, Default: false, Field: "Clear",
				Help: "stop retaining: back to the default TTL, disk copy deleted"},
		},
		Examples: []string{"board retain tree.<task-id>.design --ttl 168h", "board retain sns.timeline --ttl forever", "board retain tree.<task-id>.design --clear"},
	},
	// --- board, a topic's history: flush and archives ---
	// See docs/superpowers/specs/2026-11-02-agentboard-flush-archive-design.md.
	{
		Path: []string{"board", "flush"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardFlush},
		ModalSurfaces: []ModalSurface{
			// F on a retained topic inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-flush-btn"},
		},
		Notes: []string{
			"empty a retained topic's in-memory ring; its disk log keeps every message and a restart does not load them back.",
			"Later publishes fill the ring again. Older messages: board read <topic> --limit N, agent read --topic.",
			"cap: board_persist; a task may flush only a topic it may publish to. board topics shows flushed≤<seq>",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "flush"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Field: "Topic"}},
		Examples:        []string{"board flush sns.timeline"},
	},
	{
		Path: []string{"board", "archive"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardArchive},
		ModalSurfaces: []ModalSurface{
			// A on a topic inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-archive-btn"},
		},
		Notes: []string{
			"freeze <topic>'s history up to now into an archive nothing appends to, kept until purged:",
			"a retained topic's whole disk log, any other topic's ring. The topic is not changed. chat.* topics cannot be archived.",
			"cap: board_persist; a task may archive only a topic it may publish to",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "archive"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Field: "Topic"}},
		Examples:        []string{"board archive tree.<task-id>.design"},
	},
	{
		Path: []string{"board", "archives"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardArchives},
		ModalSurfaces: []ModalSurface{
			// v inside the board modal.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-archives-btn"},
		},
		Notes: []string{
			"list archives: id, source topic, the seq it runs through, messages, who made it, bytes on disk (cap: board_observe).",
			"Read one with board read --archive <id>, delete with board purge --archive <id>",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "archives"},
		Flags: []Flag{
			{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "only the archives of this topic"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Examples: []string{"board archives", "board archives --topic sns.timeline --json"},
	},
	// --- board, a task's standing on a topic ---
	//
	// Four verbs on one request kind (board_membership). subscribe /
	// unsubscribe touch the subscription only and grant nothing; join also
	// lets the task publish there and keeps it subscribed across a resume (and,
	// on a retained topic, a server restart); leave undoes join. See
	// docs/superpowers/specs/2026-10-31-board-membership-design.md.
	membershipVerb("subscribe",
		"subscribe <task> to <topic>, as its own agent subscribe would: only a topic the task could read itself; grants nothing (cap: board_member, scoped)"),
	membershipVerb("unsubscribe",
		"drop <task>'s subscription to <topic>; on a member it is leave (cap: board_member, scoped)"),
	membershipVerb("join",
		"make <task> a member of <topic>: subscribed, may publish there, and its posts are answered on the topic unless it names --reply-to.",
		"not chat.*, not a tree.<X>.* outside the task's lineage; a task caller joins only OTHER tasks, to a topic it may publish to without a contact (cap: board_member, scoped)"),
	membershipVerb("leave",
		"end <task>'s membership of <topic> and its subscription (cap: board_member, scoped)"),
	// --- board, thread-scoped ---
	//
	// Neither takes a <topic>, which is the visible difference from the two
	// verbs above and the whole reason these exist: a conversation spans
	// topics by construction -- each agent receives on its own
	// chat.<short-id> -- so naming one topic cannot select one conversation.
	//
	// Both carry AtLeastOne. `board thread` with no selector prints every
	// chain on the board, and a destructive twin inheriting that default
	// means "destroy the board": the --seq-left-at-zero shape recorded on
	// `board purge` above, which destroyed two messages on a live board, one
	// step wider. prune already answers this the same way.
	{
		Path: []string{"board", "retract-thread"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardTopics, protocol.TaskControlKind_BoardRead, protocol.TaskControlKind_BoardRetract},
		Notes: []string{
			"withdraw every message in ONE conversation from every agent-facing path,",
			"across all the topics it spans. They stay readable to the operator marked",
			"RETRACTED, exactly as `board retract` leaves one (cap: board_purge).",
			"No <topic>: a conversation spans topics, so naming one cannot select it.",
			"A selector is REQUIRED -- run `board thread` with the same selector first to",
			"see what this will reach.",
		},
		CmdlineSurfaces: CLI,
		ModalSurfaces: []ModalSurface{
			// w on the highlighted conversation in the chains list.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-chains-view"},
		},
		Action: "BoardAction",
		Const:  map[string]string{"Sub": "retract-thread"},
		AtLeastOne: []Rule{{Flags: []string{"seq", "task", "conversation"},
			Reason: "a bare retract-thread would withdraw every conversation on the board; say which"}},
		Flags: []Flag{
			{Name: "seq", Type: FlagUint64, Default: uint64(0), Field: "Seq",
				Help: "the chain containing this seq -- NARROWER than a conversation, so this can leave a thread half-withdrawn"},
			{Name: "task", Type: FlagString, Custom: argListValue, Field: "Tasks",
				Help: "conversations involving ANY named task (repeatable, 32-hex id); repeating UNIONS, so this also reaches what either task discussed with a third party"},
			{Name: "conversation", Type: FlagString, Default: "", Field: "Conversation",
				Help: "the key `board thread` prints in each section header -- the unit the views group by"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Examples: []string{
			"board thread --conversation 60542da9+70fbad4a",
			"board retract-thread --conversation 60542da9+70fbad4a",
			"board retract-thread --task aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	{
		Path: []string{"board", "purge-thread"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardTopics, protocol.TaskControlKind_BoardRead, protocol.TaskControlKind_BoardPurge},
		Notes: []string{
			"destroy every message in ONE conversation, across all the topics it spans,",
			"operator view included (cap: board_purge). It reaches messages retract-thread",
			"already withdrew, which is how the two are meant to be used in order.",
			"No <topic> and a REQUIRED selector, for the same reasons as retract-thread.",
			"Irreversible, and the board is the only copy: `board thread` with the same",
			"selector prints what this removes, and the WebUI chains view can export it.",
		},
		CmdlineSurfaces: CLI,
		ModalSurfaces: []ModalSurface{
			// X on the highlighted conversation in the chains list.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-chains-view"},
		},
		Action: "BoardAction",
		Const:  map[string]string{"Sub": "purge-thread"},
		AtLeastOne: []Rule{{Flags: []string{"seq", "task", "conversation"},
			Reason: "a bare purge-thread would destroy every conversation on the board; say which"}},
		Flags: []Flag{
			{Name: "seq", Type: FlagUint64, Default: uint64(0), Field: "Seq",
				Help: "the chain containing this seq -- NARROWER than a conversation, so this can leave a thread half-destroyed"},
			{Name: "task", Type: FlagString, Custom: argListValue, Field: "Tasks",
				Help: "conversations involving ANY named task (repeatable, 32-hex id); repeating UNIONS, so this also reaches what either task discussed with a third party"},
			{Name: "conversation", Type: FlagString, Default: "", Field: "Conversation",
				Help: "the key `board thread` prints in each section header -- the unit the views group by"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		},
		Examples: []string{
			"board thread --conversation 60542da9+70fbad4a",
			"board purge-thread --conversation 60542da9+70fbad4a",
		},
	},
	{
		Path: []string{"board", "send"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardSend},
		ModalSurfaces: []ModalSurface{
			// m composes on the open topic, a replies to the selected message.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-compose"},
		},
		Notes: []string{
			"publish in the OPERATOR's name: the message is stamped sender=operator (cap: board_send).",
			"--reply-to chat.operator lets the recipient answer with --in-reply-to alone; without a reply destination its reply is refused (no_reply_route).",
			"--no-wake retains the message without waking anyone; `board wake <topic>` wakes them later.",
			"--exclude-self keeps the message from the caller's own principal task; an operator with none has nothing to exclude.",
			"The body is the trailing words, or --data STRING, or --data - to read stdin.",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardSendAction",
		// The destination is a pair: a topic, or a parent the server routes
		// from. Naming neither is a send to nowhere, refused at the parse so
		// no surface dials first to find that out.
		AtLeastOne: []Rule{{Flags: []string{"topic", "in-reply-to"},
			Reason: "a send needs a destination: a topic, or the message it answers"}},
		Trailing: &Trailing{Name: "text", Field: "Positional",
			Reason: "the message body is free-form; --data or stdin are the alternatives"},
		Flags: []Flag{
			{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "agentboard topic (may be omitted with --in-reply-to)"},
			// The body's SOURCE, as on agent send: "-" is a VALUE of --data,
			// never a positional, and DataSet says whether it was typed.
			{Name: "data", Type: FlagString, Default: "-", Field: "Data", PresenceField: "DataSet",
				Help: `payload string, or "-" to read stdin`},
			{Name: "in-reply-to", Type: FlagUint64, Default: uint64(0), Field: "InReplyTo",
				Help: "seq of the message being replied to; with it, --topic may be omitted"},
			{Name: "reply-to", Type: FlagString, Default: "", Field: "ReplyTo",
				Help: "where replies to THIS message go (chat.operator to receive them on the operator surfaces)"},
			{Name: "no-retire-on-reply", Type: FlagBool, Default: false, Field: "NoRetireOnReply",
				Help: "keep this message on the board even after its recipient replies"},
			{Name: "no-wake", Type: FlagBool, Default: false, Field: "NoWake",
				Help: "retain without waking subscribers; see board wake"},
			{Name: "exclude-self", Type: FlagBool, Default: false, Field: "ExcludeSelf",
				Help: "do not deliver this message back to the caller's own task"},
		},
		Examples: []string{"board send --topic chat.abcd1234 --reply-to chat.operator please look at the failing test"},
	},
	{
		Path: []string{"board", "wake"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardWake},
		ModalSurfaces: []ModalSurface{
			// p on the open (or highlighted) topic.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			{Surface: WebUI, At: "webui/index.html#board-wake-btn"},
		},
		Notes: []string{
			"wake every task subscribed to <topic>, exactly as a publish there would; publishes nothing (cap: board_send).",
			"For after --no-wake sends. It does not check whether anything is unread.",
		},
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": "wake"},
		Args:            []Arg{{Name: "topic", Type: ArgTopic, Field: "Topic"}},
		Examples:        []string{"board wake chat.abcd1234"},
	},
	// --- spawning: session new ---
	//
	// The spawn flags are declared once (spawnFlags) so every surface gets the
	// same set. `submit` was the second spawn verb until A3 retired the
	// oneshot kind; `session new --oneshot` replaces it.
	{
		Path: []string{"session", "new"},
		MCP:  &MCPTool{SideEffect: MCPWrite, Fixed: []string{"--detach"}, Omit: []string{"detach", "x11", "x11-display", "render"}, Why: "without -d the new session takes over this process's terminal, which inside the MCP server is the JSON-RPC stream"}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OpenInteractive},
		// The WebUI's command line had no spawn verb from A3, which retired
		// `submit`, until this row reached it (operator, 2026-11-15).
		// openSession is the page's own: it routes the request the way
		// Compose's button does -- queued, detached, into the chat, or into
		// the in-page terminal -- and every one of those is a startInteractive.
		WebUIDispatch: WebUIDispatch{Fn: "openSession", Local: true},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"open/resume detachable interactive; --detach backgrounds it and prints the id"},
			WebUI: {"open/resume a session (repo/host/agent default to the Compose dropdowns, caps/scope/bound/limits to its panel; a typed flag wins); without -d it attaches the terminal above"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/actions.go:onSession"},
			// s: a detached --oneshot (A3), where it used to submit.
			{Surface: TUI, At: "tui/popup.go:PopupModel"},
			// Compose builds a session-new request, its one-shot checkbox
			// included (A3).
			{Surface: WebUI, At: "webui/index.html#compose"},
			// N, and a resume key on a background task (A-D15).
			{Surface: TUI, At: "tui/bgform.go:BgFormModel"},
			{Surface: WebUI, At: "webui/index.html#open-detachable"},
		},
		Notes: []string{
			"open a detachable interactive PTY session (--repo: HARNESS_REPO_PATH)",
			"-d / --detach: start the session and exit immediately (don't attach the terminal)",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Action:          "SpawnAction",
		Const:           map[string]string{"Kind": "session-new"},
		Flags:           spawnFlags(spawnSessionNew),
		Exclusive:       spawnExclusive(spawnSessionNew),
		Requires:        spawnRequires(spawnSessionNew),
		Validate: func(b Bound) error {
			if err := spawnValidate(b); err != nil {
				return fmt.Errorf("session new: %w", err)
			}
			return nil
		},
		Examples: []string{"session new --repo /r", "session new --repo /r -d"},
	},
	// --- the six Trailing verbs ---
	//
	// Their trailing words are literal text, so a '-'-leading word cannot be
	// told from a flag and the parse CANNOT permute. Six, not the four on
	// cli/flagorder_test.go's allowlist: `agent send` and `agent dispatch`
	// take a joined-positional payload too, and were invisible to that guard
	// because they read their positionals inside resolvePayload rather than
	// off the FlagSet.
	{
		Path: []string{"session", "send"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/grid.go:GridModel", Why: "a grid tile attaches cowrite, the mode this verb attaches in, and keys typed into the focused tile reach the PTY"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#session-grid-body", Why: "a grid tile attaches cowrite, the mode this verb attaches in, and keys typed into the focused tile reach the PTY"},
		},
		Notes: []string{
			"inject input into a session (co-writer attach, no takeover); pair with snapshot to drive it statelessly",
			"flags must precede <task-id>; everything after it is joined with spaces and sent literally",
			"the text render drops SGR: a FAINT placeholder in an input box (e.g. Claude Code's suggested next prompt) reads exactly like typed input; with --snapshot, check with --style before reporting it as input — see `harness-cli skill session-debugging`",
		},
		CmdlineSurfaces: CLI,
		Action:          "SendAction",
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// Optional with --resize: sizing, the repaint it forces and the
		// --snapshot capture of it in one call is the documented way to read
		// a full-screen program (session-debugging skill), and it types
		// nothing. Requiring the text broke that call on 2026-09-03.
		Trailing: &Trailing{Name: "text", Field: "Text", Required: true, UnlessFlag: "resize",
			Reason: "the literal text to type into the PTY"},
		// The snapshot knobs only mean something with --snapshot. Naming one
		// without it is refused rather than ignored: a caller who asked for 80
		// columns and silently got the default is debugging the wrong thing.
		//
		// --settle-ms LEFT this group on 2026-09-18. Every other member shapes
		// a RENDER, so with no render there is nothing for it to take effect
		// on; settle-ms is a duration, and time passes whether or not the
		// screen is photographed. It was refused for years on the reasoning
		// above, which the group's own test states as "a typed option either
		// takes effect or errors" — and that rule is what moved it out rather
		// than what kept it in: it can take effect, so it does.
		Requires: []Requirement{{
			Flags: []string{"rows", "cols", "style", "color", "json",
				"ansi", "without-synth", "detect", "detect-agent"},
			Needs: "snapshot",
		}},
		Flags: []Flag{
			// THE pair this design's alias rule exists for. --enter appends a
			// carriage return; -e interprets backslash escapes. They are two
			// flags, not a long form and its short form, and merging them
			// would turn `session send -e '...'` into a spurious Enter typed
			// into a live PTY -- while compiling and reviewing cleanly.
			{Name: "enter", Type: FlagBool, Default: false, Field: "Enter",
				Help: "append a carriage return (Enter) after the text — i.e. actually submit it"},
			{Name: "e", Type: FlagBool, Default: false, Field: "Interp",
				Help: `interpret backslash escapes (\n \r \t \e \xHH \\)`},
			{Name: "quiet", Type: FlagBool, Default: false, Field: "Quiet",
				Help: "suppress the one-line summary of what was sent (stderr)"},
			{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs",
				Help: "ms to let the input drain to the runner before detaching"},
			{Name: "resize", Type: FlagString, Default: "", Field: "Resize",
				Help: "before sending, set the PTY size to ROWSxCOLS (e.g. 40x150)"},
			{Name: "snapshot", Type: FlagBool, Default: false, Field: "Snapshot",
				Help: "after sending, render the session's screen to stdout"},
			{Name: "rows", Type: FlagUint, Default: uint(40), Field: "Rows", Help: "with --snapshot: fallback rows"},
			{Name: "cols", Type: FlagUint, Default: uint(120), Field: "Cols", Help: "with --snapshot: fallback cols"},
			// Default 0 rather than 1500 so "given" is readable from the value:
			// a plain send must not gain a second and a half of waiting, and
			// the snapshot path supplies the same 1500 it always did when this
			// is unset.
			{Name: "settle-ms", Type: FlagUint, Default: uint(0), Field: "SettleMs",
				Help: "ms to wait after sending, so the program has time to react " +
					"(with --snapshot this is also the window output is collected in; default 1500 there)"},
			{Name: "style", Type: FlagBool, Default: false, Field: "Style", Help: "with --snapshot: also print attribute spans"},
			{Name: "color", Type: FlagBool, Default: false, Field: "Color", Help: "with --snapshot: also print colour spans"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "with --snapshot: emit the screen as one JSON object"},
			{Name: "ansi", Type: FlagBool, Default: false, Field: "ANSI", Help: "with --snapshot: re-emit the screen WITH its colours"},
			{Name: "without-synth", Type: FlagBool, Default: false, Field: "WithoutSynth",
				Help: "with --snapshot: render only what the PTY produced, dropping the server's replay additions"},
			{Name: "detect", Type: FlagBool, Default: false, Field: "Detect",
				Help: "with --snapshot: judge the resulting state (working / blocked / idle / unknown)"},
			{Name: "detect-agent", Type: FlagString, Default: "claude", Field: "DetectAgent",
				Help: "with --detect: which agent's rule set to judge by"},
		},
		Examples: []string{
			"session send aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa hello world",
			"session send --enter aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa yes",
			`session send -e aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa line\none`,
			`session send -e --enter aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa done\t`,
		},
	},
	{
		Path: []string{"session", "exec"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		Notes: []string{
			"run one shell command line in the session's foreground shell and block until it finishes",
			"exits with the command's own code (124 timeout, 125 error, 126 foreground shell exited); needs a POSIX shell",
			"NOT `exec`, which runs its own process in the worktree with separate stdout/stderr",
			"flags must precede <task-id>; everything after it is joined with spaces as the command line",
		},
		CmdlineSurfaces: CLI,
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Action:          "SessionExecAction",
		Trailing: &Trailing{Name: "command", Field: "Cmd", Required: true,
			Reason: "the command line to run in the session's foreground shell"},
		Flags: []Flag{
			{Name: "timeout", Type: FlagDuration, Default: 30 * time.Second, Field: "Timeout",
				Help: "max wait for the command to finish before giving up (exit 124)"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				Help: `emit {"exit":N,"output":"…","timed_out":bool,"duration_ms":N} as one JSON object`},
			{Name: "exit-only", Type: FlagBool, Default: false, Field: "ExitOnly",
				Help: "print no output; only propagate the exit code"},
			{Name: "raw", Type: FlagBool, Default: false, Field: "Raw",
				Help: "return the verbatim output bytes (escape sequences intact)"},
		},
		Examples: []string{"session exec aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ls -la"},
	},
	{
		Path: []string{"session", "stream", "turn"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		WebUIDispatch: WebUIDispatch{Fn: "streamTurn"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"send a user turn (id defaults to the open chat)"}, TUI: {"send one user turn to an event-stream session"}},
		Notes: []string{
			"send one user turn to an event-stream session",
		},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// SessionAction like the rest of the family, not a type of its own:
		// the TUI dispatches the namespace on Sub, and one verb answering with
		// a different type made that verb the one that stayed hand-parsed.
		Action:   "SessionAction",
		Const:    map[string]string{"Sub": "stream-turn"},
		Trailing: &Trailing{Name: "text", Field: "Text", Required: true, Reason: "the user turn's text"},
		Flags: []Flag{
			{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs",
				Help: "ms to let the line drain to the runner before detaching"},
		},
		Examples: []string{"session stream turn aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa please continue"},
	},
	{
		Path: []string{"notify"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_Notify},
		SurfaceNotes: map[Surface][]string{TUI: {"send a notification (shows in this feed + --notify-hook egress; up to 4000 characters)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/notify.go:NotifyModel"},
		},
		Notes: []string{
			"send a notification (up to 4000 characters; refused past that)",
		},
		Action:          "NotifyAction",
		CmdlineSurfaces: CLI | TUI,
		Trailing: &Trailing{Name: "text", Field: "Text", Required: true,
			Reason: "the notification body is free-form"},
		Flags: []Flag{
			{Name: "title", Type: FlagString, Default: "", Field: "Title", Help: "short heading for the notification"},
			{Name: "level", Type: FlagString, Default: "info", Field: "Level",
				OneOf: []string{"info", "warn", "error"}, Help: "severity: info|warn|error"},
		},
		Examples: []string{"notify --level warn --title build the tree is red"},
	},
	{
		Path: []string{"progress"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ProgressSet, protocol.TaskControlKind_ProgressClear},
		// Writing a line is CLI-only (only a task's own connection may), but
		// emptying another task's line is an operator action too: the TUI key
		// and the WebUI sheet item reach that half.
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/actions.go:onProgressClear"},
			{Surface: WebUI, At: "webui/index.html#task-list"},
		},
		Notes: []string{
			"set THIS task's self-reported progress line (which task, which stage): one line, at most 256 bytes, no control characters",
			"shown in every task list beside the window title, with its age; --clear empties it",
			"writing is only from inside a task: the server writes the caller's own row and refuses an operator connection",
			"--clear --task <id> empties ANOTHER task's line: needs cancel with that task in its scope (the operator holds every bit)",
		},
		Action:          "ProgressAction",
		CmdlineSurfaces: CLI,
		Trailing: &Trailing{Name: "text", Field: "Text",
			Reason: "the progress line is free-form"},
		Flags: []Flag{
			{Name: "clear", Type: FlagBool, Default: false, Field: "Clear", Help: "empty the line instead of setting it"},
			{Name: "task", Type: FlagString, Default: "", Field: "Task", Help: "with --clear: empty this task's line instead of your own (needs cancel on it)"},
		},
		Examples: []string{"progress fixing the parser / writing tests", "progress --clear", "progress --clear --task aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path:           []string{"lifecycle"},
		MCPNotATool:    "it is a hook: it reads its event JSON from stdin, which inside the MCP server is the JSON-RPC stream",
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: "it reports the CALLING task's own state, and is written by the Claude Code, Codex, Antigravity and Kiro hooks the runner injects; a TUI or WebUI connection is the operator, which has no task, and the server refuses it (spec 2026-10-27-task-lifecycle D12)"}},
		Notes: []string{
			"report THIS task's lifecycle state; written by hooks, not called by hand or by the agent",
			"silent on stdout (or returns expected JSON for agy) and exits 0 even on failure, so a hook never disturbs the agent; failures go to stderr",
		},
		Action:          "LifecycleAction",
		CmdlineSurfaces: CLI,
		Args: []Arg{{Name: "state", Type: ArgString, Field: "State",
			OneOfArg: []string{"working", "waiting", "idle", "error"}}},
		Flags: []Flag{
			{Name: "hook", Type: FlagString, Default: "", Field: "Hook",
				Help: "the agent whose hook runs this (claude, codex, agy, or kiro): read that agent's event JSON on stdin; without it the state word alone is reported"},
		},
		Examples: []string{"lifecycle waiting", "lifecycle --hook claude idle", "lifecycle --hook codex idle", "lifecycle --hook agy idle", "lifecycle --hook kiro idle"},
	},
	{
		Path: []string{"agent", "send"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentSend},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"publish a message. The body is the trailing words, or --data STRING, or --data - to read it from stdin.",
			"A bare \"-\" is a VALUE OF --data, never a positional: `send --topic T -` publishes the one-byte body \"-\".",
			"The ok line reports bytes and source, so a body that went out wrong says so at once.",
			"delivered_to counts subscribers. On chat.operator it is always 0 and that is the reply arriving: nothing can subscribe there, and the operator reads it on the board.",
			"--reply-to R routes replies to THIS message to R instead of your own chat.<short-id>; the peer answers with --in-reply-to alone.",
			"--no-contact adds neither route to the recipient's contacts. A reply is not refused: it still passes wherever the recipient's reach allows it without the contact.",
			"--exclude-self keeps the message from yourself when you subscribe to the topic: no wake, no inbox row, not counted in delivered_to. `agent read <seq>` still shows it.",
		},
		CmdlineSurfaces: CLI,
		Action:          "AgentSendAction",
		Const:           map[string]string{"Kind": "send"},
		Trailing: &Trailing{Name: "text", Field: "Positional",
			Reason: "the message body is free-form; --data or stdin are the alternatives"},
		Flags:    agentSendFlags(false),
		Examples: []string{"agent send --topic chat.abcd1234 hello there"},
	},
	{
		Path: []string{"agent", "dispatch"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentSend, protocol.TaskControlKind_AgentWait},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"send, then block for the reply to THAT message. --reply-to R declares R as the destination AND waits there;",
			"default is your own chat.<short-id>. --timeout bounds the WHOLE call, publish ack included",
			"(scripting; NOT from an agent turn)",
		},
		CmdlineSurfaces: CLI,
		Action:          "AgentSendAction",
		Const:           map[string]string{"Kind": "dispatch"},
		Trailing: &Trailing{Name: "text", Field: "Positional",
			Reason: "the message body is free-form; --data or stdin are the alternatives"},
		Flags:    agentSendFlags(true),
		Examples: []string{"agent dispatch --topic chat.abcd1234 do the thing"},
	},
	// --- listings and catalogs ---
	{
		Path: []string{"preview"}, CmdlineSurfaces: WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "openSessionPreview", Local: true},
		SurfaceNotes: map[Surface][]string{
			WebUI: {"live screen preview of a session — click it to type (⏸/▶ pause-resume)"},
		},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#session-preview-modal"}},
		Action:        "PreviewAction",
		Args:          []Arg{{Name: "task-id", Type: ArgString, Field: "TaskID"}},
	},
	{
		// The grid grammar was ALREADY shared before this migration --
		// cli.ParseGridArgs, which the workspace config validates against so a
		// saved selection cannot name a spelling the command rejects. This
		// entry routes the command inputs through the same table as the rest;
		// the parse itself still delegates to that function.
		Path: []string{"grid"}, CmdlineSurfaces: TUI | WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "gridSet"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"live monitor grid of sessions (default: all live, 9 per page)"}, TUI: {"live session viewer over exactly these tasks (also: g for all, z/Z for the selected task's subtree); --under <id> takes that task's working set \u2014 its subtree PLUS the tasks its own scope names (ids:) \u2014 and --descendants leaves the task itself out"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/grid.go:GridModel"},
			{Surface: WebUI, At: "webui/index.html#session-grid-modal"},
		},
		Action:  "GridAction",
		Args:    []Arg{{Name: "task-id", Type: ArgTaskID, Variadic: true, Field: "IDs"}},
		Derived: []Derived{{Field: "Mode", Type: "GridScopeMode", From: "gridMode"}},
		Flags: []Flag{
			{Name: "under", Type: FlagString, Default: "", Field: "Anchor",
				Help: "the anchor whose working set to show: itself, its descendants, and the tasks its own scope names"},
			{Name: "descendants", Type: FlagBool, Default: false,
				FieldReason: "it selects a Mode rather than travelling as its own flag",
				Help:        "with --under: the descendants only, leaving the anchor out"},
		},
		Examples: []string{"grid", "grid --under aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"cancel"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_Cancel},
		WebUIDispatch: WebUIDispatch{Fn: "cancel"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"cancel a task"}, TUI: {"cancel a queued/running task"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/actions.go:onCancel"},
			// The task sheet's "✕ Cancel" item, built in JS with no id of its own.
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
		},
		Notes: []string{
			"cancel a queued/running task",
		},
		Action:   "CancelAction",
		Args:     []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Examples: []string{"cancel aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"ls"}, CmdlineSurfaces: CLI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_CapsRequestList},
		WebUIDispatch: WebUIDispatch{Fn: "list"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"refresh the snapshot and echo task rows"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/tasks.go:TasksModel"},
			{Surface: TUI, At: "tui/runners.go:RunnersModel"},
		},
		Notes: []string{
			"list runners and tasks: every task that has not ended, plus the 100 newest finished ones (--finished widens that), plus the creators of whatever is listed; --json emits one {runners,tasks,finished_omitted,runners_withheld,runners_limited,server_host_stats} object. Runners are listed only to a holder of runner_view (and the operator), whatever the caller's visibility of tasks; a runner_view conditioned to named runners lists those alone and says so (runners_limited)",
			"a task with pending caps requests carries wanted=<bits> (--json: wanted on every row, [] for none); when the caps-request list cannot be read the last line says so and --json sets caps_requests_err",
		},
		Action: "ListAction",
		// --json already carries created_by on every row, so a consumer
		// builds the tree itself; nesting the JSON to match would give the
		// same data two shapes.
		// --tree is its own order (by creator link), so it and --order
		// cannot both decide the rows.
		Exclusive: []Rule{{Flags: []string{"tree", "json"}}, {Flags: []string{"tree", "order"}},
			{Flags: []string{"parents", "filtered"}, Reason: "--filtered prints the rows the task list shows, its own parents filter included"}},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				Help: `emit a single JSON object {"runners":[...],"tasks":[...]} instead of the table`},
			{Name: "tree", Type: FlagBool, Default: false, Field: "Tree",
				Help: "order tasks by their creator link and draw the hierarchy"},
			{Name: "parents", Type: FlagBool, Default: false, Field: "Parents",
				Help: "only the tasks at a root of the creator tree that have a child (descendants= counts what is below each); with --tree, their whole trees"},
			{
				Name: "filtered", Type: FlagBool, Default: false, CmdlineSurfaces: WebUI, Field: "Filtered",
				SurfaceReason: "only the WebUI has a task-list filter pane; neither the CLI nor the TUI has a filter to honour",
				Help:          "list only the rows the task-list filter currently admits",
			},
			{
				Name: "order", Type: FlagString, Default: "", CmdlineSurfaces: CLI, Field: "Order",
				SurfaceReason: "the WebUI orders its task list with the select beside the filter chips, and the TUI with its o key",
				Help:          "order and group the tasks: created|activity|live|state|repo (default: the server's order)",
			},
			{
				Name: "finished", Type: FlagString, Default: "", CmdlineSurfaces: CLI, Field: "Finished",
				FieldType: "*uint32", Convert: "parseFinishedFlag",
				SurfaceReason: "the TUI's task table takes the same choice from its H key and the WebUI's from the button under its task list; both keep it for the polls that follow, which a one-off command line cannot",
				Help:          "how many finished tasks to list, newest first: a number or all (default 100); the tasks left out are counted on the last line",
			},
			{
				Name: "user", Type: FlagString, Default: "", CmdlineSurfaces: CLI, Field: "User",
				SurfaceReason: "the TUI's and the WebUI's task lists have a user filter of their own, kept for the polls that follow",
				Help:          "only the tasks of one user, by name or id, or operator for those no user owns; the finished count on the last line is of all tasks",
			},
		},
		Examples: []string{"ls", "ls --json", "ls --tree", "ls --parents", "ls --order state", "ls --finished all"},
	},
	{
		Path: []string{"conns"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead, Omit: []string{"follow", "watch"}, Why: "--follow streams connection events and --watch repeats the --trsf table until interrupted"}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ListConns, protocol.TaskControlKind_TrsfState},
		WebUIDispatch: WebUIDispatch{Fn: "connsView", Local: true},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/conns.go:ConnsModal"},
			// The one that started this: the verb was declared CLI and the
			// capability was on two other surfaces.
			{Surface: WebUI, At: "webui/index.html#conn-topology"},
			// The trsf reading's own surfaces. Separate rows because they are
			// separate things an operator opens: the TUI's is a mode of the
			// modal above, the WebUI's is a panel beside the topology.
			{Surface: TUI, At: "tui/conns.go:trsfColumns"},
			{Surface: WebUI, At: "webui/index.html#trsf-panel"},
		},
		SurfaceNotes: map[Surface][]string{
			TUI: {
				"`conns` opens the connections modal (the 'C' key does the same); `conns --trsf` opens it in trsf mode, which 't' toggles",
				"--watch sets the POLL interval of that mode rather than looping a printer; the modal reads while it is open and stops when it closes",
				"-f is what the modal already is -- it is populated from a snapshot and kept current by conns.status events -- so the flag opens it and adds nothing",
			},
			WebUI: {
				"`conns` shows the connections tab; `conns --trsf` also expands the trsf panel under the topology",
				"--watch sets that panel's poll interval. The panel reads only while it is expanded, so a collapsed one costs the server nothing",
				"-f is what the tab already is: the topology and the mobile list are redrawn from every snapshot poll",
			},
		},
		Notes: []string{
			"snapshot live connections; -f streams live events; --json emits JSON lines",
			"no capability is needed for the rows of connections whose principal task you can see; a runner's connection has none and is listed only to a holder of runner_view (and the operator), whatever your visibility of tasks",
			"--trsf reads each connection's congestion state instead (cwnd, srtt, in-flight, loss) AND the run loop's account of its own waiting (BLOCK%, WAIT); --runner asks a runner about its own, which needs the global view and runner_view",
			"BLOCK% is the share of the interval the loop spent parked and WAIT names what ended those parks -- timer/pacer, timer/loss, peer, or send/<reason>. The send channel is many-to-one, so its label carries the dominant PUSH reason: app (the transport was waiting on its caller), ack (the window was the constraint), self (cycling, not waiting), cwnd (congestion-blocked and revived), loss (retransmission pressure, one per lost PACKET). QUEUE is srtt-min_rtt: how much of the round trip is a queue rather than the path, which is what says whether a big cwnd is bandwidth or bufferbloat",
			"--json carries EVERY counter the answerer sent, by name, with deltas -- nothing enumerates them, so a counter added to the transport appears with no client change. A key this build does not know still appears, under a numeric fallback name, rather than being dropped. The push counts are EVENTS and do not partition the wakes",
			"every surface derives the reading through cli.TrsfSampler, so BLOCK%/WAIT/QUEUE and the absent-vs-zero rule are decided once. A surface renders the strings it is handed and does no arithmetic on a counter",
			"the delta columns need TWO readings, so all of them read '-' until the second one arrives -- immediately on the CLI's one-shot form, and for one poll interval on the TUI and the WebUI",
		},
		Action: "ConnsAction",
		// Both describe the reading, and all three surfaces used to answer a
		// `conns --runner X` with the plain connection list — the CLI by
		// silently dropping it, the other two by warning in their own
		// handlers. A cross-flag rule belongs to the verb, not to a surface:
		// stated here it is one refusal everywhere instead of three answers.
		Requires: []Requirement{{
			Flags: []string{"runner", "client", "watch"}, Needs: "trsf",
			Reason: "the connection list has no answerer to aim at and nothing to re-read",
		}},
		Flags: []Flag{
			{Name: "trsf", Type: FlagBool, Default: false, Field: "Trsf",
				Help: "report congestion state (cwnd/srtt/in-flight/loss) and where the run loop's time goes, instead of the connection list"},
			{Name: "runner", Type: FlagString, Default: "", Field: "Runner",
				Help: "with --trsf: ask this runner about its OWN transport, rather than the server about its. Needs the global view"},
			{Name: "client", Type: FlagString, Default: "", Field: "Client",
				Help: "with --trsf: ask this CLIENT connection about its own transport. The only way to see it -- a client is neither the server nor a runner, and a datagram its trsf dropped at the congestion gate never reached the client's own code as an error either. Mutually exclusive with --runner; needs the global view"},
			{Name: "watch", Type: FlagString, Default: "", Field: "Watch",
				Help: "with --trsf: re-read at this interval (e.g. 200ms) and report the DELTA. Several counters mean nothing as a single sample -- loop_iterations separates a blocked run loop from a busy-spinning one only across two reads, and BLOCK%/WAIT exist only as a delta. The CLI loops a printer; the TUI and WebUI poll their view for as long as it is open"},
			{
				Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI,
				SurfaceReason: "the other two answer with a live view, and a JSON dump is the CLI's answer shape -- stdout, to be piped or saved. Their result panes are scrolling line logs with nothing downstream of them, so the same flag there would print a wall of objects that scrolls past and cannot be piped anywhere",
				Help:          "output JSON lines instead of a table",
			},
			{Name: "follow", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Follow",
				Help: "stream live connection events (conns.status). The TUI modal and the WebUI tab already are that stream, so there the flag only opens them"},
		},
		Examples: []string{"conns", "conns -f --json", "conns --trsf --watch 1s"},
	},
	{
		// One screen over what the other verbs list in full: what needs the
		// operator, what runs, which hosts, which forwards, what the board is
		// doing (2026-11-17-overview-design.md). Computed once in
		// cli.BuildOverview; every surface prints it as given.
		Path: []string{"overview"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_ListConns, protocol.TaskControlKind_ListPortForwards, protocol.TaskControlKind_Whoami, protocol.TaskControlKind_BoardTopics, protocol.TaskControlKind_BoardRead, protocol.TaskControlKind_CapsRequestList},
		WebUIDispatch: WebUIDispatch{Fn: "overviewView", Local: true},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/overview.go:OverviewModel"},
			{Surface: WebUI, At: "webui/index.html#overview"},
		},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"`overview` opens the overview overlay (the 'V' key does the same); it re-reads conns, forwards and the board every 5s while open, and enter opens the selected row where the TUI shows it"},
			WebUI: {"`overview` shows the 概要 tab; it is refetched with the snapshot poll while it is the active tab, and a tap opens the row where the page shows it"},
		},
		Notes: []string{
			"sections: needs you, caps requests (the pending entries and the tasks waiting on them), tasks, hosts, forwards, board -- each its count and at most three rows",
			"a section whose source fails (conns, forwards, the board) prints its error; the others still print",
			"without board_observe the board is not read, so no caps request is filed for it: its line says it needs the bit (--json: board_withheld)",
			"the board rows carry the newest message's first line, escaped",
		},
		Action: "OverviewAction",
		Flags: []Flag{
			{
				Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI,
				SurfaceReason: "the other two answer with a live view, and a JSON dump is the CLI's answer shape -- stdout, to be piped or saved",
				Help:          "print the summary as JSON",
			},
		},
		Examples: []string{"overview", "overview --json"},
	},
	{
		// Machine -> runner -> task, and how each runner is reached. `conns` is
		// every connection as the server sees it, agents' included; `ls` the
		// same runners and tasks as two lists. Computed once in
		// cli.BuildTopology; every surface draws it as given.
		Path: []string{"topology"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_ListConns},
		WebUIDispatch: WebUIDispatch{Fn: "topologyView", Local: true},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/topologymodal.go:TopologyModal"},
			{Surface: WebUI, At: "webui/static/next/data/machines.js:MachinesView"},
		},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"`topology` opens the machines overlay (the '#' key does the same); it follows the task events and the snapshot, and enter opens the selected line where the TUI shows it"},
			WebUI: {"`topology` shows the 機械 screen of the new page; the old page has none and says so"},
		},
		Notes: []string{
			"a machine is the runners reporting one hostname and OS; its line has the transport, who dialed (← the runner, → the server side), active/max tasks and the runner that relays it",
			"addr is the address the server sees (a NAT's or a proxy's, when one is between), or the one the dial record names for a runner behind a relay",
			"cli, tui, webui and credential connections are listed after the machines by address, which does not say which machine they are on; `conns` has every connection",
			"? for a transport or an addr, and a note for a relay, the listing does not name; what is inferred says (inferred)",
			"live tasks only (running, detached, held); a VM is a machine of its own, and machines without a runner are not drawn",
		},
		Action: "TopologyAction",
		Flags: []Flag{
			{
				Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI,
				SurfaceReason: "the other two answer with a live view, and a JSON dump is the CLI's answer shape -- stdout, to be piped or saved",
				Help:          "print the machines, runners, tasks and clients as JSON, full ids",
			},
		},
		Examples: []string{"topology", "topology --json"},
	},
	{
		// All three surfaces. The catalog is the only place the granular
		// capabilities carry a description of what they actually gate, and it
		// used to be reachable from the CLI alone -- so a TUI or WebUI
		// operator picking chips had the names and not the sentences.
		Path: []string{"caps"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{},
		WebUIDispatch: WebUIDispatch{Fn: "capsCatalog"},
		SurfaceNotes:  map[Surface][]string{TUI: {"the capability catalog: every grantable capability and the sentence saying what it gates, plus the scope grammar"}},
		Notes: []string{
			"list the grantable --caps capability names and --scope forms",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "caps"},
		Flags:    []Flag{{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "output the capability catalog as JSON"}},
		Examples: []string{"caps", "caps --json"},
	},
	{
		// `skill ls` is this verb's own spelling of --list. It was a TOKEN
		// REWRITE in main (`if args[0] == "ls" { args[0] = "--list" }`),
		// which is the one shape a declaration cannot see: moving the CLI
		// onto the generated parser dropped it and `skill ls` started
		// looking for a skill NAMED "ls".
		//
		// Its own Const rather than a shared one, because Const values are
		// strings and --list is a bool: the two spellings reach the same
		// body through two methods, not one.
		Path: []string{"skill", "ls"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{},
		Notes: []string{
			"name every embedded skill; the same as `skill --list`",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "skill-ls"},
		Examples: []string{"skill ls"},
	},
	{
		Path: []string{"whoami"}, CmdlineSurfaces: CLI,
		// List: the caller's own row, for the bodies of its grant conditions,
		// which the whoami answer carries only as markers (grant conditions C6).
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_Whoami, protocol.TaskControlKind_List},
		Notes: []string{
			"show THIS connection's own principal + server-enforced caps and scope (no cap required)",
			"also reports which commit the SERVER is running -- the one thing nothing else on any wire carries, and the check the fleet's server-first deploy rule needs. `version` answers for the LOCAL binary, which is a different process",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "whoami"},
		Flags:    []Flag{{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "output the identity as a JSON object"}},
		Examples: []string{"whoami"},
	},
	// Three verbs the migration dispatched and never declared -- found by the
	// usage guard, not by review: usage() printed them and PathsForSurface did
	// not know them, so every completeness check passed over them.
	{
		Path: []string{"skill"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"extract", "force"}}, Sends: []protocol.TaskControlKind{},
		Notes: []string{
			"print the embedded agent skill (default: harness-cli)",
			"a skill's other files (references/, scripts/) are what a no-worktree task cannot open on disk: --files names them, `skill <name> <file>` prints one, --extract <dir> writes the whole skill as <dir>/<name>/",
		},
		Action: "CatalogAction",
		Const:  map[string]string{"Sub": "skill"},
		Args: []Arg{
			{Name: "name", Type: ArgString, Field: "Name", Optional: true},
			{Name: "file", Type: ArgString, Field: "File", Optional: true},
		},
		Exclusive: []Rule{
			{Flags: []string{"list", "files"}}, {Flags: []string{"list", "extract"}},
			{Flags: []string{"files", "extract"}},
		},
		Requires: []Requirement{{Flags: []string{"force"}, Needs: "extract"}},
		Flags: []Flag{
			{Name: "list", Aliases: []string{"l"}, Type: FlagBool, Default: false, Field: "List",
				Help: "name every embedded skill with its description instead of printing one"},
			{Name: "files", Type: FlagBool, Default: false, Field: "Files",
				Help: "name the skill's files, relative to its directory (SKILL.md included)"},
			{Name: "extract", Type: FlagString, Default: "", Field: "Extract",
				Help: "write the skill's files into the directory given, as <dir>/<name>/..., instead of printing; refuses if any already exists"},
			{Name: "force", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Force",
				Help: "with --extract: replace files that already exist"},
		},
		Examples: []string{"skill", "skill --list", "skill harness-cli",
			"skill running-parallel-workers --files", "skill running-parallel-workers references/questions.md",
			"skill running-parallel-workers --extract /tmp/skills"},
	},
	{
		Path: []string{"watch"}, CmdlineSurfaces: CLI,
		MCPNotATool: "it streams until interrupted; a tool is one request and one reply",
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/tasks.go:TasksModel", Why: "the task list applies the same task status events as they arrive (SubscribeTaskStatus); runners, issues and caps requests do the same on their own screens"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#task-list", Why: "the page runs the same cli.Watch (harness.watch) and applies each event to the task list and the runner list"},
		},
		Notes: []string{
			"stream task and runner status events",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "watch"},
		Examples: []string{"watch"},
	},
	{
		Path: []string{"notify-watch"}, CmdlineSurfaces: CLI,
		MCPNotATool: "it streams until interrupted; a tool is one request and one reply",
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/notify.go:NotifyModel", Why: "the notification pane shows the backlog and then each one as it arrives"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#notify-feed", Why: "the notification feed shows the backlog and then each one as it arrives"},
		},
		Notes: []string{
			"stream notifications (backlog + live); one human-readable line each",
			"in a task it needs notify_view, and shows the notifications from tasks in that bit's scope (forbidden without it)",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "notify-watch"},
		Examples: []string{"notify-watch"},
	},
	{
		Path: []string{"version"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{},
		Notes: []string{
			"the commit this binary \u2014 and the skills embedded in it \u2014 was built from",
			"only this binary: the server's build is the server= line of `harness-cli whoami`",
		},
		Action:   "CatalogAction",
		Const:    map[string]string{"Sub": "version"},
		Flags:    []Flag{{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "output the build stamp as a JSON object"}},
		Examples: []string{"version"},
	},
	// The MCP consumer. It is a verb so the sandbox's single bridged binary
	// already carries it; a separate binary would need its own bind mount and
	// its own copy of the dispatch. It is NOT itself a tool (an MCP server
	// cannot be reached from inside the server it serves).
	{
		Path: []string{"mcp"}, CmdlineSurfaces: CLI,
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: "it is an MCP server on its own stdin and stdout, which an MCP client starts as a child process; a TUI screen or a browser page is no process a client can start"}},
		MCPNotATool:    "it is the MCP server: a tool call cannot start the server it is served by",
		Notes: []string{
			"serve the control plane as MCP tools on stdio (one JSON-RPC message per line)",
			"every verb with a command line is a tool unless it streams, blocks or owns the terminal; the server is a transport and a declaration filter, never a second implementation",
			"a tool call runs the same body the command line runs, in this process; authority is the connection's caps, enforced server-side",
			"tools/list shows a tool when some call of it could pass with this connection's caps (and --caps, when given); the server still decides every call",
		},
		Action: "MCPAction",
		Flags: []Flag{
			{Name: "read-only", Type: FlagBool, Default: false, Field: "ReadOnly",
				Help: "expose only tools that write nothing; a tool that writes only with a flag is exposed without that flag"},
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "expose only tools some call of which these capabilities can satisfy (comma-separated names; a tool needing none is always exposed)"},
		},
		Examples: []string{"mcp", "mcp --read-only", "mcp --caps file_read,board_observe"},
	},
	{
		Path: []string{"prune-local"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List},
		Notes: []string{
			"remove worktrees in <repo>/.harness-worktrees/",
			"with no ids: time-based, removes entries older than --before",
			"with ids: removes only those (refuses active tasks unless --force)",
		},
		Action: "PruneLocalAction",
		// Same shape as `prune`, and it removes WORKTREES -- the half a
		// server-side prune leaves behind, and the only remaining copy of an
		// agent's work once the task entry is gone.
		AtLeastOne: []Rule{{Flags: []string{"task-id", "before"},
			Reason: "a bare prune-local removes every worktree older than the default; say which"}},
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Variadic: true, Field: "TaskIDs", WidensIfUnset: true}},
		Flags: []Flag{
			{Name: "repo", Type: FlagString, Default: ".", Field: "Repo",
				// The ladder is named HERE because the "(default \".\")" the block
				// prints is its BOTTOM tier, not the answer: this is the only flag in
				// the table with both a non-zero Default and tiers above it, so it is
				// the only one where the note alone reads as the whole story. Inside a
				// runner-spawned task HARNESS_REPO_PATH is always set, so "." is
				// precisely the case that never happens there -- on the verb that
				// removes worktrees. Stated in the Help rather than the shared
				// repoHelp because this verb is CLI-only and repoHelp is read in a
				// browser too, where no env var is reachable. NOT because the TUI has
				// no env tier: cmd/harness-tui/main.go:80 resolves HARNESS_REPO_PATH
				// and the workspace repo at startup and hands the result to the
				// SurfaceContext tier, so Resolve seeing one tier there is the
				// PLUMBING, not the whole process.
				Help:    "repo to prune; when not given, HARNESS_REPO_PATH, then the workspace config's repo",
				Resolve: []Tier{{Env: "HARNESS_REPO_PATH"}, {Workspace: "repo"}}},
			{Name: "before", Type: FlagDuration, Default: 7 * 24 * time.Hour, Field: "Before",
				Help: "remove worktrees older than this (ignored when TASK_IDs are passed)"},
			{Name: "force", Aliases: []string{"f"}, Type: FlagBool, Default: false, Field: "Force",
				Help: "with TASK_IDs: remove even when the server still considers the task active"},
		},
		Examples: []string{"prune-local --before 24h"},
	},

	{
		// The undo half of prune, and the reason prune's bare form had to go:
		// a sweep with no way back is a one-line accident. Rebuilt from the
		// server's own WAL -- every field comes from a record it wrote --
		// so this puts back what was forgotten and cannot invent a task.
		//
		// Ids are required and there is no --before: the WAL holds every task
		// the server has ever seen, and a sweep back would resurrect years of
		// them. The asymmetry with prune is deliberate.
		Path: []string{"restore"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RestoreTasks},
		WebUIDispatch: WebUIDispatch{Fn: "restore"},
		SurfaceNotes:  map[Surface][]string{TUI: {"with no ids (or --list): what a prune forgot and could still be put back \u2014 the ids live only in the server's WAL. With ids: put those back (the record returns, the worktree is untouched). Both need `prune` and reach the tasks in its scope"}},
		Notes: []string{
			"with no ids (or --list): list what a prune forgot and could still be put back \u2014 ids, when they were pruned, and the repo/prompt that identify them. The ids live only in the server's WAL, so this is the only way to learn them. Requires the `prune` capability; lists the tasks in its scope",
			"with ids: put those back, rebuilt from the WAL. Requires the `prune` capability and the same scope: what you could forget, you can un-forget",
			"the RECORD returns; the worktree was never touched. An id with no task_created cannot be rebuilt",
		},
		Action: "RestoreAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Variadic: true, Field: "TaskIDs"}},
		// No AtLeastOne here, unlike prune. The bare form LISTS -- it changes
		// nothing, and it is the only way to learn the ids, which live in a
		// file on the server host that no other surface reads. A restore verb
		// whose bare form did nothing would be usable only by someone who
		// wrote the id down before the accident.
		Flags: []Flag{{Name: "list", Aliases: []string{"l"}, Type: FlagBool, Default: false, Field: "List",
			Help: "list what a prune forgot and could still be put back (the default with no ids)"}},
		Examples: []string{
			"restore",
			"restore --list",
			"restore aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"restore aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		},
	},

	// --- the screen-state verbs ---
	//
	// TUI-only, and declared for the reason the design gives (Derivation
	// §TUI): "only this surface has it" is what Surfaces says, not a reason to
	// sit outside the table. What is surface-local about them is the HANDLER
	// -- D3 -- and that is true of every verb here.
	//
	// They were a hand-written switch in tui/cmdline.go plus a hand-written
	// allowlist in cmdline_help_test.go, which is two more copies of a list
	// the table can hold.
	{
		Path: []string{"clear"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"empty this result panel"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "clear"},
		Examples: []string{"clear"},
	},
	{
		Path: []string{"quit"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"leave the TUI (alias: exit); the sessions it opened keep running"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "quit"},
		Examples: []string{"quit"},
	},
	{
		// `exit` is its own path rather than an alias of quit: D16 refused a
		// path-alias mechanism because it preserves two spellings for one
		// verb, and two declared paths sharing an Action say the same thing
		// without the mechanism.
		Path: []string{"exit"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"leave the TUI"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "quit"},
		Examples: []string{"exit"},
	},
	{
		Path: []string{"help"}, CmdlineSurfaces: TUI | WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "help"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"this list"}, TUI: {"the list of commands, filtered by the words given; ? is the same window on the keys"}},
		LineCommand:   true,
		Action:        "ScreenAction", Const: map[string]string{"Sub": "help"},
		Args: []Arg{{Name: "word", Type: ArgString, Variadic: true, Field: "Words", CmdlineSurfaces: TUI,
			SurfaceReason: "the words fill the TUI help window's filter; the page prints the whole list as text and has no filter to fill"}},
		Examples: []string{"help"},
	},
	{
		Path: []string{"refresh"}, CmdlineSurfaces: TUI | WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "refreshSnapshot", Local: true},
		SurfaceNotes:  map[Surface][]string{WebUI: {"force a snapshot re-sync"}, TUI: {"force a full runners+tasks snapshot re-sync now (alias: sync)"}},
		LineCommand:   true,
		Action:        "ScreenAction", Const: map[string]string{"Sub": "refresh"},
		Examples: []string{"refresh"},
	},
	{
		Path: []string{"sync"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"the shorter spelling of refresh"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "refresh"},
		Examples: []string{"sync"},
	},
	{
		// Force the client↔server link to re-dial NOW rather than wait out a dead
		// UDP path's idle timeout. TUI-only, like the other screen verbs: it acts
		// on THIS client's own connection, not on server state, so there is
		// nothing for the CLI or WebUI to reach here.
		Path: []string{"reconnect"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"force the client↔server link to re-dial NOW, instead of waiting out a dead path's idle timeout (e.g. after the UDP route drops)"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "reconnect"},
		Examples: []string{"reconnect"},
	},
	{
		Path: []string{"trsf"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"dump the client\u2194server transport's internal state (debug)"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "trsf"},
		Examples: []string{"trsf"},
	},
	{
		// `diag` toggles; `diag on` / `diag off` are not the same request. A
		// script or a second operator saying `diag on` must not turn it OFF
		// because someone already did, which is why the positional carries the
		// word rather than the action carrying a bool.
		Path: []string{"diag"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"grid panes overlay their own state + arrival rate on row 1 (debug; bare `diag` toggles, HARNESS_GRID_DIAG seeds it at startup)"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "diag"},
		Args: []Arg{{Name: "on-off", Type: ArgString, Variadic: true, MaxCount: 1,
			Field: "Arg", OneOfArg: []string{"on", "off"}}},
		Examples: []string{"diag", "diag on", "diag off"},
	},
	{
		Path: []string{"repo"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"the default repo a spawn uses when its own line names none"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "repo"},
		Args:     []Arg{{Name: "path", Type: ArgString, Field: "Arg"}},
		Examples: []string{"repo /r"},
	},
	{
		// The TUI process's own DISPLAY, which its X11 opens (D, `session new
		// --x11`) read. It is a TUI word: a CLI process ends with its command,
		// so setting its environment would outlive nothing, and a browser has
		// no X server.
		Path: []string{"display"}, CmdlineSurfaces: TUI,
		SurfaceNotes: map[Surface][]string{TUI: {"show or set DISPLAY for this TUI's X11 opens (this process only; e.g. localhost:0 for an X server on Windows)"}},
		LineCommand:  true,
		Action:       "ScreenAction", Const: map[string]string{"Sub": "display"},
		Args:     []Arg{{Name: "value", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Arg"}},
		Examples: []string{"display", "display localhost:0"},
	},

	// --- caps set / set-parent ---
	{
		Path: []string{"caps", "set"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_SetCaps, protocol.TaskControlKind_List},
		WebUIDispatch: WebUIDispatch{Fn: "setCaps"},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"OPERATOR: re-grant a LIVE task's authority; effective on its next request, no restart. --cascade also clamps its descendants"},
			WebUI: {"re-grant a LIVE task's authority (only the halves named change); effective on its next request, no restart. --cascade also clamps its descendants. The task menu's 🔑 caps/scope 再付与 is the same re-grant as a form"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/authoritypicker.go:AuthorityPickerModel"},
			{Surface: WebUI, At: "webui/index.html#regrant-apply"},
		},
		Notes: []string{
			"re-grant a LIVE task's caps and/or scope; effective on its next request, no restart. The operator may rewrite any task; from inside a task, only your own descendants within your resume scope, bounded as a resume with the same flags would be",
			"a task bound to a schedule is refused unless the call says --also-schedule or --task-only: each firing writes the schedule's stored grant over the task (the two spawn limits only tighten)",
		},
		Action: "SetCapsAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// Naming neither leaves nothing to change. And --scope-for narrows
		// BELOW a base scope, so on this verb it needs --scope: unlike a
		// spawn, where the base comes from the session default, a re-grant
		// that names only the narrowing has no base to narrow. The Build
		// dropped a lone --scope-for silently; this says so.
		AtLeastOne: []Rule{{Flags: []string{"caps", "scope", "delegate-caps", "delegate-scope", "spawn-depth", "max-descendants"}, Reason: "there is nothing to change otherwise"}},
		Requires: []Requirement{{Flags: []string{"scope-for"}, Needs: "scope",
			Reason: "a narrowing has no base to narrow unless this call names one"},
			{Flags: []string{"grant-condition"}, Needs: "scope-for",
				Reason: "a condition attaches to one --scope-for override"}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				// No PresenceField here, unlike the spawn verbs: Caps is a
				// POINTER, so nil already says the operator named nothing.
				// SetCapsOpts has no presence bit for it to feed, and a second
				// way to say one thing is a second thing to keep in step.
				Help: "new capability set (same syntax as --caps on session new); omitted = keep the task's current caps"},
			{Name: "scope", Type: FlagString, Default: "", Field: "Scope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "new scope; omitted = keep the task's current scope"},
			{Name: "scope-for", Type: FlagString, Custom: scopeForValue, Field: "Overrides",
				FieldType: "[]protocol.ScopeOverride", Convert: "parseScopeForList",
				Help: "narrow ONE capability below --scope (written with --scope; they are one half of the authority)"},
			{Name: "grant-condition", Type: FlagString, Custom: grantConditionValue, Field: "GrantConditions",
				FieldType: "[]protocol.GrantCondition", Convert: "parseGrantConditionList",
				Help: GrantConditionHelp},
			{Name: "delegate-caps", Type: FlagString, Default: "", Field: "DelegateCaps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "new delegation bound: the caps the task may put into the tasks it creates; omitted = keep it"},
			{Name: "delegate-scope", Type: FlagString, Default: "", Field: "DelegateScope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "the most scope it may give them (--scope's grammar); with --cascade, also clamps its descendants to the new bound; omitted = keep it"},
			{Name: "spawn-depth", Type: FlagString, Default: "", Field: "SpawnDepth",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "new spawn depth (N or unbounded), on this task only -- --cascade never changes it; omitted = keep it"},
			{Name: "max-descendants", Type: FlagString, Default: "", Field: "MaxDescendants",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "new descendant limit (N or unbounded), on this task only; omitted = keep it"},
			{Name: "cascade", Type: FlagBool, Default: false, WidensIfUnset: true, Field: "Cascade",
				Help: "also clamp every descendant to the new authority — without this a revoked task can still act through a child it spawned while it was wider"},
			{Name: "keep-conns", Type: FlagBool, Default: false, Field: "KeepConns",
				Help: "on a narrowing, leave the affected tasks' connections open"},
			// A task bound to a schedule (ls: schedule=<id8>) is refused
			// without one of these: each firing writes the schedule's stored
			// grant over the task. Two flags, not one valued flag, because
			// each is a whole decision the operator reads back in the usage.
			{Name: "also-schedule", Type: FlagBool, Default: false, Field: "AlsoSchedule",
				Help: "the task is bound to a schedule (ls: schedule=<id8>): also write the named halves into that schedule's stored grant, first, as `schedule edit` would (needs schedule_edit). Required, or --task-only, for a bound task"},
			{Name: "task-only", Type: FlagBool, Default: false, Field: "TaskOnly",
				Help: "the task is bound to a schedule: write the task alone; the schedule's next firing replaces it (a spawn limit set here survives a firing only while it is tighter than the schedule's)"},
		},
		Exclusive: []Rule{{Flags: []string{"also-schedule", "task-only"}}},
		Examples: []string{"caps set aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --caps spawn,file_read",
			"caps set aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --max-descendants 3 --also-schedule"},
	},
	// --- caps requests (docs/superpowers/specs/2026-12-10-caps-request-design.md) ---
	//
	// A task asks for the bits it lacks; every permission_denied a task
	// receives lands on the same list without the task acting. The operator,
	// or a task that could `caps set` the asker, approves (a caps set adding
	// the bits, nothing else) or rejects. Nothing is granted without that act.
	{
		Path: []string{"caps", "request"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CapsRequest, protocol.TaskControlKind_CapsRequestDecide},
		Notes: []string{
			"from inside a task: ask the operator for capability bits this task lacks, with a reason. Recorded as pending, one entry per bit; nothing is granted until the operator (or a task that could `caps set` you) approves. Bits you hold are dropped",
			"every permission_denied this task receives is already on the same list, as the weakest bit that would have let it through (except a credential's on the WebUI, where opening a page asks for everything it shows); use this to add a reason, or to ask before trying",
			"bounds: at most 8 pending bits per task; a bit the operator rejected stays rejected for 30 days (asking again is counted, not shown again), an approved one is kept 90 days; after that a refusal asks again",
			"--withdraw takes back this task's own PENDING request for the bits named (all pending ones with --caps all); a decided one cannot be withdrawn",
		},
		Action:    "CapsRequestAction",
		Exclusive: []Rule{{Flags: []string{"withdraw", "reason"}}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps", Required: true,
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "the bits to ask for, comma-separated (same names as --caps on caps set); ask for the least that does the job: `caps what-if` says which bits a verb needs"},
			{Name: "reason", Type: FlagString, Default: "", Field: "Reason",
				Help: fmt.Sprintf("why, for the operator (at most %d characters); shown as written by the task", protocol.CapsRequestReasonMax)},
			{Name: "withdraw", Type: FlagBool, Default: false, Field: "Withdraw",
				Help: "take back this task's own pending request for --caps instead of asking; never a decided one"},
		},
		Examples: []string{"caps request --caps file_read --reason read-the-build-log-of-my-worker", "caps request --withdraw --caps file_read"},
	},
	{
		Path: []string{"caps", "requests"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP:           &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"forget", "need"}},
		Sends:         []protocol.TaskControlKind{protocol.TaskControlKind_CapsRequestList, protocol.TaskControlKind_CapsRequestDecide},
		WebUIDispatch: WebUIDispatch{Fn: "capsRequestList"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/capsrequests.go:CapsRequestsModel"},
			{Surface: WebUI, At: "webui/static/next/manage/perms.js:CapsRequests"},
		},
		Notes: []string{
			"the caps-request list: per task, each bit it asked for or was refused, how often, the refused request's kind and the task's reason. The operator sees every task; a task sees its own and those of the tasks it could `caps set`",
			"pending entries only unless --all, which adds the approved (kept 90 days) and rejected (kept 30 days) ones; the counts of both are printed either way",
			"--forget TASK [--need BITS] deletes that task's entries in any state (all of them without --need), so the next refusal of the bit asks again; it needs what `caps approve` needs",
		},
		Action:   "CapsRequestsAction",
		Requires: []Requirement{{Flags: []string{"need"}, Needs: "forget", Reason: "--need names the bits --forget deletes"}},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
			{Name: "all", Type: FlagBool, Default: false, Field: "All", Help: "also the approved and rejected entries"},
			{Name: "forget", Type: FlagString, Default: "", Field: "Forget",
				Help: "delete this task's entries instead of listing (any state; the next refusal asks again)"},
			{Name: "need", Type: FlagString, Default: "", Field: "Need",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "with --forget: only these bits"},
		},
		Examples: []string{"caps requests", "caps requests --all --json", "caps requests --forget aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --need notify"},
	},
	{
		Path: []string{"caps", "approve"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CapsRequestDecide},
		WebUIDispatch: WebUIDispatch{Fn: "capsRequestDecide"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/capsrequests.go:CapsRequestsModel"},
			{Surface: WebUI, At: "webui/static/next/manage/perms.js:CapsRequests"},
		},
		Notes: []string{
			"grant a task the bits it asked for (or was refused): a `caps set` adding them to its current caps, nothing else changed. Without --caps, every pending bit of that task; --caps may also name a bit rejected earlier",
			"--scope-for CAPS=SCOPE narrows bits this approval grants in the same act, as on `caps set`: the override is ADDED to the task's scope (its base, ids and its own overrides stay). It may name only bits being approved, and none the task already narrows (`caps set` rewrites those). --grant-condition attaches to one such override. Without either, the approved bits take the task's own scope",
			"who may: the operator, or a task that could `caps set` the asker (its strict descendant inside your resume scope), bounded by what you may grant",
		},
		Action: "CapsDecideAction",
		Const:  map[string]string{"Sub": "approve"},
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Requires: []Requirement{{Flags: []string{"grant-condition"}, Needs: "scope-for",
			Reason: "a condition attaches to one --scope-for override"}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "only these bits; omitted = every pending bit of the task"},
			// Unlike caps set, no --scope beside it: the override is added to
			// the scope the task has, so there is a base to narrow already.
			{Name: "scope-for", Type: FlagString, Custom: scopeForValue, Field: "Overrides",
				FieldType: "[]protocol.ScopeOverride", Convert: "parseScopeForList",
				Help: "narrow bits this approval grants (CAPS=SCOPE, repeatable): added to the task's scope beside its own overrides; omitted = the task's own scope"},
			{Name: "grant-condition", Type: FlagString, Custom: grantConditionValue, Field: "GrantConditions",
				FieldType: "[]protocol.GrantCondition", Convert: "parseGrantConditionList",
				Help: GrantConditionHelp},
		},
		Examples: []string{"caps approve aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "caps approve aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --caps file_read",
			"caps approve aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --caps exec_cowrite --scope-for exec_cowrite=ids:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"caps approve aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --caps forward_local --scope-for forward_local=none --grant-condition forward_local=ports:8080"},
	},
	{
		Path: []string{"caps", "reject"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CapsRequestDecide},
		WebUIDispatch: WebUIDispatch{Fn: "capsRequestDecide"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/capsrequests.go:CapsRequestsModel"},
			{Surface: WebUI, At: "webui/static/next/manage/perms.js:CapsRequests"},
		},
		Notes: []string{
			"refuse a task's pending request: nothing changes on the task, and the bit stays rejected -- later refusals of it are counted, never asked again (`caps approve --caps` still grants it). Without --caps, every pending bit of that task",
		},
		Action: "CapsDecideAction",
		Const:  map[string]string{"Sub": "reject"},
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "only these bits; omitted = every pending bit of the task"},
		},
		Examples: []string{"caps reject aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		// Who holds which capability, one row per bit, strongest first. The
		// rows come from cli.CapsAudit; every surface renders the same rows.
		// A schedule's stored grant is a holder too, read with schedule ls and
		// one schedule show per bound or pending schedule (AuditSchedules).
		Path: []string{"caps", "audit"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List,
			protocol.TaskControlKind_ScheduleList, protocol.TaskControlKind_ScheduleShow},
		WebUIDispatch: WebUIDispatch{Fn: "capsAuditText"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/capsauditmodal.go:CapsAuditModal"},
			{Surface: WebUI, At: "webui/index.html#caps-audit"},
		},
		Notes: []string{
			"list, per capability, the tasks holding it and the scope it reaches; --cap NAME adds the command that would revoke it",
			"a schedule's stored grant holds its bits too (every firing writes it onto the bound task), listed whether or not that task is live; a bound task whose caps the next firing will overwrite is marked",
		},
		Action: "CapsAuditAction",
		Flags: []Flag{
			{Name: "all", Type: FlagBool, Default: false, Field: "All", Help: "include ended tasks"},
			{Name: "empty", Type: FlagBool, Default: false, Field: "Empty", Help: "include capabilities nobody holds"},
			{Name: "cap", Type: FlagString, Default: "", Field: "Cap", Help: "show one capability, each holder (task or schedule) with the line that would revoke it"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI | WebUI,
				SurfaceReason: "the TUI answers with its modal, which has no JSON form; the WebUI prints the lines into its command output as `caps --json` does",
				Help:          "JSON Lines, one row per capability"},
		},
		Validate: func(b Bound) error {
			name := b.Str("cap")
			if name == "" {
				return nil
			}
			c, err := ParseCaps(name)
			if err != nil {
				return fmt.Errorf("caps audit --cap: %w", err)
			}
			if c == protocol.Capability_None || c == protocol.Capability_All || c&(c-1) != 0 {
				return fmt.Errorf("caps audit --cap %q: name one capability", name)
			}
			return nil
		},
		Examples: []string{"caps audit", "caps audit --cap spawn", "caps audit --all --json"},
	},
	{
		// What ONE task reaches, per bit it exercises, plus what it sees, what
		// it may hand down and how it is wider than its parent. The rows come
		// from cli.BuildReachReport over the caller's own listing, so a
		// confined caller is answered about what it can list, and a global set
		// says so rather than naming the tasks that happen to be listed.
		Path: []string{"caps", "reach"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List},
		WebUIDispatch: WebUIDispatch{Fn: "capsReachText"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/influencemodal.go:InfluenceModal"},
			{Surface: WebUI, At: "webui/index.html#task-tree-reach"},
		},
		Notes: []string{
			"what a task reaches per capability, sees, and may hand down; whether it is wider than its parent",
		},
		Action: "CapsReachAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// --json carries every id in full and the listing carries created_by,
		// so a consumer joins the two itself — as `ls --tree` / `ls --json`.
		Exclusive: []Rule{{Flags: []string{"tree", "json", "around"}}},
		Flags: []Flag{
			{Name: "around", Type: FlagBool, Default: false, Field: "Around",
				Help: "the task in the middle instead: the tasks that act on it above, the tasks it acts on below, each with the capabilities and why (parent, ancestor, id, global); the TUI opens it as a screen"},
			{Name: "cap", Type: FlagString, Default: "", Field: "Cap", Help: "show one capability's reach only"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI | WebUI,
				SurfaceReason: "the TUI prints into its command output, which has no JSON form; the WebUI prints the object into its command output as `caps audit --json` does",
				Help:          "one JSON object, full task ids"},
			{Name: "tree", Type: FlagBool, Default: false, Field: "Tree",
				Help: "also draw the reached tasks in the creator tree, each named and marked with what reaches it"},
		},
		Validate: func(b Bound) error {
			name := b.Str("cap")
			if name == "" {
				return nil
			}
			c, err := ParseCaps(name)
			if err != nil {
				return fmt.Errorf("caps reach --cap: %w", err)
			}
			if c == protocol.Capability_None || c == protocol.Capability_All || c&(c-1) != 0 {
				return fmt.Errorf("caps reach --cap %q: name one capability", name)
			}
			return nil
		},
		Examples: []string{"caps reach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "caps reach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --cap cancel", "caps reach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --tree", "caps reach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --around"},
	},
	{
		// What a caps set, a spawn or a set-parent WOULD change, before it is
		// sent: cli.BuildWhatIf over the caller's own listing, through the
		// rules the server enforces with. Nothing is sent but the listing
		// request. The positional is the target of a re-grant or a reparent
		// and the creator of a spawn, so the verb keeps one required id.
		Path: []string{"caps", "what-if"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List},
		WebUIDispatch: WebUIDispatch{Fn: "capsWhatIfText"},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#task-tree-whatif"},
		},
		Notes: []string{
			"what a caps set (--cascade too), a spawn by the task (--spawn) or a set-parent (--parent / --parent-none) would change, and the command that does it; nothing is sent",
		},
		Action: "CapsWhatIfAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// A spawn's child is new, so there is nothing to cascade into and no
		// parent to pick; a reparent moves no authority, so an authority flag
		// beside it describes a second change this verb would not draw.
		Exclusive: []Rule{
			{Flags: []string{"spawn", "cascade", "parent", "parent-none"}, Reason: "a spawn has no descendants and its parent is the task; a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "caps"}, Reason: "a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "scope"}, Reason: "a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "scope-for"}, Reason: "a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "grant-condition"}, Reason: "a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "delegate-caps"}, Reason: "a reparent writes no authority"},
			{Flags: []string{"parent", "parent-none", "delegate-scope"}, Reason: "a reparent writes no authority"},
		},
		AtLeastOne: []Rule{{Flags: []string{"caps", "scope", "delegate-caps", "delegate-scope", "spawn", "parent", "parent-none"},
			Reason: "there is nothing to change otherwise"}},
		Requires: []Requirement{{Flags: []string{"grant-condition"}, Needs: "scope-for",
			Reason: "a condition attaches to one --scope-for override"}},
		// A re-grant's --scope-for needs --scope, as on caps set. A spawn's
		// does not: its base is the spawn's own scope, subtree when omitted,
		// as on session new.
		Validate: func(b Bound) error {
			if b.Set["parent"] && b.Str("parent") == "" {
				return fmt.Errorf("caps what-if: --parent needs a task id; pass --parent-none for the operator root")
			}
			if b.Set["scope-for"] && !b.Set["scope"] && !b.Bool("spawn") {
				return fmt.Errorf("caps what-if: --scope-for needs --scope (a narrowing has no base to narrow unless this call names one)")
			}
			if (b.Set["spawn-depth"] || b.Set["max-descendants"]) && !b.Bool("spawn") {
				return fmt.Errorf("caps what-if: --spawn-depth / --max-descendants predict a spawn's child; pass --spawn")
			}
			return nil
		},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "the caps caps set would write, or the spawn would request; omitted = keep them (a spawn: none)"},
			{Name: "scope", Type: FlagString, Default: "", Field: "Scope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "the scope caps set would write, or the spawn would request; omitted = keep it (a spawn: subtree)"},
			{Name: "scope-for", Type: FlagString, Custom: scopeForValue, Field: "Overrides",
				FieldType: "[]protocol.ScopeOverride", Convert: "parseScopeForList",
				Help: "narrow ONE capability below --scope, as on caps set and session new"},
			// Predicted as part of the grant (containment, inheritance, the
			// agents_unbound warning) and printed in the diff's head. The bit
			// lines name targets, which a condition does not change.
			{Name: "grant-condition", Type: FlagString, Custom: grantConditionValue, Field: "GrantConditions",
				FieldType: "[]protocol.GrantCondition", Convert: "parseGrantConditionList",
				Help: "the condition on one --scope-for, as on caps set and session new; the targets listed are reached only for the objects it admits"},
			{Name: "delegate-caps", Type: FlagString, Default: "", Field: "DelegateCaps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "the delegation bound's caps; omitted = keep it (a spawn: none)"},
			{Name: "delegate-scope", Type: FlagString, Default: "", Field: "DelegateScope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "the delegation bound's scope; omitted = keep it (a spawn: subtree)"},
			{Name: "spawn-depth", Type: FlagString, Default: "", Field: "SpawnDepth",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "with --spawn: the spawn depth the child would request (N or unbounded; default: one less than the task's)"},
			{Name: "max-descendants", Type: FlagString, Default: "", Field: "MaxDescendants",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "with --spawn: the descendant limit the child would get (N or unbounded)"},
			{Name: "cascade", Type: FlagBool, Default: false, Field: "Cascade",
				Help: "the re-grant also clamps every descendant, as caps set --cascade"},
			{Name: "spawn", Type: FlagBool, Default: false, Field: "Spawn",
				Help: "a child the task would create with these flags, granted as the server grants a spawn"},
			{Name: "parent", Type: FlagString, Default: "", Field: "ParentID",
				Help: "the task and its subtree move under this task, as caps set-parent --parent"},
			{Name: "parent-none", Type: FlagBool, Default: false, Field: "ParentNone",
				Help: "the task moves to the operator root, as caps set-parent --none"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", CmdlineSurfaces: CLI | WebUI,
				SurfaceReason: "the TUI prints into its command output, which has no JSON form; the WebUI prints the object into its command output as `caps reach --json` does",
				Help:          "one JSON object, full task ids"},
		},
		Examples: []string{
			"caps what-if aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --caps file_read --cascade",
			"caps what-if aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --spawn --caps cancel --scope subtree",
			"caps what-if aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --parent-none",
		},
	},
	{
		// The session's SPAWN DEFAULTS: what a session new on this
		// surface carries when its own line names no --caps or
		// --scope. Not a request to the server -- nothing is sent -- which is
		// why there is no task id and why the CLI does not have it: a CLI
		// invocation is one command, so there is no later command to default.
		//
		// It was `caps <mask>` and `scope <mask>` in the TUI, two grammars
		// this surface alone had, with the mask joined out of the raw tokens.
		// The flags are `caps set`'s, minus the id: the two verbs set the same
		// three things, and reading them side by side is how a reader sees
		// that one takes effect now and the other at the next spawn.
		//
		// The WebUI holds the same state as the chips in the compose panel
		// (spawnCaps / spawnScope), so this is a second door onto one value,
		// not a second value.
		Path: []string{"caps", "set-defaults"}, CmdlineSurfaces: TUI | WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "parseAuthority"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"the spawn defaults THIS page carries when a spawn names neither; no flags opens the compose panel's own controls"}, TUI: {"the defaults a spawn from THIS session carries when its own line names neither; no flags opens the picker. Also spelled `scope`"}},
		Action:        "SetDefaultsAction",
		// No AtLeastOne, unlike `caps set`: naming nothing is a question --
		// show the current defaults (the TUI opens the picker on it) -- where
		// on a re-grant it would be a no-op request against a live task.
		Requires: []Requirement{{Flags: []string{"scope-for"}, Needs: "scope",
			Reason: "a narrowing has no base to narrow unless this call names one"}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "capability set future spawns carry by default; omitted = leave it as it is"},
			{Name: "scope", Type: FlagString, Default: "", Field: "Scope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "scope future spawns carry by default; omitted = leave it as it is"},
			{Name: "scope-for", Type: FlagString, Custom: scopeForValue, Field: "Overrides",
				FieldType: "[]protocol.ScopeOverride", Convert: "parseScopeForList",
				Help: "narrow ONE capability below --scope in that default (written with --scope)"},
			{Name: "delegate-caps", Type: FlagString, Default: "", Field: "DelegateCaps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "delegation bound (--delegate-caps on session new) future spawns carry by default; omitted = leave it as it is"},
			{Name: "delegate-scope", Type: FlagString, Default: "", Field: "DelegateScope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "delegate scope future spawns carry by default; omitted = leave it as it is"},
			{Name: "spawn-depth", Type: FlagString, Default: "", Field: "SpawnDepth",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "spawn depth (N or unbounded) future spawns carry by default; omitted = leave it as it is"},
			{Name: "max-descendants", Type: FlagString, Default: "", Field: "MaxDescendants",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "descendant limit (N or unbounded) future spawns carry by default; omitted = leave it as it is"},
		},
		Examples: []string{"caps set-defaults", "caps set-defaults --caps spawn,file_read",
			"caps set-defaults --scope subtree"},
	},
	{
		// `scope` is the same verb under a shorter name, the way `exit` is
		// `quit`: same Action, no Const on either, so the generator collapses
		// them onto ONE handler method rather than minting a second one
		// nothing calls.
		Path: []string{"scope"}, CmdlineSurfaces: TUI | WebUI,
		WebUIDispatch: WebUIDispatch{Fn: "parseAuthority"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"the spawn defaults THIS page carries when a spawn names neither; the same verb as `caps set-defaults`"}, TUI: {"the shorter spelling of `caps set-defaults`"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/authoritypicker.go:AuthorityPickerModel"},
			{Surface: WebUI, At: "webui/index.html#spawn-scope-details"},
		},
		Action: "SetDefaultsAction",
		Requires: []Requirement{{Flags: []string{"scope-for"}, Needs: "scope",
			Reason: "a narrowing has no base to narrow unless this call names one"}},
		Flags: []Flag{
			{Name: "caps", Type: FlagString, Default: "", Field: "Caps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "capability set future spawns carry by default; omitted = leave it as it is"},
			{Name: "scope", Type: FlagString, Default: "", Field: "Scope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "scope future spawns carry by default; omitted = leave it as it is"},
			{Name: "scope-for", Type: FlagString, Custom: scopeForValue, Field: "Overrides",
				FieldType: "[]protocol.ScopeOverride", Convert: "parseScopeForList",
				Help: "narrow ONE capability below --scope in that default (written with --scope)"},
			{Name: "delegate-caps", Type: FlagString, Default: "", Field: "DelegateCaps",
				FieldType: "*protocol.Capability", Convert: "parseCapsFlag",
				Help: "delegation bound (--delegate-caps on session new) future spawns carry by default; omitted = leave it as it is"},
			{Name: "delegate-scope", Type: FlagString, Default: "", Field: "DelegateScope",
				FieldType: "*protocol.TaskScope", Convert: "parseScopeFlag",
				Help: "delegate scope future spawns carry by default; omitted = leave it as it is"},
			{Name: "spawn-depth", Type: FlagString, Default: "", Field: "SpawnDepth",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "spawn depth (N or unbounded) future spawns carry by default; omitted = leave it as it is"},
			{Name: "max-descendants", Type: FlagString, Default: "", Field: "MaxDescendants",
				FieldType: "*protocol.SpawnLimit", Convert: "parseSpawnLimitFlag",
				Help: "descendant limit (N or unbounded) future spawns carry by default; omitted = leave it as it is"},
		},
		Examples: []string{"scope", "scope --scope none"},
	},
	{
		Path: []string{"caps", "set-parent"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_SetParent},
		WebUIDispatch: WebUIDispatch{Fn: "setParent"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"re-point the task's parent link (--none: to root; --swap: invert with its current parent); needs reparent (a task: only inside its own subtree), or is the operator's"}, TUI: {"re-point a live task's parent, the edge subtree scopes walk; --swap inverts it with its current parent; needs reparent (a task: only inside its own subtree), or is the operator's"}},
		ModalSurfaces: []ModalSurface{
			// A on the tasks pane opens the picker in parent mode.
			{Surface: TUI, At: "tui/authoritypicker.go:AuthorityPickerModel"},
			{Surface: WebUI, At: "webui/index.html#parent-apply"},
		},
		Notes: []string{
			"re-point a LIVE task's parent link \u2014 the edge subtree scopes walk. --none detaches it to the operator root; --swap inverts it with its current parent. Caps and scope are untouched. The operator may move any task; a task needs reparent and may move only a strict descendant of its own (in that bit's scope), under itself or another descendant of its own \u2014 never to the root. The move is recorded (reparent= in ls)",
		},
		Action: "SetParentAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// The three name one destination. Two of them name two, which is not
		// a narrowing but a contradiction, and none of them names nothing to
		// do.
		ExactlyOne: []Rule{{Flags: []string{"parent", "none", "swap"}}},
		// ExactlyOne is decided on PRESENCE, so `--parent ""` counts as
		// having picked --parent -- and every consumer then reads an empty
		// ParentID as "detach to the operator root", which is --none. A typo
		// moved the task somewhere nobody asked for, silently and with exit 0.
		// Refused at the value, which is the only place that can see it: a
		// consumer-side `if !None && !Swap` guard cannot, because by then the
		// presence rule has already guaranteed that branch.
		Validate: func(b Bound) error {
			if b.Set["parent"] && b.Str("parent") == "" {
				return fmt.Errorf("caps set-parent: --parent needs a task id; " +
					"pass --none to detach to the operator root")
			}
			return nil
		},
		Flags: []Flag{
			{Name: "parent", Type: FlagString, Default: "", Field: "ParentID",
				Help: "new parent task id (32 hex); the target and its whole subtree move under it"},
			{Name: "none", Type: FlagBool, Default: false, Field: "None",
				Help: "detach the task to the operator root"},
			{Name: "swap", Type: FlagBool, Default: false, Field: "Swap",
				Help: "invert the task with its CURRENT parent"},
		},
		Examples: []string{"caps set-parent aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --none"},
	},

	// --- single-task session verbs ---
	{
		Path: []string{"session", "attach"}, CmdlineSurfaces: CLI | TUI,
		MCPNotATool:  "it takes this process's terminal; inside the MCP server stdin and stdout are the JSON-RPC stream",
		SurfaceNotes: map[Surface][]string{TUI: {"reattach to a session"}},
		ModalSurfaces: []ModalSurface{
			// r / R take a live session over; v attaches view-only.
			{Surface: TUI, At: "tui/actions.go:onResume"},
			{Surface: TUI, At: "tui/actions.go:onViewOnly"},
			// The grid is a session surface, not a separate feature: it tiles
			// live interactive sessions by ATTACHING to each one.
			//
			// Every tile is cowrite, on both surfaces, which is what lets the
			// grid type into a pane in place:
			//     tui/pane_streamer.go  AttachSessionWithReplay(…Cowrite…)
			//     cli/preview_wasm.go   attachSessionRPC(…AttachMode_Cowrite…)
			//
			// grid.go's attachFocused is a different act -- leaving the grid to
			// open the focused session, bound to Control (takeover) and View
			// (read-only). Its doc comment describes THOSE modes, and reading
			// it as the tiles' is how this comment was wrong twice: the tile
			// mode is in the streamer's call, not beside it.
			{Surface: TUI, At: "tui/grid.go:GridModel"},
			{Surface: WebUI, At: "webui/index.html#session-grid-body"},
			{Surface: WebUI, At: "webui/index.html#task-actions-modal"},
			{Surface: WebUI, At: "webui/index.html#reattach-quick"},
		},
		Notes: []string{
			"reattach to a detached/running session",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "attach"},
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "view", Type: FlagBool, Default: false, Field: "View", Help: "attach in view-only mode"},
			{Name: "no-scrollback", Type: FlagBool, Default: false, Field: "NoScrollback", Help: "send the current screen without the scrollback (for a slow link)"},
			{Name: "render", Type: FlagBool, Default: false, Field: "Render", Help: RenderHelp,
				CmdlineSurfaces: CLI | TUI, SurfaceReason: RenderSurfaceReason},
		},
		Examples: []string{"session attach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "session attach --no-scrollback aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "session attach --render aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "ls"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List},
		SurfaceNotes: map[Surface][]string{TUI: {"list detachable sessions"}},
		Notes: []string{
			"JSON Lines: interactive sessions only. The rows share `ls --json`'s task",
			"vocabulary plus the session-only is_attached / ring_buffer_bytes fields.",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "ls"},
		// This listing has no text form -- it has emitted JSON Lines since it
		// was added, and scripts read it. --json is accepted so that a hand
		// which types it on `ls`, `conns`, `exec ls` and `forward ls` is not
		// refused by the one listing that needs it least.
		//
		// Declared with a Help that SAYS the output does not change, rather
		// than a flag that quietly does nothing: an option accepted and
		// dropped in silence is the defect this table exists to remove, and
		// the cure is to describe it, not to hide it.
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				Help: "accepted for symmetry with the other listings; this one is JSON Lines either way"},
		},
		Examples: []string{"session ls", "session ls --json"},
	},
	{
		Path: []string{"session", "kill"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_Cancel},
		SurfaceNotes: map[Surface][]string{TUI: {"terminate a session"}},
		Notes: []string{
			"cancel a session (alias of cancel)",
		},
		Action:   "SessionAction",
		Const:    map[string]string{"Sub": "kill"},
		Args:     []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Examples: []string{"session kill aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "rename"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_TaskRename},
		WebUIDispatch: WebUIDispatch{Fn: "taskRename"},
		Notes: []string{
			"set a task's display name (shown as name= in ls and as the board sender label); an empty name clears it; at most 64 bytes of UTF-8 with no control characters",
			"the operator may rename any task; from inside a task you may rename only your own descendants within your resume scope, never yourself (a self-rename would let a task pose as another on the board)",
		},
		Action: "SessionRenameAction",
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "name", Type: ArgString, Field: "Name"}},
		Examples: []string{"session rename aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa nightly-ci"},
	},
	{
		Path: []string{"session", "await-idle"}, CmdlineSurfaces: CLI | TUI | WebUI,
		// The long poll's watcher lives as long as the call; a notify or board
		// watcher outlives it, so those two flags are what make it write.
		MCP: &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"notify", "topic"}}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitIdle},
		WebUIDispatch: WebUIDispatch{Fn: "awaitIdle"},
		SurfaceNotes:  map[Surface][]string{WebUI: {"fire when the session's output goes idle (default: prints here on fire; --notify: notification feed + hook)"}, TUI: {"fire when the session's output goes idle (default: result line here; --notify: operator notification)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/watchpicker.go:WatchPicker"},
			{Surface: WebUI, At: "webui/index.html#watch-modal"},
		},
		Notes: []string{
			"one-shot: fire when the session goes idle. --signal picks the reading: quiet (PTY output quiescent for --threshold-ms, the default), lifecycle (the agent hooks' state leaves working), program (the program's OSC 7501 state leaves working), any (the first of the three)",
			"the fire reports fired_by and the lifecycle/program state it saw, so a turn end and a permission prompt need no snapshot; a source that never reports (no hooks, a Windows runner) leaves a lifecycle/program watcher armed — use any when unsure",
			"default long-polls; --notify/--topic arm a server-side sink and return. Every arm prints its watcher_id; see `session await-idle ls` / `kill`",
			"a watcher lives in the server's memory and on the connection that armed it: a server restart or a dropped link ends a long poll with an error saying so (arm it again once the server is back), and a --notify/--topic watcher is gone with the restart, silently",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "await-idle"},
		// Two sinks for one fire: the reply long-poll, the notification
		// egress, or an agentboard publish. Naming two asks for two.
		Exclusive: []Rule{{Flags: []string{"notify", "topic"}}},
		Args:      []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "threshold-ms", Type: FlagUint, Default: uint(0), Field: "ThresholdMs", Help: "quiescence threshold in ms (0 = server default)"},
			{Name: "notify", Type: FlagBool, Default: false, Field: "Notify", Help: "fire via the operator-notification egress"},
			{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "fire via an agentboard publish to this topic"},
			{Name: "signal", Type: FlagString, Default: "quiet", Field: "Signal",
				OneOf: []string{"quiet", "lifecycle", "program", "any"},
				Help:  "what to wait for: quiet (PTY output, default), lifecycle (agent hooks), program (OSC 7501), any (first of the three)"},
		},
		Examples: []string{"session await-idle aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "session await-idle --signal any aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "await-idle", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitList},
		WebUIDispatch: WebUIDispatch{Fn: "awaitIdleList"},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"list the armed await-idle watchers (I opens the list; x kills a row)"},
			WebUI: {"list the armed await-idle watchers / kill one"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/idlewatchersmodal.go:IdleWatchersModal"},
			{Surface: WebUI, At: "webui/index.html#await-idle-list"},
		},
		Notes: []string{
			"list armed watchers: an agent sees the ones it armed, the operator every one; --task filters, --json emits JSON lines",
		},
		Action:          "SessionAction",
		Const:           map[string]string{"Sub": "await-idle-ls"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "TaskFilter", Help: "only watchers on this task id"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI | WebUI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per watcher"},
		},
		Examples: []string{"session await-idle ls", "session await-idle ls --json"},
	},
	{
		Path: []string{"session", "await-idle", "kill"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitKill},
		WebUIDispatch: WebUIDispatch{Fn: "awaitIdleKill"},
		SurfaceNotes:  map[Surface][]string{TUI: {"disarm one watcher"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/idlewatchersmodal.go:IdleWatchersModal"},
			// Each row of the watcher list carries its own kill button.
			{Surface: WebUI, At: "webui/index.html#await-idle-list"},
		},
		Notes: []string{
			"disarm one or more watchers by id (from `session await-idle ls`, or the `watcher_id` an arm printed); nothing is delivered for a killed watcher, except `cancelled` to a caller still blocked on it",
		},
		// At least one id, as `exec kill`: none is a mistyped line.
		MinArgs:         1,
		Action:          "SessionAction",
		Const:           map[string]string{"Sub": "await-idle-kill"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "watcher-id", Type: ArgUint, Variadic: true, Field: "WatcherIDs"}},
		Examples:        []string{"session await-idle kill 3"},
	},
	{
		Path: []string{"await-progress"}, CmdlineSurfaces: CLI | TUI | WebUI,
		// As session await-idle: only the durable sinks write.
		MCP: &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"notify", "topic"}}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitProgress},
		WebUIDispatch: WebUIDispatch{Fn: "awaitProgress"},
		SurfaceNotes: map[Surface][]string{
			WebUI: {"fire when the task writes its next progress line (default: prints here on fire; --notify: notification feed + hook)"},
			TUI:   {"fire when the task writes its next progress line (default: result line here; --notify: operator notification)"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/watchpicker.go:WatchPicker"},
			{Surface: WebUI, At: "webui/index.html#watch-modal"},
		},
		Notes: []string{
			"one-shot: fire when the task writes its progress line (set or clear); works on any task, oneshot included",
			"--since takes a progress_at from `ls --json`: if the task has written since, it fires at once",
			"default long-polls; --notify/--topic arm a server-side sink and return. Every arm prints its watcher_id; see `await-progress ls` / `kill`",
			"a watcher lives in the server's memory and on the connection that armed it: a server restart or a dropped link ends a long poll with an error saying so (arm it again once the server is back), and a --notify/--topic watcher is gone with the restart, silently",
		},
		Action:    "AwaitProgressAction",
		Const:     map[string]string{"Sub": "arm"},
		Exclusive: []Rule{{Flags: []string{"notify", "topic"}}},
		Args:      []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "since", Type: FlagUint, Default: uint(0), Field: "Since", Help: "progress_at from ls --json; fire at once if the task has written since (0 = next write)"},
			{Name: "notify", Type: FlagBool, Default: false, Field: "Notify", Help: "fire via the operator-notification egress"},
			{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "fire via an agentboard publish to this topic"},
		},
		Examples: []string{"await-progress aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "await-progress --since 1760000000000000000 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"await-progress", "ls"},
		MCP:  &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitList},
		WebUIDispatch: WebUIDispatch{Fn: "awaitIdleList"},
		SurfaceNotes: map[Surface][]string{
			TUI:   {"list the armed await-progress watchers (I opens the watcher list; x kills a row)"},
			WebUI: {"list the armed await-progress watchers / kill one"},
		},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/idlewatchersmodal.go:IdleWatchersModal"},
			{Surface: WebUI, At: "webui/index.html#await-idle-list"},
		},
		Notes: []string{
			"list armed progress watchers: an agent sees the ones it armed, the operator every one; --task filters, --json emits JSON lines",
		},
		Action:          "AwaitProgressAction",
		Const:           map[string]string{"Sub": "ls"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "TaskFilter", Help: "only watchers on this task id"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				CmdlineSurfaces: CLI | WebUI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by",
				Help:            "one JSON object per watcher"},
		},
		Examples: []string{"await-progress ls", "await-progress ls --json"},
	},
	{
		Path: []string{"await-progress", "kill"},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AwaitKill},
		WebUIDispatch: WebUIDispatch{Fn: "awaitIdleKill"},
		SurfaceNotes:  map[Surface][]string{TUI: {"disarm one watcher"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/idlewatchersmodal.go:IdleWatchersModal"},
			{Surface: WebUI, At: "webui/index.html#await-idle-list"},
		},
		Notes: []string{
			"disarm one or more watchers by id (from `await-progress ls`, or the `watcher_id` an arm printed); the registry is shared with await-idle, so either kill takes either id",
		},
		MinArgs:         1,
		Action:          "AwaitProgressAction",
		Const:           map[string]string{"Sub": "kill"},
		CmdlineSurfaces: CLI | TUI | WebUI,
		Args:            []Arg{{Name: "watcher-id", Type: ArgUint, Variadic: true, Field: "WatcherIDs"}},
		Examples:        []string{"await-progress kill 3"},
	},
	{
		Path: []string{"session", "resize"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		Notes: []string{
			"set a live session's PTY size; the server echoing the new size back IS the acknowledgement",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "resize"},
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "size", Type: FlagString, Default: "", Field: "Size", Help: "new PTY size as ROWSxCOLS (e.g. 40x150)"},
			{Name: "wait-ms", Type: FlagUint, Default: uint(2000), Field: "WaitMs",
				Help: "ms to wait for the server to echo the new size back — that echo is the acknowledgement"},
			{Name: "quiet", Type: FlagBool, Default: false, Field: "Quiet", Help: "suppress the one-line result on stderr"},
		},
		Examples: []string{"session resize aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --size 40x150"},
	},
	{
		// Pillar A spec A-D19: switch a running session task between the two
		// run modes. Gated on cancel over the task: either direction changes
		// how the run ends.
		Path: []string{"session", "mode"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_SessionMode},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/actions.go:onRunMode"},
			{Surface: TUI, At: "tui/bgform.go:BgFormModel"}, // the conditions for going background
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
		},
		Notes: []string{
			"switch a running session between foreground and background; background needs --deadline (the run's deadline counts from the switch)",
			"a turn that ended before the switch does not end the run; a task may not switch itself",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "mode"},
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "mode", Type: ArgString, Field: "Mode"},
		},
		Flags: []Flag{
			{Name: "deadline", Type: FlagDuration, Default: time.Duration(0), Field: "Deadline",
				Help: "to background: the run is cancelled this long after the switch (required)"},
			{Name: "turn-end", Type: FlagString, Default: "", Field: "TurnEnd",
				Help: "to background: off|quiet|lifecycle|program|any (default any; a stream session: lifecycle)"},
			{Name: "quiet", Type: FlagDuration, Default: time.Duration(0), Field: "QuietFor",
				Help: "to background: output silence that counts as a finished turn (default 5m)"},
			{Name: "blocked", Type: FlagDuration, Default: time.Duration(0), Field: "BlockedFor",
				Help: "to background: how long the agent may wait on a human before the run ends (default 5m)"},
		},
		// The mode word is checked where the verb runs (ParseRunModeWord), not
		// here: the table's own probes synthesise positionals.
		Validate: func(b Bound) error {
			if te := b.Str("turn-end"); te != "" {
				if _, err := ParseTurnEnd(te); err != nil {
					return err
				}
			}
			return nil
		},
		Examples: []string{
			"session mode aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa background --deadline 1h",
			"session mode aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa foreground",
		},
	},
	// PTY records (pillar A spec, A1, A-D28). CLI and the TUI command line;
	// the TUI's d popup lists them and the WebUI task sheet lists, downloads,
	// deletes and switches them.
	{
		Path: []string{"record", "ls"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordList},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/detail.go:formatTaskDetail"},
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
		},
		Notes:  []string{"list PTY records: each run's start, end, end reason, size on disk, expiry, truncation; with no task, every record you may view"},
		Action: "RecordLsAction",
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Variadic: true, MaxCount: 1, Field: "TaskID"}},
		Examples: []string{
			"record ls",
			"record ls aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	{
		Path: []string{"record", "get"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"o"}}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordGet},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"}},
		Notes: []string{
			"write one run's PTY record: the raw output, as session snapshot --raw prints it, asciicast v2 (asciinema play), or plain text",
			"<task-id> is the latest run; <task-id>#<n> names a run",
			"--format text plays the record through a screen model and prints what a terminal would hold at the run's end — the lines that scrolled away, then the last screen — with no escape sequences; --tail N keeps its last N lines",
		},
		Action: "RecordGetAction",
		Args:   []Arg{{Name: "record", Type: ArgString, Field: "Ref"}},
		Flags: []Flag{
			{Name: "format", Type: FlagString, Default: "raw", Field: "Format", Help: "raw (the output bytes), asciicast (asciicast v2, for asciinema play) or text (what the terminal showed, without escape sequences)"},
			{Name: "tail", Type: FlagUint, Default: uint(0), Field: "Tail", Help: "with --format text: only the last N lines (0 = all); refused with raw and asciicast, whose end does not replay on its own"},
			{Name: "without-synth", Type: FlagBool, Default: false, Field: "WithoutSynth", Help: "drop the bytes the server made (segment heads, a seed's modes), as on session snapshot --raw"},
			{Name: "o", Type: FlagString, Default: "", Field: "Output", Help: "write to this file instead of stdout (required on the TUI command line, except with --format text, which prints in the results pane)"},
		},
		Validate: func(b Bound) error {
			switch f := b.Str("format"); f {
			case "text":
				return nil
			case "raw", "asciicast":
				if uintOf(b.Flags["tail"]) > 0 {
					return fmt.Errorf("--tail applies to --format text only: the end of a raw record or a cast does not replay on its own")
				}
				return nil
			default:
				return fmt.Errorf("--format %q: want raw, asciicast or text", f)
			}
		},
		Examples: []string{
			"record get aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"record get --format text --tail 40 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"record get --format asciicast -o run2.cast aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa#2",
		},
	},
	{
		Path: []string{"record", "rm"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordDelete},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"}},
		Notes:         []string{"delete a PTY record (record_delete); <task-id>#<n> for one run, or <task-id> --all-runs for every run"},
		Action:        "RecordRmAction",
		Args:          []Arg{{Name: "record", Type: ArgString, Field: "Ref"}},
		Flags: []Flag{
			{Name: "all-runs", Type: FlagBool, Default: false, Field: "AllRuns", Help: "delete every run's record of the task"},
		},
		Examples: []string{
			"record rm aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa#2",
			"record rm --all-runs aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	{
		Path: []string{"record", "keep"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordKeep},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/recordkeep.go:RecordKeepForm"},
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
		},
		Notes:  []string{"change how long a record is kept after its run ends: longer needs record_persist, shorter record_delete"},
		Action: "RecordKeepAction",
		Args:   []Arg{{Name: "record", Type: ArgString, Field: "Ref"}},
		Flags: []Flag{
			{Name: "forever", Type: FlagBool, Default: false, Field: "Forever", Help: "keep it until deleted (or pushed out by --record-total-max)"},
			{Name: "for", Type: FlagDuration, Default: time.Duration(0), Field: "For", Help: "keep it this long after its run ends"},
		},
		Exclusive:  []Rule{{Flags: []string{"forever", "for"}, Reason: "they are two retentions"}},
		AtLeastOne: []Rule{{Flags: []string{"forever", "for"}, Reason: "a keep with no retention changes nothing"}},
		Examples: []string{
			"record keep --forever aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa#2",
			"record keep --for 168h aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	{
		Path: []string{"record", "on"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordSwitch},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"}},
		Notes:         []string{"start recording a live interactive session (record_persist); with no record yet the record starts from the session's replay buffer"},
		Action:        "RecordSwitchAction",
		Const:         map[string]string{"Sub": "on"},
		Args:          []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Examples:      []string{"record on aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"record", "off"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_RecordSwitch},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"}},
		Notes:         []string{"stop recording a session (record_delete); the record stays"},
		Action:        "RecordSwitchAction",
		Const:         map[string]string{"Sub": "off"},
		Args:          []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Examples:      []string{"record off aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	// Agent transcripts (pillar B spec, docs/superpowers/specs/2026-11-14-pillar-b-transcripts-design.md):
	// fetched from the task's runner on demand; nothing is kept on the server.
	{
		Path: []string{"transcript", "ls"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_TranscriptList},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/detail.go:formatTranscriptsBlock"},
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
		},
		Notes: []string{
			"list the agent sessions recorded for a task's working directory (transcript_read): agent, id, times, size",
			"with a session id, list the files that session is made of",
			"a row marked shared was recorded in the repo itself (a --no-worktree task's directory), where other no-worktree tasks' sessions land too",
		},
		Action: "TranscriptLsAction",
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "session", Type: ArgString, Variadic: true, MaxCount: 1, Field: "Session"},
		},
		Examples: []string{
			"transcript ls aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"transcript ls aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
		},
	},
	// Not typable on the WebUI's command line: it has no transcript verb at
	// all (neither ls nor get), and the task sheet's transcript section and
	// the task detail's "last message" row are where the WebUI reads them
	// (issue b3f4bca4 decided not to add one for --last).
	{
		Path: []string{"transcript", "get"}, CmdlineSurfaces: CLI | TUI,
		MCP:   &MCPTool{SideEffect: MCPRead, WriteFlags: []string{"o"}},
		Sends: []protocol.TaskControlKind{protocol.TaskControlKind_TranscriptGet, protocol.TaskControlKind_TranscriptMessages},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/static/main.js:buildTaskSheet"},
			{Surface: TUI, At: "tui/detail.go:formatLastMessageBlock"},
			{Surface: WebUI, At: "webui/static/next/tasks/detail.js:LastMessageRow"},
		},
		Notes: []string{
			"write one file of an agent session as the agent stored it, or with no file the whole session as a tar (transcript_read)",
			"with --last N, or with no session at all, print the last N entries of the session's conversation instead (N defaults to 1; no session = the session last written in the task's directory), each under a line naming its role: assistant, user, tool_use (with the tool), tool_result, thinking",
			"the entries are the same for every agent: the runner's transcript helper reads each agent's own format. A turn the agent ended with tool calls and no text has no assistant entry of its own -- it is its tool_use entries, and the last assistant entry is the last text written before them",
			"the helper caps the text of one answer at 1 MiB, spent from the newest entry back; an entry it cut says so with its full size, and older ones are left out",
		},
		Action: "TranscriptGetAction",
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "session", Type: ArgString, Optional: true, Field: "Session"},
			{Name: "file", Type: ArgString, Optional: true, Field: "File"},
		},
		Flags: []Flag{
			{Name: "o", Type: FlagString, Default: "", Field: "Output", Help: "write to this file instead of stdout (required on the TUI command line, except with --last); created only once the first byte arrives"},
			{Name: "last", Type: FlagUint, Default: uint(0), Field: "Last", FieldType: "uint16", Help: "print the last N conversation entries instead of a file (also the form with no session, where N is 1)"},
			{Name: "roles", Type: FlagString, Default: "", Field: "Roles", Help: "with --last: which roles to count and print, comma-separated (assistant,user,tool_use,tool_result,thinking); default every role but thinking"},
		},
		Examples: []string{
			"transcript get aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"transcript get --last 5 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"transcript get --last 20 --roles assistant,thinking aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
			"transcript get aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
			"transcript get -o session.tar aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
		},
	},
	// Not typable on the WebUI's command line, as transcript get: the WebUI
	// has no transcript verb, and the task detail's 時間 row is where it
	// reads this (issue 8e590833).
	{
		Path: []string{"transcript", "time"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_TranscriptTiming},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/detail.go:formatTimingBlock"},
			{Surface: WebUI, At: "webui/static/next/tasks/detail.js:TimingRow"},
		},
		Notes: []string{
			"where a session's time went, summed on the task's runner from the time the agent's store keeps on each entry (transcript_read); no session = the session last written in the task's directory",
			"its span split three ways, each instant counted once: tool (any call running, from the call to its result; calls side by side count once), model (from the entry the model answered -- a user turn or a tool result -- to its last entry of that answer), gap (neither: waiting for a human, between runs)",
			"then per tool the calls and their summed spans (a shell tool split by the command's first word: Bash git, Bash make), and the --top longest calls with what each was given (a shell command's text; cut at 512 bytes)",
			"measured for every agent whose transcripts the runner reads; for one it cannot measure the answer names it and says so",
		},
		Action: "TranscriptTimeAction",
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "session", Type: ArgString, Optional: true, Field: "Session"},
		},
		Flags: []Flag{
			{Name: "top", Type: FlagUint, Default: uint(10), Field: "Top", FieldType: "uint16", Help: "how many of the longest calls to list (at most 100; 0 lists none)"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "print the answer as JSON: every number exact, times as unix ns",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by"},
		},
		Validate: func(b Bound) error {
			if n := uintOf(b.Flags["top"]); n > 100 {
				return fmt.Errorf("transcript time: --top is at most 100, got %d", n)
			}
			return nil
		},
		Examples: []string{
			"transcript time aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"transcript time --top 30 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
			"transcript time --json aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	// Not typable on the WebUI's command line, as transcript time: the task
	// detail's トークン row is where it reads this (issue 4da8d0ab).
	{
		Path: []string{"transcript", "usage"}, CmdlineSurfaces: CLI | TUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_TranscriptUsage},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/detail.go:formatUsageBlock"},
			{Surface: WebUI, At: "webui/static/next/tasks/detail.js:UsageRow"},
		},
		Notes: []string{
			"the tokens a task used, summed on its runner from the counts the agent writes to its transcript (transcript_read): input (not read from the cache), output (reasoning included), read from the cache, written to it -- four counts that do not overlap",
			"no session = every session recorded in the task's own worktree, so a resume, a /clear or a second agent adds up; in a directory shared with other work (a --no-worktree task's) only the session last written",
			"a model request counts once however often the transcript repeats it, a fork's copy of its parent's included; what subagents used is in the total and shown apart",
			"cost is what the agent itself reported, or not reported; the harness computes no price. A request the agent does not write to its transcript is not counted",
			"measured for claude, codex, pi, opencode, agy and harness-agent; kiro records no token counts and reads \"not measured\", never 0",
		},
		Action: "TranscriptUsageAction",
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "session", Type: ArgString, Optional: true, Field: "Session"},
		},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "print the answer as JSON: every number exact, cost in millionths of a US dollar",
				CmdlineSurfaces: CLI,
				SurfaceReason:   "the TUI renders into a results pane, not a pipe, so there is nothing for JSON to be read by"},
		},
		Examples: []string{
			"transcript usage aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			"transcript usage aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0f3c2a1e-5b6d-4e7f-8a9b-0c1d2e3f4a5b",
			"transcript usage --json aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	},
	// --- schedules (pillar S, docs/superpowers/specs/2026-11-15-pillar-s-schedules-design.md) ---
	//
	// The run and authority flags are the spawn rows (spawnFlags with
	// spawnSchedule), not copies. Typable on all three surfaces; the TUI
	// table and the WebUI dialog (and Compose's cron field, for `new`) are the
	// ModalSurfaces rows.
	{
		Path: []string{"schedule", "new"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ScheduleCreate},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleCreate"},
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#compose-cron"}, {Surface: TUI, At: "tui/bgform.go:OpenSchedule"}},
		Notes: []string{
			"create a server-kept cron schedule: each firing resumes the schedule's background task (the first firing creates it, or --task binds one now)",
			"needs the schedule_edit capability; the stored authority is bounded by yours, from the same --caps / --scope / --scope-for / --delegate-* flags as session new",
			"needs --cron, --repo or --task, --prompt, --deadline and (without --task) --agent; the run flags are session new --background's",
		},
		Action:    "ScheduleSpecAction",
		Const:     map[string]string{"Sub": "new"},
		Flags:     scheduleVerbFlags(true),
		Exclusive: scheduleExclusive(),
		AtLeastOne: []Rule{{Flags: []string{"repo", "task"},
			Reason: "the first firing needs a repo to create the task in, or --task names the task whose repo it is"}},
		Validate: func(b Bound) error {
			if err := scheduleValidate(b, true); err != nil {
				return fmt.Errorf("schedule new: %w", err)
			}
			return nil
		},
		Examples: []string{
			"schedule new --cron @daily --tz Asia/Tokyo --repo /r --agent claude --prompt triage --deadline 30m",
			"schedule new --cron @hourly --task aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --prompt check --deadline 10m",
		},
	},
	{
		Path: []string{"schedule", "edit"}, CmdlineSurfaces: CLI | TUI | WebUI,
		ModalSurfaces: []ModalSurface{{Surface: WebUI, At: "webui/index.html#schedules-modal-edit"}, {Surface: TUI, At: "tui/schedules.go:onScheduleEdit"}},
		MCP:           &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ScheduleEdit},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleEdit"},
		Notes: []string{
			"change a schedule's future firings: only the flags named are changed (--cron or --tz recomputes the next firing; --task binds a task to a schedule with none)",
			"the stored authority is recomputed with YOU as granter whether or not an authority flag is named, so an edit never leaves it wider than you",
			"--agent-arg and --runner/--host/--ip replace the stored value when named; naming none keeps it. A bare `schedule edit <id>` only refreshes the authority",
		},
		Action:    "ScheduleSpecAction",
		Const:     map[string]string{"Sub": "edit"},
		Args:      []Arg{{Name: "schedule-id", Type: ArgTaskID, Field: "ID"}},
		Flags:     scheduleVerbFlags(false),
		Exclusive: scheduleExclusive(),
		// One size block on the wire: naming one of the pair would overwrite
		// the other with its default.
		Requires: []Requirement{
			{Flags: []string{"rows"}, Needs: "cols", Reason: "the run's size is one value on the wire; naming one alone would overwrite the other with its default"},
			{Flags: []string{"cols"}, Needs: "rows", Reason: "the run's size is one value on the wire; naming one alone would overwrite the other with its default"},
		},
		Validate: func(b Bound) error {
			if err := scheduleValidate(b, false); err != nil {
				return fmt.Errorf("schedule edit: %w", err)
			}
			return nil
		},
		Examples: []string{
			"schedule edit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --cron @weekly",
			"schedule edit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --oneshot=false --deadline 1h",
		},
	},
	{
		Path: []string{"schedule", "run"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ScheduleRun},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleRun"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/schedules.go:SchedulesModel"},
			{Surface: WebUI, At: "webui/index.html#schedules-modal"},
		},
		Notes: []string{
			"fire a schedule now, outside its times (recorded run_now); its next firing is unchanged. Needs the schedule_run capability and reach to the schedule's task, plus spawn before its task is created or resume or resume_exact over its bound task",
			"a firing that starts nothing is recorded as such (skipped_busy while its task is queued, running or still stopping, skipped_no_task, skipped_task_gone, skipped_refused with the reason) and answered as an error naming that outcome, so the exit code is non-zero; --allow-skip prints it as the result and exits 0",
		},
		Action: "ScheduleIDAction",
		Const:  map[string]string{"Sub": "run"},
		Args:   []Arg{{Name: "schedule-id", Type: ArgTaskID, Field: "ID"}},
		Flags: []Flag{
			{Name: "allow-skip", Type: FlagBool, Default: false, Field: "AllowSkip", Help: "a skipped firing (skipped_busy, …) is the result and exits 0, not an error"},
		},
		Examples: []string{"schedule run aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "schedule run --allow-skip aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"schedule", "rm"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ScheduleDelete},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleDelete"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/schedules.go:SchedulesModel"},
			{Surface: WebUI, At: "webui/index.html#schedules-modal"},
		},
		Notes: []string{
			"delete a schedule; its task stays as an ordinary background task and a run in progress is not cancelled (cancel it to stop it)",
		},
		Action:   "ScheduleIDAction",
		Const:    map[string]string{"Sub": "rm"},
		Args:     []Arg{{Name: "schedule-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"schedule rm aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"schedule", "ls"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_ScheduleList},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleList"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/schedules.go:SchedulesModel"},
			{Surface: WebUI, At: "webui/index.html#schedules-modal"},
		},
		Notes: []string{
			"one row per schedule you can reach: id, cron + zone, next firing (in its zone), last outcome and age, task, agent, repo, prompt head. Needs no capability",
		},
		Action: "ScheduleLsAction",
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"schedule ls", "schedule ls --json"},
	},
	{
		Path: []string{"schedule", "show"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_ScheduleShow},
		WebUIDispatch: WebUIDispatch{Fn: "scheduleShow"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/schedules.go:SchedulesModel"},
			{Surface: WebUI, At: "webui/index.html#schedules-modal"},
		},
		Notes: []string{
			"a schedule's definition, stored authority, history (last 50 firings) and the wait statistics over its runs. Needs no capability",
		},
		Action: "ScheduleShowAction",
		Args:   []Arg{{Name: "schedule-id", Type: ArgTaskID, Field: "ID"}},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"schedule show aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	// --- issues (docs/superpowers/specs/2026-12-09-issue-tracker-design.md) ---
	//
	// The server-kept list a watcher files into and an operator decides from:
	// deciding an issue starts its task now. Typable on all three surfaces; the
	// TUI table and forms and the WebUI dialog are the ModalSurfaces rows.
	{
		Path: []string{"issue", "new"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueNew},
		WebUIDispatch: WebUIDispatch{Fn: "issueNew"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issueform.go:IssueFormModel"}, {Surface: WebUI, At: "webui/index.html#compose-issue"}},
		Notes: []string{
			"file an issue into the server's list (at most 1000; `issue rm` a closed one when it is full). Needs the issue_edit capability. Filing starts nothing: an operator or a task holding issue_decide and spawn answers it with `issue decide`",
			"--key makes filing idempotent: a key the list already holds answers `exists` with that issue's id (or none, when the issue is outside your reach) and files nothing",
			"--repo is where the decision's task will work (required before it is decided; `issue edit` can add it); --agent names the profile, empty = the runner default; each --agent-arg is kept with the issue and given to its agent when a decision runs it and names no args of its own",
		},
		Action:   "IssueNewAction",
		Flags:    issueNewFlags(),
		Validate: issueNewValidate,
		Examples: []string{
			"issue new --title flaky-TestX --body fails-1-in-6 --key https://ci.example/run/42 --repo /r --agent claude --proposal retry-it --proposal pin-the-seed",
		},
	},
	{
		Path: []string{"issue", "edit"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueEdit},
		WebUIDispatch: WebUIDispatch{Fn: "issueEdit"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issueform.go:IssueFormModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal-edit"}},
		Notes: []string{
			"change an open issue's title, body, repo, agent or agent args: only the flags named are changed (--agent-arg replaces the whole list; --agent-arg \"\" clears it); the key never changes. Needs issue_edit",
			"--proposal N --text T rewrites proposal N in place: the same number, the other proposals untouched; a proposal is never removed or reordered, so the numbers a decider read stay theirs. One proposal per edit; `issue propose` adds one",
		},
		Action:     "IssueEditAction",
		Args:       []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Flags:      issueEditFlags(),
		AtLeastOne: []Rule{{Flags: []string{"title", "body", "repo", "agent", "agent-arg", "proposal", "text"}, Reason: "an edit that names nothing changes nothing"}},
		Requires:   issueEditRequires(),
		Validate:   issueEditValidate,
		Examples:   []string{"issue edit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --repo /r", "issue edit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --proposal 1 --text pin-the-seed-to-42"},
	},
	{
		Path: []string{"issue", "propose"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssuePropose},
		WebUIDispatch: WebUIDispatch{Fn: "issuePropose"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issueform.go:IssueFormModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"add an approach to an open issue, for the decider to choose by number (at most 8 per issue). Needs issue_edit",
		},
		Action:   "IssueProposeAction",
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Flags:    []Flag{{Name: "text", Type: FlagString, Default: "", Field: "Text", Required: true, Help: fmt.Sprintf("the approach, at most %d characters", protocol.IssueTextMax)}},
		Validate: issueTextValidate("issue propose"),
		Examples: []string{"issue propose aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --text skip-it-on-CI"},
	},
	{
		Path: []string{"issue", "decide"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueDecide},
		WebUIDispatch: WebUIDispatch{Fn: "issueDecide"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issueform.go:IssueFormModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"answer an open issue by choosing a proposal (--proposal N) and/or writing free text (--text): this starts a task now, in the issue's repo with its agent, as a background run (--deadline, default 1h) and returns the task's id. The issue is running until the task ends, then closes as task_succeeded, task_failed or task_cancelled",
			"which bits: a NEW task needs issue_decide and spawn, and a place under your spawn limits; --task <ended task of yours> resumes one instead and needs issue_decide and resume (the task in your resume scope), creates nothing, and so needs no spawn and no room. A task denied spawn, or refused spawn_limit, should look in ls for an ended task of its own to resume before asking the operator",
			issueDecideOffNote(),
			"the run ends as a `session new --background` run does: at a turn's end by --turn-end's signal (default any: the screen quiet for --quiet, the agent's lifecycle idle, or its program status idle or done; a --stream session: lifecycle), after --blocked waiting on a human, at --deadline, or still queued after --queue-timeout (default 1h here; 0 = none). --turn-end off keeps a run alive across turn ends until its deadline; the task's prompt says which signals end it",
			"--agent A runs this decision's task with agent profile A instead of the issue's (the issue keeps its own; with --task, A also replaces the task's recorded agent), and each --agent-arg is appended to that run's agent command line, as on `session new`. Naming no --agent-arg, the run takes the issue's own agent args (issue new / edit --agent-arg) when it runs the issue's agent, and none when --agent names another; a lone --agent-arg \"\" runs with none. A profile no connected runner serving the repo advertises is refused (profile_unavailable; with none connected the task queues). The decision and its history entry record the agent and args the run was given",
			"--deliver (default commit) says what the task leaves behind, in its prompt: commit on its own branch, land as the repository's rules say, or none for an investigation. For commit and land, a task that ends succeeded is checked: uncommitted changes in its worktree close the issue as `unfinished` instead of task_succeeded, and its history names the paths",
			"The started task holds only what you grant by --caps / --scope / --scope-for / --delegate-*, bounded by yours; naming none grants none. The task that filed the issue, and its descendants, may decide it too",
			"--task <ended task id> resumes that task instead of starting a new one: the same id, chat topic and worktree, with the same prompt shape, --deadline default, runner pin and authority rules as a new task (what you grant replaces the task's previous authority; naming none grants none). It needs resume instead of spawn and the task in your resume scope; a task that is queued, running or detached is refused (task_running). The agent starts fresh in the worktree unless --resume-conversation is given. The issue closes when that run ends; the task id stays in the issue's record",
			"--drop --text REASON answers \"do not do this\" instead: no task is started, the issue closes as `dropped` and the reason is kept as the decision. It needs issue_decide only (no spawn, and the issue needs no repo) and takes no --proposal, --task, --deliver or `session new` option. The filer may drop its own issue this way; `issue close` withdraws one with no reason",
			"the issue's title and body reach the task fenced as the filer's words, never as an instruction",
		},
		Action:     "IssueDecideAction",
		Args:       []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Flags:      issueDecideFlags(),
		Exclusive:  issueDecideExclusive(),
		Requires:   issueDecideRequires(),
		AtLeastOne: []Rule{{Flags: []string{"proposal", "text"}, Reason: "a decision tells the task something: choose a proposal or write text; a --drop needs --text, the reason"}},
		Validate:   issueDecideValidate,
		Examples: []string{
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --proposal 1 --deadline 30m",
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --text fix-it --caps file_read,file_write",
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --drop --text already-fixed-on-main",
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --proposal 0 --task bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --text look-into-it --deliver none --agent codex --agent-arg --model --agent-arg o3",
			"issue decide aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --proposal 2 --turn-end off --deadline 3h",
		},
	},
	{
		Path: []string{"issue", "close"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueClose},
		WebUIDispatch: WebUIDispatch{Fn: "issueClose"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"drop an open issue without starting anything (it closes as `dropped`; it can be reopened). Needs issue_edit",
		},
		Action:   "IssueIDAction",
		Const:    map[string]string{"Sub": "close"},
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"issue close aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"issue", "reopen"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueReopen},
		WebUIDispatch: WebUIDispatch{Fn: "issueReopen"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"reopen a closed issue so it can be decided again. Needs issue_edit",
		},
		Action:   "IssueIDAction",
		Const:    map[string]string{"Sub": "reopen"},
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"issue reopen aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"issue", "rm"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueRm},
		WebUIDispatch: WebUIDispatch{Fn: "issueRm"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"delete a closed issue, or an archived one (an open or running one is refused: close it first). Needs issue_edit",
		},
		Action:   "IssueIDAction",
		Const:    map[string]string{"Sub": "rm"},
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"issue rm aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"issue", "archive"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueArchive},
		WebUIDispatch: WebUIDispatch{Fn: "issueArchive"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/static/next/manage/issues.js:IssuesView"}},
		Notes: []string{
			"move a closed issue out of the live list into the archive: `issue ls` stops showing it and the live list's 1000-issue cap stops counting it, but `issue ls --archived` and `issue show` still read it and its --key still answers `exists`. A closed issue is archived by itself a week after it closed; this does it now. An open or running one is refused. Needs issue_edit",
		},
		Action:   "IssueIDAction",
		Const:    map[string]string{"Sub": "archive"},
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"issue archive aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"issue", "unarchive"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueUnarchive},
		WebUIDispatch: WebUIDispatch{Fn: "issueUnarchive"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/static/next/manage/issues.js:IssuesView"}},
		Notes: []string{
			"move an archived issue back into the live list, closed (reopen it to decide it). Refused when the live list already holds 1000 issues. Needs issue_edit",
		},
		Action:   "IssueIDAction",
		Const:    map[string]string{"Sub": "unarchive"},
		Args:     []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"issue unarchive aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		// CLI only: a script calls it right after its push.
		Path: []string{"issue", "landed"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueLanded},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: "the record is the time the server hears of the push, so only what pushed can send a true one; the TUI and the page push nothing, and a button there would record when it was pressed"}},
		Notes: []string{
			"say that an issue's work is on the trunk, for whatever pushed it to call right after the push succeeded (a landing script, or the task that landed). The issue's history gets one `landed` entry with the server's time, and `issue stats` reads the wait from the end of the run to it. Nothing is checked against a repository: it is your word. The issue's state does not change",
			"name the issue by its id, or by --task: the issue that task's row names (`issue=` in `ls`), which a script finds from a branch called harness/<task-id>. One landing per run is kept: repeating it answers ok and keeps the first. An archived issue takes one too; an issue no decision started a task for has no run and is refused (no_run)",
			"needs issue_edit, with the issue in that bit's scope; the task a decision started or resumed needs no bit for its own issue",
		},
		Action: "IssueLandedAction",
		Args:   []Arg{{Name: "issue-id", Type: ArgTaskID, Optional: true, Field: "ID"}},
		Flags: []Flag{
			{Name: "task", Type: FlagString, Default: "", Field: "Task",
				Help: "the task whose work landed (32 hex), instead of an issue id: the task of the issue's newest run"},
			{Name: "commit", Type: FlagString, Default: "", Field: "Commit",
				Help: "the commit that was pushed (hex), kept in the history entry"},
		},
		ExactlyOne: []Rule{{Flags: []string{"issue-id", "task"}, Reason: "both name the issue"}},
		Validate:   issueLandedValidate,
		Examples:   []string{"issue landed --commit 0123abcd aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "issue landed --task bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	},
	{
		Path: []string{"issue", "ls"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueList},
		WebUIDispatch: WebUIDispatch{Fn: "issueList"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"one row per issue you can reach: id, state, close reason, title, repo, proposals, tasks, age. --state, --repo and --key-prefix each narrow the list and combine with AND; --group repo or --group key-prefix lists it under one heading per repo or per key prefix. Needs issue_view, issue_edit or issue_decide; an operator sees every issue; a task by default only those its own subtree filed, more with a wider scope for the issue bit it holds",
		},
		Action: "IssueLsAction",
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
			{Name: "state", Type: FlagString, Default: IssueStateAll, Field: "State",
				FieldType: "IssueStateFilter", Convert: "parseIssueStateFlag",
				Help: "list only issues in these states: all, open, running, closed, or closed:REASON (the word the state column prints, e.g. closed:dropped); several joined by commas. Applies to --json too"},
			{Name: "repo", Type: FlagString, Custom: argListValue, Field: "Repos",
				Help: "list only issues filed for this repo (repeatable: any of them). Matched EXACTLY against the registered repo string (the repo= column), no prefix, substring or path cleaning; - selects issues filed with no repo. Applies to --json too"},
			{Name: "key-prefix", Type: FlagString, Default: "", Field: "KeyPrefix",
				Help: "list only issues whose key (issue new --key) starts with this; an issue with no key never matches a non-empty prefix. Applies to --json too"},
			{Name: "archived", Type: FlagBool, Default: false, Field: "Archived",
				Help: "list the archive instead of the live list: closed issues moved out by `issue archive` or by the server a week after they closed. The other flags narrow it as they narrow the live list"},
			{Name: "group", Type: FlagString, Default: "none", Field: "Group",
				FieldType: "IssueGroupBy", Convert: "parseIssueGroupFlag",
				Help: "none, repo or key-prefix: a heading per repo, or per key up to its first \":\" (ux:, flaky:), with its rows beneath; in byte order, issues with none last under -. With --json the document is {\"groups\":[{\"repo\":...,\"issues\":[...]}]}, key_prefix in place of repo for key-prefix, \"\" for none"},
		},
		Examples: []string{"issue ls", "issue ls --json", "issue ls --state running", "issue ls --state open,running", "issue ls --state closed:task_failed",
			"issue ls --repo /src/app --repo /src/lib", "issue ls --group repo", "issue ls --group key-prefix", "issue ls --key-prefix flaky:", "issue ls --archived"},
	},
	{
		Path: []string{"issue", "show"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueShow},
		WebUIDispatch: WebUIDispatch{Fn: "issueShow"},
		ModalSurfaces: []ModalSurface{{Surface: TUI, At: "tui/issues.go:IssuesModel"}, {Surface: WebUI, At: "webui/index.html#issues-modal"}},
		Notes: []string{
			"an issue's body (written by the filer), numbered proposals, decision, the tasks it started and its history (last 50 entries). Needs issue_view, issue_edit or issue_decide, and the issue within your reach; a task started or resumed by an issue decision shows that issue with no bit",
		},
		Action: "IssueShowAction",
		Args:   []Arg{{Name: "issue-id", Type: ArgTaskID, Field: "ID"}},
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"issue show aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"issue", "stats"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_IssueStats},
		WebUIDispatch: WebUIDispatch{Fn: "issueStats"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/issue_stats.go:IssueStatsModel"},
			{Surface: WebUI, At: "webui/static/next/manage/issue_stats.js:IssueStatsView"},
		},
		Notes: []string{
			"how fast issues are filed and closed: one row per time bucket with how many issues were filed in it, how many closed in it, and how many were open at its end. Counts every issue you can reach, as `issue ls` does (one request; the server answers each issue's filing and closing time). Needs issue_view, issue_edit or issue_decide",
			"closed = the latest time each issue that is closed NOW moved to closed: the `closed` history entry (issue close, decide --drop) or the `ended` entry of the run that closed it; an `ended` entry that only replaces a provisional task_cancelled reason does not move it again. An issue reopened and closed again counts once, at its latest close; one reopened and still open counts as never closed, so reopening an issue removes its earlier close from the past buckets",
			"open = filed and not closed by the end of the bucket (open and running both count): filed up to then minus closed up to then, over every issue you can reach, not only those filed inside the window. A removed issue (`issue rm`) is in no count",
			"buckets start on local clock boundaries (1h: each hour; 3h: 00:00, 03:00, …; 1d: midnight) and the last one holds now. --since (default: 24 buckets) is how far back the first bucket reaches; --repo counts only the issues filed for that repo, matched exactly (- for no repo)",
			"--json also gives, over the same issues: the pace (filed and closed a day in the window, and days until none is open only while more close than are filed); the wait for a decision and the time in runs (median and p85); the share closed within N days of filing, by Kaplan-Meier, so issues still open count as not closed yet instead of being left out; the age of the open ones and the oldest; the share reopened; new issues per close, by kind; and the wait from the end of a run to its landing. A kind is the key up to its first \":\", as `issue ls --group key-prefix` groups. Only the pace and new-per-close are about the window; the rest is about every issue counted",
			"each figure prints how many issues it is over (n). What the record does not show is counted as unknown, never as 0: a history past its 50 entries, a run with no recorded end, a landing nobody reported. Landings are what `issue landed` was told, so that wait is a reference value",
		},
		Action: "IssueStatsAction",
		Flags: []Flag{
			{Name: "bucket", Type: FlagString, Default: "3h", Field: "Bucket", FieldType: "IssueStatsBucket",
				Convert: "parseIssueStatsBucketFlag", OneOf: IssueStatsBucketNames,
				Help: "bucket size: 1h, 3h or 1d"},
			{Name: "since", Type: FlagString, Default: "", Field: "Since", FieldType: "time.Duration",
				Convert: "parseIssueStatsSinceFlag",
				Help:    fmt.Sprintf("how far back the first bucket reaches: a duration such as 12h, 7d or 1d12h (default: %d buckets; at most %d buckets)", IssueStatsDefaultBuckets, IssueStatsMaxBuckets)},
			{Name: "repo", Type: FlagString, Default: "", Field: "Repo",
				Help: "count only issues filed for this repo, matched EXACTLY against the registered repo string (no prefix or path cleaning); - counts the issues filed with no repo. Default: every repo"},
			{Name: "key-prefix", Type: FlagString, Custom: argListValue, Field: "KeyPrefixes",
				Help: "count only issues whose key starts with this, e.g. bug: (repeatable: any of them); - is the issues of no kind, whose key has no \":\" or that have no key"},
			{Name: "exclude-key-prefix", Type: FlagString, Custom: argListValue, Field: "ExcludeKeyPrefixes",
				Help: "leave out issues whose key starts with this (repeatable; - as for --key-prefix), e.g. idea: to count only work"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document: the window, the totals, every bucket and every figure, zeros included; a value that is not known is null"},
		},
		Validate: issueStatsValidate,
		Examples: []string{"issue stats", "issue stats --bucket 1h --since 12h", "issue stats --bucket 1d --since 14d --repo /src/app", "issue stats --exclude-key-prefix idea:", "issue stats --json"},
	},
	// --- credentials (docs/superpowers/specs/2026-11-21-credential-tasks-design.md) ---
	//
	// keygen and bind write a secret file on the host that will use the
	// credential, so they are CLI only; new / rekey / ls / revoke are on all
	// three command lines, beside the TUI's credentials table and the WebUI's
	// Credentials dialog. The authority flags are the spawn rows
	// (credentialAuthorityFlags), not copies.
	{
		Path: []string{"credential", "keygen"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{},
		Notes: []string{
			"on the host that will use the credential: generate an Ed25519 key pair, write the seed to --out (mode 0600, never overwritten) and print the public key (64 hex) for `credential new --pubkey`; the seed never leaves this host",
			"the file holds the seed alone: once `credential new --pubkey` has printed the task id, the credential is `<task-id>:<seed>`",
		},
		Action: "CredentialKeygenAction",
		Flags: []Flag{
			{Name: "out", Type: FlagString, Default: "", Field: "Out", Required: true,
				Help: "file the seed is written to (mode 0600); an existing file is refused"},
		},
		Examples: []string{"credential keygen --out ./ci.seed"},
	},
	{
		Path: []string{"credential", "bind"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{},
		Notes: []string{
			"on the host that will use the credential, after `credential new --pubkey` / `credential rekey --pubkey` printed the task id: turn the seed file `credential keygen` wrote into the credential file `<task-id>:<seed>` (mode 0600, replaced atomically; the seed is never printed)",
			"refuses a file that already holds `<id>:<seed>`, one that is not a bare 64-hex seed, and one readable by group or other",
		},
		Action: "CredentialBindAction",
		Args:   []Arg{{Name: "credential-id", Type: ArgTaskID, Field: "ID"}},
		Flags: []Flag{
			{Name: "file", Type: FlagString, Default: "", Field: "File", Required: true,
				Help: "the seed file from `credential keygen --out`; rewritten in place as the credential file"},
		},
		Validate: func(b Bound) error {
			if len(b.Args) > 0 {
				if raw, err := hex.DecodeString(b.Args[0]); err != nil || len(raw) != 16 {
					return fmt.Errorf("credential bind: credential id: want 32 hex characters")
				}
			}
			return nil
		},
		Examples: []string{"credential bind aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --file ./ci.seed"},
	},
	{
		Path: []string{"credential", "new"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CredentialIssue},
		WebUIDispatch: WebUIDispatch{Fn: "credentialNew"},
		// The TUI issues from its command line (N in the credentials table
		// prefills it), so the table is not this verb's surface there.
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#credentials-modal"},
		},
		SurfaceNotes: credentialSecretNotes,
		Notes: []string{
			"issue a credential task: an expiring identity for a script outside the harness, holding at most your own caps within your scope (needs credential_issue). It never holds credential_issue or schedule_edit",
			"without --pubkey a key pair is generated here and the secret `<task-id>:<seed>` is handed over once (where, below); with --pubkey nothing secret exists on this side and the output names the `credential bind` command the key holder runs",
			"the script then runs with HARNESS_CREDENTIAL_FILE=<file> (or HARNESS_CREDENTIAL, or --credential-file): it connects as this task and as nothing else",
		},
		Action:    "CredentialIssueAction",
		Const:     map[string]string{"Sub": "new"},
		Flags:     credentialIssueFlags(true),
		Exclusive: []Rule{{Flags: []string{"out", "pubkey"}, Reason: "one generates the key here and the other registers a key made elsewhere"}},
		Validate:  credentialIssueValidate("credential new"),
		Examples: []string{
			"credential new --ttl 30d --name nightly --caps schedule_run,resume_exact --out ./nightly.cred",
			"credential new --ttl 7d --pubkey 0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a",
		},
	},
	{
		Path: []string{"credential", "rekey"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CredentialRekey},
		WebUIDispatch: WebUIDispatch{Fn: "credentialRekey"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/credentials.go:CredentialsModel"},
			{Surface: WebUI, At: "webui/index.html#credentials-modal"},
		},
		SurfaceNotes: credentialSecretNotes,
		Notes: []string{
			"give a credential a new key and a new expiry under the same id; the old key stops at once. Works on a live, revoked or expired one. Needs credential_issue, and the credential must be your own descendant (the operator: any)",
			"--caps / --scope / ... only narrow what the credential recorded; naming none keeps it",
		},
		Action:    "CredentialIssueAction",
		Const:     map[string]string{"Sub": "rekey"},
		Args:      []Arg{{Name: "credential-id", Type: ArgTaskID, Field: "ID"}},
		Flags:     credentialIssueFlags(false),
		Exclusive: []Rule{{Flags: []string{"out", "pubkey"}, Reason: "one generates the key here and the other registers a key made elsewhere"}},
		Validate:  credentialIssueValidate("credential rekey"),
		Examples: []string{
			"credential rekey aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --ttl 30d --out ./nightly.cred",
		},
	},
	{
		Path: []string{"credential", "ls"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List},
		WebUIDispatch: WebUIDispatch{Fn: "credentialList"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/credentials.go:CredentialsModel"},
			{Surface: WebUI, At: "webui/index.html#credentials-modal"},
		},
		Notes: []string{
			"one row per credential task you can reach: id, status, name, expiry, last use (unknown after a server restart), caps and scope. Needs no capability",
		},
		Action: "CredentialLsAction",
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"credential ls", "credential ls --json"},
	},
	{
		Path: []string{"credential", "revoke"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_Cancel},
		WebUIDispatch: WebUIDispatch{Fn: "credentialRevoke"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/credentials.go:CredentialsModel"},
			{Surface: WebUI, At: "webui/index.html#credentials-modal"},
		},
		Notes: []string{
			"end a credential now (the existing cancel, refused for a task that is not a credential): its connections close and its next handshake is refused `revoked`. Needs cancel over it; `credential rekey` brings the id back with a new key",
		},
		Action:   "CredentialRevokeAction",
		Args:     []Arg{{Name: "credential-id", Type: ArgTaskID, Field: "ID"}},
		Examples: []string{"credential revoke aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	// --- users (docs/superpowers/specs/2026-12-29-users-design.md) ---
	{
		Path: []string{"user", "add"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_CredentialIssue, protocol.TaskControlKind_UserInvite},
		WebUIDispatch: WebUIDispatch{Fn: "userAdd"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		SurfaceNotes: userSecretNotes,
		Notes: []string{
			"add a person: a login of their own whose tasks, schedules and credentials belong to them, seeing only those. Operator only. NAME is lower-case letters, digits and hyphens, unique, not operator",
			"it holds every capability a user may (not the board's operator bits, the server's or the runners'); --caps narrows it, and --delegate-caps what its tasks may hand on (default: the same)",
			"its tasks start only on a runner that serves it: runner enroll --serves NAME, or runner serves KEY NAME",
			"best with --pubkey, from `credential keygen` on the person's own machine: then no secret passes through here, and the output names the `credential bind` they run. Without it the secret is handed over once",
			"with an identity provider configured (oidc provider set), --invite adds them with no key at all: they open the link it prints and log in there",
			"it does not expire unless --ttl says when; user disable stops it at any time",
		},
		Action:    "CredentialIssueAction",
		Const:     map[string]string{"Sub": "user-add"},
		Args:      []Arg{{Name: "name", Type: ArgString, Field: "Name"}},
		Flags:     userIssueFlags(true),
		Exclusive: []Rule{{Flags: []string{"out", "pubkey", "invite"}, Reason: "the key is generated here, or made elsewhere, or there is none"}},
		Validate:  userIssueValidate("user add"),
		Examples: []string{
			"user add alice --pubkey 0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a",
			"user add alice --out ./alice.cred",
			"user add alice --invite",
			"user add alice --ttl 30d",
		},
	},
	{
		Path: []string{"user", "ls"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserLogins},
		WebUIDispatch: WebUIDispatch{Fn: "userList"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"one row per user you can see: id, live, disabled or expired, name, when it expires, the tasks it owns and how many are live, the connected runners that serve it, how it can log in and how many logins it has, last login (unknown after a server restart), caps and scope",
		},
		Action: "UserLsAction",
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"user ls", "user ls --json"},
	},
	{
		Path: []string{"user", "rekey"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_CredentialRekey},
		WebUIDispatch: WebUIDispatch{Fn: "userRekey"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		SurfaceNotes: userSecretNotes,
		Notes: []string{
			"give a user a new key; the old one and every login of theirs stop at once. A disabled or expired user is enabled again, with its schedules and credentials as they were. Operator only",
			"the expiry stays as it was unless --ttl; one that has passed needs a new --ttl, or user expiry --never first",
			"--caps / --scope / ... only narrow what the user holds; naming none keeps it",
		},
		Action:    "CredentialIssueAction",
		Const:     map[string]string{"Sub": "user-rekey"},
		Args:      []Arg{{Name: "user", Type: ArgString, Field: "Name"}},
		Flags:     userIssueFlags(false),
		Exclusive: []Rule{{Flags: []string{"out", "pubkey"}, Reason: "one generates the key here and the other registers a key made elsewhere"}},
		Validate:  userIssueValidate("user rekey"),
		Examples:  []string{"user rekey alice --out ./alice.cred"},
	},
	{
		Path: []string{"user", "disable"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_Cancel},
		WebUIDispatch: WebUIDispatch{Fn: "userDisable"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"stop a user: its connections close, its login and its credentials are refused, its schedules do not fire. Its tasks, running and queued, go on unless --cancel-tasks. user enable enables it again. Operator only",
		},
		Action: "UserDisableAction",
		Args:   []Arg{{Name: "user", Type: ArgString, Field: "User"}},
		Flags: []Flag{
			{Name: "cancel-tasks", Type: FlagBool, Default: false, Field: "CancelTasks",
				Help: "also cancel every task it owns that has not ended"},
		},
		Examples: []string{"user disable alice", "user disable alice --cancel-tasks"},
	},
	{
		Path: []string{"user", "rm"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_PruneTasks},
		WebUIDispatch: WebUIDispatch{Fn: "userRm"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"forget a disabled user. Refused while a task or a schedule still belongs to it: prune the tasks and remove the schedules first. Its workspace copies on the server are deleted with it. Operator only",
		},
		Action:   "UserRmAction",
		Args:     []Arg{{Name: "user", Type: ArgString, Field: "User"}},
		Examples: []string{"user rm alice"},
	},
	{
		Path: []string{"user", "enable"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserEnable},
		WebUIDispatch: WebUIDispatch{Fn: "userEnable"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"make a disabled user live again with the key and the identity links it had; its schedules fire and its credentials work again. Its ended logins stay ended. An expiry it had still holds; one that has passed is moved with user expiry. Operator only",
		},
		Action:   "UserEnableAction",
		Args:     []Arg{{Name: "user", Type: ArgString, Field: "User"}},
		Examples: []string{"user enable alice"},
	},
	{
		Path: []string{"user", "expiry"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserExpiry},
		WebUIDispatch: WebUIDispatch{Fn: "userExpiry"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"set when a user stops by itself, or that it never does. At that time it is as if disabled: its login and credentials are refused and its schedules do not fire, while its running and queued tasks go on. Operator only",
			"a user the expiry stopped is live again at once; one stopped with user disable stays disabled",
		},
		Action: "UserExpiryAction",
		Args:   []Arg{{Name: "user", Type: ArgString, Field: "User"}},
		AtLeastOne: []Rule{{Flags: []string{"ttl", "never"},
			Reason: "say when the user expires, or --never"}},
		Exclusive: []Rule{{Flags: []string{"ttl", "never"}, Reason: "one sets an expiry and the other removes it"}},
		Flags: []Flag{
			{Name: "ttl", Type: FlagString, Default: "", Field: "TTL",
				Help: "how long from now, on the server's clock: a Go duration or days (`30d`), at most 3650d"},
			{Name: "never", Type: FlagBool, Default: false, Field: "Never", Help: "remove the expiry"},
		},
		Validate: userTTLValidate("user expiry"),
		Examples: []string{"user expiry alice --ttl 30d", "user expiry alice --never"},
	},
	{
		Path: []string{"user", "invite"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserInvite},
		WebUIDispatch: WebUIDispatch{Fn: "userInvite"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"print a one-time link, good for 24 hours, that links an identity at a configured provider to the user: whoever opens it first and logs in becomes that user. A new one replaces an unused one. Operator only",
			"the link opens in a browser; `harness-cli login -` asks for it in a terminal, so that it stays out of the shell's history",
		},
		Action:   "UserInviteAction",
		Args:     []Arg{{Name: "user", Type: ArgString, Field: "User"}},
		Examples: []string{"user invite alice"},
	},
	{
		Path: []string{"user", "unlink"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserUnlink},
		WebUIDispatch: WebUIDispatch{Fn: "userUnlink"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"remove a user's links to one issuer, named by its URL or its provider's name; the logins made through it end. Operator only",
		},
		Action:   "UserUnlinkAction",
		Args:     []Arg{{Name: "user", Type: ArgString, Field: "User"}, {Name: "issuer", Type: ArgString, Field: "Issuer"}},
		Examples: []string{"user unlink alice home"},
	},
	{
		Path: []string{"user", "logins"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_List, protocol.TaskControlKind_UserLogins, protocol.TaskControlKind_UserLoginEnd},
		WebUIDispatch: WebUIDispatch{Fn: "userLogins"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"the identities a user is linked to and the logins that work now, each with when it ends; every user you may ask about when none is named. A user sees and ends their own only",
		},
		Action: "UserLoginsAction",
		Args:   []Arg{{Name: "user", Type: ArgString, Field: "User", Optional: true}},
		Flags: []Flag{
			{Name: "end", Type: FlagString, Default: "", Field: "End",
				Help: "end one login, named by at least 8 hex of the id the list shows, or all; needs the user named"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Validate: func(b Bound) error {
			if b.Str("end") != "" && len(b.Args) == 0 {
				return fmt.Errorf("user logins: --end needs the user named")
			}
			return nil
		},
		Examples: []string{"user logins", "user logins alice", "user logins alice --end 3f9c01ab7e2d4c5a"},
	},
	{
		Path: []string{"logout"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_UserLoginEnd},
		WebUIDispatch: WebUIDispatch{Fn: "logout"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/users.go:UsersModel"},
			{Surface: WebUI, At: "webui/static/next/manage/users.js:UsersView"},
		},
		Notes: []string{
			"end the login this connection uses, made by `login` or the WebUI's login; its connections close. A user's own key is not a login and is not ended",
		},
		Action:   "LogoutAction",
		Examples: []string{"logout"},
	},
	{
		Path: []string{"login"}, CmdlineSurfaces: CLI,
		MCPNotATool: "it waits for the code its person reads in a browser, on this process's stdin",
		Sends:       []protocol.TaskControlKind{},
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: Impossible, Why: "a TUI with no login has no connection to show a screen for; harness-tui --login URL runs it before the screen starts"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/static/next/kernel/login.js:LoginView", Why: "the page logs in itself, without a code"},
		},
		Notes: []string{
			"log in as a user through an identity provider: prints a link to open in any browser, asks for the code the page shows, and writes a login that ends by itself (oidc ls: login ttl)",
			"URL is the server's https address, or a whole invitation link. The login goes to ~/.config/harness/login/HOST.cred and is used only when named: --credential-file or HARNESS_CREDENTIAL_FILE",
		},
		Action: "LoginAction",
		Args:   []Arg{{Name: "url", Type: ArgString, Field: "URL"}},
		Flags: []Flag{
			{Name: "out", Type: FlagString, Default: "", Field: "Out", Help: "write the login to this file instead (mode 0600; an existing file is never overwritten)"},
		},
		Examples: []string{"login https://harness.example.com", "login 'https://harness.example.com/#invite=...'"},
	},
	// --- the identity providers (2026-12-29-oidc-login-design.md §4) ---
	{
		Path: []string{"oidc", "ls"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OidcShow},
		WebUIDispatch: WebUIDispatch{Fn: "oidcList"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/oidc.go:OIDCModel"},
			{Surface: WebUI, At: "webui/static/next/manage/oidc.js:OIDCView"},
		},
		Notes: []string{
			"how users log in through identity providers: the public URL, the redirect URI to register at a provider, the login lifetime, and each provider with its linked users. A client secret is shown only as set or not. Operator only",
		},
		Action: "OIDCLsAction",
		Flags: []Flag{
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "one JSON document with every field, none elided"},
		},
		Examples: []string{"oidc ls", "oidc ls --json"},
	},
	{
		Path: []string{"oidc", "set"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OidcSet},
		WebUIDispatch: WebUIDispatch{Fn: "oidcSet"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/oidc.go:OIDCModel"},
			{Surface: WebUI, At: "webui/static/next/manage/oidc.js:OIDCView"},
		},
		Notes: []string{
			"change the public URL or the login lifetime; it applies at once. Operator only",
		},
		Action: "OIDCSetAction",
		Flags: []Flag{
			{Name: "public-url", Type: FlagString, Default: "", Field: "PublicURL",
				Help: "where browsers reach this server: https://HOST[:PORT], or http to a loopback host"},
			{Name: "login-ttl", Type: FlagString, Default: "", Field: "LoginTTL", FieldType: "time.Duration", Convert: "ParseLoginTTL",
				Help: "how long a login lasts, 5m to 90d (7d until set). A shorter one also cuts the logins there are; a longer one applies to new ones only"},
		},
		AtLeastOne: []Rule{{Flags: []string{"public-url", "login-ttl"}}},
		Examples:   []string{"oidc set --public-url https://harness.example.com", "oidc set --login-ttl 30d"},
	},
	{
		Path: []string{"oidc", "provider", "set"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OidcShow, protocol.TaskControlKind_OidcProviderSet},
		WebUIDispatch: WebUIDispatch{Fn: "oidcProviderSet"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/oidc.go:OIDCModel"},
			{Surface: WebUI, At: "webui/static/next/manage/oidc.js:OIDCView"},
		},
		Notes: []string{
			"add an identity provider, or change one: what is not named stays as it is. The provider's discovery document is read first, and nothing is stored when it is missing or names another issuer. Operator only",
			"another issuer drops the stored client secret, and ends the logins made through the old one: refused, with the users listed, until --force",
		},
		SurfaceNotes: map[Surface][]string{WebUI: {"a client secret is typed in the provider's form, not here"}},
		Action:       "OIDCProviderSetAction",
		Args:         []Arg{{Name: "name", Type: ArgString, Field: "Name"}},
		Flags: []Flag{
			{Name: "issuer", Type: FlagString, Default: "", Field: "Issuer", Help: "the provider's issuer URL, exactly as its discovery document names it"},
			{Name: "client-id", Type: FlagString, Default: "", Field: "ClientID", Help: "the client id the provider gave this server"},
			{Name: "client-secret-file", Type: FlagString, Default: "", Field: "ClientSecretFile", CmdlineSurfaces: CLI | TUI,
				SurfaceReason: "a browser page has no file to name; the provider's form takes the secret",
				Help:          "read the client secret from this file (- for stdin, on the CLI)"},
			{Name: "no-client-secret", Type: FlagBool, Default: false, Field: "NoClientSecret", Help: "remove the stored client secret"},
			{Name: "scopes", Type: FlagString, Default: "", Field: "Scopes", Help: "what to ask the provider for, comma-separated; must include openid (openid,email until set)"},
			{Name: "no-check", Type: FlagBool, Default: false, Field: "NoCheck", Help: "store it without reading its discovery document"},
			{Name: "force", Type: FlagBool, Default: false, Field: "Force", Help: "change the issuer even though users lose their login"},
		},
		Exclusive: []Rule{{Flags: []string{"client-secret-file", "no-client-secret"}, Reason: "one sets the secret and the other removes it"}},
		Examples: []string{
			"oidc provider set home --issuer https://id.example.com/realms/main --client-id harness --client-secret-file ./home.secret",
			"oidc provider set home --scopes openid,email,profile",
		},
	},
	{
		Path: []string{"oidc", "provider", "rm"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_OidcProviderRm},
		WebUIDispatch: WebUIDispatch{Fn: "oidcProviderRm"},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/oidc.go:OIDCModel"},
			{Surface: WebUI, At: "webui/static/next/manage/oidc.js:OIDCView"},
		},
		Notes: []string{
			"remove an identity provider; the logins through it end at once. Refused while users have one or no other way in, listing them, until --force. The links stay, so setting the same issuer again restores them. Operator only",
		},
		Action: "OIDCProviderRmAction",
		Args:   []Arg{{Name: "name", Type: ArgString, Field: "Name"}},
		Flags: []Flag{
			{Name: "force", Type: FlagBool, Default: false, Field: "Force", Help: "remove it even though users lose their login"},
		},
		Examples: []string{"oidc provider rm home", "oidc provider rm home --force"},
	},
	{
		// CLI only. It renders a session's screen to STDOUT for something that
		// reads text -- an agent driving a loop, a script. The TUI has its own
		// session viewer and the WebUI a live preview panel, so neither has a
		// route for a text render, and neither ever grew one: declared for all
		// three, it was reachable on one, and the TUI's help was made to
		// advertise a line its cmdline refuses.
		Path: []string{"session", "snapshot"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/actions.go:onViewOnly", Why: "a view-only attach shows the live screen; the text render and its --json / --style / --detect forms are not offered"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#session-preview-modal", Why: "the preview renders the session's screen; the text render and its --json / --style / --detect forms are not offered"},
		},
		Notes: []string{
			"print the session's current PTY screen as text (view attach; non-intrusive, works without a TTY)",
			"--raw writes the verbatim PTY bytes instead of the VT render (not combinable with --style/--color/--json/--detect)",
			"the text render drops SGR: a FAINT placeholder in an input box (e.g. Claude Code's suggested next prompt) reads exactly like typed input; check with --style before reporting it as input — see `harness-cli skill session-debugging`",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "snapshot"},
		// --raw is the verbatim byte stream, so the renderers have nothing to
		// act on: combining them asks for two different outputs at once.
		Exclusive: []Rule{
			{Flags: []string{"raw", "style"}}, {Flags: []string{"raw", "color"}},
			{Flags: []string{"raw", "json"}}, {Flags: []string{"raw", "detect"}},
			{Flags: []string{"ansi", "raw"},
				Reason: "--ansi re-emits the final screen; --raw emits the whole replay verbatim"},
			{Flags: []string{"ansi", "json"},
				Reason: "--json encodes the render for a reader that parses; --ansi paints it for one that looks"},
		},
		Requires: []Requirement{{Flags: []string{"detect-agent"}, Needs: "detect",
			Reason: "there is nothing to judge by without a judgement"}},
		Args: []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags: []Flag{
			{Name: "rows", Type: FlagUint, Default: uint(40), Field: "Rows", Help: "fallback rows when the session reports no size"},
			{Name: "cols", Type: FlagUint, Default: uint(120), Field: "Cols", Help: "fallback cols when the session reports no size"},
			{Name: "settle-ms", Type: FlagUint, Default: uint(1500), Field: "SettleMs", Help: "ms to collect output before rendering"},
			{Name: "style", Type: FlagBool, Default: false, Field: "Style", Help: "also print attribute spans"},
			{Name: "color", Type: FlagBool, Default: false, Field: "Color", Help: "also print fg/bg colour spans"},
			{Name: "without-synth", Type: FlagBool, Default: false, Field: "WithoutSynth",
				Help: "render only what the PTY produced, dropping the server's replay additions"},
			{Name: "raw", Type: FlagBool, Default: false, Field: "Raw",
				Help: "write the verbatim replay bytes instead of the VT-rendered screen"},
			{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
				Help: "emit the screen as one JSON object — {rows,cols,title,lines[],spans[]} — instead of text"},
			{Name: "ansi", Type: FlagBool, Default: false, Field: "ANSI", Help: "re-emit the screen WITH its colours and attributes"},
			{Name: "detect", Type: FlagBool, Default: false, Field: "Detect",
				Help: "also judge what STATE the screen shows — working / blocked (waiting on a HUMAN) / idle / unknown — naming the rule it matched and the text it read"},
			{Name: "detect-agent", Type: FlagString, Default: "claude", Field: "DetectAgent", Help: "with --detect: which agent's rule set"},
		},
		Examples: []string{"session snapshot aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "stream", "attach"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCPNotATool:   "it streams until interrupted; a tool is one request and one reply",
		WebUIDispatch: WebUIDispatch{Fn: "openChatFor", Local: true},
		SurfaceNotes:  map[Surface][]string{TUI: {"follow an event-stream session's events (the counterpart of attaching to a PTY)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: TUI, At: "tui/chat.go:ChatModel"},
			{Surface: WebUI, At: "webui/index.html#chat-log"},
		},
		Notes: []string{
			"follow an event-stream session's events",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "stream-attach"},
		Args:   []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		// No screen for this kind: --no-scrollback caps the replay at
		// cli.GridPaneReplayLimit instead, so the view does not open empty.
		Flags:    []Flag{{Name: "no-scrollback", Type: FlagBool, Default: false, Field: "NoScrollback", Help: "send the current screen without the scrollback (for a slow link)"}},
		Examples: []string{"session stream attach aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "stream", "interrupt"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		WebUIDispatch: WebUIDispatch{Fn: "streamInterrupt"},
		SurfaceNotes:  map[Surface][]string{TUI: {"abandon the running turn; the agent survives to take the next one"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#chat-interrupt"},
		},
		Notes: []string{
			"abandon the running TURN; the agent survives to take the next one",
		},
		Action:   "SessionAction",
		Const:    map[string]string{"Sub": "stream-interrupt"},
		Args:     []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags:    []Flag{{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs", Help: "ms to let the line drain"}},
		Examples: []string{"session stream interrupt aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "stream", "finish"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		WebUIDispatch: WebUIDispatch{Fn: "streamFinish"},
		SurfaceNotes:  map[Surface][]string{TUI: {"close the agent's stdin so it ends the turn in flight and exits cleanly"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#chat-finish"},
		},
		Notes: []string{
			"close the agent's stdin so it completes the turn in flight and exits 0",
		},
		Action:   "SessionAction",
		Const:    map[string]string{"Sub": "stream-finish"},
		Args:     []Arg{{Name: "task-id", Type: ArgTaskID, Field: "TaskID"}},
		Flags:    []Flag{{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs", Help: "ms to let the line drain"}},
		Examples: []string{"session stream finish aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	},
	{
		Path: []string{"session", "stream", "approve"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		WebUIDispatch: WebUIDispatch{Fn: "streamApprove"},
		SurfaceNotes:  map[Surface][]string{TUI: {"answer a tool-approval request the agent is blocked on"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#chat-approval"},
		},
		Notes: []string{
			"answer one pending tool request. The request id is the staleness guard: an answer aimed at a request that has gone is REFUSED, not applied to whatever is pending now",
			"--message is the DENY reason and reaches the AGENT verbatim as a failed tool result; --suggestion accepts the request's Nth suggestion (a STANDING change, so it rides either verdict)",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "stream-approve"},
		// The verdict is the whole point of the verb, so neither omitting it
		// nor giving both is an answer.
		ExactlyOne: []Rule{{Flags: []string{"allow", "deny"}}},
		// --message is the DENY reason. On an allow the agent gets no text at
		// all, so naming one is a mistyped verdict, not a note.
		Exclusive: []Rule{{Flags: []string{"allow", "message"},
			Reason: "--message is the deny reason; an allow carries none"}},
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "request-id", Type: ArgString, Field: "RequestID"},
		},
		Flags: []Flag{
			{Name: "allow", Type: FlagBool, Default: false, Field: "Allow", Help: "run the tool as requested"},
			{Name: "deny", Type: FlagBool, Default: false, Field: "Deny", Help: "refuse it"},
			{Name: "message", Type: FlagString, Default: "", Field: "Message",
				Help: "with --deny, the reason. It reaches the AGENT verbatim as a failed tool result"},
			// An INDEX into the request's suggestions, not a payload. Its zero
			// is the first suggestion, so presence is what says whether the
			// operator picked one -- the pre-migration flag used -1 for that
			// and this is the same distinction spelled in the declaration.
			{Name: "suggestion", Type: FlagUint, Default: uint(0), Field: "Suggestion",
				PresenceField: "SuggestionSet",
				Help:          "accept the request's Nth suggestion (0-based) as well; a suggestion is a STANDING change (e.g. stop asking for this tool), not an answer to this one call"},
			{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs", Help: "ms to let the line drain"},
		},
		Examples: []string{"session stream approve aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa req-1 --allow"},
	},
	{
		Path: []string{"session", "stream", "answer"}, CmdlineSurfaces: CLI | TUI | WebUI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AttachSession},
		WebUIDispatch: WebUIDispatch{Fn: "streamAnswer"},
		SurfaceNotes:  map[Surface][]string{TUI: {"answer a question the agent is blocked on (the chat answers it with keys)"}},
		ModalSurfaces: []ModalSurface{
			{Surface: WebUI, At: "webui/index.html#chat-approval"},
		},
		Notes: []string{
			"answer a QUESTION request (claude's AskUserQuestion) the agent is blocked on. A tool approval is `approve`; answers sent to one are refused",
			"KEY is the question's text or its header; VALUE is an option's label, or free text in place of one. Repeat --answer with the same KEY to pick several on a multi-select question",
			"the adapter checks every KEY against the request and refuses one that names no question, leaving the request pending",
		},
		Action: "SessionAction",
		Const:  map[string]string{"Sub": "stream-answer"},
		// An answer with nothing in it is the failure this verb exists to
		// replace: an allow that answered no question.
		AtLeastOne: []Rule{{Flags: []string{"answer", "reply"}}},
		Args: []Arg{
			{Name: "task-id", Type: ArgTaskID, Field: "TaskID"},
			{Name: "request-id", Type: ArgString, Field: "RequestID"},
		},
		Flags: []Flag{
			{Name: "answer", Type: FlagString, Custom: argListValue, Field: "Answers",
				Help: "KEY=VALUE: KEY is a question's text or header, VALUE a label or free text (repeatable; the first '=' splits)"},
			{Name: "reply", Type: FlagString, Default: "", Field: "Reply",
				Help: "a freeform reply that answers none of the questions in particular"},
			{Name: "flush-ms", Type: FlagUint, Default: uint(400), Field: "FlushMs", Help: "ms to let the line drain"},
		},
		Examples: []string{"session stream answer aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa req-1 --answer Format=Summary"},
	},

	// --- the agent-runtime verbs ---
	//
	// CLI-only by construction: they are called from inside a task's Bash tool
	// and read HARNESS_* env, which no operator surface has.
	{
		Path: []string{"agent", "inbox"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentInbox, protocol.TaskControlKind_AgentInboxAdvance},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"idempotent dump of subscribed topics; --since 0 (default) = the whole ring",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "inbox"},
		Flags: append(agentCommonFlags(),
			Flag{Name: "since", Type: FlagUint64, Default: uint64(0), Field: "Since", Help: "start from this seq (0 = whole ring)"},
			agentJSONEitherWay(),
			Flag{Name: "user-prompt-submit-hook", Type: FlagBool, Default: false, Field: "UserPromptSubmitHook",
				Help: "hook mode: ask for what has not been injected, and mark it injected in the same operation"},
			Flag{Name: "hook", Type: FlagString, Default: "", Field: "Hook", OneOf: []string{"claude", "codex", "kiro"},
				Help: "with --user-prompt-submit-hook: the agent whose hook runs this, which decides the output: claude and codex (and none) get their hook envelope, kiro the messages as they are, since it splices a hook's stdout into the prompt whole"},
			Flag{Name: "in-reply-to", Type: FlagUint64, Default: uint64(0), Field: "InReplyTo", Help: "only messages replying to this seq"},
		),
		Requires: []Requirement{{Flags: []string{"hook"}, Needs: "user-prompt-submit-hook",
			Reason: "it picks the hook envelope, and only the hook mode writes one"}},
		Examples: []string{"agent inbox", "agent inbox --json"},
	},
	{
		Path: []string{"agent", "wait"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentWait},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"take everything after --since, blocking only if there is nothing;",
			"omitting --since means cursor 0, so a non-empty ring returns AT ONCE with old messages",
			"(scripting; NOT from an agent turn)",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "wait"},
		Flags: append(agentCommonFlags(),
			Flag{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "topic to wait on"},
			Flag{Name: "since", Type: FlagUint64, Default: uint64(0), Field: "Since", Help: "take everything after this seq"},
			Flag{Name: "in-reply-to", Type: FlagUint64, Default: uint64(0), Field: "InReplyTo", Help: "only messages replying to this seq"},
			Flag{Name: "timeout", Type: FlagDuration, Default: 5 * time.Minute, Field: "Timeout",
				Help: "max block duration"},
			agentJSONEitherWay(),
		),
		Examples: []string{"agent wait --topic chat.abcd1234"},
	},
	{
		Path: []string{"agent", "subscribe"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentSubscribe},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"register a subscription",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "subscribe"},
		// --self names the agent's own id-directed topic, so pairing it with
		// --topic asks for two destinations at once.
		Exclusive: []Rule{{Flags: []string{"self", "topic"}}},
		Flags:     append(agentCommonFlags(), agentTopicSelfFlags()...),
		Examples:  []string{"agent subscribe --topic chat.abcd1234"},
	},
	{
		Path: []string{"agent", "unsubscribe"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentUnsubscribe},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"remove a subscription",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "unsubscribe"},
		// --self names the agent's own id-directed topic, so pairing it with
		// --topic asks for two destinations at once.
		Exclusive: []Rule{{Flags: []string{"self", "topic"}}},
		Flags:     append(agentCommonFlags(), agentTopicSelfFlags()...),
		Examples:  []string{"agent unsubscribe --topic chat.abcd1234"},
	},
	{
		Path: []string{"agent", "topics"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardTopics},
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/board.go:BoardModal", Why: "the board screen sends the same board_topics request `board topics` does, which is this verb's whole request"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#board-topics", Why: "the board tab sends the same board_topics request `board topics` does, which is this verb's whole request"},
		},
		Notes: []string{
			"list every topic on the board (JSON Lines) (cap: board_observe)",
		},
		Action:   "AgentAction",
		Const:    map[string]string{"Sub": "topics"},
		Flags:    append(agentCommonFlags(), agentJSONEitherWay()),
		Examples: []string{"agent topics"},
	},
	{
		Path: []string{"agent", "archives"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentArchives},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"list the archives of one topic this task may read (JSON Lines; no cap). Read one with agent read --archive <id>.",
			"Every archive, of any topic: board archives (cap: board_observe)",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "archives"},
		Flags: append(agentCommonFlags(),
			Flag{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Required: true, Help: "agentboard topic"},
			agentJSONEitherWay()),
		Examples: []string{"agent archives --topic example.topic"},
	},
	{
		Path: []string{"agent", "subscriptions"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentListSubscriptions},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"list this agent's registered patterns (JSON Lines)",
		},
		Action:   "AgentAction",
		Const:    map[string]string{"Sub": "subscriptions"},
		Flags:    append(agentCommonFlags(), agentJSONEitherWay()),
		Examples: []string{"agent subscriptions"},
	},
	{
		Path: []string{"agent", "contacts"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentListContacts},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"list this agent's contacts, newest first (JSON Lines): reply routes it may publish to without board_peer because someone addressed it from there; at most 64, forgotten on server restart (no cap)",
		},
		Action:   "AgentAction",
		Const:    map[string]string{"Sub": "contacts"},
		Flags:    append(agentCommonFlags(), agentJSONEitherWay()),
		Examples: []string{"agent contacts"},
	},
	{
		Path: []string{"agent", "retained"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentListRetained},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"list a topic's retained ring as metadata only, no payload (no cap)",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "retained"},
		// --self names the agent's own id-directed topic, so pairing it with
		// --topic asks for two destinations at once.
		Exclusive: []Rule{{Flags: []string{"self", "topic"}}},
		Flags:     append(append(agentCommonFlags(), agentTopicSelfFlags()...), agentJSONEitherWay()),
		Examples:  []string{"agent retained --self"},
	},
	{
		Path: []string{"agent", "thread"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentListRetained, protocol.TaskControlKind_AgentListSubscriptions, protocol.TaskControlKind_AgentReadSeq},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"print the calling task's side of the reply chain, across its subscribed topics (no cap).",
			"Only what this task can see: a reply whose parent sat on a peer's topic renders as an",
			"ORPHAN fragment, which is the honest answer, not a viewer bug. Each topic holds at most",
			"the last 64 messages, kept until 30 minutes after its last publish (longer when retained:",
			"board retain); one left empty goes when its last subscriber task finishes.",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "thread"},
		Flags: append(agentCommonFlags(),
			Flag{Name: "seq", Type: FlagUint64, Default: uint64(0), Field: "Seq",
				Help: "only the chain containing this seq; one outside what this task can see is an error, not an empty result"},
			Flag{Name: "task", Type: FlagString, Custom: argListValue, Field: "Tasks",
				Help: "keep chains involving ANY named task (repeatable, 32-hex id); a task matches what it sent and what landed on its chat.<id8> topic"},
			Flag{Name: "headers-only", Type: FlagBool, Default: false, Field: "HeadersOnly",
				Help: "print rows without bodies"},
			Flag{Name: "raw", Type: FlagBool, Default: false, Field: "Raw",
				Help: "print the body bytes unescaped even on a terminal"},
			Flag{Name: "json", Type: FlagBool, Default: false, Field: "JSON", Help: "JSON Lines instead of text"},
		),
		Examples: []string{"agent thread", "agent thread --seq 42", "agent thread --task <taskid32hex>"},
	},
	{
		Path: []string{"agent", "purge"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardPurge, protocol.TaskControlKind_BoardArchivePurge},
		NoModalSurface: []NoScreen{
			{Surface: TUI, Kind: OtherForm, At: "tui/board.go:BoardModal", Why: "the board screen sends the same board_purge request `board purge` does; --self is the task's own chat topic, which the operator names"},
			{Surface: WebUI, Kind: OtherForm, At: "webui/index.html#board-purge-topic-btn", Why: "the board tab sends the same board_purge request `board purge` does; --self is the task's own chat topic, which the operator names"},
		},
		Notes: []string{
			"drop a topic's retained buffer, or one message by seq (cap: board_purge)",
		},
		Action: "AgentAction",
		Const:  map[string]string{"Sub": "purge"},
		// --self names the agent's own id-directed topic, so pairing it with
		// --topic asks for two destinations at once.
		Exclusive: []Rule{{Flags: []string{"self", "topic", "archive"}}},
		Flags: append(append(agentCommonFlags(), agentTopicSelfFlags()...),
			Flag{Name: "archive", Type: FlagString, Default: "", Field: "Archive",
				Help: "purge from this archive: --seq one message, omitted the whole archive"},
			Flag{Name: "seq", Type: FlagUint64, Default: uint64(0), Field: "Seq", WidensIfUnset: true,
				Help: "drop one message by seq; omitted drops the topic's retained buffer"},
		),
		Examples: []string{"agent purge --self", "agent purge --topic chat.abcd1234 --seq 42", "agent purge --archive 0a1b2c3d4e5f --seq 42"},
	},
	{
		Path: []string{"agent", "read"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPRead}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentReadSeq, protocol.TaskControlKind_AgentReadPage, protocol.TaskControlKind_AgentArchiveRead},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"fetch one retained message, whole; the hooks name it when they decline to inline a large body.",
			"With --topic/--self instead of <seq>: one page of that topic, newest first; on a retained topic",
			"it reaches past the 64-message ring into the disk log. The next page is --before <last seq printed>.",
			"Limited to topics this task subscribes to.",
		},
		Action:     "AgentAction",
		Const:      map[string]string{"Sub": "read"},
		Args:       []Arg{{Name: "seq", Type: ArgUint, Optional: true, Field: "Seq"}},
		ExactlyOne: []Rule{{Flags: []string{"seq", "topic", "self", "archive"}}},
		Validate: func(b Bound) error {
			if len(b.Args) > 0 && (b.Set["before"] || b.Set["limit"]) {
				return fmt.Errorf("agent read: --before and --limit page a topic or an archive; use them with --topic, --self or --archive, not with <seq>")
			}
			if l := uint64Of(b.Flags["limit"]); b.Set["limit"] && (l == 0 || l > 65535) {
				return fmt.Errorf("agent read: --limit must be 1..65535")
			}
			return nil
		},
		Flags: append(append(agentCommonFlags(), agentTopicSelfFlags()...),
			Flag{Name: "archive", Type: FlagString, Default: "", Field: "Archive",
				Help: "page this archive (agent archives --topic lists them); only archives of topics this task may read"},
			Flag{Name: "before", Type: FlagUint64, Default: uint64(0), Field: "Before",
				Help: "page: only messages with a seq below this one (0 = from the newest)"},
			Flag{Name: "limit", Type: FlagUint64, Default: uint64(20), Field: "Limit",
				Help: "page: at most this many messages (max 65535)"},
			agentJSONEitherWay(),
		),
		Examples: []string{"agent read 42", "agent read --topic example.topic --limit 20", "agent read --topic example.topic --before 42", "agent read --archive 0a1b2c3d4e5f"},
	},
	{
		Path: []string{"agent", "retract"}, CmdlineSurfaces: CLI,
		MCP: &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_AgentRetract},
		NoModalSurface: []NoScreen{{Surface: TUI | WebUI, Kind: Impossible, Why: agentAsTask}},
		Notes: []string{
			"withdraw a message YOU sent: gone from every agent path, still visible to the operator as retracted",
			"(no cap; authorship-checked). A reply to a message addressed to you retracts it automatically;",
			"send --no-retire-on-reply to keep one alive past its answer.",
		},
		Action:   "AgentAction",
		Const:    map[string]string{"Sub": "retract"},
		Args:     []Arg{{Name: "seq", Type: ArgUint, Field: "Seq"}},
		Flags:    agentCommonFlags(),
		Examples: []string{"agent retract 42"},
	},
}

// Lookup finds the spec for a verb path.
//
// A verb with no hand-written Build gets the generated one, keyed by path.
// Wiring it here rather than in the table literal is what keeps table.go free
// of generated names -- so the package still compiles when actions_gen.go is
// missing, which is the only way the generator can be run to produce it.
// MaxPathLen is the longest verb path in the table -- `session stream turn` and
// its siblings are three words. A lookup that walks candidate prefixes must
// start here, not at a literal 2: the WebUI bridge hard-coded 2 and left every
// three-word path unreachable.
var MaxPathLen = func() int {
	n := 0
	for _, v := range Verbs {
		if len(v.Path) > n {
			n = len(v.Path)
		}
	}
	return n
}()

func Lookup(path ...string) (VerbSpec, bool) {
	for _, v := range Verbs {
		if len(v.Path) != len(path) {
			continue
		}
		match := true
		for i := range path {
			if v.Path[i] != path[i] {
				match = false
				break
			}
		}
		if match {
			return v, true
		}
	}
	return VerbSpec{}, false
}

// PathsForSurface lists the verb paths declared for one surface, so a surface
// can assert its dispatch covers all of them.
func PathsForSurface(s Surface) []string {
	var out []string
	for _, v := range Verbs {
		if v.CmdlineSurfaces.Has(s) {
			out = append(out, v.FlagSetName())
		}
	}
	return out
}

// parseUintArgs converts positional ids, naming the verb and what the number
// means so a typo says which argument it was.
func parseUintArgs(verbName, what string, args []string) ([]uint64, error) {
	out := make([]uint64, 0, len(args))
	for _, raw := range args {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: bad %s %q", verbName, what, raw)
		}
		out = append(out, n)
	}
	return out, nil
}

// uintFlag reads a uint flag, returning 0 when it is absent.
func uintFlag(b Bound, name string) uint {
	v, _ := b.Flags[name].(uint)
	return v
}

// agentSendFlags is the flag set shared by `agent send` and `agent dispatch`.
// dispatch adds a timeout because it blocks for the reply.
func agentSendFlags(withTimeout bool) []Flag {
	out := []Flag{
		{Name: "server-cid", Type: FlagString, Default: "", Field: "ServerCID",
			Help: "server address, transport:host:port-id or a ws(s):// URL (env: HARNESS_SERVER_CID)"},
		{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "agentboard topic"},
		// The payload's SOURCE, not its bytes: "-" is a VALUE of --data, never
		// a positional, and reading stdin belongs to the caller that owns it.
		// DataSet rather than Data != "" because the default IS "-", so the
		// value alone cannot say whether the operator chose it.
		{Name: "data", Type: FlagString, Default: "-", Field: "Data", PresenceField: "DataSet",
			Help: `payload string, or "-" to read stdin`},
		{Name: "reply-to", Type: FlagString, Default: "", Field: "ReplyTo",
			Help: "route replies to THIS message to this topic instead of your own chat.<short-id>"},
	}
	if withTimeout {
		return append(out, Flag{Name: "timeout", Type: FlagDuration, Default: 5 * time.Minute, Field: "Timeout",
			Help: "max wait for the whole call (publish ack + reply)"})
	}
	return append(out,
		Flag{Name: "in-reply-to", Type: FlagUint64, Default: uint64(0), Field: "InReplyTo",
			Help: "seq of the message being replied to; with it, --topic may be omitted (the server routes the reply where that message asked)"},
		Flag{Name: "no-retire-on-reply", Type: FlagBool, Default: false, Field: "NoRetireOnReply",
			Help: "keep this message on the board even after its recipient replies"},
		// Not on dispatch: it waits for the reply this flag exists not to
		// open a route for (reach spec D17).
		Flag{Name: "no-contact", Type: FlagBool, Default: false, Field: "NoContact",
			Help: "open no reply route: the recipient gains no contact from this message (for a tool that waits for no answer)"},
		Flag{Name: "exclude-self", Type: FlagBool, Default: false, Field: "ExcludeSelf",
			Help: "do not deliver this message back to yourself: no wake, no inbox row (for a topic you both send to and read)"},
	)
}

// agentAsTask is the agent family's Impossible on TUI and WebUI. The server
// gives a board identity to an agent handshake carrying a task ticket or to
// a credential handshake (server/agent_handler.go establishAgentIdentity),
// and a TUI or WebUI is the operator unless a credential was loaded, so each of these requests is refused or answered
// empty there. `agent topics` and `agent purge` are not on it: they send the
// operator face's own requests.
const agentAsTask = "it acts as the calling task on the board, and a TUI or WebUI connection is the operator unless it was given a credential, " +
	"which has no task: the server gives a board identity only to an agent handshake carrying a task ticket " +
	"or to a credential handshake"

// agentCommonFlags is the one flag every agent verb carries. --server-cid is
// env-primary (HARNESS_SERVER_CID); the auth ticket is env-ONLY and has no
// flag at all, on purpose.
func agentCommonFlags() []Flag {
	return []Flag{{
		Name: "server-cid", Type: FlagString, Default: "", Field: "ServerCID",
		Help:    "server address, transport:host:port-id or a ws(s):// URL (env: HARNESS_SERVER_CID)",
		Resolve: []Tier{{Env: "HARNESS_SERVER_CID"}},
	}}
}

// agentJSONEitherWay is the --json of an agent verb that has no text form.
// Every agent read verb but `thread` emits JSON Lines unconditionally, while
// the skill teaches `agent inbox --json`; a hand that carries that habit to
// `agent subscriptions` got `flag provided but not defined: -json` (seen on
// the live board, 2026-11-03). Same answer as `session ls`: accept it, and
// let the Help say it changes nothing.
func agentJSONEitherWay() Flag {
	return Flag{Name: "json", Type: FlagBool, Default: false, Field: "JSON",
		Help: "accepted for symmetry with the other listings; this one is JSON Lines either way"}
}

// agentTopicSelfFlags is the --topic / --self pair: name a topic, or the
// agent's own id-directed one.
func agentTopicSelfFlags() []Flag {
	return []Flag{
		{Name: "topic", Type: FlagString, Default: "", Field: "Topic", Help: "agentboard topic"},
		{Name: "self", Type: FlagBool, Default: false, Field: "Self", Help: "this agent's own chat.<short-id> topic"},
	}
}

// Family-wide prose: what the whole first word is for, said once. See
// FamilyNotes for why this is not repeated onto each path.
func init() {
	FamilyNotes["git"] = []string{
		"read-only git view of a task's worktree (requires file_read)",
		"runs in the worktree while the task lives, and against the retained",
		"harness/<task-id> branch after it ends (committed work only)",
		"--subrepo DIR runs any of them inside a nested repository (a plain",
		"nested repo is invisible from outside it); subrepos lists them",
	}
	FamilyNotes["workspace"] = []string{
		"the TUI applies a workspace on start, on reconnect, and on `workspace apply`,",
		"and `workspace detach [--stop]` there stops it re-applying;",
		"neither exists here — a forward dies with the process that holds it.",
		"push / pull move one workspace between this file and a copy the server keeps,",
		"for another PC (workspace_view reads it, workspace_edit writes it)",
	}
	FamilyNotes["agent"] = []string{
		"agent-to-agent message ops, run from inside a task's own shell.",
		"Env-primary (HARNESS_*): SERVER_CID, TASK_ID, RUNNER_ID, HOSTNAME, WS_PATH, REPO_PATH.",
		"HARNESS_AUTH_TICKET is env-only -- no flag accepts it, so an agent cannot be told to present someone else's.",
		"Under a loaded credential (HARNESS_CREDENTIAL / HARNESS_CREDENTIAL_FILE / --credential-file) they act as that credential task, with no process to wake: --self is its own chat topic.",
	}
	FamilyNotes["server"] = []string{
		"server-side operations, addressed to the server rather than to a task",
	}
	FamilyNotes["board"] = []string{
		"inspect/withdraw/purge/publish on the agentboard (cap: board_observe; retract and purge: purge; send and wake: board_send)",
	}
}

// membershipVerb is one of the four board verbs on board_membership: they
// differ only in the operation and its notes.
func membershipVerb(sub string, notes ...string) VerbSpec {
	return VerbSpec{
		Path: []string{"board", sub},
		MCP:  &MCPTool{SideEffect: MCPWrite}, Sends: []protocol.TaskControlKind{protocol.TaskControlKind_BoardMembership},
		Notes:           notes,
		CmdlineSurfaces: CLI,
		Action:          "BoardAction",
		Const:           map[string]string{"Sub": sub},
		Args: []Arg{
			{Name: "task", Type: ArgTaskID, Field: "Task"},
			{Name: "topic", Type: ArgTopic, Field: "Topic"},
		},
		Examples: []string{"board " + sub + " <taskid32hex> sns.timeline"},
		ModalSurfaces: []ModalSurface{
			// S / J / U / L in the board modal's subscribers view.
			{Surface: TUI, At: "tui/board.go:BoardModal"},
			// 購読させる / 参加させる and each row's 購読を外す / 外す.
			{Surface: WebUI, At: "webui/static/main.js:boardMembershipApply"},
		},
	}
}
