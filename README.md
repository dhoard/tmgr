# tmgr

A terminal UI for managing tmux sessions.

## Features

- List all tmux sessions
- Navigate with arrow keys (↑/↓) or vim keys (j/k)
- Attach to a session with Enter — or, when tmgr is started inside a tmux
  session, switch the current client to it instead of nesting a new one
- Visual indicator for attached sessions
- Rename sessions
- Create new sessions

## Installation

### Download binary

Download the latest release from the releases page.

### Build from source

Requires Go, [GoReleaser](https://goreleaser.com/), and [UPX](https://upx.github.io/).

```bash
./build-and-package.sh
sudo install -m 755 bin/tmgr /usr/local/bin/tmgr
```

## Usage

```bash
tmgr                      # open the interactive session list
tmgr <session-name>       # attach directly to an existing session
tmgr --attach <name>      # attach to <name>, creating it if it does not exist
tmgr --list               # print session names, one per line, and exit
tmgr --help               # show usage help and exit
tmgr --version            # print the version and exit
```

If `<session-name>` does not exist, tmgr prints the existing session names in
alphabetical order and exits with a non-zero status.

`--attach <name>` (or `--attach=<name>`) attaches to the named session,
creating it as a detached session first when it does not exist. When tmgr runs
inside tmux, the current client is switched to it instead of nesting. The name
is normalized the way tmux stores session names (`:` and `.` become `_`). A
session created by `--attach` is kept if activation fails.

`--list` prints the session names in alphabetical order, one per line, and
exits successfully even when there are no sessions.

Only long options are supported; there are no short options. Any unrecognized
option is rejected with a usage error and exit status 2.

### Keybindings

| Key           | Action                                                              |
|---------------|---------------------------------------------------------------------|
| ↑ / k         | Move up                                                             |
| ↓ / j         | Move down                                                           |
| Enter / Space | Attach to session (switch the client when running inside tmux)       |
| r             | Rename session (pre-filled with the current name)                   |
| n             | Create new session                                                  |
| q / Esc       | Quit                                                                |

## Building

```bash
./build-and-package.sh
```

This runs tests, vet, cross-compiles all targets, and compresses binaries
with UPX. The local binary is placed at `bin/tmgr` and distributable
archives are placed in `package/`.

For a quick local build without GoReleaser or UPX:

```bash
go build -o tmgr .
```

## License

MIT

---

Copyright (c) 2026-present Douglas Hoard

