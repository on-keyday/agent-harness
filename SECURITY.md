# Security Policy

## Reporting a vulnerability

Report it privately through GitHub: on this repository's **Security** tab,
choose **Report a vulnerability**
([direct link](https://github.com/on-keyday/agent-harness/security/advisories/new)).
Please do not open a public issue or pull request for it.

A useful report says:

- the commit you tested (`harness-cli version`; a server's or runner's is the
  `rev=` on its `harness-cli ls` row),
- which program is affected (server, runner, CLI, TUI, WebUI, sandbox kit),
- what the attacker needs to start with (network access only, a user's or a
  credential's key, a running task and its capabilities, an enrolled runner),
- the steps, and what the attacker gains.

Remove keys, `#psk=` / `#cred=` links and transcripts of your own from logs
before attaching them.

A flaw in the transport itself (`objproto`, `trsf`) can be reported here too;
its code is in [objtrsf](https://github.com/on-keyday/objtrsf).

## What to expect

This is a personal project by a single developer, published as-is, with no
support or security guarantees and no promised response time. There is no bounty.

## Supported versions

Only the current `main` gets fixes. There are no releases and no backports:
update the server first, then the runners
([docs/operations.md](docs/operations.md)).

## What counts

The harness starts coding agents that run commands, so some of what it does by
design looks like a vulnerability. Examples of reports that are wanted:

- connecting, or registering a runner, without a valid key or login;
- a task, credential or user doing something its capabilities, scope or grant
  conditions do not allow, or reading what they hide;
- a client reading or writing files outside the directories it was given;
- a sandboxed agent getting past a limit that
  [docs/sandbox-security.md](docs/sandbox-security.md) says holds;
- script injection in the WebUI, or a leak of a key or token in logs or output.

Known and by design:

- An agent that is not sandboxed can do whatever its runner's OS user can. The
  sandbox is opt-in.
- The server is trusted: it handles file contents, terminal streams, agent
  transcripts and forwarded bytes in plaintext, and whoever controls it controls
  its runners.
- The operator's key has every power, and so does whoever holds a `#psk=` link.
- Users of one server are expected to trust each other
  ([docs/users.md](docs/users.md)).
- The transport's cryptographic protocol is home-made and has not been
  independently reviewed. Do not rely on it alone on a network you do not
  control.

If you are not sure which side something falls on, report it privately.
