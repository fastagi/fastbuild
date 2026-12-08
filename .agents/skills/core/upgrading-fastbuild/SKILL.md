---
name: upgrading-fastbuild
description: Move an initialized project to a newer FastBuild release with project:upgrade, UPGRADING.md, and fastbuild.plugins.lock; not for installing plugins or routine dependency bumps.
---

# Upgrading FastBuild

## Purpose

Move a project created by `project:init` to a newer FastBuild release without losing the project's
own changes: preview, merge, resolve, apply the release notes, update installed plugins, and prove
the result. The CLI does the deterministic merge; you resolve what needs judgment.

## When to Use

Use this skill when the builder asks to upgrade, update, or sync the project to a FastBuild release,
asks what an upgrade would change, or left an upgrade half-resolved (`<<<<<<< local` markers or
`*.fastbuild-new` files).

Skip it for adding a plugin (`plugin-integration`), bumping one Go or npm dependency, and work in
the scaffold repository itself, which has no `.fastbuild-project.json` and releases by
[docs/scaffold/VERSIONING.md](../../../../docs/scaffold/VERSIONING.md).

## Workflow

Run commands from `api/` with `go run ./cmd/fastbuild`, on a clean working tree and a new branch.

1. **Locate.** Read `scaffold_version` in `.fastbuild-project.json` (or MCP `project_info`). It must
   be a release tag such as `v0.26.0`; a commit hash means the project was copied from an untagged
   commit, and the builder must name the release it matches before anything else. Choose the target
   release with the builder; never skip backwards.
2. **Read the notes first.** Open `UPGRADING.md` at the target release and list every entry between
   the two versions, newest first, with its impact level. High entries that require an action
   before the merge (a directory move, a toolchain minimum) are done first, as their entry says.
3. **Preview.** `project:upgrade --to=<release> --dry-run --format=json`. Report the counts and the
   files under `conflicts` and `incoming` to the builder before changing anything. Offline, pass
   extracted releases with `--base-dir` and `--target-dir`.
4. **Upgrade.** `project:upgrade --to=<release>`. Per file that changed between the releases:
   untouched files take the new release, edited files merge three ways, files the project deleted
   stay deleted, and the marker records the new version. Nothing changes if it fails.
5. **Resolve.** Fix every `<<<<<<< local` conflict and fold every `*.fastbuild-new` file into its
   original, then delete it. Keep the project's intent and the release's fix; when both cannot
   hold, ask the builder. Never resolve `wire_gen.go` or generated contract types by hand.
6. **Regenerate.** `go mod tidy && make wire`, then `corepack pnpm install` and
   `corepack pnpm generate` in `packages/contracts/`, then `make sync` from the repository root.
7. **Apply the notes.** Work through the `UPGRADING.md` entries from step 2 in order: migrations,
   renamed configuration, removed APIs. Use the upgraded copy on disk; it now matches the release.
8. **Plugins.** `project:upgrade` does not touch `fastbuild.plugins.lock` or installed plugin files.
   For each plugin in `plugin:status`, run
   `plugin:update <name> --source=github:fastagi/fastbuild@<release>` when the release ships a
   newer version, resolve its conflicts the same way, and finish with `plugin:doctor`.
9. **Verify and hand over.** Run the checks below. Summarize the versions, the notes applied, the
   conflicts resolved and how, plugin versions, and anything left to the builder (environment
   variables in deployed environments, migrations to run, operators signing in again).

## Rules

- Do not edit `.fastbuild-project.json` or `fastbuild.plugins.lock` by hand; the commands own them.
- Do not copy files from a newer release around `project:upgrade`: the marker would no longer
  describe the files, and the next upgrade would merge against the wrong base.
- Upgrade one release line at a time when a High entry sits between the two versions.
- The four scaffold-only directories (`registry/`, `tools/scaffold/`, `.agents/skills/scaffold/`,
  `docs/scaffold/`) are never restored; do not recreate them.
- Guidance is upgraded with the code. After the upgrade, reread the `AGENTS.md` of each unit you
  touch and run `agent:sync`; rules from before the upgrade may be stale.

## Verification

| Step | Proof |
|---|---|
| Merge complete | `git grep -n '<<<<<<< local'` and `git ls-files -o '*.fastbuild-new'` print nothing |
| Version | `.fastbuild-project.json` records the target release |
| Generated code | `make sync-check` passes |
| Plugins | `plugin:doctor` reports no problems; `plugin:status` shows the intended versions |
| Whole project | `make check` from the repository root; an upgrade is a cross-cutting change |

## Related Skills

- `plugin-integration` for plugin install, update, and removal details.
- `contract-evolution` when an upgrade note changes HTTP behavior the project's clients rely on.
- `systematic-debugging` when a check fails after the merge and the cause is unclear.
