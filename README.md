# Hold

A local-first tool for tracking multiple git repositories in one interface.
Hold keeps a registry of local project repos, parses their `.git` folders
directly, and reports their state: dirty working tree, unpushed commits,
stashes, branches and more. No network, no daemons required.

## Status

Early development. The current target is **v0.1.0** (core); the server lands in
v0.2.0 and the first complete CLI — including CI/CD and release tooling — in
v0.3.0. The TUI is planned for v0.4.0; a web UI comes later.

## Architecture

One Go binary plays every role:

```
hold                              # TUI (reserved for later; prints help for now)
hold add|rm|ls|status|serve ...    # CLI
hold serve                        # local HTTP API backend
```

- **Backend:** Go HTTP server (`hold serve`). It owns the repository registry
  and does all parsing. CLI, TUI and web UI are thin clients of the same API.
- **CLI:** the first presentation layer. It auto-spawns the backend on demand
  (`--no-spawn` / `HOLD_NO_SPAWN=1` disables this, e.g. in Docker or CI).
- **Git data:** a custom `.git` parser. No libgit2 and no git binary at
  runtime; git is used only in tests to build fixture repositories.
- **Registry:** `$XDG_CONFIG_HOME/hold/config.json` (override with
  `HOLD_CONFIG`), written atomically. Repos are identified by a stable short ID
  derived from their canonical path; the folder name is display-only.

## CLI

```
hold add [path]                       # no path: walk up from cwd; path: must be a repo root; always confirms
hold rm <name> [--id <id>|--path <p>] # duplicate names → numbered path picker
hold ls [repo] [--all]                # drill-down: repo → branch → commits (paginated)
hold status [repo] [filters]          # filtered repo list, or file changes for one repo
hold serve                            # run the backend in the foreground
hold server status|stop|logs          # manage the auto-spawned backend
```

Global flags: `--json`, `--no-input`, `--yes`, `--addr`, `--config`.

- `add` with no path walks up from the current directory to the nearest
  repository. `add <path>` is strict: the path must itself be a repository
  root (`.git` directory, worktree `.git` file, or bare repo). Both forms
  confirm before adding; `--yes` skips the prompt for non-interactive use.
- `rm` untracks by display name; when names collide it lists the matching
  paths and asks for an index. A path or ID flag disambiguates non-interactively.
- `ls` navigates with index inputs (`1`, `2`, …), `b` to go back and `q` to
  quit. Commits are paginated 20 per page. `--all` adds remote-tracking
  branches to the branch list.
- `status` filters the repo list with `--dirty`, `--ahead`, `--behind`,
  `--no-upstream`, `--missing`, `--clean` (OR semantics). Given a repo, it
  lists staged, unstaged, untracked and conflicted files instead.
- Prompts appear only on a TTY. `--no-input` makes every command
  non-interactive; `--json` is the stable machine-readable contract.
- Repository discovery (`internal/scan`) is internal only: there is no
  `scan` command.

## API

| Method | Route | Description |
|--------|-------|-------------|
| GET | `/api/health` | Backend liveness |
| GET | `/api/repos` | List tracked repos with snapshots |
| POST | `/api/repos` | Track a repo root by canonical path |
| DELETE | `/api/repos/{id}` | Untrack a repo |
| GET | `/api/repos/{id}` | Repo detail |
| GET | `/api/repos/{id}/branches` | Branch list |
| GET | `/api/repos/{id}/commits` | Commit history (`ref`, `page`, `per_page`) |
| GET | `/api/repos/{id}/changes` | File changes |

## .git parsing

Implemented in layers so each milestone is useful on its own:

1. gitdir discovery (`.git` directory or file, bare repos, worktree commondir)
2. refs (HEAD, loose refs, packed-refs, symbolic refs) and config (INI)
3. index (v2/v3/v4) and HEAD tree diff → staged changes and conflicts
4. working-tree scan with ignore rules → unstaged, untracked, dirty state
5. object database (loose objects and packfiles with deltas) → commit graph,
   merge-base, ahead/behind ("unpushed")
6. stash refs and in-progress operation markers (merge, rebase, cherry-pick)

**v0 scope:** normal repositories, worktrees, packed refs/objects, ignore rules.
**Out of scope (clear warnings instead):** shallow clones, submodule recursion,
sparse checkouts, split index, SHA-256 object-format repos, replace refs.

Correctness is guarded by differential tests: fixtures are real repositories
created with git, and Hold's output is compared against
`git status --porcelain=v2`, `git rev-list --count` and friends.

## Milestones

| Version | Scope |
|---------|-------|
| v0.1.0 | Core: config, custom `.git` parser (gitdir, refs, index, working tree, object DB, graph), `scan`, `registry`; unit and differential tests |
| v0.2.0 | Server: HTTP API over the core (health, repos, branches, commits, changes) |
| v0.3.0 | CLI + release engineering: all commands, prompts, auto-spawn, table/JSON output, GitHub Actions CI/CD, cross-compiled binaries, checksums, Docker image |
| v0.4.0 | TUI (`hold` with no command) over the same HTTP API |

## Development

Requires Go 1.22+ (module targets the installed toolchain) and git for tests.

```bash
go run ./cmd/hold serve
go run ./cmd/hold add .
go run ./cmd/hold ls
go test ./...
go vet ./...
```

## CI/CD

Lands at the end of v0.3.0. GitHub Actions: CI on pull requests runs formatting
checks, vet, lint, tests (with race detector) and a build. Release on `v*` tags
cross-compiles the binary matrix, publishes checksums and a GitHub Release,
and pushes a container image to GHCR.
