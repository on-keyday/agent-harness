package protocol

// What one `restore --list` answer holds. The answer is ONE control message
// carrying every candidate's repo path and prompt, and an operator reaches every
// task the WAL ever saw pruned, so without a bound the message grows with the
// server's history: past what a path carries, it is lost without an error and
// the asker waits for good. 30 rows of at most 160 prompt characters stay
// well under 32 KiB, the read limit of a browser's websocket.
//
// Older prunes are not gone: `restore <id>` takes any id the WAL holds. The
// list is the newest ones, which is where an accident being undone is.
const (
	RestoreListMax         = 30
	RestoreListPromptRunes = 160
)
