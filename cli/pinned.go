package cli

import "errors"

// ErrPinnedLacksRoot is wrapped into the error returned for
// OpenInteractiveStatus_PinnedLacksRoot: the runner the open pinned is
// connected, and none of its roots is the repo.
var ErrPinnedLacksRoot = errors.New("pinned runner does not serve the repo")

// pinnedLacksRootText is the refusal when the server sent no reason of its
// own; it always sends one, which names the runner and the repo.
const pinnedLacksRootText = "pinned_lacks_root: the specified runner is connected but none of its roots is the repo"

// runnerChoiceHiddenText is runner_choice_hidden's refusal when the server
// sent no reason of its own (it always sends one): more than one runner can
// take the open and the caller's runner_view does not show them all
// (runner-view spec D4).
const runnerChoiceHiddenText = "runner_choice_hidden: more than one runner can take this task and your runner_view does not show them all; choose one you see with --runner or --host, or ask the operator to"

type pinnedLacksRootError struct{ msg string }

func (e *pinnedLacksRootError) Error() string        { return e.msg }
func (e *pinnedLacksRootError) Is(target error) bool { return target == ErrPinnedLacksRoot }

// PinMissed reports whether err refuses a pinned open because the pin could
// not place it: the runner is not connected (ErrPinnedNotFound), or it is and
// does not serve the repo (ErrPinnedLacksRoot). A caller that pinned only to
// prefer a runner, as a resume prefers the task's last one, retries with the
// any selector on either.
func PinMissed(err error) bool {
	return errors.Is(err, ErrPinnedNotFound) || errors.Is(err, ErrPinnedLacksRoot)
}
