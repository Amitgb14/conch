# AGENTS.md

Guidance for AI coding agents (and people) working on conch. Read it before
changing code; it is the contract for how work here is done.

## What conch is

conch is a terminal orchestrator for AI coding agents — Claude Code, Codex,
Gemini CLI, OpenCode, Devin, Copilot CLI, Cline, Qwen Code and Goose, and
more it only runs — written in Go.

- A **server** daemon owns the pseudo-terminals the agents and shells run in,
  so they keep running when the UI closes. It speaks newline-delimited JSON
  over a unix socket (`~/.config/conch/conch.sock`, or `$CONCH_HOME`).
- A **Bubble Tea TUI** shows a tree of machines → Workspace (projects) and CLI → branches, agents
  and terminals, beside tabs and splits that behave like tmux windows.
- **Remote machines** are reached over SSH: conch installs itself there and
  bridges the remote server's socket.
- The **brain** turns plain-language requests into proposed actions using a
  pluggable model provider; nothing runs until the user confirms.
- The server **hot-reloads** onto a new build by exec'ing itself, keeping
  PTYs open; the TUI detects new builds and updates itself.

Module: `github.com/Amitgb14/conch` · Go version: see `go.mod` · License:
Apache-2.0 · Default branch: `master`.

## Repository map

| Path | What lives there |
| --- | --- |
| `cmd/conch` | The `conch` CLI: TUI launch, `server`, `new/send/read/close`, `project`, `task`, `branch`, `worktree`, `machine`, `ask`, `web`, `app` (conch in a terminal of its own, configured by conch rather than by whoever set that terminal up, and in the desktop's applications with its icon — `app.go`, `appinstall.go`), `mcp` (an MCP server over stdio in front of the same socket — `mcp.go` is the transport, `mcptools.go` the tools, and `await.go` the wait both it and the commands share), `update`, hook reports, status line |
| `cmd/conch-sandbox` | `conch-sandbox`, a second program for tools that are not conch (herdr, the herdr app, Orca): makes, starts, stops and deletes conch's sandboxes with the same provider files, keys and ssh key, and prints JSON (`"schema": 1`) for them. It links `internal/sandbox`, `internal/sshkey` and `internal/config` and **nothing of the server, the TUI or the agents** — `TestLinksNoServer` lists its dependencies and fails on any other conch package — and never installs anything inside a sandbox. Its ssh aliases (`conch-PROVIDER-ID`) live in `$CONCH_HOME/ssh/sandboxes`, **not** `ssh/config` beside it: conch rewrites that whole at every start and it includes `~/.ssh/config`, so the `Include` conch-sandbox adds to the top of `~/.ssh/config` (asked once, `--yes`, or refused with what to run) would make each include the other. Its blocks sit between `# >>>`/`# <<<` marks and anything else in the file is left alone; values from a provider's reply with a quote or control character are refused, since they could add lines of their own, and so are `%` and `${` (ssh expands them, in keys that differ by version). Each block carries a `# conch-sandbox provider=… id=… root=…` line, which is how `--machine ALIAS` and `--from-herdr` get a sandbox back without splitting an alias at a guessed `-`; an alias without one is not conch-sandbox's to act on, and `setAlias` never writes over a block that line gives to another sandbox. The line also says which tool the sandbox was made for (`tool=herdr|herdr-app|orca|cli`: `pick`, `create --tool`, Orca's flags; none written is `cli`), and `orphans --tool X` counts only X's — a sandbox Orca is using is never herdr's to offer for deletion. `--from-herdr` reads only the context's machine fields (`target`, `machine`, `machine_id`, a `machine` object's `id`/`host`) and matches herdr's machine ids, never labels: a workspace here is often named as a sandbox's machine is labelled. The `Include` counts only where it applies to every host (before any `Host`/`Match`, or under `Host *`/`Match all`). Its tokens ask for the longest life `[ssh] max_secs` allows (`sandbox.LongLived`); conch's own `SSHAccess` asks for an hour at most. `key set` changes the one `api_key` line in config.toml where it can, and rewrites the file for an inline table or dotted keys (`config.SetSandboxKey`). Somebody without conch has no provider files, so a verb naming a provider that is not installed (and `provider install NAME`) fetches it from the registry — **only from an index signed by the key compiled in** (`sandbox.FetchSignedIndex`, `integration.RegistryKey`; `$CONCH_PROVIDERS_KEY` counts only in a test binary, through `envKeyCounts`, since conch-sandbox installs with nobody asked; with no key compiled in it says so before any request — conch's own registry does not sign yet, so until it does nothing is installed from it this way), the file checked against the index's hash and its hosts and key variable against the index's — and `providers --json` lists the index's providers with ssh as `installed: false`. Its messages never send anybody to the `conch` command. For the tools: `create --repo/--branch/--ref` clones over ssh (`ssh -F` the alias file alone, so no Include is needed for it) with git inside the sandbox — a whole clone and `checkout -B BRANCH REF` when there is a commit, since the branch is often not pushed yet, and `TestCloneScriptWithRealGit` runs the script against a bare repository on disk; ssh refusing for good (`Permission denied` and the like) ends the tries after a minute rather than the whole deadline — `--from-orca`/`--format orca` speak Orca's recipe (the one place a token is printed: Orca has no other way to it), and `orphans`/`pick` read herdr's and the herdr app's machine lists loosely (`herdr machine list --json`, `hc machine ls --json`: every string in an item), since only the alias is needed there. Tests reach no real ssh, herdr or hc: `isolate` points `CONCH_SSH` and `HERDR_BIN_PATH` at nothing, and `fakeSSH` runs the script it is sent with sh against a git that only writes down what it was asked. `make conch-sandbox` builds it. The plugins run it through `scripts/conch-sandbox.sh`, a launcher that pins a version (`want=`) and each build's sha256 (`sha_OS_ARCH=`): conch-sandbox on `PATH` if it is that version or newer (a pre-release is older than its release), else the copy in `~/.local/share/conch-sandbox/VERSION/`, else that build fetched from the release (`$CONCH_SANDBOX_URL` elsewhere) — and never one whose hash is not pinned; `--fetch` only fetches. `make sandbox-release` (`scripts/sandbox-release.sh`, run by `release.yml` after `release.sh`) builds the four, writes `SHA256SUMS` and the launcher with both pinned into `dist/`. The launcher's tests run it with sh against a fake release by `file://` and on loopback, HOME a scratch folder, and the release script's with a `$GO` that writes stand-ins |
| `internal/server` | The daemon: panes, projects/worktrees, sessions, agent hooks and usage, hot reload, local files, agent setup, worktree watching, and the autopilot (`autopilot.go`: a failed CI run or check sent back to the branch's agent, a green pull request merged — the server's, so it runs with no TUI open; the TUI only hands it the policy from Settings and does both itself against a server without `autopilot.v1`), and intake (`intake.go`: open GitHub issues with a project's `[verify.intake]` label queued as tasks, each once, kept in `intake.json`) and triage (`triage.go`: an agent in a detached checkout of the base reads each issue with the `[verify.triage]` label and writes a verdict; the server comments and labels it ready, needs-info or too-big, kept in `triage.json`) |
| `internal/pane` | A program on a PTY with an emulated screen (charmbracelet/x/vt), key/mouse encoding, detach/adopt for reload |
| `internal/proto` | Wire protocol: messages, methods, events, payload types, capability list, `Version` |
| `internal/client` | Protocol client (calls, notifications, events, handshake) and starting a local server |
| `internal/tui` | The TUI: tree, tabs/splits/scoping, keys, mouse, views (changes, sessions, setup), dialogs, settings, brain bar, updates |
| `internal/remote` | How a machine is reached (`Transport`: ssh, a sandbox through its provider's ssh gateway with a fresh token, or a local command), ssh config and commands, remote install, bridging, machine catalog, release downloads, cross builds |
| `internal/sandbox` | Hosted sandbox providers: create, start, stop, delete, list conch's own, ssh access — a fresh token, or a key of your own authorized in the sandbox. **conch has no provider of its own**: every one, Daytona, boat.dev and Tensorlake included, is described by a file (`custom.go`, `providerfile.md` the format): `$CONCH_HOME/providers/NAME.toml` says which call does what and how ssh gets in, read by one provider of conch's own — a description, never generated code, so a wrong file fails rather than does something else. Format 4 (`format4.go`) is what the Go providers did that a file could not say: `[[setting]]` region and image (choices fixed or read from the API, `{region}` `{image}`), `[size]` names or limits, `[lifetime]`, `[snapshot]`, `[preview]`, `[usage]`, `[ssh] endpoint`/`wait_secs`/`command`, `[list] all_mine`, `[get] desired`; a file provider has every capability's methods, so callers ask `sandbox.As[T](p)`, never a bare type assertion. A machine made by the old built-ins still opens: `adopt.go` installs daytona's, boat's or tensorlake's file from the registry the first time — unasked only because the file must send the same variable to the same host the built-in did — and Devin Cloud is dropped (`Dropped`, still parsed as a sandbox target so its machine says so rather than becoming an ssh host). In a test binary the registry's address is a dead one (`integration.OwnURL`), so no test reaches it. `config.ProviderCfg` has `region`, `image`, `size`, `cpu`, `memory`, `disk`; the older `target` and `snapshot` are read as region and image. `conch sandbox adapt` (`cmd/conch/adapt.go`) has an agent draft one from the provider's API docs in a pane of its own; the key stays conch's. Format 2 (`format = 2`: a wrapped reply's `[get] item`, `{public_key}` in a create body via `sandbox.PublicKey`, which `internal/remote` sets, and `list[key=value]` selectors in paths) and format 3 (`headers`, top-level and per call, with `{uuid}` new for each request — an `Idempotency-Key`, a delete's confirmation; never the key, never a header conch sets) and `[ssh] port = "{reply.PATH}"` (`SSHPort`, a gateway that names its port per connection) are refused by older conches as an unknown key, which is the point. `registry.go` is the provider registry (github.com/Amitgb14/conch-integrations, which holds every kind of integration in a folder each — `sandbox/`, `ci/`, … — and was conch-sandbox-providers, an address kept as a mirror of its sandbox providers for older conches, its index on Pages, `CONCH_PROVIDERS_URL` to point elsewhere): install checks the file's hash against the index and records it in `providers/registry.json`, so update can leave an edited file alone and asks again when a file's hosts change — a provider file sends the person's key to its `api` host. Publishing (`cmd/conch/registry.go`) is a pull request through `gh api`, after a live check with the key; tests never reach the real registry (`TestMain` points it at a dead address) |
| `internal/sshkey` | The ssh key conch reaches machines with (the user's default key, else conch's own, made with ssh-keygen) and the step that lets a sandbox in with it (`Authorize`: a key handed over through the API, or one registered with the account): shared by `internal/remote` and `conch-sandbox` so both offer the same key |
| `internal/phone` | The gateway `conch web` runs for a phone: HTTP and a WebSocket in front of every machine's server (a client of each, as the TUI is — `machines.go` keeps one per machine, reached in the background so a phone never waits on ssh, and a pane is addressed `machine:pane`; capabilities are asked of *each* machine, since every one runs its own conch — `phoneNeeds` against that machine's handshake, said in its `Behind` before anything is tried, and refused by `lacks` with that machine named and `conch machine upgrade` rather than "reload the server", which is the wrong advice about a machine nobody is sitting at), pairing codes, per-device tokens kept hashed in `phone.json`, the socket deflated with the window kept across messages (`CompressionContextTakeover`), since a frame is the screen and the next frame is that screen slightly changed — measured 14.9× fewer bytes end to end and *less* processor time a frame than compressing each alone, for a 32 KB window and a flate writer a socket; `view`/`reply`/`full` checked on every route and socket message — and *where*, since the gateway reaches every machine with the person's credentials: a device reaches this computer and the machines named for it (`Device.Machines`, `Reaches`), which is why `machinesFor`, `machineFor`, `paneOn`, `everyAgent`, `everyPane` and the socket's own `paneOn` all take the device, a machine it was not given is left out of every list rather than merely refused, pushes about one are not sent, and an older `phone.json` loads as this computer alone, reading a waiting agent's choices off its screen — each socket holds its *own* connection per machine, since frames come from its own subscriptions and one phone's subscribing would otherwise decide another's, so a message naming a machine this socket has not joined dials it and waits (`machineReady`) rather than refusing: refusing meant the agent a phone had just been shown would not open for the first seconds after the app started, which is how it was found — and the phone's app (`ui/`: plain HTML, CSS and ES modules embedded as they are, no build step — each file deflated once at first use and served that way to a phone that takes it (`uiDeflated`, 102 KB of shell as 34 KB), since nothing in `ui/` can change while conch runs; its logic in `ui/lib.mjs`, tested with node from `uitest/` through `TestUILogic`, which skips without node). `POST /api/attach` (`attach.go`) saves a file from the phone under a pane's `.conch/attachments/` through that machine's own server (`fs.upload` into the folder, as `conch upload -to` does — never written from the gateway, so a remote pane gets it on its machine), and keeps that folder out of git through the repository's `.git/info/exclude`. Reviewing a pane's branch (`gitreview.go`: `/api/changes`, `/api/diff`, `/api/stage`, `/api/review/note`, `/api/commit`, `/api/push`, `/api/pr`) is the TUI's and Conch.app's own calls on that machine — `project.changes`, `project.diff`, `project.commit`, `branch.stage`, `review.set`, `branch.commit`, `branch.push`, `branch.pr` — and `branch.git`'s two diffs for a file only part staged, which is the one case a single diff cannot say which hunks are in the index; a hunk is named by a hash of its path, side and text. `GET /api/artifacts` (`artifacts.go`) lists the claude.ai artifacts Claude Code published — a pane's, or with no pane every session's on this computer — read from its transcripts, since a link it printed has scrolled off a full-screen agent; each transcript is cached until it changes. `GET /api/limits` (`limits.go`) is `agent.limits` for the phone — each agent account's plan windows as the agent named them, the older three spelled out as `five_hour`, `seven_day` and `spend_limit` when it named none — this computer only, as resources are. `GET /api/ask` (`ask.go`) is the AskUserQuestion an agent's conversation ends on, still unanswered, read through `agent.chat` — every question, option and description, since a menu longer than the screen cannot be read off it; empty when it asks nothing that way. `hello`'s `features` names every route added since `APIVersion` 2 (`featureRoutes`, a test ties each to its routes), so a client can tell before calling; they are additions and leave `APIVersion` alone. Its shapes are a contract (`api.go`) a test pins |
| `internal/relay` | How a phone reaches conch web without Tailscale: `conch relay` (`relay.go`, the server — rooms keyed by a hash of a secret only the gateway holds, a phone's WebSocket spliced to one the gateway opens for it, nothing stored), the gateway's link out to it (`link.go`), and the tunnel inside (`tunnel.go`): a Noise NK session (`Noise_NK_25519_AESGCM_SHA256`, flynn/noise) keyed by the gateway's key, which the pairing QR code carries in its fragment past the relay; the phone's calls and its socket carried as length-prefixed JSON frames and served by the gateway's own handler through an in-memory listener, the gateway's direction deflated before it is encrypted. The phone's end is `internal/phone/ui/tunnel.mjs` in WebCrypto, run against this Go end by `TestTunnelJSAgainstGo`; `phone.go` is the same end in Go, for tests. A test taps the relay's bytes and fails if any plaintext is among them. **The relay is trusted all the same**: it serves the phone's app — the code that makes the session and keeps the device's token in `localStorage` — so it could serve one that reads everything; the docs say to run one of your own, and nothing here may claim more. A device paired through the tunnel is marked (`Device.Relay`, from `relay.Through`, which only the in-memory connection can set) so `conch web relay reset` revokes it with the key |
| `internal/preview` | The phones a mobile app is tried on, on this computer: iOS simulators through `xcrun simctl`, Android emulators and phones through `adb` and `emulator` (found in the SDK where Android Studio puts it, not only on `PATH`), and AXe (else `idb`) for touching an iOS simulator, which simctl cannot — in points, the screenshot's pixels divided by the device type's `mainScreenScale`. Xcode is found in `/Applications` when `xcode-select` points at the Command Line Tools (`DEVELOPER_DIR` is set for every tool, AXe included, which asks `xcode-select -p` itself); `[preview]` in config.toml names it otherwise. Lists, boots, screenshots, taps, types, presses home or back, and says what kind of mobile app a folder is. `conch preview` (`cmd/conch/preview.go`) is the command over it, asking no server; Conch.app's **Mobile Preview** tab (`MobilePreviewView.swift`, the testable part in `ConchKit/MobilePreview.swift`) runs that command a few times a second while on screen, and an agent looks at its own work with `conch preview shot`. Tests answer from a table of command lines and never reach a real simulator |
| `internal/procs` | What processes on this computer use: `ps -A -o pid=,ppid=,rss=,time=,comm=` parsed and added up by process tree (a pane is its program and everything it started), and the whole machine's memory and CPU (`/proc` on Linux, `sysctl` and `vm_stat` on macOS, no cgo). The TUI's resource monitor (`internal/tui/resources.go`) and the phone's `GET /api/resources` (`internal/phone/resources.go`, this computer only, sampled only when asked) both count with it |
| `internal/latency` | When typing and its echo pass each step between Conch.app's terminal and a pane's program, for the app's **Window → Typing Latency** (`macos/Sources/ConchApp/TypingLatencyWindow.swift`, the figures in `ConchKit/TypingLatency.swift`): JSON lines appended to the file `CONCH_LATENCY_TRACE` names — by `conch attach -raw` when it is in attach's environment, and by a pane created with it in its `Env` (pane.write, pane.read, pane.raw, pane.typed). Off otherwise, and only ever to a file ending `.latency.jsonl`, since a pane's Env is anybody's to fill |
| `internal/fleet` | A client per machine — this computer and every enabled machine in the catalog — reached in the background so nothing waits on ssh, a machine that cannot be reached carrying why, and panes named `machine:pane` outside their machine. The phone gateway uses it |
| `internal/adapter` | How to launch each agent: commands, settings/hooks, resume and prompt arguments |
| `internal/acp` | The Agent Client Protocol's client: JSON-RPC over an agent's stdio (`rpc.go`, one message a line, a line past 32 MB dropped and the connection kept), the session calls and the client's half — `fs/*` and `terminal/*` kept inside the folder the agent started in (`fsterm.go`) — and `Run`, what `conch acp` draws in an ACP agent's pane (`ui.go`): a scrolling transcript with a prompt line or permission menu at the bottom, the agent's state reported over OSC 7501 from the protocol, a permission drawn as a numbered menu with ❯ so `internal/phone` reads it. `Main` is `conch acp` itself, in this package so the server's test binary can stand in for conch in a pane. Tested against `internal/tools/acpfake`, a fake agent |
| `internal/detect` | Which agent runs in a pane and its state (working, waiting, done, idle) from hooks, titles and screens |
| `internal/brain` | Model providers (Claude CLI, Anthropic, OpenAI-compatible), planner, action execution, summaries |
| `internal/sessions` | Reading and deleting each agent's saved conversations |
| `internal/usage` | Token usage and plan limits from transcripts and rollouts; `history.go` adds up what each agent saved over the last day, week and month by model (`usage.history.v1`), reading each file once and then only what was appended |
| `internal/sysstat` | The whole machine for `system.stats.v1` (Conch.app's System Monitor): CPU and each core, memory and where it goes, load, disk, every process with its CPU and memory. Linux is read from `/proc` (ps counts whole seconds there), macOS from sysctl, `vm_stat`, `ps` and — with cgo — the Mach host's per-core ticks; without cgo the CPU is reckoned from the processes. Every parser is platform-neutral so both are tested everywhere. A `Sampler` reads only when asked, and keeps an hour of history while somebody keeps asking; the server names which processes are conch's (`internal/server/system.go`). A process's CPU is measured from the last reading *of processes*, not the last reading — a summary in between once made `yes` 52 cores |
| `internal/agentsetup` | What an agent loads in a checkout: instructions, skills, MCP servers, trust — and, the other way, writing one agent's instructions, skills and servers where the others look for them (`sync.go`), with a record to undo it; the library of servers and skills the agents follow (`library.go`); each agent's way of naming a variable (`vars.go`); conch's skills for agents driving agents (`skills/*/SKILL.md`: conch, conch-team, conch-review, conch-ship, conch-factory and conch-autopilot, installed together by `skill.go`) — their commands are checked against the CLI's usage by a test |
| `internal/gitx` / `internal/ghx` | git status, branches, worktrees, untracked files / pull requests via the `gh` CLI |
| `internal/update` | Version comparison, same-build checks, release installs, reloading servers |
| `internal/keymap` | What a key after the prefix does, and which key that is: the actions, their default keys (tmux's, key for key), and `[keys.bind]` from `config.toml` laid over them (`Resolve`, with what was wrong with it said rather than dropped). A package of its own because more than the TUI talks about these — `conch keys` lists them, `conch doctor` checks them, the settings page offers the names — and because an action's name is a promise to somebody's config file: renaming one breaks their keys silently. Its zero `Map` is the default keys, since a Model is copied for every message and a zero table would be a conch whose prefix table did nothing |
| `internal/config` | Paths (`CONCH_HOME`), `config.toml` loading and saving, and the custom actions it holds (`[[actions]]`: a named command of your own on the row menus, run where the row is) |
| `internal/configweb` | The settings page: every key of `config.toml` as a form in the browser (`,` then `e` in the TUI, or `conch config web`). The schema the page draws is Go (`schema.go`, a test says it covers `config.Config`); the API answers on 127.0.0.1 only, to a token carried in the URL's fragment and sent back in a header, and refuses a save made from a version of the file that has since changed. The page (`app/`: React, Tailwind, shadcn) is built by `make settings-ui` into `dist/`, which is committed and embedded, so conch still builds with go alone; its logic is in `app/src/lib/model.js`, tested with node through `TestUILogic`. The TUI serves it itself and takes each save (`internal/tui/configweb.go`), because it holds the configuration in memory and would otherwise write its older copy back |
| `internal/buildinfo` | Build identity (executable hash) used to detect stale servers and TUIs |
| `internal/report` | What `conch bug` and the TUI's *Report a problem…* hand over: versions, counts, sizes, a server's missing capabilities and conch's own last error, rendered for a GitHub issue. **Facts, never contents** — no path, project, branch, pane title or screen — which is what makes one keystroke safe; it sends nothing itself |
| `internal/doctor` | What `conch doctor` finds and how it is said (a check, its outcome, its fix); the checks run in `cmd/conch/doctor.go`, and the TUI is handed them (`Doctor`, `internal/tui/health.go`) to run a moment after it starts — with `ask` false, since asking the terminal what it can do (`cmd/conch/doctorterm.go`) is the command's alone |
| `internal/tools` | Programs for driving conch under test: `clicker` clicks and drags a pane through the protocol, `standin` is a pane conch detects as an agent (by the name it is built under) that starts panes as an agent does, `acpfake` an agent that speaks ACP and nothing else |
| `internal/nodetest` | Finds node for the tests that run conch's JavaScript (the phone's app, the settings page): skipped without it on a developer's machine, failed without it under CI, where a skip would pass code nobody ran |
| `internal/sshtest` | A stand-in for ssh in tests: the test binary run under the name `ssh` logs in by waiting as a shell would, and asked for sftp serves a folder as the host's home (hosts `denied`, `nosftp`, `hang` fail as ssh does). A test package calls `sshtest.Main()` from `TestMain` and `sshtest.Install(t)` to put it on `CONCH_SSH`. It is how the files of a terminal's ssh host (`fs.ssh.v1`, `internal/server/sshfiles.go`) are tested without a network |
| `macos/` | Conch.app, a native macOS window on the same server: Swift, built with the Command Line Tools (`swift build`, `swift test`; `macos/bundle.sh` makes the bundle and puts a Go-built `conch` inside it). `go build ./...` never sees it. `ConchKit` is what can be tested — the socket client, the protocol types (optional wherever the server's are `omitempty`), the tree, the counts, search and the tab/split layout — and `ConchApp` the AppKit toolbar and menus around SwiftUI. Each pane is a terminal running `conch attach` (`cmd/conch/attach.go`), behind one seam (`TerminalHost.swift`): Ghostty's (`GhosttyHost.swift`, libghostty from a pinned upstream release built by `macos/ghostty.sh` into the ignored `macos/vendor`, which needs Xcode 26 and Zig) when that library is there, SwiftTerm's when it is not — `Package.swift` decides by whether the xcframework exists, so the Command Line Tools alone still build it. Ghostty's panes run `conch attach -raw` where the pane's server has `pane.raw.v1`: Ghostty is given the program's own output (`internal/pane/raw.go`, `cmd/conch/attachraw.go`) and draws the pane at the server's size, letterboxed while another client holds it (`ConchKit/Window.swift`), the window telling attach how much room it has by a control paste; the scratch layer (`Scratch.swift`), tabs down a side (`SideTabs.swift`), ⌘K's live preview (`Preview.swift`, `attach -raw -view`) and `[app]` in config.toml are the same app's; a waiting agent's answer buttons run `conch agent question` / `answer`, the phone's own menu reading, rather than a second copy of it. Every machine in machines.json is shown too, each spoken to through `conch machine bridge ID` (the protocol on a process's stdin and stdout, `remote.BridgeCommand`), so panes, projects and branches are named `machine|id` throughout the app (`ConchKit.key`) — a pane id alone is not unique once two servers are in one window. The app has several windows (#194), each a `Store` of its own and a client of each server like any other (`AppWindow.swift`, `Windows+Store.swift`; what is decided without AppKit — a project window's scope, the windows saved in the app's preferences rather than ui.json, which window holds a pane — in `ConchKit/Windows.swift`); what is said once for all of them, a notification or the Dock's badge, is the first window's store's (`primary`), and a pane is shown in one window at a time. A branch's git tab (`GitTab.swift` the views, `ChangesView.swift` its model, the testable part in `ConchKit/GitView.swift`) commits hunks through `branch.hunks.v1`, opens commits through `project.commit.v1` and submits pull request reviews through `pr.review.v1` (`ghx.Review`); its message is drafted by `conch commit-message`. CI runs `swift test` on macOS (without Ghostty, so the SwiftTerm side); run it in `macos/` before pushing a change to it, and build with Ghostty when you touch `GhosttyHost.swift` |
| `ui/` | conch-ui: the views the desktop app draws with HTML — the inspector (⌃⌘I), a branch's Changes (`[app] web_views`) and the Agents overview (⌃⌘A) — React and Vite, its logic in `src/lib/lib.mjs` tested with node (`pnpm test`). Its build is committed as Swift (`macos/Sources/ConchKit/ConchUIBundle.swift`, written by `scripts/swift.mjs`), so Conch.app builds with `swift build` alone; `make conch-ui` remakes it and CI's `conch-ui` job fails if it moved. In the app each view is a `ConchUIHost` (`ConchUIHost.swift`): a page that loads and runs nothing of its own, conch-ui in a content world apart from it with the one message handler, the view sent its whole state as JSON (`WebUI.swift`, `ChangesWeb.swift`, `AgentsWeb.swift`, `Inspector.swift`) and every message checked by its view's parser and then against what the view listed before the app acts. The bridge is host-neutral (`src/bridge.ts`), so a Linux or Windows app could load the same views. Tests run each view in a real WKWebView (`ConchUIPage`, `WebUITests.swift`) |
| `desktop/` | The Linux and Windows app (Electron), a preview: a window on conch's server like the TUI and Conch.app. `src/main.cjs` runs `conch bridge` (`command.cjs`: on Windows through `wsl.exe`, conch living in WSL) and speaks the protocol over it (`connection.cjs`); the window reaches the server only through the preload and only the methods `allowed` names. The window (`renderer/`) draws the tree, a tab per pane with xterm.js on the pane's raw output (`pane.raw`, as Conch.app's Ghostty panes), and conch-ui's Agents view, its host `window.conchHost`. Its logic (`renderer/lib/model.mjs`, the bridge command, the connection) is tested with node (`make desktop-test`, in CI); `CONCH_DESKTOP_DRIVE=DIR` lets a test or an agent drive it and snap the window. `pnpm dist:linux` / `dist:win` package it (AppImage, tar.gz, zip; x64 and arm64) |
| `web/` | The documentation website (Next.js, MDX under `web/src/app/docs`). Its pictures are made, not taken: `scripts/tui-capture` stages a demo project in a scratch conch and saves the TUI's screens as styled text (`tui-frames.json`, drawn by `tui-screen.tsx`, and as PNGs for the README through `topng.py`), `scripts/phone-capture` reuses that demo, puts `conch web` in front of it on loopback and photographs the phone app in headless Chrome. Both run by hand on a Mac and never in CI, which is why `TestCaptureScriptsParse` checks that they parse and that the phone one still unsets the developer's own `CONCH_SOCKET` and binds to 127.0.0.1 |
| `docs/plans` | Design plans for deferred work. The roadmap and the gap plan are kept out of the repository (see `.gitignore`); ask for them rather than looking for them here |
| `docs/testing` | The [end-to-end plan](docs/testing/end-to-end.md): paths the automated tests only cover with fakes |

## Build, run, test

```sh
make build                     # bin/conch
make test                      # go test -race -timeout 20m ./...
make vet                       # go vet ./...
make lint                      # gofmt -l, go vet and staticcheck (pinned; staticcheck.conf says what it leaves out)
gofmt -l cmd internal          # must print nothing
go test -race -count=1 -timeout 20m ./...   # the whole suite: CI runs it on every pull request
make gate                      # lint, then the same suite in ~4 minutes: internal/server split across processes (scripts/test.sh, as CI does across jobs)
go test -coverprofile=/tmp/c.out ./... && go tool cover -func=/tmp/c.out | tail -1
make settings-ui-check         # rebuild internal/configweb/dist and fail if it moved (needs pnpm)
make app-release VERSION=0.2.0 NOTARY=conch-notary # Conch.app's zip for a release, Developer ID-signed and notarized (Apple Silicon, Ghostty built): dist/
```

CI (`.github/workflows/ci.yml`) runs `make lint` and the race-enabled suite on
**Linux and macOS** — the suite split across jobs by `scripts/test.sh`'s
`PART`, since `internal/server`'s tests run one at a time and alone took
~16 minutes: on Linux the rest and five shards, a job each; on macOS,
which runs at most five jobs at once for the account, the rest and four
shards two to a job — with node installed, `swift test` for Conch.app on
macOS, and rebuilds the settings page to check the committed `dist/`
against `app/`. Code and tests must work on both.
Under CI (`CI=true`) the JavaScript tests fail rather than skip without node
(`internal/nodetest`); locally they still skip. `pages.yml` builds the
website on any pull request that touches `web/`, and deploys only from
master and tags; `release.yml` runs the same race-enabled suite before
cutting a release.

## Working rules

1. **Every change comes with tests — including small ones.** A bug fix gets a
   test that fails without the fix. A new feature gets tests for its normal
   use *and* its edge cases. A refactor keeps or improves coverage. Do not
   commit a change whose tests you haven't run.
2. **Cover edge cases on purpose.** For each change, think through and test:
   - empty, nil and zero values; missing files and directories; malformed or
     truncated input (bad JSON lines, overlong lines, partial writes)
   - boundaries: first/last item, lists of one, exact limits, off-by-one
   - errors from every dependency: failed calls, timeouts, cancelled contexts,
     closed connections, an old server lacking a capability
   - concurrency: run with `-race`; think about events arriving mid-operation
   - terminal UI sizes: tiny (1×1, 20×5), narrow (< 40 columns) and large;
     rendered lines must never exceed the width
   - platform differences between macOS and Linux (paths, tools, pty
     behaviour)
   - state that persists: saved files from older versions must still load
3. **Keep the full suite green.** CI runs `go test -race -count=1 -timeout 20m ./...`
   (every package, Linux and macOS) on every pull request; a change merges only
   when all of it is green. A flaky test is a bug: fix it, don't retry it.
4. **Found a bug you're not fixing now?** Write the test for the correct
   behaviour and mark it `t.Skip("bug: <what and where>")` so it stays
   visible; say so in your summary.
5. **Match the surrounding code.** Short, plain comments that explain *why*;
   names and idioms like the neighbouring code; no speculative abstractions.
6. **User-visible changes update their docs** in the same change: the help
   overlay (`internal/tui/overlay.go` `helpGroups`: a group, a key and its
   details, laid out for the screen by `helpLines` — a key after the prefix
   is named there by its `keymap.Action`, never by the letter, so that
   `[keys.bind]` moves it everywhere at once), status bar hints, CLI usage
   in `cmd/conch/main.go`, and the pages under `web/src/app/docs` (notably
   `interface/page.mdx` and `keys/page.mdx`).
7. **Commit only when asked**, with a message that says what changed and why.
8. **Nothing merges red.** Every new change — a feature, a fix, a doc
   tweak that touches code — carries its own tests. Before a push, run
   `make lint` (gofmt, vet, staticcheck), the tests of every package the
   change touches (`go test -race -count=1 ./internal/server/ ./cmd/conch/`
   …), and `swift test` in `macos/` when Swift changed — after the *last*
   edit, not just the big one. The whole suite is CI's to run, on Linux and
   macOS, so it does not tie up the machine somebody is working on; merge
   only when every CI job is green. A red job is a failure to fix and push
   again: never merge with a failing, skipped-to-pass or
   retried-until-green test.

## Test isolation — required

Tests must never touch the developer's real conch, agents, machines or
network. The person running the tests may be *inside* a live conch session.

- **Config and home:** use `t.TempDir()` and
  `t.Setenv("HOME", …)`, `t.Setenv("CONCH_HOME", …)`. Never read or write
  `~/.config/conch`, `~/.claude`, `~/.codex`, `~/.gemini`,
  `~/.local/share/opencode`, `~/.copilot`, `~/.cline`, `~/.qwen` or
  `~/.config/goose` and `~/.local/share/goose` — and clear the variables
  that move them (`COPILOT_HOME`, `CLINE_DIR`, `QWEN_HOME`,
  `GOOSE_PATH_ROOT` and the rest) where a test reads the real environment. TUI models in tests keep `statePath` empty so
  `ui.json` is never written.
- **Inherited session variables:** `t.Setenv("CONCH_SOCKET", "")` and
  `t.Setenv("CONCH_PANE_ID", "")` in anything that could connect. When running
  a conch binary by hand for testing, use
  `env -u CONCH_SOCKET -u CONCH_PANE_ID` and a separate `CONCH_HOME` — an
  inherited socket once sent test keystrokes into a real session.
- **Never stop, reload or send to the user's running server.**
- **No real agents or model calls.** Don't run `claude`, `codex`, `gemini` or
  `opencode`, and don't spend API usage. Use fake scripts on a temporary
  `PATH`, a fake `SHELL`, or `/bin/sh` commands; model providers go through
  `httptest` servers.
- **No network or SSH.** Use the hooks: `CONCH_SSH` (fake ssh script),
  `CONCH_SSH_CONFIG`, `CONCH_RELEASE_URL` (httptest), `CONCH_REMOTE_BINARY`,
  `CONCH_SOURCE`, `CONCH_GH` (fake gh).
- **Unix sockets:** macOS limits socket paths to ~104 bytes; make socket dirs
  with `os.MkdirTemp("", "x")`, not deep `t.TempDir()` paths.
- **Waiting on terminals:** poll with a timeout for a marker that only the
  program's *output* contains — never text that also appears in the typed
  command line (that produced a flaky test). Avoid fixed sleeps.
- **Clipboard, browser, notifications, sounds:** assert that a command is
  returned; don't run it. In `internal/tui` the reaching-out itself is
  behind variables — `putClipboard`, `openInBrowser`, `runOutward`,
  `startOutward`, `ringBell`, `setPointerShape` — and `TestMain` replaces
  all of them, because
  a test that ran a copy once put its own fixture on the developer's
  clipboard: the OSC 52 escape conch prints was honoured by the terminal
  running `go test`. Keep new outward effects behind a variable too, and
  set it in `TestMain` rather than trusting every test to remember.
- **git:** only in temporary repositories, with an explicit identity.

Reuse the existing helpers before writing new ones — e.g. `startServer`
(server tests), `startShell`/`waitScreen` (pane tests), `splitModel`,
`prefixed`, `a1Fixture`, `a1FakeClient` (TUI), the fake-server and fake-ssh
helpers in `cmd/conch` and `internal/remote`.

## Architecture notes that bite

- **Protocol compatibility.** Clients and servers of different builds talk to
  each other (a TUI may reach an older remote server). A new method or
  behaviour gets a capability string in `proto.Capabilities`; clients check
  `MissingCapabilities` before relying on it and degrade with a clear message.
  New payload fields are `omitempty` and optional.
- **A raw client answers nothing conch answers.** `pane.raw` gives a
  client the program's own output for a terminal of its own to draw (the
  Mac app's Ghostty, `conch attach -raw`). conch's emulator still sees
  every byte first and still answers the program's questions — device
  attributes, cursor position, mode and colour queries, OSC 7501's probe —
  so `queryFilter` (`internal/pane/raw.go`) takes exactly those out of the
  raw stream; a terminal fed them would answer as well, and the program
  would read two replies. The questions conch stays silent on (kitty
  graphics, XTVERSION, the key protocol) are left for the client to
  answer, which is how images work there. The other way, what the client's
  terminal sends back is split into typing and *replies*
  (`PaneSendTextParams.Reply`: focus events, its answers, the pointer
  merely moving), and a reply takes the pane's size for nobody — otherwise
  a terminal answering a query, or a pointer crossing a letterboxed pane,
  took the size from whoever was working in it. And a raw stream only
  makes sense at the pty's size, so a client never draws it at its own:
  the app letterboxes, and attach run by the app waits to be told the
  room rather than asking for its terminal's size, which is the
  letterbox's own while another client holds the pane. The first telling
  can arrive before attach is reading, so the app says it again until the
  pane takes it. Anything new added to the stream has to answer: who else
  answers this?
  A replay for a new size is held half a second for the window to
  follow, then drawn anyway — and a window that was not laid out then (a
  tab not on screen) shows it reflowed at the wrong width, which Ghostty
  keeps when it does get there. So attach notes anything it drew while
  its terminal was not the pane's size and, once it is, asks for the
  screen again (`pane.raw.resync`, sent in order on the stream).
  `CONCH_RAW_LOG=FILE` makes attach write down each size it drew at.
- **Hot reload.** The server `syscall.Exec`s itself; PTY and listener fds
  survive via `KeepOnExec`, and pane state passes through a reload-state file
  (`CONCH_RELOAD_STATE`). Anything added to a pane or server entry that must
  survive a reload has to be serialized there, and older state files must
  still load.
  **`syscall.Exec` can hang on macOS.** `runtime_BeforeExec` waits there for
  every pending async preemption signal to be taken, and in a process with
  many threads — a pane each, clients, a CoreFoundation thread per FSEvents
  stream — one is not, so the exec never happens: the server stops serving
  (its listener is already handed over) but never comes back, panes still
  running. Seen once on a real server, and reproducible with
  `go test -race -count=2 ./internal/server/`, which hangs in
  `TestA5ReloadExecFailureCarriesOn` and passes under
  `GODEBUG=asyncpreemptoff=1` (Go issue #41702). So `conch server` starts
  itself again once on macOS with that set (`withoutAsyncPreemption` in
  `cmd/conch/main.go`), while it still has nothing to preempt — the one exec
  that is safe to make. A client that meets a wedged server clears the socket
  and starts a fresh one (`client.EnsureServer`), so conch always starts
  again, but that server's panes are lost.
- **Scrollback on the alternate screen.** A program that takes the whole
  screen — an agent's interface, vim, less — leaves no scrollback: the
  screen is repainted, nothing scrolls off, and the emulator keeps none.
  `internal/pane/altscroll.go` watches the screen between writes and keeps
  the rows that moved off the top, so `ctrl+b [` and selection reach what an
  agent said a page ago. It is recognition, not recording: output goes into
  the emulator half a screen at a time so a burst cannot scroll a screenful
  past unseen, and a program that repaints rather than scrolls leaves
  nothing behind, which is right — none of it scrolled away. An agent's
  interface scrolls only the conversation, above a prompt and status line
  that stay put, so each finished frame — where a synchronized update
  (mode 2026) ends, or at the end of a write — is also compared with the
  last for a scroll in part of the screen (`scrolledRegion`); lines the
  agent brings back by scrolling its own view are not kept twice. The lines are
  kept as text, capped at `altHistoryMax`, dropped when the program leaves
  the alternate screen, and carried through a reload in
  `Snapshot.AltHistory`: text read off the screen, which no replay could
  rebuild. A pane reloaded on the alternate screen also replays the main
  screen's history first, or it would be lost — both once were, at every
  reload, for every agent with a full-screen interface.
- **History is text, not cells.** The emulator stores every character as a
  cell of over a hundred bytes, so ten thousand lines of scrollback cost
  ~145 MB a pane. After each piece of output, `internal/pane/history.go`
  renders what scrolled off the main screen to text (colours and links as
  escape codes) into `p.hist` and clears the emulator's own scrollback;
  frames, search and the reload replay read `p.hist`. The emulator also
  keeps an unreadable scrollback for the alternate screen, which an agent's
  full-screen interface filled just as fast; `dropAltScrollback` turns it
  off by reflection, since the emulator gives no way in — after upgrading
  `charmbracelet/x/vt`, `TestAltScreenKeepsNoCells` and `TestHistoryMemory`
  say whether that still holds. The same emulator gives each terminal's
  parser a 4 MB buffer for one escape sequence's payload, allocated whole —
  184 MB of a real server's 300 with 46 panes; `shrinkParserData` makes it
  64 KB the same way, and `TestParserDataIsSmall` says whether it still
  can.
- **One owner per pty.** `Detach` hands the *same* `*os.File` to the caller,
  so for a moment two panes hold one descriptor: the one that gave it away
  and the one that adopted it, each with its own `mu`. The pane that gave it
  away marks itself `handedOver` and no longer closes the terminal when its
  program ends (`Resume` takes it back) — otherwise it closes a descriptor
  the adopted pane is using, which the race detector saw intermittently as
  `wait`'s `Close` against `Adopt`'s `Fd`. Anything new that writes to
  `p.ptmx` outside the read loop has to answer the same question: whose is
  it now?
- **What a machine is given has to be this build, and only a probe
  knows.** conch installs itself on a machine from a cross-build cached in
  `~/.config/conch/binaries/<os>-<arch>/`, and that cache was keyed on the
  client's own build hash alone — "rebuilding conch locally makes the next
  install rebuild for remotes too". It does not, because the source tree
  can move under a conch that is not rebuilt (a `git reset` to origin,
  a conch built in one worktree and run from the main checkout), and then
  every install copies a binary from a build nobody runs. Nothing noticed:
  the install said it installed, the server started from it lacked
  capabilities, and the TUI said *server is from an older build · m →
  reload server* — for ever, since the reload re-execs the same binary,
  and `conch machine upgrade` re-copied the same cache. Seen on a real
  machine (R49-era busybox, 2026-10-20): the remote was two capabilities
  behind for two days. So `cacheKey` is the client build **and** a
  fingerprint of the source tree (`sourceStamp` in
  `internal/remote/build.go`), and a cache that cannot be remade is
  *said* rather than passed off as this build. And because a cache key
  cannot see a binary somebody put in `CONCH_REMOTE_BINARY`,
  `remote.VerifyInstalled` re-probes after every install and names what
  is still missing, and where that binary came from: an install that
  changed nothing is not the running server's fault, and advice to reload
  it cannot work. Anything else conch installs and then trusts has the
  same question to answer: who said it worked?
- **Compression belongs to a connection, not to a session on it.** Asking
  for it per command does nothing here: conch shares connections
  (`ControlMaster auto`), so a bridge run with `ssh -C` multiplexes onto
  whatever master a probe or an install opened first and ssh ignores the
  flag — `-v` says `auto-mux: Trying existing master` and never names a
  compression method. That shipped once and did nothing. So it is asked
  for where the master is made, in the config conch generates
  (`Compression yes`, `sshConfigs` in `internal/remote/ssh.go`), which
  means it is per machine and settled when that machine's first
  connection is, and `Compress()` is read while the config is written —
  a setting changed now is for the next conch, not this one. And not even
  reliably then: a master outlives a reload, because a bridge holds a
  session on it for as long as the machine is up so `ControlPersist`
  never retires it, and the restarted TUI's bridge simply joins the old
  connection with the old setting. Seen on a real machine right after the
  fix went in (R49). Only closing it (`ssh -O exit`) makes conch open a
  new one; `R` Reconnect on its own usually rejoins the same master. Worth it
  because those connections carry frames: a screenful of styled text,
  12 KB deflating to under 1 KB, 4.3 MB of real traffic crossing a LAN
  as 54 KB and arriving sooner. The local socket never gets it — there
  is no connection to settle it on, and it moves a frame in ~12µs where
  compressing would cost ~26µs, which is why this is an ssh matter and
  not something in `internal/proto`. `[remote] no_compression` turns it
  off for a link as fast as the processor.
- **How a machine is reached belongs to the machine.** A host that
  needs more than its name — a jump host, an old key exchange, a key of
  its own — keeps those options in the catalog (`Machine.Opts`), because
  conch reaches a machine again and again: a probe, an install, every
  reconnect, and the bridge that carries the protocol. So they go on the
  transport (`SSH`, `TransportFor`), not on one command, and *every*
  reader of `machines.json` has to pass them — the TUI, the updater, the
  phone gateway, the commands — or a machine added in one place is
  unreachable from another. One missed call is not loud: the check after
  an install went without them (R60), so ssh tried the local username,
  asked a real machine for a password in the middle of an install and
  failed — and `VerifyInstalled` says nothing when it fails, so the add
  carried on and nothing was ever verified. A test that asks whether
  *some* ssh carried them passes with that bug in; the one that caught it
  asks whether every one did. They are given to ssh **after** conch's own
  settings, since ssh keeps the first value it is told for each: a host
  cannot turn off the `BatchMode` that stops an unwatched connection
  waiting on a password prompt. And they are filtered to what a second
  way in can use (`MachineOpts`, the same set `ParseLogin` keeps for a
  terminal's host): a forward, a tty or agent forwarding belongs to one
  session, and a second `-L` on a port already taken fails the
  connection outright. A saved ssh host carries the same options, which
  is what makes `M` on one — that host as a machine — a filling-in
  rather than a retyping.
- **A program that reports its own state has to be answered first.**
  conch is the terminal, so it reads the Program Status Protocol (OSC
  7501) off the pty — `state=working`, `state=blocked:kind=permission`,
  and the rest — in `internal/pane/status.go`, and prefers it in
  `internal/detect` over the screen rules, which are conch guessing from
  an agent's spinner and were rewritten every time one changed. The part
  that is easy to miss: a program **asks** whether the terminal speaks it
  (`OSC 7501 ; ?`) and stays silent for the rest of the session if
  nothing answers, so reading the stream is not enough — conch writes the
  same body back through the emulator's input pipe, the way it sends keys,
  because that is the one goroutine that owns the terminal. Claude Code
  2.1.295 does this probe; a build without the answer sees no reports at
  all, which is what the pty test checks by reading the reply back inside
  the program. The records live on the pane (ids form a tree, `clear`
  removes a subtree, the cap is the protocol's), are carried through a
  reload in `Snapshot.Status` — a program reports on change, so one that
  is still blocked will not say so again for the new server — and
  `working`/`blocked` are dropped when the program exits or the next
  shell prompt begins (OSC 133 A), while `done`/`error` stay, since those
  are what nobody has seen yet. A report decides a pane's state, never
  whether it is an agent: that is still the manifest and the foreground
  process. And a program speaks only when something changes, so the same
  record is seen at every tick — `done` is raised once (`programAt`), or
  it nags for ever.
  **Asking the terminal is the command's, never the TUI's.** The same
  rule cuts the other way in `conch doctor`: `TERM` is set by whatever
  started the shell, so the terminal is asked what it is and which modes
  it has (`DECRQM`, `XTVERSION`, device attributes last as the sentinel,
  `cmd/conch/doctorterm.go`) rather than guessed at from the environment
  — a Ghostty whose terminfo was never installed still names itself while
  `TERM` says plain xterm. The reply lands on stdin, which is why only the
  command may ask: `doctorChecks(ask bool)` is called with false from
  `main.go`'s TUI launch, and a reply arriving under Bubble Tea would be
  read as an escape and then as the digits of the mode number. The asking
  takes raw mode and is skipped unless both ends are the terminal, or the
  queries would be written into whatever somebody redirected conch's
  output to; a tty takes no read deadline on macOS, so the read is a
  goroutine left blocked when nothing answers, which the command's exit
  moments later ends. And silence is not an answer: a terminal that
  replies to no mode query does not implement `DECRQM`, which says
  nothing about whether it has the modes, so `termAnswers.lacks` is false
  for everything it did not speak about. Reporting silence as a fault is
  how a working terminal gets told it is broken.
  **conch emits one too, and does not ask first.** conch is also a
  program on somebody's terminal, so `internal/tui/hoststatus.go` sends
  a single aggregate record up stdout — `blocked` while any agent waits,
  `error` for one that failed, else `working`/`done`/`idle` — for a
  Ghostty or kitty tab to show while conch is not on screen. The
  formatter lives beside the parser (`pane.FormatStatus`) so one file
  owns the wire format both ways, and a round-trip test says they agree.
  It counts *every* agent conch knows, not the workspace on screen, since
  a tab is outside workspaces. What it must not do is probe: the reply
  lands on conch's own stdin, and Bubble Tea v1 has no OSC parsing on
  input, so `ESC ] 7 5 0 1 ;` would reach the TUI as an escape and then
  as the keys `7`, `5`, `0`, `1` — digits that switch tabs. Never asking
  is what keeps stdin clean, and it is why this half is write-only.
- **The pointer's shape is the terminal's to draw.** Hovering a link
  underlines it, which conch does by drawing; the arrow becoming a hand
  is asked for with `OSC 22` (kitty's pointer shape, which Ghostty takes
  too) and nothing else can do it — the mouse protocols carry no such
  thing, and iTerm2 and Terminal.app have no escape for it, so there the
  underline is the whole feature. `internal/tui/pointer.go` remembers the
  shape it asked for, because hover reports every cell the pointer
  crosses and a write per cell for a shape already set is waste; the zero
  value is an arrow, since that is what a terminal shows before conch
  asks. Every way out goes through `quitting` or `releasePointer`: a hand
  asked for by conch outlives conch, over whatever the shell draws next.
- **The layout is the TUI's, and the server only carries it.** An agent
  in a pane can reach the server and nothing else, so for it to see the
  screen — or ask for panes to be put in front of the person — the
  server is the go-between: a TUI publishes what it is showing
  (`view.state`), anything may read the newest (`view.get`), and a
  `view.show` is broadcast for the TUIs to act on
  (`internal/server/view.go`, `internal/tui/view_share.go`). The server
  holds no opinion about tabs; it keeps the last state each client sent
  and forgets it when that client goes, because a layout nobody is
  looking at is not an answer. Each machine is told only about its own
  panes: a tab can hold one from here beside one from busybox, but an
  agent asking its own server wants panes it could address. And a show
  is a *request* — it gathers the panes asked for into one tab and
  touches nothing else, which still moves them, since a pane is shown in
  exactly one place.
- **A pane has more than one client, and its size is the server's to
  say.** The TUI resizes every pane it draws to the space it has, and it
  used to decide by what it had last asked for. The phone gateway is a
  client of the same server and resizes the same panes to a phone's
  screen, so answering an agent on the phone and then coming back to the
  terminal left it drawing 76 columns into 247: the cache said that size
  had been asked for already. `syncView` now compares the layout's width
  with `PaneInfo.Cols/Rows` — what the pane *is* — and keeps the cache
  only to avoid re-sending a request while it is in flight, which it can
  do because the reported size does not change until the server
  confirms. Anything else conch remembers having asked a server for has
  the same question to answer: who else is asking?
  With two clients drawing the same pane at full size, the server
  settles it (`pane.size.latest.v1`,
  `internal/server/size.go`): every client's size is kept, and the pane
  takes that of the client the person last typed into — tmux's
  `window-size latest`. Until anyone types, the last resize wins as
  before. A resize from the other client is not an error; it waits.
  Only a client that has asked for a size takes the pane by typing: an
  agent's `conch agent prompt`, `conch send` or the MCP tools type into
  panes they never show, and taking the size for them flipped a pane
  between the window's size and the one it was made at every time an
  agent was messaged — garbled screens. Every size decision
  is logged (who asked, who holds it), since it is otherwise invisible.
- **A frame is also how a client learns who holds the mouse.** A program
  asking for mouse reports, or giving them back, moves no cell, so nothing
  in the output path sends a frame — and a client goes on deciding by the
  `Mouse` flag in the last one it got. That is how a wheel kept being
  forwarded to an agent that had stopped asking for the mouse, which
  printed the reports into its prompt as `<65;121;38M`: twice from use,
  the second time after the forwarding itself had been fixed. So
  `setMode` notifies when the *overall* mouse state changes (not per mode:
  a program holding two and releasing one still wants it). Anything else
  put in a frame that the screen does not show has the same question to
  answer: what sends the frame that says it changed?
- **On the main screen the wheel is conch's, not the program's.** A
  program that asks for mouse reporting usually wants clicks: an agent
  takes the mouse and does nothing with the wheel, so forwarding it there
  printed the reports into the agent's prompt as `<65;121;38M` — twice
  from use, and the pane really did hold the mouse both times
  (`mouse=True altScreen=False history=5000`, read off the live server),
  which is why routing the wheel to the right pane had not cured it. So
  the wheel scrolls conch's history while the program is on the main
  screen and conch has history to show, as tmux does; on the alternate
  screen it goes to the program, which keeps its own scrollback and would
  otherwise be unreachable. Alt or ctrl hands it over either way. This
  overturned what `TestA2WheelScrollsWhileSelecting` used to say in so
  many words — "no selection: the wheel belongs to the program" — so the
  rule is worth knowing before changing it back.
- **A mouse report cut in two becomes keys.** Bubble Tea v1 reads the
  terminal 256 bytes at a time and parses each read alone, so a fast
  wheel or a moving pointer that fills the buffer can cut an SGR report
  at its edge; the halves come out as alt+[ and the runes `<65;130;43M`,
  which conch forwards to the focused pane like any key — a shell then
  printed `65;130;43M` at its prompt while somebody scrolled. The pane
  had never asked for the mouse, which is how it was told apart from the
  wheel-routing bugs below. `tui.WholeSequences` wraps stdin and holds an
  unfinished escape back for the next read; `TestWholeSequencesThroughBubbleTea`
  says whether a newer Bubble Tea still needs it.
- **The mouse goes to the pane under the pointer, not the focused one.**
  A click or a wheel over another split asks for that split's focus, and
  the asking is a command that has not run yet — so for that event the
  focused pane is still the old one. `paneMouse` therefore takes the
  machine and pane it is acting on and reads *that* pane's frame and
  client (`internal/tui/mouse.go`). Deciding by the focused frame sent SGR
  mouse reports to a pane that had never asked for the mouse, which
  printed them into an agent's prompt as `<65;106;43M`, and would have
  sent another machine's pane id down this computer's connection.
  Scrolling conch's own history stays the focused pane's business, since
  its offset and selection are what move.
- **A conch inside a pane never shows that pane.** conch refuses to open a
  TUI in one and says how to do it anyway (`CONCH_PANE_ID= conch`), which
  leaves the case: the TUI resizes every pane it draws to the space it has,
  so showing its own pane shrinks the terminal it is drawing in, which
  shrinks the space, which shrinks the pane — 1×1, with each redraw
  producing the next. Which pane that is comes from the server
  (`pane.caller`, as scoping does), never from `CONCH_PANE_ID`: clearing
  that variable is how somebody got here. `assign` never puts it in a
  leaf — `show` refusing it was not enough, since moving the cursor onto
  its row previewed it (`pickTab` → `showPreview`) and enter then put the
  keyboard there — `syncView` never resizes it, and no key, paste or click
  is ever sent to it (`sendKey`, `paneMouse`): typed into its own pane, a
  key comes straight back as input and is typed in again, for ever, which
  is how a TUI locked up in R63 (`internal/tui/tabs.go`, `ownPane`).
- **A panic ends every pane, so the server's goroutines take theirs.**
  Any goroutine's panic ends the process, and with it every pane and
  agent. Twice that was the terminal emulator (a program's scroll region
  past the bottom of a screen that had just shrunk), which is why the
  pane clamps margins (`internal/pane/guard.go`) and feeds the emulator
  through `fed`, which resets that pane's screen rather than dying. In
  `internal/server` a new goroutine is started with `goSafe` (a long-lived
  loop with `s.keep`, which starts it again), and requests run under
  `recovering`, never a bare `go` (`survive.go`). A recovered panic still
  ends the server when it left one of the server's own locks held — a hung
  server is worse than a restarted one — and under test it panics again
  (`repanic`), so a test meets the bug. Go's fatal errors (a map written
  concurrently, out of memory) are past any recover.
- **Panes on macOS.** `poll` doesn't work on ttys and read deadlines aren't
  supported on ptys; the read loop uses `select`. Shared pane fields are
  guarded by `p.mu`/`p.emuMu` — check with `-race`.
- **Tabs are tmux-like.** A pane is shown in exactly one place; splits and new
  tabs start new shells instead of mirroring; closing a split or tab ends its
  panes after confirming; panes that exit close their split or tab (except
  failures in the first seconds). The tab bar lists the tabs of the group
  selected in the tree (`internal/tui/scope.go`); the machine row lists none
  and shows a preview.
- **Scoping agents that drive conch.** `internal/server/scope.go` keeps an
  agent calling from inside its pane to its own work: panes it started (a
  lineage, carried through reloads), panes in its project, and that
  project's branches and worktrees. The caller is found from the socket's
  peer pid (`peer_darwin.go`, `peer_linux.go`) walked up its parents to a
  pane's program — never from `CONCH_PANE_ID` — and only a pane with an
  agent detected in it is scoped. A new method that changes a pane or a
  project belongs in `scoped` with a verb, or an agent can reach past its
  scope through it. Tests put a real caller inside a pane by running the
  test binary there (`TestScopeHelper`).
  Across machines the remote server can't see the caller, so `conch -m`
  asks the local one (`pane.caller`) and, for a scoped agent, declares it
  there (`scope.act_for`, `cmd/conch/scope.go`); a connection that acts
  for an agent elsewhere reaches only what that agent started. Declaring
  only narrows, so it is taken at its word; a remote without
  `scope.remote.v1` isn't driven from an agent's pane.
  **It fails open, and silently.** A connection whose ancestors include
  no pane is the person — their shell, the TUI, a script — and acts as
  them. So an agent whose process tree is reparented (a detached helper,
  a harness that re-spawns under launchd) stops being scoped and gains
  every pane and project, with nothing said. The server cannot tell that
  from the person's own shell: both are a pid with no pane above it.
  Seen live, in this repo: the same `conch server reload` refused at
  13:19 went through hours later from the same session, because the
  walk reached pid 1 in five hops without passing the pane's program.
  There is no fix in `CONCH_PANE_ID` — an agent can set it, which is why
  the walk exists — so what conch does instead is write it down: every
  refusal is logged, and `CONCH_LOG_CALLER=1` logs where each connection
  was placed with the ancestry it climbed.
  **A pane's token closes most of it** (#350, `internal/server/tokens.go`).
  Every pane is given its own access token in `CONCH_TOKEN`, and
  `client.New` presents it (`auth.token`), so a reparented helper that
  kept its environment is still held to its pane — and stays held after
  the pane closes, never becoming the person. When the walk *does* find a
  pane, the walk wins: a token is a string anybody reading another
  process's environment could copy. A process that drops the variable
  is back to the walk alone; this is a guard against a confused model,
  not a sandbox. The person's own tokens (`conch token`, `conch mcp
  -http`) carry a level — read, prompt, drive, full — and projects;
  `tokenAllows` runs before `inScope`, and a method in none of the
  `tokenReads`/`tokenPrompts`/`tokenDrives` lists needs full, so a new
  method is closed to the lesser levels until somebody adds it. Secrets
  are kept hashed in `tokens.json`; a token names the store that made it,
  so another machine's is refused by name and another server's pane
  token is ignored (a test server meeting the developer's inherited
  one). A client never takes a person's token to a server without
  `token.v1`, which would act as the person. `conch server` unsets
  `CONCH_TOKEN` for itself, and `SanitizeEnv` keeps it out of new panes'
  base environment.
- **Saved ssh hosts** live in `ui.json`, not `machines.json`
  (`internal/tui/ssh.go`, `sshhosts.go`). `saved_ssh` stays the plain list
  of hosts older builds read; a host's name and extra ssh options sit
  beside it in `ssh_hosts` (by host). A host's folder is a `{"host": …}`
  member of an SSH-section folder (`folders.go`), so its sessions follow
  it; the tree settles hosts before pane members. Options are checked by
  `remote.NormalizeLoginArgs` and go before the `--`, so `sshTarget` still
  finds the host as the last word.
- **Machine-level panes** (under a machine's `CLI` group) are created with
  `NoProject` and start in the home directory.
- **Build identity.** `buildinfo.Build()` hashes the executable at start-up;
  stale-server and stale-TUI detection depend on it.
- **Worktree watching.** `internal/server/watch.go` watches every project's
  worktrees with fsnotify and broadcasts `worktree.changed`, so a diff on
  screen follows an agent's edits: git's own metadata does not move when a
  file is written, and rewriting a line leaves its `+`/`−` counts alone.
  Directories git ignores are never watched (one `git ls-files --directory`
  per walk keeps `node_modules` free), `.git` is left to the project ticker,
  and the number of watched directories is capped. A machine that gives no
  watches leaves `s.watcher` nil — every method is nil-safe — and the server
  then *drops* `worktree.watch.v1` from its capabilities, so clients keep
  polling. Never announce a capability the running server cannot honour.
- **Watch backends differ by platform.** `watchBackend` (watch.go) hides
  them: `watch_fsevents.go` (`darwin && cgo`) takes a whole tree per stream,
  `watch_fsnotify.go` (everywhere else) is told about each directory.
  fsnotify's kqueue backend opens a descriptor per watched path — the
  directory *and* every file in it — while Linux's inotify keeps one for the
  lot. Descriptors go out lowest first and `internal/pane.readable` waits on
  a pty with `select`, whose `fd_set` holds 1024: a kqueue watcher holding
  thousands once left a new pane's pty past the set and panicked the whole
  server. So a backend that charges per path is `budgeted()`, keeps to
  `watchMaxFDs` (far under 1024), and a worktree is watched whole or not at
  all. `Changes.Watched` tells the client which it got, so an unwatched
  worktree keeps the fast poll instead of silently going stale.
  **FSEvents needs cgo**, which `scripts/release.sh` and the remote
  cross-builder cannot use across platforms: a macOS binary built without it
  still works, it just watches by kqueue and so mostly polls.
  **A dropped event must not drop the change.** Both backends throw a
  path away rather than block when the reader is behind — blocking a pump
  that must keep draining is worse — but "the next event will do" is only
  true until the last one of a burst, which has no next. So a backend that
  drops sets `lost`, `missed()` hands that to the watcher once, and
  `noteAll` marks every watched worktree changed with `More`: the client
  re-reads git rather than trusting a list it was never given. Without it
  an edit could leave the diff stale until the slow poll — the one thing
  watching is for.
  **FSEvents hands its batches over from a CoreFoundation callback**, so
  whatever reads `EventStream.Events` must keep reading until the stream
  closes it. A callback whose send has no receiver blocks inside cgo on a
  thread locked to it and stays blocked, leaking that thread for the life of
  the process — so the pump drains its stream for as long as the stream
  lives, forwarding only while it is wanted.

## Adding an agent

**There are two tiers, and this section is about the first one.** (A third
way in is an agent that speaks the Agent Client Protocol: a manifest's
`[acp]` table, run by `conch acp` in its pane — `internal/acp`,
`internal/adapter/acp.go`. It reports itself as the "runs here" tier with
`Protocol` "acp", its state is the protocol's and never screen rules, and
its sessions are listed through `session/list` where it offers it,
`internal/server/acpsessions.go`. Settings adds, checks, changes and
removes one on the machine it is looking at through the server
(`agent.acp.add.v1`, `internal/server/agentacp.go`), which reads its agents
again without a reload — so the registry and detection manifests are read
through `registry()` and `agentManifests()`, never the fields.) *Supported*
is the contract below: nine agents meet it. *Runs here* is a manifest —
`$CONCH_HOME/agents/<name>.toml`, or one conch ships in
`internal/detect/manifests` — naming the binary, how a first message is
passed and how a session is resumed, **or saying neither**. conch starts and
watches such an agent and nothing more: its sessions are not read, and the
agent menu and the Sessions view say so rather than showing an empty list —
unless `internal/sessions` has a store for it, written from that agent's
own files on a real machine (Pi, Grok, Cursor, Kilo Code and Antigravity CLI so far;
`sessions.Reads` is the list, and `agent.status` says it per agent as
`sessions`). Never write a store from a format you have not seen.
`conch agent add` writes one. The rules that keep it honest: a manifest may
not take a supported agent's name; an agent whose manifest did not say how to
pass a first message is not given one (several agents' prompt flags answer
and *exit*, so a guess would start something already over), which is why a
handoff to one is refused; and one file an agent, read by `internal/detect`
for the screen rules and `internal/adapter` for the `[run]` table.

**Either tier, an agent conch ships gets a mark of its own** — see
**Marks** below. An agent of the second tier also gets an `install` line
in its manifest where that agent publishes an installer; without one the
agent menu says conch has none rather than offering an install, because
running an empty install script started a pane, exited 0, and told
somebody their agent was installed. And remember the agent list a client
holds is from when it connected: anything that depends on what is
installed asks again (`checkAgents`) rather than trusting it.

An agent is supported only when it works everywhere the others do. Adding one
means all of these, each with tests (a fake binary on a scratch `PATH` or
`HOME`, never the real agent):

- **Adapter** (`internal/adapter`): in the `Registry`, with its binary, the
  directory its installer uses, how a first message and a resume are passed,
  and an `InstallScript` so `c` / `conch agent install NAME` can install it.
- **Detection** (`internal/detect/manifests/NAME.toml`): its process names,
  and screen or title rules taken from the real agent — never copied from
  another agent's strings. Leave the state unknown rather than guess.
- **Sessions** (`internal/sessions`): its saved conversations **must** show in
  the project's Sessions view, resume with its own option, and delete with
  `d`. Read its session files when their format is known; when it keeps them
  somewhere undocumented (Devin's database), ask its CLI (`devin list
  --format json`). Find the binary through the `Env` a store is given, not
  this process's `PATH`. A store that runs another program is listed through
  `slowList` (`internal/sessions/slow.go`), so a program that hangs holds up
  the list for a grace and no longer; the list then says it is incomplete and
  the TUI asks again. Say in the docs if search or sharing can't read it.
- **Setup** (`internal/agentsetup`): an inspector for the `i` view, where it
  keeps instructions, skills and MCP servers in a checkout (`writable`) and
  in your home (`userFiles`), how it refers to a variable (`vars.go`), and
  which other agents' files it reads by itself, so sync and the library
  don't give it a second copy.
- **Labels**: `agentLabels` in `internal/tui/model.go` and the handoff labels
  in `internal/sessions/handoff.go`.
- **Marks**: an agent with no mark is the one row in the tree with a blank
  where every other says which agent it is, which reads as "conch does not
  think this is an agent". So every agent conch ships gets all three of
  `agentDots`, `agentGlyphs` and `agentColors` (`internal/tui/view.go`),
  and no two agents share one: **circles** for the supported tier,
  **squares** for an agent conch only runs, so the shape says which tier it
  is — and once the six coloured squares ran out, anything but a circle
  (👻 for Kiro, 🔷 for Kimi). The tests read the shipped manifests
  (`shippedAgentNames`, `internal/tui/shipped_test.go`), so an agent with
  a manifest and no mark fails them. Take the shape from the agent's own mark wherever a character comes
  close (a cube for Cursor, an ✕ for Grok, six-fold for Codex), and its
  colour from the brand where one is published; the comment beside each
  line says which are the agent's own and which were chosen, because a
  guess written as fact outlives the person who guessed it. Keep the glyph
  in the Font Awesome 4.7 range (U+F000–U+F2FF), or use an ordinary
  character every font has, since a v2 font draws nothing above that
  range — two tests say so. A mark also has to be *visible*: a hairline
  character reads as punctuation rather than a mark, and ⬜ or ⬛ is an
  outline that disappears into a dark or a light terminal. Both of those
  shipped, and both came back. Where nothing suits, the default stands for
  what it is: 🤖 and a microchip
  (`agentDotOther`, `agentGlyphOther`), which is also what an agent
  somebody describes in their own manifest gets. A mark must be the same
  width as the others (two cells for an emoji, one for a glyph) or the
  names stop lining up. And an agent may put its own mark at the start
  of its window title, which conch's name column then draws a second
  time — `π π - conch` — so `undoubleMark` drops that copy, matching the
  very same character and nothing that merely looks like one.
- **Docs and plans**: the Supported agents table (`web/src/app/docs/agents`),
  the Sessions page's resume table, the mark in the sidebar's list
  (`web/src/app/docs/interface`), the agent lists here and on the home page,
  and a row in `docs/testing/end-to-end.md` for installing, starting, state and
  sessions with the real agent.

Its hooks or plugins are added only once it's confirmed they don't replace the
user's own configuration.

## Before you finish

- [ ] Tests added or updated for the change, covering edge cases
- [ ] `make lint` is clean (gofmt, `go vet`, staticcheck)
- [ ] Changed `internal/configweb/app`? `make settings-ui` and commit `dist/`
- [ ] The touched packages' tests pass locally after the last edit (and `swift test` for Swift); CI's full suite is green before merging
- [ ] Help text, CLI usage and web docs updated for user-visible changes
- [ ] Summary says what was tested, what wasn't, and any skipped bug tests
- [ ] A new agent's sessions show, resume and delete in the Sessions view
- [ ] Anything fakes can't prove has a row in
      [docs/testing/end-to-end.md](docs/testing/end-to-end.md)
