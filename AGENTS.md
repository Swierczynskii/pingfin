# AGENTS.md

Start by reading `ROUTE.md` when orienting in the repository — it maps all packages, entrypoints, HTTP routes, DB/sqlc files, analytics engines, shared helper packages, templates/locales, and tooling.

## Workflow

Work is tracked with `tk` tickets (stored in `.tickets/`, **not git-tracked**; see `tk help`).

1. **Pick a ticket**: `tk ready`, then `tk show <id>` and `tk start <id>`.
   No ticket for the work? `tk create "title"` first.
   **Exception:** "meta" tasks (e.g. rethinking the backlog, or addressing review feedback / post-review fixes for a task) need no ticket; just proceed.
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

### Epics

When working on an epic (`type: epic`), use a dedicated epic branch instead of merging each granular child ticket directly into `main`:
1. Create the epic branch from `main` once: `git branch epic/<epic-id> main`.
2. Branch each granular child ticket worktree off the epic branch:
   `git worktree add .worktrees/<child-id> -b <child-id> epic/<epic-id>`
3. As each child ticket finishes, close it (`tk close <child-id>`), rebase onto `epic/<epic-id>`, fast-forward merge it into `epic/<epic-id>`, and remove the child worktree/branch. Do **not** bump the version on child merges.
4. Once all child tickets in the epic are merged and `mise run check` + `mise run audit` pass/are reviewed on `epic/<epic-id>`, push `epic/<epic-id>` and open a GitHub PR (see **Hybrid CI/PR Flow**), or rebase `epic/<epic-id>` onto `main` and fast-forward merge into `main` (with user go-ahead), close the epic ticket, delete `epic/<epic-id>`, and bump SemVer once for the whole epic (see **Versioning**).

### Hybrid CI/PR Flow

PingFin uses GitHub Actions (`.github/workflows/ci.yml`, `security.yml`, `release.yml`) with a hybrid local/PR workflow:
- **GitHub `main` protection (recommended Ruleset):** block `force-push` and branch deletion on `main`, without requiring mandatory PR/reviewer approval (or with admin bypass), so linear solo/agent merges remain frictionless while history stays protected.
- **Small/routine standalone tickets:** continue the fast local flow — implement in `.worktrees/<id>`, run `mise run check` locally, rebase + `git merge --ff-only` into `main` (with user go-ahead), bump version (`mise run bump`), and push; `ci.yml` + `security.yml` run on `push` to `main` as a clean-environment safety net.
- **Large features, risky refactors, and epics (`epic/<epic-id>`):** push the branch (`git push -u origin <branch>`) and open a GitHub Pull Request (e.g. via `gh pr create`), run `mise run check` and `mise run audit` locally, wait for green `ci` + `security` checks (and review the non-blocking `audit` summary) and review the diff on GitHub, then land with **Rebase and merge** (linear history, no merge commits) or local `ff-only` merge; pull `main` and bump version once on `main` (feature/epic branches never bump `cmd/pingfin/main.go` themselves).
- **Releases:** keep the SemVer bump + `chore(release): v<version>` commit on `main`; pushing a `v*` tag triggers `release.yml` to validate the tag against `cmd/pingfin/main.go`, run `mise run check`, cross-build all 4 binaries + `SHA256SUMS`, and publish a GitHub Release (marking `-alpha`/`-beta`/`-rc` tags as prereleases).

## Rules
- Comments in code are forbidden (keep only mandatory compiler/tool directives such as `//go:build`, `//go:embed`, `sqlc` `-- name:` annotations, PEP 723 script headers, shebangs, strictly required `//nolint`, and vendored third-party license headers).
- Keep Go production source files at or under **500 LOC** (excluding generated `internal/db/sqlcdb/` files if unavoidable). Split growing files thematically before crossing 500 LOC.
- Frontend scripts live in `internal/web/frontend/` (strict TypeScript, `tsconfig.json`). Write frontend code only in `.ts` files — never hand-edit generated `.js` bundles in `internal/web/static/js/`. After editing `.ts` sources, run `mise run ts-build` (drift and types are verified by `mise run ts-check`, `mise run ts-diff`, and `mise run check`).
- Group code thematically by domain responsibility and reuse existing shared helpers (`internal/money`, `internal/timeutil`, `internal/sqlutil`, `internal/filelock`, `internal/xlsx`, plus package-local shared files listed in `ROUTE.md`) before introducing new helpers or duplicating logic. Never create a monolithic `utils` grab-bag.
- Keep `ROUTE.md` in sync whenever packages, folders, HTTP routes, shared helpers, or major entrypoints change.
- Don't commit `.tickets/`, `data/`, or `fixtures/`.
- Don't merge or push without the user's go-ahead.
- Found unrelated work? `tk create` a new ticket, don't widen the current one. Do **not** create new tickets for post-review fixes to a task — treat them as meta and apply them directly under current ticket.
- All code must pass `tsc --noEmit`, `ts-diff`, `go vet`, `golangci-lint run ./...` + `gofmt`, `sqlc diff`, and `go test -race ./...` (`mise run check`). Dev DB reset is Go-only: `mise run db-reset` (via `tools/dbreset`).

## Versioning

PingFin follows [Semantic Versioning](https://semver.org/) with prerelease channels:
- **Patch (`X.Y.Z+1`)**: small fixes, bugfixes, UI tweaks, and docs/chore updates.
- **Minor (`X.Y+1.0`)**: new features and backwards-compatible enhancements.
- **Major (`X+1.0.0`)**: major releases or breaking changes.
- **Prerelease (`X.Y.Z-alpha.N`, `X.Y.Z-beta.N`, `X.Y.Z-rc.N`)**: preview builds for work that is still changing; breaking changes and rewrites are allowed between prereleases. Promote with `release` once stable.

**Current pre-1.0 alpha policy:** PingFin is on the `1.0.0-alpha.N` prerelease channel while under heavy development (breaking changes allowed, not production-ready). Keep incrementing the alpha channel (`mise run bump -- --pre alpha`) on merges to `main` until the user explicitly decides to promote to `beta`, `rc`, or stable `1.0.0` (`mise run bump -- release`).

**Per-task & epic bump rule:** Feature/fix branches do **not** bump the version on their own (to avoid conflicts across parallel worktrees). **Only the agent merging into `main`** decides the appropriate bump level and bumps the version on `main`:
- For standalone tickets merged directly to `main`: while on the alpha channel, bump with `mise run bump -- --pre alpha`; once past `1.0.0`, bump `patch`, `minor`, or `major` based on the change (add `--pre alpha|beta|rc` to land a prerelease).
- For epics: do **not** bump when merging granular child tickets into `epic/<epic-id>`; when the completed epic branch is merged into `main`, bump once (e.g. `mise run bump -- --pre alpha`).

The single source of truth for the version is `var version` in `cmd/pingfin/main.go`. There is deliberately no separate `VERSION` file: release builds inject it with `-ldflags "-X main.version=<version>"` (extracted from `main.go` by the `build`/`build-*` mise tasks), so `pingfin --version` always matches. When merging a ticket to `main`:
1. Bump the version: `mise run bump -- patch|minor|major [--pre alpha|beta|rc]`, `mise run bump -- --pre alpha|beta|rc` to increment a prerelease, or `mise run bump -- release` to promote a prerelease (add `--dry-run` anywhere to preview; edits `cmd/pingfin/main.go`).
2. `mise run check`
3. `git add cmd/pingfin/main.go && git commit -m "chore(release): v<version>"`
4. **Git tags (`X.Y` only for now):** Only create git tags for `X.Y` (major/minor) milestones (or when explicitly asked by the user) — do **not** tag patch (`Z`) or routine `-alpha.N` bumps: `git tag -a v<version> -m "Release v<version>"`. Pushing a `v*` tag triggers `.github/workflows/release.yml` to validate the tag, run `mise run check`, build all 4 binaries + `SHA256SUMS`, and publish a GitHub Release.
