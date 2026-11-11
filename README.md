# fzf-rex

Run fzf in a temporary Rex floating terminal, with ordinary fzf as the fallback.
The command preserves tmux popup priority and streams candidates and results
between the calling shell and fzf. It is a standalone Go binary with no
interpreter or third-party Go packages.

[![fzf-rex opening a native Rex popup with file previews and pipeline input](docs/assets/fzf-rex-demo.gif)](docs/assets/fzf-rex-demo.mp4)

[Watch the demo (MP4)](docs/assets/fzf-rex-demo.mp4): search files with live
previews, select a result, and filter a shell pipeline. Recorded in Rex with
sample data.

## Requirements

- macOS or Linux. The installed binary needs no Go toolchain or language runtime.
- `fzf` on `PATH` (tested with 0.71.0 and 0.75.0).
- The Rex CLI and a running local Rex server for popup/pane modes (tested with
  Rex Beta 0.1.0 build 1853, server API revision 11).
- `fzf-tmux` for the existing tmux popup behavior. Homebrew's `fzf` package
  includes it.

The native layout runs on the same machine and account as the invoking shell.
Rex configuration changes, server restarts, App Remote Control, and a separate
background service are not required.

## Install with Homebrew

This repository also serves as its own Homebrew tap:

```sh
brew tap tru2dagame/fzf-rex https://github.com/tru2dagame/fzf-rex.git
brew install tru2dagame/fzf-rex/fzf-rex
```

The explicit URL keeps the existing `fzf-rex` repository name. Without the URL,
Homebrew would look for a separate `homebrew-fzf-rex` repository. Source,
`Formula/fzf-rex.rb`, the workflow, and release assets all belong to this one
repository.

The release Formula downloads a prebuilt macOS Apple Silicon or Intel binary.
It depends on `fzf`; Go and a source checkout are not needed on the installing
Mac. These download URLs assume a public repository and published release.
Repository creation, visibility changes, and publication are separate steps.

After installation:

```sh
fzf-rex --rex-version
brew test tru2dagame/fzf-rex/fzf-rex
```

Try `fzf-rex` directly before changing shell configuration. To keep using the
`fzf` command, add the alias below. Keyboard integration is optional. The
installer does not edit shell configuration. Updates use `brew update`
followed by `brew upgrade fzf-rex`.

If this Mac already uses the local snapshot tap below, switch its package
source once the published release is available:

```sh
brew uninstall tru2dagame/fzf-rex-local/fzf-rex
brew untap tru2dagame/fzf-rex-local
brew tap tru2dagame/fzf-rex https://github.com/tru2dagame/fzf-rex.git
brew install tru2dagame/fzf-rex/fzf-rex
```

## Install a local snapshot with Homebrew

With Homebrew and Go 1.22+ available, run one command from this directory:

```sh
make brew-install
```

`make install` is an alias for the same operation. This builds the local source,
packages the binary and README into a checksummed archive, and installs it as:

```text
tru2dagame/fzf-rex-local/fzf-rex
```

The installer creates a local tap without publishing or committing anything.
Its formula installs the already-built binary and depends only on `fzf`; it
does not ask Homebrew to install Go or another language runtime. The archive
stays in Homebrew's cache so reinstalling the same snapshot does not need this
checkout. Local packages are specific to the machine's OS and CPU.

Use normal Homebrew commands afterward:

```sh
fzf-rex --rex-version
brew list --versions fzf-rex
brew test tru2dagame/fzf-rex-local/fzf-rex

# Reinstall the currently packaged snapshot.
brew reinstall tru2dagame/fzf-rex-local/fzf-rex

# Remove the Homebrew package.
brew uninstall fzf-rex
```

After changing the source, run `make brew-install` again to build and install
the new snapshot. Re-running it is supported. An older symlink from
`~/.local/bin/fzf-rex` to this checkout is migrated to Homebrew's command only
after installation succeeds. Other files or links are left alone.

The snapshot tap is independent of the repository's release Formula. Use it
while reviewing unpublished changes. Releasing a version does not change an
existing local installation automatically.

## Prepare a release locally

With the exact Go version recorded in `.go-version`, run:

```sh
make release-prepare
make release-check
```

Preparation builds both macOS architectures into `dist/v<version>/`, writes
`SHA256SUMS`, and updates `Formula/fzf-rex.rb` with the real archive hashes.
Check mode rebuilds the archives and fails if the Formula differs. Neither
command installs a package, creates a Git commit/tag, pushes, or publishes.

The tag workflow repeats the tests and byte checks before creating a draft
GitHub Release. Publication remains a manual step, and the workflow does not
write commits or push branches. See [the release guide](docs/releasing.md) for
the complete order, including when to update the default-branch Formula.

## Build

Building or testing the source requires Go 1.22 or later (tested with 1.23.0).
The build uses the standard library only, disables cgo, and does not download
modules or a replacement Go toolchain.

```sh
make build
```

This atomically writes the native executable to `bin/fzf-rex`. Rebuild after
source changes. To deploy it elsewhere, copy the binary for that machine's OS
and CPU; the source checkout is not needed at runtime. Cross-compilation is
also available, for example:

```sh
CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off GOOS=linux GOARCH=amd64 \
  go build -trimpath -o /tmp/fzf-rex-linux-amd64 ./cmd/fzf-rex
```

## Try it

From this checkout:

```sh
./bin/fzf-rex --cycle
rg --files | ./bin/fzf-rex --multi
selected=$(printf '%s\n' alpha beta | ./bin/fzf-rex)
```

`--help`, `--version`, and other fzf arguments belong to fzf.
`--rex-help` describes this wrapper; `--rex-version` shows its version.

Legacy `fzf-tmux` popup arguments are supported for existing aliases and widgets:

```sh
fzf-rex -p 90% --cycle
fzf-rex -p90%,70% --multi
```

`-p` is consumed by the wrapper: it sets Rex popup size, is forwarded as a
layout option to `fzf-tmux`, and is removed when running ordinary fzf. A bare
`-p` means 50% width and height, matching `fzf-tmux`. This compatibility supports
percentage sizes; cell counts and other `fzf-tmux` layout flags are not added.
The explicit `-p` size takes precedence over `FZF_REX_SIZE`. Arguments after
`--` are not interpreted as wrapper popup options.

The Homebrew installation makes the command available on `PATH`. You can also
run `./bin/fzf-rex` directly when developing without installing it.

For manual calls, run `fzf-rex` directly or use the aliases below. No shell
initialization command is required to try it.

For a visible smoke test, run the first command in a terminal and select an item
with Enter, or cancel with Escape. To explicitly exercise a Rex popup or pane
from a Rex terminal:

```sh
printf '%s\n' alpha beta | FZF_REX_MODE=popup FZF_REX_DEBUG=1 fzf-rex --cycle
printf '%s\n' alpha beta | FZF_REX_MODE=pane fzf-rex --cycle
```

The debug message goes to stderr and identifies the selected backend. Explicit
popup/pane modes still fall back to the original terminal if Rex context cannot
be verified. Default auto mode keeps tmux priority and the conservative iOS
behavior described below.

## Zsh configuration

### Manual aliases first

For manual `fzf` calls and pipelines, this is enough:

```zsh
alias fzf='fzf-rex'
```

Run it in the current terminal to try it, or put it after existing `fzf` alias
definitions in `.zshrc`. If an old alias included options, keep them while
changing the command name, for example `alias fzf='fzf-rex --cycle'`.

If existing manual `fzf-tmux` calls only use the supported percentage popup
option, this second alias is optional:

```zsh
alias fzf-tmux='fzf-rex'
```

This supports calls such as `fzf-tmux -p 80%`. It is not a complete replacement
for `fzf-tmux` layout flags or cell-based sizes; keep the original command for
those uses. Aliases apply to calls in this shell, not every subprocess.

### Optional keyboard widgets and completion

Aliases do not reliably reach Ctrl-R, Ctrl-T, histdb, or fzf-tab: these paths
can disable aliases or execute a command name stored in a variable. To route
those existing integrations too, run this after fzf and the plugins load:

```zsh
eval "$(fzf-rex --rex-zsh)"
```

This optional adapter preserves manual aliases, key bindings, and `FZF_*`
option variables. It only redirects launchers; it does not load plugins,
install missing widgets, add automatic hooks, or take over an unrelated
history tool's Ctrl-R binding.

| Existing entry point | Adapter |
| --- | --- |
| Official Ctrl-T, Ctrl-R and Alt-C widgets | fzf's `__fzfcmd` selector |
| zsh-histdb-fzf Ctrl-R | Histdb command variables |
| fzf-tab | Its `fzf-command` style |

If a deferred plugin later replaces a launcher, run `_fzf_rex_setup` after that
plugin loads. There is no need to change a plugin manager just to try the
adapter in an already-loaded shell.

The launcher retains tmux priority, the Mac-only auto popup check, and inline
fallback for iOS or unknown clients. `FZF_REX_PREFER=rex` still explicitly prefers
Rex when tmux is also present. The history launcher disables fzf's own nested
tmux option so the outer wrapper controls the layout. fzf-tab's completion,
preview metadata, and group switching remain managed by fzf-tab itself; popup
geometry is managed by the wrapper instead of its old cursor-anchored adapter.

fzf's own `--zsh`, `--bash`, and `--fish` output options are noninteractive
passthrough calls. They print the upstream shell code without opening a layout.

## Backend selection

| Context | Default behavior |
| --- | --- |
| Noninteractive fzf options, or nested `fzf-rex` | Real fzf in the original terminal |
| Inside a verified tmux pane, with tmux 3.2+ and `fzf-tmux` | `fzf-tmux -p 80%` |
| Valid local Rex terminal, attached App clients all identified as macOS | Centered Rex popup, 80% width and height |
| iPhone/iPad client attached, mixed or unknown client platforms | Real fzf in the original terminal |
| No App client attached, missing/invalid Rex context, no controlling TTY | Real fzf in the original terminal |
| Rex is unavailable or the endpoint is not local Unix | Real fzf in the original terminal |

The wrapper validates the source terminal's session, window, placement, and
host ID. It never starts a missing Rex server. It does not use a pane's owner as
proof of the current input device. Session/client metadata cannot reliably say
which device is typing in a shared session; auto mode is intentionally
conservative. iPad floating windows are supported by recent Rex versions, but
this version requires an explicit popup preference until device acceptance.

The fallback retains your normal fzf options. It does not impose a new fullscreen
or height setting. An explicit `--filter`, help/version, or filter in
`FZF_DEFAULT_OPTS` bypasses layout creation. When `FZF_DEFAULT_OPTS_FILE` is set,
the wrapper also uses the ordinary backend without reading that file; this
avoids opening a layout for a noninteractive configuration in it.

## Preferences

Use environment variables so wrapper options do not conflict with fzf options:

| Variable | Values and default |
| --- | --- |
| `FZF_REX_MODE` | `auto` (default), `popup`, `pane`, `inline` |
| `FZF_REX_PREFER` | `tmux` (default) or `rex`; applies in auto mode |
| `FZF_REX_SIZE` | Width,height percentages; default `80%,80%`; one value applies to both |
| `FZF_REX_PANE_SIZE` | Temporary pane height; default `40%`, strictly below 100% |
| `FZF_REX_DEBUG` | `1` prints selection/fallback reasons to stderr |
| `FZF_REX_FZF` | Real fzf executable override for native and ordinary backends |
| `FZF_REX_REX` | Rex CLI executable override |

Examples:

```sh
# Prefer Rex when both Rex and tmux are present.
FZF_REX_PREFER=rex fzf-rex --cycle

# Explicit Rex popup, including on a client you have verified yourself.
FZF_REX_MODE=popup FZF_REX_SIZE=90%,70% fzf-rex

# A temporary split below the source pane, removed when fzf finishes.
FZF_REX_MODE=pane fzf-rex

# Always use the original terminal.
FZF_REX_MODE=inline fzf-rex
```

Explicit `popup`/`pane` preferences take precedence over tmux and bypass the
automatic client-platform check. They still require valid local Rex context;
otherwise they use ordinary fzf. A zoomed window uses ordinary fzf instead of
creating a split, because Rex's split API would end its zoom.

`FZF_REX_PREFER=rex` tries Rex first, then tmux if available, then ordinary fzf.
The tmux backend is the existing `fzf-tmux` implementation, including its own
error and environment behavior.

## Input, output, and lifecycle

- Pipe input is streamed with bounded buffering. The wrapper does not wait for
  EOF before showing results. With TTY stdin, fzf retains its new terminal's
  stdin so its walker or `FZF_DEFAULT_COMMAND` can work normally.
- Output is a byte stream, without decoding or shell command substitution.
  Multi-select, `--expect`, `--print-query`, `--read0`/`--print0`, Unicode, and
  trailing newlines retain fzf's own semantics. Rex metadata never goes to stdout.
- Normal completion returns fzf's actual status. External native-window closure
  is cancellation (130); controller/backend failures return 2. A closed output
  consumer returns 141. Rex's `wait` status is not used as fzf's result.
  Native fzf diagnostics are displayed in its terminal; a nonzero error also
  reports a short message to the caller. Use inline mode to inspect the full
  diagnostics of a command that exits too quickly to read.
- The worker uses the calling directory and exported environment, while keeping
  the new Rex terminal's own `REX_*` context. Local shell variables, aliases, and
  unexported functions do not cross into a new process.
- Native fzf gets `--no-height`, `--no-tmux`, and `--bind=ctrl-z:ignore`, like
  `fzf-tmux`'s layout controls. This prevents a second nested layout or suspending
  a popup with no interactive shell to resume it. Other bindings pass through.
- Each invocation has a private temporary directory (0700), FIFOs, and a private
  manifest (0600) for arguments and exported variables. The worker deletes the
  manifest immediately after successfully reading it, before publishing READY
  or starting fzf. If deletion fails, the worker stops. The wrapper does not
  put exported environment values in its worker command line or logs. On exit,
  cleanup also attempts to remove the remaining private files.
- The controller and worker complete a READY/GO handshake before fzf starts,
  and a RUNNING handshake before the controller reads caller stdin. A startup
  deadline does not impose a time limit on browsing.
- After creation has been attempted, errors are reported instead of silently
  restarting fzf. A timeout can have a late result; starting a second UI could
  consume data twice. Late workers cannot start fzf without GO and expire.
- Cleanup targets only this invocation's exact block ID, or its unique
  nonce label after an ambiguous create. It does not reload config, close other
  programs, or force focus back if the user has switched away. Rex handles the
  normal focus return when the owned layer closes.

Commands that detach a background process while leaving its stdout attached
to fzf's result channel are not supported: if it remains open after completion,
the controller reports an error and cleans up the native terminal.

The selected backend remains fixed for one invocation. Switching from Mac to
iPhone while a popup is already open does not migrate that running fzf.
Creating a Rex popup or split changes the session's shared layout.

## Repository layout

```text
cmd/fzf-rex/       Program source: main.go, rex.go, ipc.go, and OS adapters
  shell/          Zsh integration embedded in the executable
tests/            CLI, shell, plugin, and real-server integration tests
tools/
  brew-local/     Local Homebrew snapshot installer
  release/        Reproducible archives and release Formula generator
Formula/          Homebrew release Formula
docs/             Maintainer release guide
.github/workflows/ GitHub release workflow
```

The three main runtime files handle backend selection, Rex calls, and the
worker/FIFO lifecycle. The two small `terminal_*.go` adapters select the proper
terminal ioctl for macOS and Linux. Tests and maintainer tools are not part of
the installed program. Unit tests that exercise private state stay beside their
package; external behavior checks live in `tests/`. Generated binaries in
`bin/` and release archives in `dist/` are ignored by Git.

## Verification

Run the isolated CLI contract tests (no Rex server or tmux needed):

```sh
make test
```

Real-server integration checks are separate from device acceptance. iPhone
touch/keyboard/rotation and iPad floating-window behavior require testing on
those devices before enabling their popup preference. Global shell integrations
and other machines are not changed by these tests.

For an explicit local Unix server, run the opt-in server tests:

```sh
make test-rex REX_SERVER="$REX_SERVER"
```

These create disposable sessions and synthetic fzf data, send terminal input
only to those sessions, and remove them afterward. They do not select an App
window or establish physical-device acceptance.

To run those checks against the Homebrew-installed binary instead of a fresh
test build:

```sh
FZF_REX_TEST_BINARY="$(brew --prefix)/bin/fzf-rex" make test-rex REX_SERVER="$REX_SERVER"
```

The core contract and worker fixtures use Go. Zsh integration tests also use
isolated Zsh processes and small POSIX shell fixtures; no Python or third-party
Go packages are required. Tests use synthetic candidates, not personal history.

Optional plugin checks can also use the installed binary. Pass the installed
fzf-tab directory and histdb plugin source explicitly:

```sh
FZF_REX_TEST_BINARY="$(brew --prefix)/bin/fzf-rex" \
FZF_REX_TEST_SERVER="$REX_SERVER" \
FZF_REX_TEST_FZF_TAB="/path/to/fzf-tab" \
FZF_REX_TEST_HISTDB_PLUGIN="/path/to/fzf-histdb.zsh" \
go test -count=1 -run '^(TestFzfTabIntegration|TestZshWidgetIntegration)$' -v ./tests
```

These checks exercise the real plugin/widget functions with private ZDOTDIR,
synthetic history/completion rows and a new fixture database. They do not use
personal history or run a selected command. ZLE redraw calls are stubbed in the
widget checks; physical keyboard and mobile-client acceptance remain separate.

## References

- [Rex floating-layer API](https://www.superlogical.com/rex/docs/reference/api#sessionnewlayer)
- [Rex split API](https://www.superlogical.com/rex/docs/reference/api#sessionnewsplit)
- [Rex CLI context](https://www.superlogical.com/rex/docs/automate/cli#command-targets)
- [fzf-tmux 0.71.0](https://github.com/junegunn/fzf/blob/v0.71.0/bin/fzf-tmux)
- [Homebrew taps](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap)
