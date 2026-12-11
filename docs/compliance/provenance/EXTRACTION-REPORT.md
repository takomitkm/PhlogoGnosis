# Extraction Report

## Method

1. Phase A fixed the target/archive baselines and bundled the frozen archive history.
2. Phase B generated a manifest from `audit:03-FILE-PROVENANCE.csv`, preserving original commit
   SHAs, author/committer metadata, co-author evidence, audit class, retention decision, and notes.
3. Phase C copied only files marked `retain_exact` from the old snapshot into the new target, then
   added two minimal independent replacements for blocked packages.
4. Phase D drafted new documentation from the retained implementation. It is pending OPaimon review
   and is not attributed to OPaimon.
5. Phase E prepared a clean staged history using the verified local identity
   `takomitkm <takomitkm@outlook.com>`. No push is performed.

## Audit evidence

- Audit baseline: `117592809cb9b93e957d944096bd85603bde82b9`.
- Audit reports in the frozen old snapshot, hashed in `BASELINE.json`.
- Raw ledger: `file-provenance.csv` (293 rows) and `file-inventory.csv` (293 rows).
- Key audit result: FAIL for permissive relicensing of the old snapshot due to upstream-derived
  scoring/docs/OpenAPI spec and OPaimon rights questions.

## Retained material

- 105 files copied byte-for-byte from the audited snapshot:
  - 100 Go files
  - `go.mod`, `go.sum`
  - `.github/workflows/go-verify.yml`
  - two example JSON configs
- Two independent replacement files:
  - `scoring/result.go`
  - `observability/observability.go`
- New provenance/report documents under `docs/compliance/provenance/`.
- Newly drafted docs/README pending OPaimon review (also packaged as a patch outside the repo).

## Excluded material

See `EXCLUDED-MATERIAL.md`. The main exclusions are the audited EWMA port, OPaimon-derived
redaction/logging code and tests, all old docs, the logo asset, the original LICENSE, and E2E/netem
workflows.

## Unresolved issues

- OPaimon documentation review/approval is not yet available; the documentation contribution stage
  remains BLOCKED for attribution.
- Licensing remains pending; no license file or license claim is added.
- External MiaoSpeed/Sub-Store/Mihomo/sing-box/Xray artifacts are not part of this reconstruction.

## New repository structure

```text
README.md                    (pending OPaimon review as documentation contribution)
docs/
  architecture.md building.md configuration.md api.md development.md testing.md
  compliance/provenance/      (BASELINE, EXTRACTION, FILE-MANIFEST, AUTHorship mapping, EXCLUDED, VALIDATION)
adapters/ cmd/ config/ domain/ engine/ examples/ internal/
measurement/ observability/ scheduler/ scoring/ security/ selection/ storage/ testing/
.github/workflows/go-verify.yml
go.mod go.sum
```

## Limitations

- This is a source-level reconstruction, not a judicial or license determination.
- The frozen archive's full Git history was read as evidence but not imported.
- The new history is intentionally small and truthful; it does not claim to reconstruct every
  historical authoring step.
- The documentation patch is not attributed to OPaimon until reviewed and approved.
