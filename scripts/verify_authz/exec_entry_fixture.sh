#!/usr/bin/env bash
# Stand-in exec entry for the authorization cases: marks the environment so a
# case can tell an exec that came through the entry from one that did not,
# then runs the argv. It isolates nothing.
AUTHZ_EXEC_ENTRY=through-entry exec "$@"
