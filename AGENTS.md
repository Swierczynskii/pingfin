# AGENTS.md

## Workflow

Work is tracked with `tk` tickets (stored in `.tickets/`, **not git-tracked**; see `tk help`).

1. **Pick a ticket**: `tk ready`, then `tk show <id>` and `tk start <id>`.
   No ticket for the work? `tk create "title"` first.
   **Exception:** "meta" tasks (e.g. rethinking the backlog) need no ticket; just proceed.
2. **One ticket = one worktree + branch**, never work on `main` directly:
   `git worktree add .worktrees/<id> -b <id> main`
   Run this from the repo root. Several agents may work at once, so stay in your own worktree.
3. **Implement** inside that worktree. Small, focused commits.
4. **Finish**: `tk close <id>`, then keep history linear. Rebase onto `main`, fast-forward merge, and bump the version (see **Versioning**):
   ```
   git -C .worktrees/<id> rebase main
   git merge --ff-only <id>        # run from the main worktree
   ```
   No merge commits. Squash/fixup noise commits during the rebase.
5. **Clean up**: `git worktree remove .worktrees/<id> && git branch -d <id>`.

## Rules
- Comments in code are forbidden.
- Don't commit `.tickets/`, `data/`, or `fixtures/`.
- Don't merge or push without the user's go-ahead.
- Found unrelated work? `tk create` a new ticket, don't widen the current one.
- All Go code must pass `go vet`, `golangci-lint run ./...` + `gofmt`, `sqlc diff`, and `go test -race ./...` (`mise run check`). Dev DB reset is Go-only: `mise run db-reset` (via `tools/dbreset`).

## Versioning

PingFin follows [Semantic Versioning](https://semver.org/) starting at `0.1.0`, bumped **per merged task/ticket**:
- **Patch (`X.Y.Z+1`)**: small fixes, bugfixes, UI tweaks, and docs/chore updates.
- **Minor (`X.Y+1.0`)**: new features and backwards-compatible enhancements.
- **Major (`X+1.0.0`)**: major releases or breaking changes.

**Per-task bump rule:** Feature/fix branches do **not** bump the version on their own (to avoid conflicts across parallel worktrees). **Only the agent merging a ticket into `main`** decides the appropriate bump level (`patch`, `minor`, or `major`) based on the merged changes and bumps the version on `main`.

The single source of truth for the version is `var version` in `cmd/pingfin/main.go`. There is deliberately no separate `VERSION` file: release builds inject it with `-ldflags "-X main.version=<version>"` (extracted from `main.go` by the `build`/`build-linux-{amd64,arm64}` mise tasks), so `pingfin --version` always matches. When merging a ticket to `main`:
1. `mise run bump -- patch|minor|major` (add `--dry-run` before or after the part to preview, e.g. `mise run bump -- --dry-run patch`; edits `cmd/pingfin/main.go`).
2. `mise run check`
3. `git add cmd/pingfin/main.go && git commit -m "chore(release): vX.Y.Z"`
4. `git tag -a vX.Y.Z -m "Release vX.Y.Z"`
