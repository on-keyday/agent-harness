#!/usr/bin/env bash
# Stand-in forward entry for the authorization cases: leaves a line in the
# task's directory each time it is started, so a case can tell a forward that
# came through the entry from one that did not, then runs the real helper
# (sandbox-connect-proxy, $1). It isolates nothing.
echo used >>.authz-forward-entry
exec "$1" forward-stdio
