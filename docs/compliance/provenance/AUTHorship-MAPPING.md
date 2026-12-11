# Authorship Mapping

This document distinguishes historical contribution evidence from reconstruction authorship. It
does not make legal ownership conclusions based solely on Git metadata.

## Historical implementation

- The retained Go implementation files were authored in the archived project history primarily by
  `takomitkm <takomitkm@outlook.com>`.
- The manifest preserves original commit SHAs and author/committer metadata for every retained
  file (see `FILE-MANIFEST.csv` and the private internal manifest).
- No implementation file is automatically marked as jointly authored.

## Historical documentation

- `OPaimon <62583707+OPaimon@users.noreply.github.com>` authored commit
  `43857cfdcccb5eecc26a6b17cd029fb5d1e2f958` with `Co-authored-by: takomitkm
  <takomitkm@outlook.com>`.
- That commit contained documentation, redaction-code, test, asset, and project-document changes.
  Because some of it was audited as inherited/rights-uncertain, it was excluded rather than copied
  into this repository.
- No old document was copied wholesale into the new repository.

## Genuine joint contribution evidence

- The only `Co-authored-by:` trailer found in the relevant history is in `43857cf`.
- No retained implementation file carries that trailer.
- No reconstructed commit uses `Co-authored-by` unless a maintainer explicitly confirms it.

## New reconstructed stages

1. **Documentation stage — BLOCKED for OPaimon attribution.** The new README and `docs/*.md`
   files were drafted from the retained implementation and committed in the initial documentation
   commit under takomitkm's verified identity. They are **not attributed to OPaimon** because
   OPaimon has not reviewed or approved them. A separate patch bundle is kept outside the
   repository for OPaimon review (`patches/docs-pending-opaimon-review.tar.gz`).
2. **Implementation stage — ready as takomitkm.** Retained implementation files and two minimal
   independent replacements (`scoring/result.go`, `observability/observability.go`) are staged for
   a truthful takomitkm commit using the configured identity `takomitkm <takomitkm@outlook.com>`.
3. **Integration stage — takomitkm.** Provenance/report generation and any integration fixes use
   the same verified local identity.

## Unattributed or uncertain material

- Excluded upstream-derived docs/OpenAPI/scoring: provenance is uncertain for permissive release;
  they are not present in the target.
- Excluded OPaimon-derived redaction/logging/asset/doc material: ownership is known but permission
  to relicense/reuse is not documented; not present in the target.
- The logo asset from the old project is excluded.

## Commit identity checks

- Local Git config used for reconstruction: `takomitkm <takomitkm@outlook.com>`.
- OPaimon identity is **not** configured or used for commits.
- No signatures were forged and no historical timestamps were reused.
