---
name: conch-manage
description: Operate conch itself for the person from the command line — see what is running and on screen, start and name terminals and agents, put panes side by side in one tab, move or switch an agent, add and upgrade remote machines, make, start, stop and delete hosted sandboxes, copy files to a machine, and hand over the commands that change their own setup. Use when you are inside conch (CONCH_PANE_ID is set) and the person asks you to do something with conch — split the window, open a terminal, add a machine, create a sandbox, install an agent — rather than with their code.
metadata:
  installed-by: conch
---

# Running conch for the person

conch is the terminal you are in. Its `conch` command reaches the same
server the window does, so most of what the person does with keys and
menus you can do with a command. Three things decide what you may do:

1. **Your scope.** From your pane conch lets you reach the panes you
   started and your project. It refuses the rest with a message saying
   why — read it to the person, don't look for a way round it.
2. **Their setup is theirs.** Accounts, settings, the library, machines
   and sandboxes belong to the person. Some conch refuses you outright;
   the others it allows, but you still ask first.
3. **Money and deletion wait for a yes.** A sandbox costs money while it
   runs, and deleting one, a machine or a pane cannot be undone. Say
   what you are about to run and wait for the person to agree.

Check first that you are in conch:

```sh
test -n "$CONCH_PANE_ID" && command -v conch
```

## Look before you change anything

```sh
conch status                     # every pane: what runs there, its agent and state, its size
conch status -json               # the same, for reading in a script
conch view                       # what the window shows: its tabs, and which pane has the keyboard
conch doctor                     # anything missing or broken, and how to fix it
conch machine ls                 # the remote machines added
conch sandbox stats              # every provider's sandboxes, and what state each is in
```

Every command that takes a pane ID also takes the pane's name.

## Terminals and agents

```sh
conch new -name tests -- make test      # a terminal running a command, in this folder
conch new -cwd ~/src/api -name api -- zsh
conch new -agent claude                 # an agent, here
conch rename p12 tests                  # name a pane; without a name it gets its own back
conch redraw p12                        # draw a pane again when it shows stale text
conch close p12                         # close one — only a pane you started, once its work is read
```

From an agent's pane you may start a shell, but you may type only into
panes running an agent; `conch send` into a plain shell is refused.
Message an agent with `conch agent prompt`, which waits until it can
take the message, rather than typing at it:

```sh
conch agent prompt -wait p14 "Run the tests and tell me what failed"
conch read p14                          # what its screen shows now
conch wait -state done -timeout 30m p14   # flags before the pane
```

For handing work to a helper agent and reading its answer, the `conch`
skill says more; for several at once, `conch-team`.

## Splitting the window

There is no split command. The window is the person's, and you ask it to
show panes: `conch show` puts the panes you name side by side in one tab,
in front of the person, and leaves every other tab alone.

```sh
conch show p12 p14                      # these two side by side
conch show -name review p12 p14 p15     # three, in a tab called review
conch view                              # check it took
```

A pane is shown in one place at a time, so showing a pane moves it out of
the tab it was in. You may show only panes in your scope. The window
decides how the split is laid out; you choose which panes and the tab's
name, not the direction.

## Agents: install, teams, accounts

```sh
conch agent status                      # which agents are installed here
conch agent install claude              # install one (ask first: it changes their computer)
conch agent team p14 backend            # put an agent in a team
conch agent team p14 -                  # in no team
conch agent move -account work p14      # carry its conversation to another account
conch agent switch -preview p14 codex   # what moving it to another agent would carry
conch agent switch p14 codex            # then do it: it waits for the turn to end
conch account list                      # every account and how much of its plan is used
```

Adding an account (`conch account add`), pinning one to a folder, the
agent library and installing skills are the person's setup: conch refuses
them from your pane. Give the person the command to run.

## Remote machines

A machine is another computer reached over ssh, with conch installed on
it. Adding one installs conch there — ask first.

```sh
conch machine add -label build me@build.example.com
conch machine add -o ProxyJump=bastion me@10.0.0.20   # a host behind a jump host
conch machine ls
conch machine upgrade build             # put this conch's build on it
conch machine rename build "Build box"
conch machine rm build                  # forget it (ask first)
```

`-m MACHINE` runs any command against that machine's server instead:

```sh
conch -m build status
conch -m build new -agent claude -cwd ~/src/api
conch -m build upload -to ~/src/api/fixtures data.json   # copy files there
conch -m build download ~/src/api/out.log                # and back
```

## Sandboxes

A sandbox is a machine in the cloud, made through a provider (Daytona,
boat.dev, Tensorlake and others) and added to conch as a machine. It
costs money for as long as it runs. Every command except `stats` needs
`-provider`.

```sh
conch sandbox providers                  # which providers are installed, and whether each has its key
conch sandbox provider search            # providers others have published
conch sandbox -provider daytona settings # the regions, images and sizes it offers
```

A provider that is not installed is the person's to install: `conch
sandbox provider install NAME` says where their key goes before anything
is saved. Never ask for an API key in the conversation; it goes in the
provider's environment variable or Settings → Sandboxes.

Making one — say which provider, size and region you will use and wait
for a yes. A sandbox made with `create` is added as a machine, so
`-m` reaches it like any other:

```sh
conch sandbox -provider daytona create -label scratch -size SIZE   # a size settings listed
conch sandbox -provider daytona ls       # conch's sandboxes with that provider, and their IDs
conch sandbox -provider daytona ssh ID uptime     # run a command in it
conch sandbox -provider daytona url ID 3000       # a link to a port inside it
conch sandbox -provider daytona usage ID          # what it has cost
```

Stopping keeps it, and stops most of the cost; deleting it is for good.
Both ask before they act; run them with `-y` only after the person said
yes to that sandbox by name.

```sh
conch sandbox -provider daytona stop ID
conch sandbox -provider daytona start ID
conch sandbox -provider daytona snapshot -name base ID   # keep it to make others from
conch sandbox -provider daytona rm ID
```

## Their settings

Settings are in `config.toml`. `conch config path` says where it is; it
holds API keys too, so read only the setting you need, never the whole
file into the conversation. Let the person change it: `conch config web`
opens every setting as a form, and the window's Settings does the same.
`conch keys` lists what each key after the prefix does, and `conch keys
-toml` prints the `[keys.bind]` lines to rebind one.

## Rules

- Look first (`conch status`, `conch view`), then change one thing, then
  look again to see it took.
- Ask before anything that costs money, deletes, or installs: a sandbox
  made, stopped or deleted, a machine added or removed, an agent
  installed.
- Never stop or reload the server (`conch server stop`, `conch server
  reload`): every pane and agent runs in it. If a build needs a reload,
  tell the person to do it from conch's window or a terminal pane.
- Close only panes you started, and only once what they did has been read.
- Use `conch agent prompt` to message an agent, never `conch send`.
- When conch refuses something as outside your scope or as the person's
  own setup, say so and give them the command; don't retry it another way.
- Never put a key, token or password in a command line or the
  conversation.
