# Reference code (proven on macOS, 2026-12-02)

Throwaway spike from task 01 / S1. **Not compiled here** (`.go.txt` on purpose). It is the verified starting point for task 04.

| File | What it proves |
|---|---|
| `keychain_cgo.go.txt` | cgo + Security.framework: list identities, select by CN + validity (latest NotBefore), `crypto.Signer` over `SecKeyRef` (ECDSA-X962, RSA-PSS, RSA-PKCS1v15 digest signing), `SecKeychainUnlock` (spike only, do NOT ship) |
| `main.go.txt` | HTTPS server with `GetCertificate` reading an `atomic.Pointer[tls.Certificate]`, periodic re-resolve (renewal), keep old cert on failure |
| `run-as-root.sh` | root + launchd system daemon test against a throwaway keychain file |
| `run-as-root-system.sh` | same against the real System keychain (`IDLE_TEST=1` adds the 330 s idle relock check) |

Results and the exact ACL recipe: `../experiments.md`. Do not copy the spike's `-pwfile` / unlock code into `src/`: the product never handles a keychain password.
Original working copy: `spike/keychain-https/` at the repo root (untracked, contains a built binary; safe to delete once task 04 lands).
