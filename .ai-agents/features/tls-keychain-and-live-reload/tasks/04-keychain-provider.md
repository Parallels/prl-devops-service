# Task 04 — macOS Keychain provider (beta)

**Depends on: 02 · blocks: 04a, 08 · size: L** (S1 is done: see `../experiments.md`, reference code in `../reference/`)

Read [00-implementation-guide.md](00-implementation-guide.md) first (D6 cgo, D9 no password, error table §9, what you can't test here §2).

| File | Contents |
|---|---|
| `src/security/tlsprovider/keychain_select.go` (new, **no build tag, testable on Linux**) | pure Go: `type identityCandidate{DER []byte; Signer crypto.Signer}`, `selectIdentity(candidates, filter, now)` (CN/label, SHA-1, issuer filter; drop expired and not-yet-valid; latest `NotBefore` wins) |
| `src/security/tlsprovider/keychain_signer.go` (new, **no build tag**) | pure Go: `timeoutSigner` wrapping any `crypto.Signer` with a hard timeout and fail-fast error; `mapKeychainError(osStatus)` per guide §9 |
| `src/security/tlsprovider/keychain_darwin_cgo.go` (new, `//go:build darwin && cgo`) | thin cgo layer ported from `../reference/keychain_cgo.go.txt`: list identities (`kSecMatchLimitAll`, never `kSecAttrLabel`: it returned the wrong cert), `SecKeyRef` signer (ECDSA-X962, RSA-PSS, RSA-PKCS1v15 digest signing). **Drop the spike's unlock/`-pwfile` code** (D9). Keep deprecation warnings contained (`SecKeychainOpen`, `kSecUseAuthenticationUI`) |
| `src/security/tlsprovider/keychain_stub.go` (new, `//go:build !(darwin && cgo)`) | returns `ErrUnsupportedPlatform` / `ErrBuiltWithoutKeychain`; startup validation shows a clear message (not a silent fallback) |
| `src/cmd/` | `prldevops tls inspect`: selected identity, test-sign result, ACL status, `notAfter`; works non-interactively |
| `src/constants/main.go`, `src/config/network.go` | `TLS_KEYCHAIN`, `TLS_KEYCHAIN_IDENTITY_LABEL`, `TLS_KEYCHAIN_IDENTITY_SHA1`, `TLS_KEYCHAIN_ISSUER_CN` |
| build | O2 (D6): set `CGO_ENABLED=1` for the darwin job in `.github/workflows/release.yml`, `release_beta.yml`, `release_canary.yml` (the macOS-runner jobs; find with `rg -n CGO_ENABLED .github Makefile`); add the macOS compile+test job in card 08. Never leave a darwin release on `CGO_ENABLED=0` |

Rules: no prompt ever. S1 showed `kSecUseAuthenticationUIFail` does NOT stop the dialog at sign time, so wrap `Sign()` with a hard timeout (and an `LAContext` with `interactionNotAllowed` via `kSecUseAuthenticationContext`), fail fast with an admin-readable error; a failed sign is an error, never a hang. Never log the key reference beyond the SHA-1 of the leaf. Tests: selection rule with fake identities (pure Go); real Keychain tests are `darwin`-tagged and skipped in CI without a keychain. Ship flagged **beta** until the customer canary (plan §8) confirms.
