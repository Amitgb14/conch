export type DocPage = { title: string; href: string; description: string }
export type DocSection = { title: string; pages: DocPage[] }

// The docs sidebar, in reading order. Each href has a page.mdx under
// src/app/docs; the pager at the bottom of a page follows this order too.
export const docs: DocSection[] = [
  {
    title: "Getting started",
    pages: [
      { title: "Introduction", href: "/docs", description: "What conch is and how it is put together." },
      { title: "Installation", href: "/docs/installation", description: "Install, update and reload conch." },
      { title: "Quick start", href: "/docs/quick-start", description: "From an empty terminal to agents working in parallel." },
      { title: "Why conch", href: "/docs/why", description: "What conch does that other agent orchestrators leave to you." },
      { title: "Moving from Conductor", href: "/docs/from-conductor", description: "Bring your Conductor workspaces, setup scripts and conversations to conch before Conductor Cloud shuts down." },
    ],
  },
  {
    title: "Using conch",
    pages: [
      { title: "The interface", href: "/docs/interface", description: "The tree, splits and tabs, scrollback and settings." },
      { title: "Tasks and worktrees", href: "/docs/tasks", description: "One branch and worktree per task, with your local files." },
      { title: "Agents", href: "/docs/agents", description: "Supported agents, their states, usage and plan limits." },
      { title: "Agents working together", href: "/docs/agents-together", description: "Let one agent hand work to another — a reviewer, a tester — and read what it did." },
      { title: "Skills", href: "/docs/skills", description: "conch's eleven skills for agents, each with a real example of it in use." },
      { title: "Sessions", href: "/docs/sessions", description: "Resume saved conversations and interrupted runs." },
      { title: "Switching agents", href: "/docs/switching", description: "Carry a running agent's conversation to another agent, in the same pane." },
      { title: "Remote machines", href: "/docs/remote-machines", description: "Run agents on other machines over ssh." },
      { title: "Sandboxes", href: "/docs/sandboxes", description: "Run agents in a Daytona sandbox that keeps going with your laptop closed." },
      { title: "Sandboxes for other tools", href: "/docs/sandbox-tools", description: "conch-sandbox: conch's sandboxes for herdr, the herdr app and Orca, over plain ssh." },
      { title: "Integrations", href: "/docs/integrations", description: "Read CircleCI, GitLab CI, Buildkite and Jenkins failures the way conch reads GitHub Actions." },
      { title: "Mac app", href: "/docs/mac-app", description: "Conch.app step by step: install it, add a project, start agents and tasks, answer a waiting agent, tabs and splits." },
      { title: "Mac app: settings", href: "/docs/mac-app-settings", description: "Settings, agents, skills, accounts, teams, machines and pairing a phone, in Conch.app." },
      { title: "Mac app: reviewing work", href: "/docs/mac-app-review", description: "A branch's changes, the commit graph, files and sessions, in Conch.app." },
      { title: "Mac app: browser and workbench", href: "/docs/mac-app-browser", description: "Browser tabs, artifacts, the workbench and the scratch layer, in Conch.app." },
      { title: "Mac app: Activity and copy mode", href: "/docs/mac-app-terminal", description: "Every agent waiting, working or done in one list, and a pane's whole history from the keyboard, in Conch.app." },
      { title: "Agent Chat", href: "/docs/agent-chat", description: "Claude Code, Codex or an ACP agent as a chat in Conch.app: approvals, plans, a queue, rewind and fork." },
      { title: "Mobile preview", href: "/docs/mobile-preview", description: "Your app on a real iOS simulator in Conch.app, beside the agent writing it." },
      { title: "Phone", href: "/docs/phone", description: "See your agents from your phone, reply to one and answer what it asks." },
      { title: "iPhone app", href: "/docs/iphone", description: "Set up Conch for iPhone: pairing, permissions, attachments and review." },
      { title: "Brain", href: "/docs/brain", description: "Ask for work in plain words and approve the plan." },
    ],
  },
  {
    title: "Reference",
    pages: [
      { title: "Keys and mouse", href: "/docs/keys", description: "Every key binding in the TUI." },
      { title: "Command line", href: "/docs/cli", description: "Scripting conch from a shell." },
      { title: "Configuration", href: "/docs/configuration", description: "Files conch keeps and config.toml." },
      { title: "Protocol", href: "/docs/protocol", description: "The NDJSON protocol and the source layout." },
    ],
  },
]

export const docPages = docs.flatMap((s) => s.pages)
