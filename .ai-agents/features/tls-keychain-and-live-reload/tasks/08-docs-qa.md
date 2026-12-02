# Task 08 — Docs, swagger, CHANGELOG, QA runbook, canary hand-off

**Depends on: each phase · size: S per phase**

Read [00-implementation-guide.md](00-implementation-guide.md) first (decisions, verification commands, what you cannot test off-macOS).

- `docs/docs/devops/getting-started/configuration.md`: new keys, per-key reload tier table (generated from the registry), OS support table.
- Docs page must include copy-paste examples for **certbot/Let's Encrypt** (`fullchain.pem` + `privkey.pem` under `/etc/letsencrypt/live/<name>/`, service user must read the key; no `--deploy-hook` restart needed) and **Kubernetes/cert-manager secret mounts**.
- New page `docs/docs/devops/security/tls-certificates.md`: sources, Keychain import and ACL steps for Jamf, renewal behaviour, `tls inspect`, upgrade/drain procedure.
- `make generate-swagger` (+ `generate-postman`) for the new endpoints. `CHANGELOG.md` entry per phase.
- **CI (so the cgo code is verified without a local Mac):** add a `macos-latest` job to `.github/workflows/pull_request.yml` that runs `cd src && CGO_ENABLED=1 go vet ./security/... && CGO_ENABLED=1 go test -count=1 ./security/tlsprovider/...`. Darwin-tagged tests must create a throwaway keychain (`security create-keychain`, as the release workflow already does) and import a generated non-extractable identity, and must skip cleanly if the keychain APIs are unavailable. Keep the Ubuntu cross-build matrix as is (darwin = stub path).
- The macOS QA runbook is its own card: [09-qa-runbook.md](09-qa-runbook.md). Keep it in step with each phase and link it from the docs page.
- **Canary hand-off pack for the customer:** beta build, checklist, `prldevops tls inspect` instructions, what to send back. Draft reply per brief §4, marked for human review before it goes out.
