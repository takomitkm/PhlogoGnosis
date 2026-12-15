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

1. **Documentation stage — confirmed/authorized for joint attribution.** The new README and
   `docs/*.md` files were drafted from the retained implementation. OPaimon explicitly authorized
   use of their identity in PR #1 and approved/merged the LGPL-3.0-only proposal. A follow-up
   documentation commit records OPaimon as author and takomitkm as co-author for the rewritten
   project documentation, matching the historical arrangement (OPaimon: documentation; takomitkm:
   implementation).
2. **Implementation stage — takomitkm.** Retained implementation files and two minimal
   independent replacements (`scoring/result.go`, `observability/observability.go`) are committed
   under the verified identity `takomitkm <takomitkm@outlook.com>`.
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
- OPaimon's explicit authorization was recorded in PR #1:
  - OPaimon review state: `APPROVED` at `2026-12-15T01:37:16Z`.
  - OPaimon comment at `2026-12-15T01:48:01Z` confirmed agreement to LGPL-3.0-only and authorized
    retained contributions to be distributed under LGPL-3.0-only.
  - The user confirmed that OPaimon explicitly authorized use of the OPaimon identity for the
    documentation attribution commit.
- The follow-up docs commit uses OPaimon as author and takomitkm as committer/co-author; no
  signature is forged and no historical timestamp is reused.
