# notchd

`notchd.app` is a menu-bar-less daemon that alone owns the MacBook notch,
through [`go-macos/notch`](https://github.com/go-macos/notch) v0.1.0. Go
applications drive it over **Connect, gRPC or gRPC-Web** on a **Unix socket**
(connect-go serves all three from one handler, see its README, lines 13 and
29). Several applications can use the notch at once: the daemon arbitrates, and
everything an application shows vanishes when its session or its connection
ends.

```text
app A ─┐                    ┌──────────────────────────┐
app B ─┼─ Unix socket 0600 ─┤ notchd.app (LSUIElement) │── notch panel (AppKit)
app C ─┘  Connect/gRPC      └──────────────────────────┘
```

## Use it from Go

```go
c, err := client.Dial("") // "" is the default socket path
s, err := c.Register(ctx, "my-app", client.Icon{})
defer s.Close() // removes everything this session shows

err = s.SetEar(ctx, client.Left, client.Ear{Icon: client.Symbol("bolt.fill"), Text: "82%"})
_, err = s.Notify(ctx, client.Notification{Text: "Build finished", Duration: 3 * time.Second})
_, err = s.ShowMenu(ctx, []client.MenuItem{{ID: "a", Label: "Pause"}, {ID: "b", Label: "Quit"}}, time.Minute)
for ev := range s.Events() { // click, menu selection, dismissal, eviction
	_ = ev
}
```

## Use it from anywhere: curl

The socket is `~/Library/Application Support/notchd/notchd.sock`. The unary
calls take plain JSON:

```sh
curl --unix-socket "$HOME/Library/Application Support/notchd/notchd.sock" \
  -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
  -d '{"app":"demo"}' http://localhost/notchd.v1.Notchd/Register
```

The wire contract is [`proto/notchd/v1/notchd.proto`](proto/notchd/v1/notchd.proto):
`Register`, `Unregister`, `SetEar`, `ShowMenu`, `Notify`, `Ears` (fold or
unfold the ears), and the server stream `Events` (its first event is always
`attached`).

## Install it: the disk image

Every release carries `Notchd-<tag>-arm64.dmg` (Apple silicon) and
`Notchd-<tag>-amd64.dmg` (Intel), each with a `.sha256` beside it. Open the
image, drag Notchd to Applications, open it. There is no root helper and no
installer: it is a per-user program.

A launch registers Notchd as a login item (SMAppService, best effort: a refusal
is printed on stderr and the daemon still runs) and starts the daemon.
`/Applications/Notchd.app/Contents/MacOS/notchd login --off` removes the login
item, and later launches do not bring it back; the same command without `--off`
does. It has no Dock tile and no menu-bar item (`LSUIElement`). The bundle is
called Notchd.app in the Finder, its executable is lower-case:
`/Applications/Notchd.app/Contents/MacOS/notchd ctl ping`.

Each launch also makes `~/.local/bin/notchd` a symbolic link to the executable
of the running bundle (created if missing, repointed if it still points at an
older Notchd.app), so `notchd ctl ping` works from a shell once `~/.local/bin`
is on your `PATH`. Notchd is recognised by its bundle identifier, so a copy you
renamed (`Notchd copy.app`) counts and another app called `Notchd.app` does not.
An install that has been deleted can only be recognised by the name
`Notchd.app`: if the link points at a renamed copy you have since deleted, or at
a bundle still there without its `Info.plist`, remove the link yourself and
launch Notchd again. A regular file, or a link to
anything that is not a Notchd executable, is never overwritten: the launch logs
it on stderr and carries on.
A launch from the mounted disk image, from any other volume under `/Volumes`, or
from a copy Gatekeeper translocated leaves the link as it is and registers no
login item, because both would break when that place goes away. The daemon still
runs. If you keep Notchd.app on an external disk for good, register it yourself
with `Notchd.app/Contents/MacOS/notchd login`.

Prefer the Installer? Each release also carries `Notchd-<tag>-arm64.pkg` and
`Notchd-<tag>-amd64.pkg` (with `.sha256`), built by
[apppkg](https://github.com/go-macos/apppkg): unsigned, no install scripts, it
enables both install domains (the whole disk and the user's home), so the
Installer offers its usual choice: the default puts Notchd.app in
`/Applications` and asks for an administrator password; "Install for me only"
puts it in `~/Applications` without one. Gatekeeper treats it like the image (open it with right-click, Open).

The images and packages are built in CI from the tag, on Linux, in pure Go
(`internal/release/mkdmg`), and are reproducible: check out the tag, build the
darwin executable with the flags of `.github/workflows/release.yml`, run
`go run ./internal/release/mkdmg` under `umask 022`, and the SHA-256 is the
published one. **The app is not signed with a Developer ID** (the project has
none), so Gatekeeper refuses a downloaded copy the first time. On macOS 14 and
earlier, right-click Notchd.app, choose Open, then Open again. On macOS 15 and
later that override is gone: try to open it once, then System Settings, Privacy
& Security, Open Anyway. On any version you can instead remove the quarantine
flag with `xattr -d com.apple.quarantine /Applications/Notchd.app`. Check the
download with `shasum -a 256 -c Notchd-<tag>-arm64.dmg.sha256`.

## Run it from source

```sh
go install github.com/go-macos/notchd/cmd/notchd@latest
notchd bundle --dir ~/Applications       # notchd.app, LSUIElement: no Dock tile
open ~/Applications/notchd.app
~/Applications/notchd.app/Contents/MacOS/notchd login   # start at login (SMAppService)
```

`notchd start [--socket P] [--priorities file.json] [--config file.json] [--trace]`
runs it in the foreground. `--priorities` is a `{"app name": priority}` file for
ear arbitration. `notchd ctl ear|menu|notify|ping` drives a running daemon by hand.

## Fold the ears

The ears sit on either side of the notch and hide what is under them, the
menu-bar icons of the right-hand side included. They stay symmetric and visible
by default; when you need to see below them, fold them:

- **Hot key**: press `⌃⌥⌘F8` (control, option, command, F8) anywhere to fold,
  and again to unfold. It is claimed system-wide through
  [`go-macos/hotkey`](https://github.com/go-macos/hotkey) (no Accessibility
  permission), on this keyboard only. A toggle is fine here because the ears'
  state is visible on screen.
- **Command line**: `notchd ears fold|unfold|toggle [--socket P]` prints
  `folded` or `unfolded`; `notchd ears status` also prints the combination
  actually **granted**, and says when the ladder moved it
  (`shortcut: ⌃⇧⌥⌘F8 (asked for ⌃⌥⌘F8, it was taken)`) or when nothing could be
  claimed (`shortcut: none (asked for ..., it could not be claimed)`).
- **Go and gRPC**: `client.Ears(ctx, client.EarsFold|EarsUnfold|EarsToggle|EarsState)`,
  `client.EarsInfo` (state plus granted and wanted shortcut), the `Ears` method
  of the proto (session-less, like `ctl ping`).

A folded notch shows nothing in its ears: what apps show there is kept and
reappears on unfold. The state survives a restart, in
`~/Library/Application Support/notchd/state.json`.

The shortcut follows the conventions of go-xrkit/desk, read by the shared
[`go-macos/hotkey/shortcuts`](https://github.com/go-macos/hotkey) package
(hotkey v0.12.0). It is set in HCL, in
`~/Library/Application Support/go-macos/notchd.hcl` (override with `--config`
or the `NOTCHD_CONFIG` environment variable):

```hcl
shortcut "ears" {
  keys = "ctrl+alt+cmd+F8"   # or "off" to claim nothing
}

# Tried in order when the combination is taken. Default: Control, Shift,
# Control+Shift. An empty list refuses and reports instead.
fallback = ["ctrl", "shift", "ctrl+shift"]
```

Since v0.5.0 `fallback` is strict: it must be a list of modifier names
(`ctrl`, `shift`, `alt`, `cmd`, joined with `+`), and anything else stops the
daemon at start with a diagnostic at the offending entry. In particular
`fallback = null`, and a fallback in which no rung adds anything because every
shortcut already carries it (`fallback = ["cmd"]` with the default `⌃⌥⌘F8`),
were silently read as "no fallback" up to v0.4 and are now errors. (A single
useless rung among useful ones, such as `["cmd", "shift"]`, is accepted and
skipped.) To claim with no fallback,
write `fallback = []`.

Upgrading from v0.3.0: its `notchd/config.json` is no longer read. While it
exists and the HCL file does not, the daemon refuses to start and says so.
On a default Apple keyboard F8 needs `fn` unless the function keys are
standard.

Key names are the legend printed on your keyboard, never the ANSI position.
The default shares the desk's `⌃⌥⌘` prefix but is not a letter, so it never
collides with the desk's own shortcuts. Mistakes (unknown action, duplicate,
unreadable combination) stop the daemon at start with `file:line:col: message`
diagnostics, one per line.

## Arbitration

- One expanded panel at a time; other menus and notifications are queued.
- Ear slots are bounded; the higher per-app priority wins, equal priority never
  takes an occupied ear.
- Each session has a rate limit.

## Limits

| What | Cap |
| --- | --- |
| App name / text / badge | 64 / 200 / 8 runes |
| Item id, SF Symbol name | 64 bytes |
| PNG icon | 64 KiB and 128 x 128 pixels, read from the header only; 256 KiB per request |
| Menu | 12 rows per level, 64 items, two levels |
| Notification | 60 s |
| Sessions | 16 in all, 8 per uid; 64 open connections |

## Security model

- The socket is created 0600 in a private directory; no TCP listener exists.
- Caller identity comes from peer credentials (`LOCAL_PEERCRED`, `LOCAL_PEERPID`,
  `SOL_LOCAL` in the SDK header `sys/un.h`, lines 85-89); only the daemon's own
  uid is served.
- A session is identified by an unguessable id and owned by the registering
  uid; its Events stream ends it, and an idle session expires (30 s by default,
  300 s at most), so a crashed client's items disappear. The id is not bound to
  one connection.
- Request bodies are capped at 384 KiB before parsing (the largest legal menu
  is 256 KiB of icons, 342 KiB as base64 JSON, plus text); icon bytes and pixel dimensions are checked
  from the PNG header, before any image decode. The other field limits are
  checked right after the message is decoded, so a hostile request of that size
  made of empty menu items can still cost about 25 MB transiently, from a
  same-uid caller (a known limitation of v0.1.0: a decode-time item cap needs
  a per-method limit).
- `FuzzValidate` (corpus under `internal/core/testdata/fuzz`) and the bomb tests
  (100k menu rows, a 50 MiB label, a PNG header claiming a 2-billion-pixel
  bitmap, an oversized body, a connection flood) assert a **refusal**; CI runs
  them under `GOMEMLIMIT` and `ulimit -v`. govulncheck runs in CI.

## Limitations of v0.1.0

- `go-macos/notch` v0.1.0 has no image primitive: PNG icons render as the
  placeholder symbol `app.fill`; SF Symbols render. Hover and ear-click events
  wait for a notch release that exposes them (the go.mod will be bumped to
  v0.1.1 once tagged).
- No now-playing integration.

## Live test

On a notched MacBook, with the built bundle:

```sh
NOTCHD_APP=$HOME/Applications/notchd.app/Contents/MacOS/notchd \
  gotest -tags live -count=1 -v -run TestLiveContention ./cmd/notchd
```

Two client processes contend for the ear; the first is killed. Measured on the
real notch: the second client's ear appears 51.6 ms after the kill, and when it
is killed too the ears clear after 51.7 ms.

## CI

The darwin job runs with `timeout-minutes: 60` because `macos-latest` runners
are starved (go-macos/notch uses 45 and has been close to it).

## Bibliography

connect-go README (handlers serve Connect, gRPC and gRPC-Web), the Connect
protocol documentation (unary JSON over HTTP POST), SDK headers `sys/un.h` and
`unistd.h` (`getpeereid`).

BSD 3-Clause.
