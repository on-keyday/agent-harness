# shellcheck shell=bash
# The directories the harness keeps in the user's home, for the shell side
# (harnessdirs/harnessdirs.go is the Go side). Everything the harness keeps
# there is under a directory named harness; scripts/check_home_dirs.py refuses
# resolving the roots anywhere but here and there.
#
#   . scripts/harness_dirs.sh; harness_dirs "$HOME"
#
# sets harness_cache_dir ($XDG_CACHE_HOME, else ~/.cache, then /harness: what
# is kept there can be rebuilt), harness_state_dir ($XDG_STATE_HOME, else
# ~/.local/state, then /harness: kept across runs) and harness_config_dir
# (~/.config/harness whatever XDG_CONFIG_HOME says; harnessdirs.Config says
# why). A relative XDG value is ignored, as the XDG spec says.
harness_dirs() {
  local home=$1 cache state
  case "${XDG_CACHE_HOME:-}" in /*) cache=$XDG_CACHE_HOME ;; *) cache=$home/.cache ;; esac
  case "${XDG_STATE_HOME:-}" in /*) state=$XDG_STATE_HOME ;; *) state=$home/.local/state ;; esac
  harness_cache_dir=$cache/harness
  harness_state_dir=$state/harness
  harness_config_dir=$home/.config/harness
}
