# BASELINE — PhlogoGnosis reconstruction

Recorded: 2026-12-11 (Asia/Shanghai)

## Target repository (new)

- URL: <https://github.com/takomitkm/PhlogoGnosis>
- Created: `2026-12-11T11:32:51Z`
- Default branch: `main`
- State at inspection: **empty Git repository**
  - no commits
  - no tags
  - no branch tips
  - working tree clean/unborn
  - no existing new-project work to preserve
- Remote: `https://github.com/takomitkm/PhlogoGnosis.git`
- License metadata: none
- Visibility: public

The clone at `target/` was made locally. No remote changes were performed.

## Original archive (frozen)

- URL: <https://github.com/takomitkm/PhlogoGnosis-archive>
- Former URL: <https://github.com/takomitkm/PhlogoGnosis> (now redirected/renamed)
- Created: `2026-11-09T00:39:13Z`
- Archived: yes
- Fork parent: `openpaily/paily-core`
- Default branch: `main`
- HEAD: `b6d955a7996ce09e80ad7994a093b0ec9ca41de0`
- HEAD author: `tkm <takomitkm@outlook.com>`
- HEAD committer: `GitHub <noreply@github.com>`
- HEAD parent: `117592809cb9b93e957d944096bd85603bde82b9`

Refs observed:

| Ref | SHA |
|---|---|
| `refs/heads/main` | `b6d955a7996ce09e80ad7994a093b0ec9ca41de0` |
| `refs/heads/archive` | `24dcf507caceb79bea0ce548a8afde778a73aa68` |
| `refs/heads/rust-core` | `97a7bcd87f267118c19d88c228d74189a0f7c140` |

Tags: none.

The frozen archive was cloned with `git clone --bare` into `archive-bare/` for local evidence and
bundled to `archive-full.bundle` (SHA-256
`2eb0dea52ba9f41fbaac2802b60069da9d3c3873713b57466da4e243701ec7da`). No remote changes were
performed.

## Relationship

The target is a **new**, non-fork public repository. The archive is the frozen historical fork of
`openpaily/paily-core`. The previous audit was performed against the archive's pre-rename baseline
`117592809cb9b93e957d944096bd85603bde82b9`; the archive HEAD is a later commit adding the frozen
archive notice/renaming and has that baseline as its parent.

## Audit references

Audit reports used as authority: `S:\apps\llm\agentwork\PhlogoGnosis\docs\compliance\provenance\`
(with hashes recorded in `BASELINE.json`). Raw evidence:
`S:\apps\llm\agentwork\.tmp\phlogognosis-provenance-audit-117592809\raw\`.

Key audit result: **FAIL**. Blocking issues in the old snapshot were:

- `scoring/engine.go` — declared port of upstream AGPL scoring code;
- six archived legacy docs and the near-verbatim `openapi/spec.yaml` — upstream-derived;
- OPaimon-derived redaction/logging code, tests, logo, and documentation contributions;
- published history/branches containing upstream source and ports.

## Reconstruction constraints

- Do not modify the frozen archive.
- Do not import its Git history into the target.
- Do not copy the original `LICENSE`.
- No license is added in this stage; licensing is **PENDING**.
- Documentation must be rewritten and must not be attributed to OPaimon until reviewed/approved.
- Implementation commits must use truthful takomitkm identity from Git configuration.
- No push without explicit authorization.

## Machine-readable record

See `BASELINE.json` in this directory.