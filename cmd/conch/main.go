// Command conch is a terminal orchestrator for AI coding agents.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/buildinfo"
	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/doctor"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sandbox"
	"github.com/Amitgb14/conch/internal/server"
	"github.com/Amitgb14/conch/internal/tui"
	"github.com/Amitgb14/conch/internal/update"
)

// shortUsage is what `conch help` prints: the commands somebody starting
// out needs, not all of them. The whole list was over a hundred lines,
// which answered "what can it do?" and not "what do I type?".
const shortUsage = `conch — run AI coding agents side by side, on your own machines

Start:
  conch                       open conch; agents keep running when you close it
  conch project add PATH      add a git repository you work in
  conch task PROMPT           give an agent a task, on a branch of its own
                              -agent codex picks the agent; -n 3 makes 3 tries
  conch new -agent claude     start an agent in this folder

Keep an eye on them:
  conch status                every pane and agent, and what it is doing
  conch read ID               what an agent's screen shows
  conch send ID TEXT          type into it
  conch wait ID               wait until it is done

More:
  conch machine add HOST      run agents on another machine, over ssh
  conch web                   answer your agents from a phone
  conch config web            every setting, as a form in the browser
  conch update                the newest release, without stopping agents
  conch doctor                check what conch needs, and say how to fix it
  conch completion zsh        tab completion, for zsh, bash or fish
  conch bug                   report a problem

conch help COMMAND (or conch COMMAND -h) says how one goes; conch help all lists
every command; in conch, ? lists every key.
Docs: https://amitgb14.github.io/conch/docs/
`

const usage = `conch — terminal orchestrator for AI coding agents

Usage:
  conch                         open the TUI (starts the server if needed)
  conch server                  run the server in the foreground
  conch server stop             stop the server and every pane it owns
  conch server reload           run a new conch build without stopping panes
  conch server heap [-json]     write the server's heap and goroutines to files, and say its memory
  conch status [-wide] [-json] [-team NAME]
                                show server and pane status, with the host a terminal is on with ssh;
                                fitted to the terminal (-wide: every column, as piped); BACKGROUND
                                is what an idle agent left running (-json: agent.background, agent.jobs);
                                -team: only that team's agents
  conch new [-cwd DIR] [-name N] -- CMD [ARGS...]
                                start a pane (with -m, default: that machine's home)
  conch send ID TEXT            type TEXT into a pane (-keys to send key names); from an agent's
                                pane, only into panes running an agent, never a plain shell
                                ([agents] unrestricted_launch lifts it)
  conch read [-history] ID      print a pane's visible screen (-history: its history first,
                                the lines a full-screen agent scrolled away included)
  conch attach [-hold] [-raw] [-view] [-control SOCKET] ID
                                show a pane in this terminal and type into it (the Mac app's panes);
                                -hold keeps an ended pane's screen until a key; -raw gives this
                                terminal the program's own output to draw, not conch's screen;
                                -view (with -raw) never resizes the pane or takes its size;
                                -control (with -raw) takes the app's size messages from SOCKET
  conch close ID                close a pane
  conch rename ID [NAME]        name a pane; without NAME it gets its own back. Every
                                command taking a pane ID takes its name too
  conch redraw ID               draw a pane's screen again (after a program left stale text)
  conch wait ID [-state done] [-timeout 30m]
                                block until a pane's agent is done (or waiting, working, idle);
                                exits 124 if the time runs out
  conch new -agent claude [-account NAME] [-cwd DIR] [-- CLAUDE ARGS...]
                                start Claude Code with state tracking. From an agent's pane, only
                                -- --model NAME, and no CMD ([agents] unrestricted_launch lifts it);
                                -account starts it on another of its accounts (default: the
                                folder's pin, else its own; "default" is its own)
  conch new -agent claude -chat [-permission ask|accept_edits|auto|full] [-resume SESSION]
                                start it as a Chat session (Claude Code, Codex, ACP agents): its
                                own protocol rather than its terminal, drawn as a chat in Conch.app;
                                -resume continues that conversation as one
  conch account list | add AGENT NAME [-dir DIR] [-key-env VAR] | remove AGENT NAME
                                an agent's other accounts (Claude Code, Codex): a work and a
                                personal subscription, each a folder of its own to sign in to
                                once; list shows each one's plan usage and agents
  conch account pin [PATH] NAME | unpin [PATH]
                                agents started in a project, worktree or task folder use that
                                account (the longest pin wins; NAME is any agent's of that name)
  conch account failover PERCENT|off|default [-agent AGENT]
                                a new agent whose account is past PERCENT of a plan window
                                starts on the agent's next account; running agents never move.
                                -agent gives one agent (claude, codex) its own line; default
                                puts it back on every agent's
  conch account suggest [AGENT]
                                the agent's accounts ranked as a move would weigh them: signed
                                in, the most room, the fewest agents; the pick first
  conch account back [ACCOUNT]
                                every agent moved off ACCOUNT (default: the agent's own) moved
                                back to it, once it has room
  conch ssh TARGET [SSH OPTION...]
                                a terminal here logged in to a host with ssh, outside every
                                project, as the TUI's H opens one; prints its pane ID
  conch ssh -copy-key TARGET [SSH OPTION...]
                                a terminal that puts this computer's key on the host, asking
                                for its password there once, so later logins need none
  conch ssh -check-key TARGET [SSH OPTION...]
                                whether the host takes the key: prints key, password or
                                unreachable (a batch-mode login, which never asks)
  conch agent explain ID        show how a pane's agent state was decided
  conch agent question ID       what a waiting agent asks, and its choices, as JSON (null when not waiting)
  conch agent answer [-question QID] ID CHOICE
                                pick a choice of a waiting agent's menu without opening its pane;
                                s is a multi-select question's Submit
  conch agent team ID [TEAM | - | -clear]
                                which team an agent is in, or put it in one: - keeps it out of
                                every team, -clear leaves it to [[teams]]' rules in config.toml
  conch agent move [-account NAME] [-continue] [-force] ID
                                carry an agent's conversation to another of its accounts and
                                resume it there (Claude Code), in a pane that replaces its own;
                                no -account: the one with most room. At its limit an agent moves
                                by itself unless [agents] no_move_at_limit. Background commands
                                it left running stop with it: refused unless -force
  conch agent switch [-now] [-preview] [-handoff] [-no-continue] ID AGENT
                                switch an agent's conversation to another agent, which resumes it
                                in the same pane: Claude Code, Codex, Gemini CLI and Qwen Code
                                as a session of their own (tried and read back first), any other
                                agent with it as a document for its first message. Never mid-turn: waits for the
                                turn to end and up to 10m for background commands (-now: not
                                for those, which stop). -preview says what would cross.
                                -cancel ID calls a waiting one off; -undo RECORD removes what it wrote
                                At a plan limit with no account of its own agent left, another agent
                                is offered; [agents] switch_at_limit = "codex" switches unasked
  conch agent prompt [-wait] [-until done,idle,waiting] [-timeout 30m] [-at TIME] ID TEXT
                                send an agent its next message, refused (exit 3) while it
                                waits on a question; control characters in TEXT are dropped;
                                -wait blocks until that work ends;
                                -at sends it later (14:05, +30m), once the agent is free
  conch view                    what the terminal is showing: its tabs, and which pane has the keyboard
  conch show [-name N] ID...    ask the terminal to put those panes in front of the person
  conch skill [-list | NAME]    print conch's skill (or conch-team, conch-review, conch-ship,
                                conch-factory, conch-autopilot, conch-qa, conch-cicd,
                                conch-setup, conch-status, conch-manage) instead, for an agent conch cannot
                                install it for
  conch agent skill [-skill NAMES] [-agent NAMES] [-remove] [-apply]
                                teach the agents conch: its skills, in each agent's own skills
                                folder — conch (start, prompt and read other agents),
                                conch-team (several at once), conch-review (review, fix,
                                review again), conch-ship (tests, pull request, CI, merge),
                                conch-factory (a ticket all the way to a merged PR) and
                                conch-autopilot (set up the automated workflow for a project),
                                conch-qa (test a branch as a user would), conch-cicd (red CI,
                                pipelines, deploys), conch-setup (a project ready for agents),
                                conch-status (what every agent is doing, and tidying up)
                                and conch-manage (run conch itself: panes side by side,
                                terminals, machines, sandboxes)
  conch agent add NAME -command BINARY [-label L] [-prompt 'FLAG {prompt}'] [-resume 'FLAG {id}']
                                describe an agent conch has no adapter for, so it starts and is
                                watched like the others; what you leave out it will not pretend
                                to do (its sessions are not read either)
  conch agent add NAME -acp 'COMMAND [ARGS]' [-label L] [-force]
                                add an agent that speaks the Agent Client Protocol (ACP): conch
                                draws its conversation, takes its first message and reads its
                                state and permission requests from the protocol; the running
                                server (or -m's) offers it at once. Settings › Agents does too
  conch acp [-agent NAME] [-prompt TEXT] [-load SESSION] -- COMMAND [ARGS...]
                                run an ACP agent in this terminal as its client (what an ACP
                                agent's pane runs); escape stops a turn, ctrl+d leaves
  conch chat -backend claude|codex|acp [-agent NAME] [-prompt TEXT] [-resume SESSION]
             [-model M] [-permission ask|accept_edits|auto|full] [-plan] -- COMMAND [ARGS...]
                                run an agent as a Chat session in this terminal: what a Chat
                                session's pane runs, speaking the agent's own protocol and
                                drawing a plain log; Conch.app draws the chat itself
  conch agent status | install claude
                                check or install Claude Code (use -m for a machine)
  conch agent setup [-agent NAME] [-copy] [DIR]
                                what each agent loads there: instructions, skills, MCP servers
  conch agent sync [-user] [-from NAME] [-to NAMES] [-apply] [-undo] [DIR]
                                give the other agents one agent's setup — a checkout's, or
                                with -user your own (~/.claude and the rest); without
                                -apply it only says what it would do
  conch agent library [list | add | mcp | skill | on | off | rm | import AGENT | plan | apply | undo]
                                MCP servers and skills kept in conch, each given to the
                                agents you choose: add NAME (URL | -- COMMAND ARGS),
                                skill [NAME] FOLDER | owner/repo[/path][@ref] (from GitHub),
                                -to NAMES, -env K=${VAR}; mcp adds conch's own tools
                                (conch mcp); plan says what apply writes
  conch project add PATH | create [-no-git] PATH | clone URL [DIR] | ls | rm [-close] ID | files ID [-reset | -none | PATTERN...]
                | git-init ID|PATH
                                make a plain-folder project a git repository: git init and an
                                empty first commit (its files stay uncommitted), so a task can
                                make a branch in it
                | move [-plan] [-into DIR] [-y] [-json] ID -to MACHINE
                                move a whole project to another machine: the repository (cloned
                                there from its origin), every worktree with its uncommitted work,
                                every branch with commits its origin lacks, and the agents with
                                their conversations; -plan says what would move
                | setup ID [-none | COMMAND]
                                manage projects shown in the sidebar; setup is run in a
                                terminal of its own in each new worktree (npm install…),
                                and every pane there gets its own ports from $CONCH_PORT
  conch group [ls [-json]] | add NAME PROJECT... | rm NAME [PROJECT...] | rename OLD NEW | notes NAME [TEXT]
                | task [-branch B] [-agent A] [-account NAME] [-each] [-only P,P] NAME PROMPT... | tasks NAME | task-rm NAME BRANCH
                | merge [-order P,P] [-remove] [-stop] NAME BRANCH
                                projects kept together because they change together (an API, its
                                web app, their specs), each still a project of its own
  conch task [-cwd DIR] [-branch B] [-base B] [-agent A,B] [-n N] [-name N] [-at TIME] [-every SPAN] [-queue [-wip N]] [-after REF] [-issue N | -ticket KEY] [-account NAME] [-team NAME] [-chat] [-sandbox PROVIDER] PROMPT
                                new branch + worktree + Claude with PROMPT; in a folder that isn't a
                                git repository the agent works there instead (with -m and no -cwd:
                                that machine's home);
                                -n / several agents try it once each, one branch per attempt;
                                -name names the pane; -at starts it later (14:05, +2h), -every
                                again and again (1d, weekly), each run on a branch of its own;
                                -queue holds it until fewer than -wip (3) agents are busy in the project
                                (working, waiting on you, or just started);
                                -after REF waits for that branch, pane or scheduled task to finish
                                and starts from its branch (stacked work; -base to start elsewhere);
                                -issue N works on that GitHub issue (PROMPT is then optional);
                                -ticket KEY on that Linear or Jira ticket (ENG-123, linear:ENG-123,
                                or its address), set up in [trackers] in config.toml, or a tickets
                                integration's (shortcut:123);
                                -account NAME starts the agents on that account of theirs;
                                -chat starts it as a Chat session, its conversation drawn by Conch.app;
                                -sandbox P runs it in a new sandbox, the project cloned from origin
  conch schedule [ls | rm ID]   what the server will do later (prompt -at, task -at/-every)
  conch run ls | new [-cwd DIR] [-manual] NAME | add [-id ID] [-after A,B] [-agent A] [-gate TEXT] RUN SPEC
                                a job of tasks that depend on one another, kept by the server:
                                each task starts once the tasks it is -after are done, on a branch
                                made from the first one's (-manual: only on conch run start);
                                -gate waits for your approval before the task starts
  conch run show [-json] RUN | start RUN [TASK] | wait [-timeout D] RUN | rm RUN
                                where each task is; wait returns on a question to answer, the run
                                over, or nothing left that can move by itself
  conch run done RESULT | fail WHY | ask [-option O]... [-default O] [-timeout D] QUESTION
                                for a task's worker: report once, or ask the run's coordinator and
                                wait for the answer (-run, -task when not run from the worker's pane)
  conch run answer RUN QUESTION ANSWER | approve RUN TASK | deny RUN TASK
                                answer a worker's question; approve a gate (the person's alone)
  conch mail send [-wait D] TO TEXT | reply ID TEXT | ls | show ID | wait ID | cancel ID | deliver ID
                                a message held by the server until the agent TO has finished its
                                turn (and is asking nobody anything), then typed in; TO is a pane,
                                its name, @TASK or coordinator in a run, or you; -wait prints the
                                reply (exit 4 if none came, 3 if refused); deliver types it now
  conch ticket ls [-mine] | show TICKET | comment TICKET TEXT | status TICKET STATUS | link TICKET URL | check | all
                                tickets in Linear or Jira ([trackers] in config.toml) or a tickets
                                integration (Shortcut, GitLab issues: NAME:KEY): list the project's
                                open ones, read one, comment, move it, link a pull request
  conch branch commit [-file PATH]... -m MESSAGE
                                commit a task branch's changes (-cwd, -branch pick it;
                                -cwd needed with -m)
  conch branch push [-rebase] | pr [-title T] [-draft] | merge [-no-squash] | discard [-force]
                                finish a branch: push, open a pull request, merge into
                                the base, or delete it and its worktree
  conch branch prune [-days N | -merged] [-y] [-force]
                                delete local branches with no commit in N days (30) that
                                lose nothing, or (-merged) every merged one; a dry run
                                without -y
  conch branch fix-ci [-agent A] send a branch's failed CI run to its agent (or start one
                                in its worktree with it), as f in the review queue: GitHub
                                Actions, else the project's CI integration (CircleCI, GitLab CI),
                                else its deploy's failed build; -source vercel [-deploy ID]
                                sends that deploy's build
  conch branch rerun-ci         re-run what failed in a branch's CI (every Actions workflow red at its head)
  conch review [ls | add | rm | send | reply] [-cwd DIR] [-branch B] ...
                                comments on a branch's diff for its agent: list them, add
                                FILE[:LINE] NOTE, rm ID, send [-agent A] them to it, or
                                reply ID ANSWER to one you were sent
                                (the same ones as a and S in the changes view)
  conch worktree ls | clean [-y] [-force] [PATH...]
                                list leftover worktrees, or remove the finished ones
  conch machine add [-label L] [-o Setting=value]... SSH_TARGET
                                add a remote machine (installs conch there); -o is an ssh
                                setting it is reached with (-o ProxyJump=bastion)
  conch machine ls | rm ID | rename ID LABEL | upgrade ID | hosts
  conch machine bridge ID       conch's protocol to that machine's server, on stdin and stdout
                                (how the Mac app reaches it); installs nothing
  conch sandbox -provider P create [-label L] [-template T] [-image I] [-region R] [-size NAME] [-cpu N] [-memory GiB] [-disk GiB] [-env NAME]... [-yes | -keep] [-progress FILE]
                                make a sandbox with an installed provider (each is a provider file:
                                conch sandbox provider install daytona, boat, tensorlake, …; its key
                                in its variable, e.g. $DAYTONA_API_KEY, or Settings → Sandboxes)
                                and add it as a machine; it runs until stopped, so agents keep
                                going with the TUI closed. Every sandbox command but stats needs
                                -provider: there is no default, and a sandbox named under another
                                provider is refused
  conch sandbox -provider P add [-label L] [-progress FILE] ID
                                make a sandbox ls shows with no machine one of conch's machines:
                                one whose machine was removed, or on boat.dev one made in its own
                                interface. Started if stopped and conch installed; never deleted
                                if that fails
  conch sandbox providers [-json]  which providers conch can make a sandbox with, and whether each has its key
  conch sandbox adapt [-agent A] [-name N] [-new] [-json] URL...
                                a provider conch doesn't know: conch downloads its API docs, an agent
                                (claude by default) writes a provider file from them in a pane of its
                                own, and conch checks the file; the key is tried against the API only
                                once you agree to where it goes. Nothing is saved yet.
                                One already in the provider registry is offered instead (-new adapts anyway)
  conch sandbox adapt -revise TEXT NAME   ask that agent to change the draft, and check it again
  conch sandbox provider check [-offline] [-json] NAME|FILE | show NAME | save NAME | rm NAME
                                check a provider file, print it, make a draft a provider, or forget one
                                (its sandboxes are left alone)
  conch sandbox provider search [-json] [TERM]
                                the providers others adapted and published (github.com/Amitgb14/conch-integrations)
  conch sandbox provider install [-y] [NAME]
                                install one: says where your key and ssh go first, and checks the file's hash
  conch sandbox provider update [-y] [NAME]
                                take newer versions of installed ones; a file edited here is left alone,
                                and new hosts are only taken when you say yes
  conch sandbox provider publish [-dry-run] [-json] NAME
                                check a provider of yours with your key, then propose it to the registry
                                as a pull request through gh (your key is never part of it)
  conch integration search [-json] [KIND|WORDS]
                                CI services, trackers (tickets), webhooks (notify) and deploy
                                previews conch can talk to, from the registries
                                (each a file describing an API, never code)
  conch integration info [-json] NAME
                                what it does in conch, where your key goes, who wrote it
  conch integration install [-y] [-key-stdin] [-base URL] [-cwd DIR] NAME
                                says the hosts your key goes to first, checks the file's hash,
                                asks for the key (kept in the Keychain on a Mac) and checks it here:
                                a CI's runs, a tracker's tickets, a test message for a webhook;
                                a hook (a command run on events) shows its command first
  conch integration key [-stdin] [-base URL] [-cwd DIR] NAME
                                give an integration, shipped or installed, its key: without echo,
                                kept in the Keychain on a Mac (elsewhere it says the variable)
  conch integration ls [-json] [-cwd DIR]
                                every integration here — built in, shipped, installed — its key's
                                state and whether this project uses it
  conch integration update [-y] [NAME] | remove NAME | check [-json] NAME|FILE | guide | icons [-json]
                                take newer versions (new hosts, or a hook's new command, always
                                asked), delete one, check a
                                file, or print the format to write one
  conch integration previews [-json] [-cwd DIR] [-branch B] [-head SHA] [NAME]
                                a branch's deploys on Vercel or Netlify (a deploy integration):
                                state, preview link, why one failed
  conch integration deploy-log [-lines N] [-cwd DIR] [NAME] DEPLOY | redeploy [-cwd DIR] [NAME] DEPLOY
                                the end of a deploy's build log, or build it again
  conch integration promote [-y] [-cwd DIR] [NAME] DEPLOY
                                release a deploy to production; asks first, -y to skip asking
  conch integration use [-off] [-cwd DIR] NAME
                                say a project deploys there when its files don't (Vercel linking
                                the repository from its own dashboard); kept in config.toml
  conch integration adapt [-kind ci] [-agent A] [-name N] [-json] [-cwd DIR] URL...
                                an agent in a pane of its own reads a service's API docs and writes
                                NAME.toml; conch checks it, then reads the service with your key once
                                you agree where it goes (the agent never has it); -revise TEXT NAME,
                                -check NAME, -save NAME keeps it
  conch integration publish [-dry-run] [-json] [-y] [-cwd DIR] FILE|NAME
                                check a file with your key, then propose it and its index entry to
                                the registry as a pull request through gh, the check's result in it
  conch sandbox stats           every provider's sandboxes, their state and size, and a line
                                per provider (-provider P narrows it to one)
  conch sandbox -provider P ls | start ID | stop [-y] ID | rm [-y] ID
                                list conch's sandboxes, start or stop one, or delete it for good
  conch sandbox -provider P ssh [-t] ID [COMMAND...]
                                a shell in a running sandbox, or COMMAND run there
                                (-t gives it a terminal); exits with its status
  conch sandbox -provider P url [-expires 1h] [-open] ID PORT
                                a link to a port inside a sandbox
  conch sandbox -provider P usage [-since 720h] ID
                                what a sandbox has cost, period by period
  conch sandbox -provider P snapshot [-name N] ID | snapshots [-rm NAME]
                                keep a sandbox to make others from, or list what is kept
  conch sandbox -provider P settings [-json]
                                what its provider file lets you choose — a region, a default image,
                                a size — with the choices it offers, and what config.toml chose
  conch -m MACHINE COMMAND      run a command against a remote machine
  conch -m MACHINE upload [-to DIR [-p]] [-f] PATH...
                                copy files or folders to a machine — into DIR there (~ is its
                                home; -p makes it if missing), else its uploads folder — and
                                print where each landed; a name taken is numbered unless -f
  conch -m MACHINE download [-to DIR] [-f] PATH...
                                copy files or folders from a machine into DIR here (default: the
                                current folder) and print where each landed; -f as for upload
  conch upload|download -ssh PANE ...
                                the same with the host the terminal PANE (ID or name) is logged
                                in to with ssh; upload's DIR defaults to that host's home
  conch web [-listen ADDR] [-port N] [-url URL] [-cert FILE -key FILE]
                                serve your phone: see the agents, reply to one and answer what
                                it asks. Listens only on this machine's Tailscale address
                                unless -listen names another; -url is the https address
                                phones open (the one tailscale serve gives)
  conch web -relay wss://HOST  (or [web] relay in config.toml)
                                also reach the phone from any network, through a relay:
                                conch web connects out to it, and phone and computer
                                encrypt everything with the key the pairing QR code carries
  conch web relay [reset]       how the link to the relay is, and the words its key is
                                said in; reset makes a new key and revokes the phones
                                that paired through the relay
  conch relay [-listen ADDR] [-cert FILE -key FILE]
                                run a relay on a server of your own (:8443 by default), for
                                phones and computers to meet at; it forwards what it can't
                                read and stores nothing, but serves the phone's app, so
                                use only a relay you trust as you trust the computer
  conch login [-no-browser] [-json] [-api URL]
                                sign this device in to Conch Cloud: prints a code, opens
                                the page to approve it, and waits. The server is
                                CONCH_CLOUD_URL, else [cloud] api in config.toml, else
                                Conch Cloud; -json says each step as a line of JSON
  conch logout                  sign this device out of Conch Cloud (revokes its sign-in)
  conch account [-json]         who is signed in, the plan, this month's hours and
                                storage, and the account's devices
  conch cloud machine ls [-json] | new NAME [-size S] [-region R] [-provider ID] [-wait]
                                the account's cloud machines, or make one
  conch cloud machine wake|sleep NAME [-force] | rm NAME [-y] | forget-key NAME
                                wake one or put it to sleep (-force while agents work),
                                destroy one, or forget the key pinned for it so the next
                                connection pins the one Conch Cloud gives
  conch cloud exec [-t] NAME [-- SCRIPT…]
                                run a script on a cloud machine (a login shell with no
                                script), through Conch Cloud's relay end to end; it wakes
                                the machine and waits for it. Exits with the script's
                                status, 255 when the tunnel failed, 254 when it never will
                                (signed out, a machine key that changed)
  conch cloud bridge NAME       conch's protocol to a cloud machine's server on stdin and
                                stdout: what conch machine bridge runs for one
  conch cloud agent [-boot FILE] [-state DIR] [-user NAME] [-socket PATH] [-server-socket PATH]
                                runs inside a Conch Cloud machine, started by its host (the
                                conch-cloud-agent systemd unit): reads boot.json (root-only,
                                0600), says hello to the control plane, starts this machine's
                                conch server as -user (conch when root), reports what its
                                agents do so the machine sleeps when idle, and joins the relay
                                so clients reach the server through an end-to-end tunnel.
                                Exits 3 when the control plane refuses its token
  conch cloud install [-user NAME]
                                ready a machine image for Conch Cloud (as root): the
                                conch-cloud-agent systemd unit, enabled, and its state directory
  conch cloud git-credential [-socket PATH] get
                                git's credential helper on a Conch Cloud machine: the machine
                                token for the git proxy, asked of the cloud agent
  conch web pair [-permission view|reply|full] [-machine NAME]... [-json]
                                a one-time code (5 minutes) that pairs a phone, with a QR code
                                that opens it; full by default (-permission reply or
                                view for a phone that may only answer, or only look). It
                                reaches this computer only unless -machine names a machine;
                                -json says it all as JSON, for a window to draw (Conch.app)
  conch web devices | revoke ID | rename ID NAME | permission ID view|reply|full [-machine NAME] | start | stop
                                list the paired phones, cut one off at once, or change
                                what one may do (full types into terminals) and which
                                machines it reaches (-machine, repeatable; this computer
                                only until you name one, 'local' to take them away);
                                start runs conch web in the background as it was last
                                started (or at the settings' address), stop ends it
  conch config web [-port N] [-no-open]
                                every setting in config.toml as a form in the browser, on
                                127.0.0.1 until ctrl+c; a TUI that is open edits them live
                                instead (Settings, then e)
  conch config path             print where config.toml is
  conch mcp [-http ADDRESS]     an MCP server on stdin and stdout, for an agent that would rather
                                call a tool than a command: start, prompt, wait, read, task, list
                                and rename, with the scope of the pane it is started in; -http
                                serves them over HTTP at ADDRESS/mcp, to an access token only
  conch token create [-level read|prompt|drive|full] [-project P]... [-expires 30d|never] NAME
                                an access token for an agent outside conch, printed once: read
                                reads, prompt also sends to agents, drive also starts and stops
                                them, full does what you can; -project limits it to projects
  conch token ls | revoke NAME  the access tokens you made; revoke ends one at once
  conch completion bash|zsh|fish
                                print a script that completes commands, panes, machines and agents
                                on tab; without a shell, says how to turn it on
  conch doctor [-json]          check config, server, agents, git, gh, terminal and machines,
                                each with the command that fixes it; exits 1 if any must be fixed
  conch import conductor [-db PATH] [-out DIR] [-ids ID,… [-dir FOLDER]] [-project=false] [-resumable=false] [-markdown] [-n] [-json]
                                Conductor's conversations, read from its own database (a copy of it,
                                so an open Conductor is left alone): each Claude one written as a
                                Claude Code session that claude --resume carries on, anything else
                                as a handoff document in imports/conductor in conch's folder (-out
                                for another); -markdown writes the document for every one too,
                                -resumable=false only the documents. Importing again adds only what
                                is new; each repository is added to conch as a project (-project=false not);
                                -n lists what it would do with ids, -ids only those conversations;
                                -dir resumes those in a folder of your choosing, for ones whose
                                workspace and repository are gone (Resume In… in Conch.app)
                                (Integrations → Import in Conch.app does this)
  conch keys [-bound] [-toml] [-json]
                                what every key after the prefix does, and which key it is on now
                                (tmux's list-keys); rebind one under [keys.bind] in config.toml,
                                which -toml prints ready to edit
  conch app [-terminal NAME] [-n]
                                open conch in a terminal of its own, configured by conch and not by
                                whoever set that terminal up (-n writes that configuration and
                                prints the command without starting it); ls says which terminals are
                                here, install adds it to the desktop's applications with its icon,
                                remove takes it out
  conch app update check [-json] [-version V] | install [-app PATH] VERSION | rollback [-app PATH]
                                Conch.app's own update, which the app runs: check asks GitHub for a
                                newer release (a build from source never asks), install downloads it,
                                checks its checksum, signature, team and notarization and puts it in
                                place of the app, keeping the one before for rollback
  conch [-m MACHINE] autopilot push
                                hand the server the autopilot policy config.toml's [verify]
                                sets, as the TUI does when it connects; for a window that is
                                not the TUI (Conch.app runs it)
  conch bug [-open] [-log] [WHAT HAPPENED...]
                                the facts about this conch for a bug report — versions, counts
                                and the last error, never a path or a screen; -open fills in a
                                GitHub issue with them, which you read before you submit it
  conch ask [-y | -n] [-model] [-pane ID] REQUEST
                                ask the brain; it proposes actions and runs them once you confirm
                                (show, close, tell one agent or everyone, what is waiting: planned
                                at once, without the model; -model asks it anyway); -pane is the
                                pane "this" and "here" mean
  conch ask -suggest [-pane ID] [EARLIER REQUEST...]
                                what is worth asking now, as JSON, with what each costs; asks no
                                model (Conch.app's ✦ Ask draws it)
  conch preview devices [-json]
                                the iOS simulators and Android emulators and phones on this computer
  conch preview boot DEVICE     start one (by name or ID), in the background
  conch preview shutdown DEVICE|-all
                                stop one, or every running simulator and emulator
  conch preview delete DEVICE   delete an iOS simulator for good (by ID, or a name only it has)
  conch preview shot [-device D] [-o FILE]
                                a PNG of the running device's screen; prints its path, for an
                                agent to look at its own work
  conch preview tap [-device D] X Y | type [-device D] TEXT | button [-device D] home|back|lock|side
                                touch, type or press a button on it; X Y are pixels of the shot
                                (an iOS simulator needs AXe or idb for these)
  conch preview keyboard [-device D] show|hide
                                whether a simulator shows its own keyboard beside a hardware one
  conch preview run [-device D] [-scheme S] [-status FILE] [DIR]
                                build an Xcode project for a simulator, install it and open it
  conch preview detect [DIR...] what kind of mobile app a folder is and how its dev server starts
                                (several folders: a JSON line each, naming its folder)
  conch commit-message [-context TEXT]
                                write a commit message for the diff on stdin with the brain; prints it
  conch update [VERSION | latest | list | rollback]
                                replace this binary with the latest release, a named one
                                (an older version moves conch back), list what upstream
                                publishes, or return to the version before the last update
  conch version [--json]        print version
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "__complete" {
		runComplete(os.Args[2:]) // every tab: before hashing the executable, which costs more than the answer
		return
	}
	buildinfo.Build() // hash the executable now, before a rebuild can replace it
	buildinfo.ResolveVersion()
	// A sandbox provider's key may be in the Keychain, where Integrations
	// keeps the keys it is given. Set here, not in an init, so no test
	// binary reads the developer's Keychain.
	sandbox.KeyLookup = keychainKey
	log.SetFlags(log.LstdFlags)
	args := os.Args[1:]
	for len(args) >= 2 && (args[0] == "-m" || args[0] == "--machine") {
		machineFlag, args = args[1], args[2:]
	}
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	// A pane named machine:pN, as conch's windows show and copy one, is
	// that machine's pane.
	if a, m, err := machinePane(cmd, args, machineFlag); err != nil {
		fmt.Fprintln(os.Stderr, "conch:", err)
		os.Exit(2)
	} else {
		args, machineFlag = a, m
	}
	// conch CMD -h is answered here, before CMD can take -h for something
	// else or start a server first (help.go).
	if len(args) > 0 && isHelpFlag(args[0]) && helpCommand(cmd) != "" {
		fmt.Print(commandHelp(helpCommand(cmd)))
		return
	}
	// Conch Cloud's commands, while it is hidden (cloudswitch.go).
	if err := cloudGate(cmd, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	var err error
	switch cmd {
	case "":
		err = runTUI()
	case "server":
		err = runServer(args)
	case "status", "ls":
		err = runStatus(args)
	case "new":
		err = runNew(args)
	case "ssh":
		err = runSSHLogin(args)
	case "send":
		err = runSend(args)
	case "read":
		err = runRead(args)
	case "attach":
		err = runAttach(args)
	case "acp":
		err = runACP(args)
	case "chat":
		err = runChat(args)
	case "commit-message":
		err = runCommitMessage(args)
	case "preview":
		err = runPreview(args)
	case "rename":
		err = runRename(args)
	case "close":
		err = runClose(args)
	case "redraw":
		err = runRedraw(args)
	case "wait":
		err = runWait(args)
	case "agent":
		err = runAgent(args)
	case "group", "groups":
		err = runGroup(args)
	case "project":
		err = runProject(args)
	case "task":
		err = runTask(args)
	case "schedule":
		err = runScheduleCmd(args)
	case "run", "runs":
		err = runRun(args)
	case "mail":
		err = runMail(args)
	case "token", "tokens":
		err = runToken(args)
	case "ticket", "tickets":
		err = runTicket(args)
	case "branch":
		err = runBranch(args)
	case "review":
		err = runReview(args)
	case "worktree", "worktrees":
		err = runWorktree(args)
	case "report":
		runReport(args) // called by agent hooks; must never fail the agent
	case "machine", "machines":
		err = runMachine(args)
	case "sandbox", "sandboxes":
		err = runSandbox(args)
	case "integration", "integrations":
		err = runIntegration(args)
	case "bridge":
		err = runBridge()
	case "update":
		err = runUpdate(args)
	case "upload":
		err = runUpload(args)
	case "download":
		err = runDownload(args)
	case "ask":
		err = runAsk(args)
	case "web":
		err = runWeb(args)
	case "relay":
		err = runRelay(args)
	case "cloud":
		err = runCloud(args)
	case "login":
		err = runLogin(args)
	case "logout":
		err = runLogout(args)
	case "account":
		err = runAccount(args)
	case "config":
		err = runConfig(args)
	case "mcp":
		err = runMCP(args)
	case "bug":
		err = runBug(args)
	case "autopilot":
		err = runAutopilot(args)
	case "app":
		err = runApp(args)
	case "doctor":
		err = runDoctor(args)
	case "import":
		err = runImport(args)
	case "keys":
		err = cmdKeys(args)
	case "completion":
		err = runCompletion(args)
	case "view":
		err = runView(args)
	case "show":
		err = runShow(args)
	case "skill", "--skill":
		// The text itself, for an agent conch cannot install it for: one
		// whose skills folder conch does not manage, a system prompt
		// somebody assembles by hand, a sandbox where it goes inline.
		// `conch agent skill -apply` is the way to install it.
		err = printSkill(args)
	case "version", "--version", "-v":
		runVersion(args)
	case "help", "--help", "-h":
		switch {
		case len(args) > 0 && args[0] == "all":
			fmt.Print(fullUsage())
		case len(args) > 0 && helpCommand(args[0]) != "":
			fmt.Print(commandHelp(helpCommand(args[0])))
		case len(args) > 0:
			fmt.Fprint(os.Stderr, unknownCommand(args[0]))
			os.Exit(2)
		default:
			fmt.Print(shortUsage)
		}
	default:
		fmt.Fprint(os.Stderr, unknownCommand(cmd))
		os.Exit(2)
	}
	if errors.Is(err, flag.ErrHelp) {
		return // a subcommand's own -h: the flag package has printed its flags
	}
	var late waitTimeout
	if errors.As(err, &late) {
		fmt.Fprintln(os.Stderr, "conch:", err)
		os.Exit(124) // as timeout(1) does, so a script can tell it apart
	}
	var status exitStatus
	if errors.As(err, &status) {
		os.Exit(int(status)) // a command run elsewhere; it has said why
	}
	var refused mailRefused
	if errors.As(err, &refused) {
		fmt.Fprintln(os.Stderr, "conch:", err)
		os.Exit(3) // the server would not take it; retrying won't change that
	}
	var over mailWaitOver
	if errors.As(err, &over) {
		fmt.Fprintln(os.Stderr, "conch:", err)
		os.Exit(4) // no reply yet, which is not a failure of the message
	}
	var blocked agentBlocked
	if errors.As(err, &blocked) {
		fmt.Fprintln(os.Stderr, "conch:", err)
		os.Exit(3) // the question is someone's to answer; retrying won't
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "conch:", errorText(cmd, err))
		os.Exit(1)
	}
}

// nestedPane is the pane this process runs in when it would connect to the
// server that owns it: a pane inherits both CONCH_PANE_ID and the socket of
// its server. Drawing a TUI inside one of its own panes is confusing — keys
// and the mouse go to the inner one, and closing the pane kills it — so
// conch refuses, like tmux. Clearing either variable (a separate server, or
// CONCH_PANE_ID= to force) opens one anyway.
func nestedPane() string {
	id, sock := os.Getenv("CONCH_PANE_ID"), os.Getenv("CONCH_SOCKET")
	if id == "" || sock == "" || machineFlag != "" && machineFlag != "local" {
		return "" // not in a pane, or aimed at another machine's server
	}
	return id
}

func runTUI() error {
	if id := nestedPane(); id != "" {
		return fmt.Errorf("this is already conch, in pane %s: detach first with %s d, "+
			"or run `CONCH_PANE_ID= conch` to open one inside this pane anyway", id, tuiPrefix())
	}
	cfg, cfgWarning := configForTUI()
	c, err := connect(true)
	if err != nil {
		return err
	}
	if c, err = offerUpgrade(c); err != nil {
		return err
	}
	defer c.Close()

	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if cfg.UI.Mouse {
		// All-motion reports every cell the pointer crosses, which is what
		// lighting the row under it needs; without hover, only drags are
		// reported, which is one message per drag instead of per cell.
		if cfg.UI.Hover {
			opts = append(opts, tea.WithMouseAllMotion())
		} else {
			opts = append(opts, tea.WithMouseCellMotion())
		}
	}
	if term.IsTerminal(os.Stdin.Fd()) {
		// Otherwise Bubble Tea opens /dev/tty itself, as it should.
		opts = append(opts, tea.WithInput(tui.WholeSequences(os.Stdin)))
	}
	wd, _ := os.Getwd()
	p := tea.NewProgram(tui.New(c, cfg).Warn(cfgWarning).LaunchedIn(wd).Doctor(func() []doctor.Check { return doctorChecks(false) }), opts...)
	final, err := p.Run()
	if err == nil && tui.RestartRequested(final) {
		// An update replaced this binary: run the new one in its place.
		c.Close()
		exe, xerr := update.Executable()
		if xerr != nil {
			return xerr
		}
		os.Stdout.WriteString(restartScreen)
		if eerr := syscall.Exec(exe, os.Args, tui.RestartEnv(final)); eerr != nil {
			os.Stdout.WriteString(leaveAltScreen) // nothing took over: give the terminal back
			return eerr
		}
	}
	return err
}

// Bubble Tea gives the terminal back when it quits, so a TUI exec'ing the
// new build would show the shell underneath for as long as the new one takes
// to draw. Going back to the alternate screen first keeps that flash out of
// the way, and says what is going on in case the new build is slow to start.
const (
	altScreen      = "\x1b[?1049h"
	leaveAltScreen = "\x1b[?1049l"
	restartScreen  = altScreen + "\x1b[H\x1b[2J" + "  conch is starting the new build…\r\n"
)

// configForTUI reads the settings, or says why it could not. A config.toml
// with a typo in it used to stop conch starting at all — with no way in
// short of editing the file — so it runs on the defaults instead and puts
// the reason on screen.
func configForTUI() (config.Config, string) {
	cfg, err := config.Load()
	if err == nil {
		return cfg, ""
	}
	return cfg, "settings not read (" + err.Error() + "); using the defaults"
}

func runServer(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "stop":
			c, err := connect(false)
			if err != nil {
				return downTo("stop", err)
			}
			return stopServer(c, machineFlag == "" || machineFlag == "local")
		case "reload":
			fs := flag.NewFlagSet("server reload", flag.ContinueOnError)
			bin := fs.String("binary", "", "program to reload into (default: the server's own executable path)")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			c, err := connect(false)
			if err != nil {
				return downTo("reload; run conch to start one on this build", err)
			}
			nc, err := reloadServer(c, *bin)
			if err != nil {
				return err
			}
			defer nc.Close()
			fmt.Printf("server reloaded: build %s, pid %d (panes kept)\n", nc.Server.Build, nc.Server.PID)
			return nil
		case "heap":
			return runServerHeap(args[1:])
		default:
			return unknownSubcommand("server", args[0])
		}
	}
	if err := withoutAsyncPreemption(); err != nil {
		return err
	}
	// A server started from inside a pane inherited that pane's access
	// token; anything it connects to later is its own business, not the
	// pane's.
	_ = os.Unsetenv(proto.TokenEnv)
	err := server.New(config.SocketPath(), config.Dir()).Run()
	if errors.Is(err, server.ErrAlreadyRunning) {
		return fmt.Errorf("%w on %s", err, config.SocketPath())
	}
	return err
}

// withoutAsyncPreemption makes sure the server runs with async preemption
// off, starting itself again once to get there. A reload is a syscall.Exec,
// and on macOS runtime_BeforeExec waits for every pending preemption signal
// to be taken: in a server with a thread per pane, per client and per file
// watch, one of them is not, and the exec never happens — the server stops
// serving without ever coming back (see the hot reload note in AGENTS.md).
// This runs before anything else, while there is nothing to preempt, so the
// exec here is the one that is safe to make.
func withoutAsyncPreemption() error {
	godebug, again := asyncPreemptOff(runtime.GOOS, os.Getenv("GODEBUG"))
	if !again {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil // nothing to start again: carry on as we are
	}
	env := config.MergeEnv(os.Environ(), "GODEBUG="+godebug)
	_ = execSelf(exe, os.Args, env) // an exec that fails leaves us as we are
	return nil
}

// execSelf is syscall.Exec. The tests' TestMain refuses it: run by a test,
// the exec started the whole test binary again with that test's
// temporary HOME, whose cleanup then never ran — 256 MB of Go caches left
// behind at every run of the package on macOS.
var execSelf = syscall.Exec

// asyncPreemptOff is the GODEBUG the server wants and whether it has to
// start again to get it: only on macOS, and only once.
func asyncPreemptOff(goos, godebug string) (string, bool) {
	const off = "asyncpreemptoff=1"
	if goos != "darwin" {
		return godebug, false
	}
	for _, f := range strings.Split(godebug, ",") {
		if strings.TrimSpace(f) == off {
			return godebug, false
		}
	}
	if godebug == "" {
		return off, true
	}
	return godebug + "," + off, true
}

func runNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "working directory (default: current)")
	name := fs.String("name", "", "pane name")
	agent := fs.String("agent", "", "launch a known agent (claude); remaining args are passed to it")
	account := fs.String("account", "", "the agent's account to start on (conch account list); default: the folder's pin, else its own")
	chatSession := fs.Bool("chat", false, "start the agent as a Chat session, spoken to in its own protocol (Claude Code, Codex, ACP agents)")
	permission := fs.String("permission", "", "a Chat session's permission: ask, accept_edits, auto or full")
	resume := fs.String("resume", "", "continue this conversation as a Chat session")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *account != "" && *agent == "" {
		return errors.New("-account is an agent's: give -agent too")
	}
	if (*chatSession || *permission != "" || *resume != "") && *agent == "" {
		return errors.New("-chat is an agent's: give -agent too")
	}
	if (*permission != "" || *resume != "") && !*chatSession {
		return errors.New("-permission and -resume are a Chat session's: give -chat too")
	}
	command := fs.Args()
	agentArgs := ""
	if *agent != "" {
		for _, a := range command {
			agentArgs += adapter.ShellQuote(a) + " "
		}
		command = nil
	}
	// No command is the server's login shell, which is also the only
	// command an agent's pane may ask for (internal/server/launchrule.go).
	params := proto.PaneCreateParams{Name: *name, Agent: *agent, Account: *account, AgentArgs: agentArgs, Command: command, Cwd: *cwd, Cols: 120, Rows: 40,
		Chat: *chatSession, ChatPermission: *permission, ChatResume: *resume}
	switch {
	case onRemoteMachine() && *cwd == "":
		// The server starts it in that machine's home, as a machine-level
		// pane, like the TUI's panes under the machine's CLI group.
		params.NoProject = true
	case onRemoteMachine():
		if err := remoteDir(*cwd); err != nil {
			return err
		}
	default:
		if params.Cwd == "" {
			params.Cwd, _ = os.Getwd()
		}
		dir, err := filepath.Abs(params.Cwd)
		if err != nil {
			return err
		}
		params.Cwd = dir
	}
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	if *account != "" {
		if err := needAccounts(c); err != nil {
			return err
		}
	}
	if *chatSession {
		if miss := c.MissingCapabilities([]string{proto.CapChat}); len(miss) > 0 {
			return fmt.Errorf("the conch server (pid %d) is from an older build without Chat sessions: upgrade it (conch machine upgrade, or reload it), or start the agent without -chat", c.Server.PID)
		}
	}
	var info proto.PaneInfo
	if err := call(c, proto.MethodPaneCreate, params, &info); err != nil {
		return err
	}
	fmt.Println(info.ID)
	return nil
}

func runSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	keys := fs.Bool("keys", false, "treat arguments as key names (e.g. enter ctrl+c)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: conch send [-keys] ID TEXT...")
	}
	rest := fs.Args()[1:]
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	id, err := resolvePane(c, fs.Arg(0))
	if err != nil {
		return err
	}
	if *keys {
		return call(c, proto.MethodPaneSendKeys, proto.PaneSendKeysParams{ID: id, Keys: rest}, nil)
	}
	return call(c, proto.MethodPaneSendText, proto.PaneSendTextParams{ID: id, Text: strings.Join(rest, " ")}, nil)
}

func runRead(args []string) error {
	fs := flag.NewFlagSet("read", flag.ContinueOnError)
	history := fs.Bool("history", false, "print the pane's history before its screen")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch read [-history] ID")
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	id, err := resolvePane(c, fs.Arg(0))
	if err != nil {
		return err
	}
	var lines []string
	if *history {
		if lines, err = readHistory(c, id); err != nil {
			return err
		}
	} else {
		var res proto.PaneReadResult
		if err := call(c, proto.MethodPaneRead, proto.PaneRef{ID: id}, &res); err != nil {
			return err
		}
		lines = res.Lines
	}
	// Drop trailing blank rows.
	end := len(lines)
	for end > 0 && lines[end-1] == "" {
		end--
	}
	_, err = io.WriteString(os.Stdout, strings.Join(lines[:end], "\n")+"\n")
	return err
}

// readHistory is a pane's whole history and screen, read back a part at a
// time from the newest, as the server gives it (pane.read.history.v1).
func readHistory(c *client.Client, id string) ([]string, error) {
	if len(c.MissingCapabilities([]string{proto.CapPaneReadHistory})) > 0 {
		return nil, errors.New("this machine's conch is older and reads only the screen: upgrade it (conch machine upgrade) for -history")
	}
	var lines []string
	before := 0
	for {
		var part proto.PaneReadResult
		if err := call(c, proto.MethodPaneRead, proto.PaneReadParams{ID: id, History: true, Before: before, Limit: proto.PaneReadMax}, &part); err != nil {
			return nil, err
		}
		lines = append(part.Lines, lines...)
		if part.Start <= 0 || len(part.Lines) == 0 {
			return lines, nil
		}
		before = part.Start
	}
}

func runRedraw(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: conch redraw ID")
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	if len(c.MissingCapabilities([]string{"pane.redraw.v1"})) > 0 {
		return errors.New("the conch server predates redrawing panes; reload it with `conch server reload`")
	}
	id, err := resolvePane(c, args[0])
	if err != nil {
		return err
	}
	return call(c, proto.MethodPaneRedraw, proto.PaneRef{ID: id}, nil)
}

func runClose(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: conch close ID")
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	id, err := resolvePane(c, args[0])
	if err != nil {
		return err
	}
	return call(c, proto.MethodPaneClose, proto.PaneRef{ID: id}, nil)
}

// stopServer asks the server to stop and waits until it has, so a following
// command doesn't reach the dying server. It closes c. A local server is
// gone when its socket refuses connections; a remote one (local false) when
// the connection to it closes.
func stopServer(c *client.Client, local bool) error {
	defer c.Close()
	if err := call(c, proto.MethodServerStop, nil, nil); err != nil {
		return err
	}
	if !local {
		// The bridge ends with the server. Don't wait long for it: connecting
		// again goes through a new bridge anyway.
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && c.Err() == nil; {
			time.Sleep(50 * time.Millisecond)
		}
		return nil
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		nc, err := net.Dial("unix", config.SocketPath())
		if err != nil {
			return nil
		}
		nc.Close()
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("server did not stop within 10s")
}

// offerUpgrade checks that the running server supports everything this
// binary uses. A server started by an older build keeps running across
// rebuilds (that is the point of it), so ask before replacing it: restarting
// stops its panes. Declining keeps the old server; the TUI then warns.
func offerUpgrade(c *client.Client) (*client.Client, error) {
	missing := c.OlderBuild()
	if len(missing) == 0 {
		return c, nil
	}
	var list proto.PaneList
	_ = call(c, proto.MethodPaneList, nil, &list)
	running := 0
	for _, p := range list.Panes {
		if p.State == proto.PaneRunning {
			running++
		}
	}
	fmt.Fprintf(os.Stderr, "The conch server (pid %d, running since %s) is from an older build and lacks: %s.\n",
		c.Server.PID, c.Server.Started.Format("Jan 2 15:04"), strings.Join(missing, ", "))
	if len(c.MissingCapabilities([]string{"server.reload.v1"})) == 0 {
		fmt.Fprint(os.Stderr, "Reload it onto this build? Panes keep running. [Y/n] ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a == "n" || a == "no" {
			return c, nil
		}
		exe, _ := buildinfo.Executable()
		return reloadServer(c, exe)
	}
	if running > 0 {
		fmt.Fprintf(os.Stderr, "Restarting it stops its %d running pane(s).\n", running)
	}
	fmt.Fprint(os.Stderr, "Restart the server now? [y/N] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		return c, nil
	}
	if err := stopServer(c, true); err != nil {
		return nil, err
	}
	return connect(true)
}

// reloadServer asks the server to exec bin (default: its own executable) and
// returns a connection to the reloaded server. The old connection is closed.
func reloadServer(c *client.Client, bin string) (*client.Client, error) {
	pid, loaded := c.Server.PID, loadedAt(c.Server)
	var res proto.ServerReloadResult
	err := call(c, proto.MethodServerReload, proto.ServerReloadParams{Binary: bin}, &res)
	c.Close()
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		nc, err := connect(false)
		if err != nil {
			continue
		}
		if nc.Server.PID == pid && loadedAt(nc.Server).After(loaded) {
			return nc, nil // the same process, started again
		}
		if nc.Server.PID != pid {
			nc.Close()
			return nil, errors.New("a different server answered; the reload may have failed: see " + config.ServerLogPath())
		}
		nc.Close()
	}
	return nil, errors.New("the server did not come back within 15s; its panes are lost — run `conch` to start a fresh one. See " + config.ServerLogPath())
}

// reloadedNote says when a server last loaded a binary, for printing
// after its uptime. "up" counts from the *first* server of a chain of
// reloads — by design, since its panes have been alive that whole time —
// so a server upgraded a minute ago still reads as days old, and
// somebody read exactly that as proof their change had not reached the
// machine. Nothing for a server that has never reloaded, or one too old
// to say.
func reloadedNote(h proto.HelloResult) string {
	if h.LoadedAt.IsZero() || !h.LoadedAt.After(h.Started) {
		return ""
	}
	return fmt.Sprintf("  (reloaded %s ago)", time.Since(h.LoadedAt).Round(time.Second))
}

// loadedAt is when a server's program started. Servers from before
// loaded_at reset Started at every reload instead.
func loadedAt(h proto.HelloResult) time.Time {
	if !h.LoadedAt.IsZero() {
		return h.LoadedAt
	}
	return h.Started
}

// connect dials the local server (or the -m machine's), optionally starting
// it first.
// tuiPrefix is the configured tmux-style prefix, for messages.
func tuiPrefix() string {
	if cfg, err := config.Load(); err == nil && cfg.Keys.Prefix != "" {
		return cfg.Keys.Prefix
	}
	return "ctrl+b"
}

func connect(start bool) (*client.Client, error) {
	if machineFlag != "" && machineFlag != "local" {
		c, err := connectMachine(machineFlag)
		if err != nil {
			return nil, err
		}
		if err := actForHere(c, machineFlag); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}
	sock := config.SocketPath()
	if start {
		if err := client.EnsureServer(sock, config.ServerLogPath()); err != nil {
			return nil, err
		}
	}
	c, err := client.Dial(sock, "conch-cli")
	if err != nil {
		return nil, serverDial(err)
	}
	return c, nil
}

func call(c *client.Client, method string, params, out any) error {
	return callFor(c, method, params, out, callWait)
}

// callWait is how long call waits for an answer; tests shorten it.
var callWait = 10 * time.Second

// callFor is call with a longer wait, for work that reaches the network or
// touches many files.
func callFor(c *client.Client, method string, params, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := c.Call(ctx, method, params, out)
	var perr *proto.Error
	if errors.As(err, &perr) && perr.Code == proto.ErrUnknown {
		return fmt.Errorf("the conch server (pid %d) is from an older build without %s; restart it with `conch server stop` (its panes stop) or run `conch` to be asked", c.Server.PID, method)
	}
	return err
}
