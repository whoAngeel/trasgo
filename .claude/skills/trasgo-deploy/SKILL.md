---
name: trasgo-deploy
description: Guide the release and deployment of a new trasgo version (tag, GitHub Release, GHCR image, coordinator on apps01, worker on the desktop). Use when the user asks to deploy, release, update, publish a version, bump the version, or roll back trasgo.
---

# Deploy a trasgo version

Deployment is manual on purpose: no workflow reaches apps01 or the tailnet.
You guide, the user decides and runs every step on their machines. Details live
in `docs/releases.md` and `docs/deployment.md`; do not duplicate them, point to
them.

## Rules

- Never run `ssh`, `scp` or any command on apps01 or the desktop. Give the
  commands, the user runs them and pastes the output. One step at a time, wait
  for the output before the next.
- Never read, print or ask for `.env`, tokens or passwords. The REST token goes
  in with `read -rs` (the user's shell is zsh: `read -rs "T?Token: "`).
- Nothing irreversible without the user's explicit go: pushing a tag publishes
  an image and a Release that are never rewritten (a fix is a new version).
- Coordinator and worker always run the same version. Coordinator first.
- Do not create or push the tag yourself unless the user asks; walk them through it.
- Commits: conventional, no Co-Authored-By or AI attribution.

## Steps

1. **Choose the version.** SemVer `vX.Y.Z`. While `0.x`, a breaking change bumps
   MINOR, a compatible change or fix bumps PATCH. Tags `v2+` are ignored by Go
   unless the module path gets `/v2`. The user decides the number.
2. **Pre-flight (read only, you can run these).**
   - `main` CI green: `GH_TOKEN=$(gh auth token --user whoAngeel) gh run list -R whoAngeel/trasgo --branch main --limit 3`
   - The version is not already tagged: `git ls-remote --tags origin`
   - Migrations pending? (`internal/storage/sqlite` migrations changed since the last tag) If yes, plan `--backup-data`.
3. **Tag** (the user runs it): `git fetch origin && git tag -a vX.Y.Z origin/main -m "vX.Y.Z" && git push origin vX.Y.Z`.
4. **Watch the Release run.** Poll `gh run view` until `Build and publish` succeeds,
   then check `gh release view vX.Y.Z --json assets`: `trasgo-coordinator`,
   `trasgo-worker`, `BUILDINFO`, `SHA256SUMS`, `trasgo-coordinator-image.tar.gz`.
   First release only: the GHCR package must be made public (check anonymously
   with the token endpoint of ghcr.io, no credentials).
5. **Coordinator on apps01.** Scripts exist from the version that includes them
   (v0.1.1 on). Have the user fetch `deploy/update-coordinator.sh` from the tag,
   read it, run `--dry-run`, then run it (add `--backup-data` when migrations
   changed). Before v0.1.1 use the manual procedure in `docs/deployment.md`.
6. **Worker on the desktop.** `deploy/update-worker.sh vX.Y.Z --dry-run`, then
   without it. It aborts if the worker is busy: the user waits or pauses it
   (the script never pauses). The token comes from `TRASGO_API_TOKEN`.
7. **Verify end to end.** Both log `v0.1.x`, worker registered and `idle`, `/health`
   200, `/api/v1/jobs` 401 without a token, and one OCR job completes on
   `desktop-01` (script in the deployment doc). Ask for the pasted output; do
   not claim success without it.
8. **Record it.** In the private homelab repo (`~/code/personal/homelab`, English):
   `services/trasgo.md` (version, verified date) and a `CHANGELOG.md` entry. Push
   to its `main` only when the user says so.
9. **Report.** A short Spanish report the user can paste to the architect: what
   shipped, what was verified, what is pending.

## Rollback

Run the same update script with the previous version. If the new version applied
migrations, restore the `data-backup-*` copy first. The worker keeps old
releases under `/opt/trasgo/releases/`; its script prints the exact `ln`/`mv`
commands when it fails.

## Known pitfalls

- A 401 right after setting `$AUTH` usually means an empty token (`read -p` does
  not work in zsh).
- `df`/`du` are aliased to duf/dust on the desktop: use `command df`.
- btrfs can report ENOSPC with free space when nothing is unallocated:
  `sudo btrfs balance start -dusage=10 /`.
