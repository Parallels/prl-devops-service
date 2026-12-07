# Task 02 — `CertificateProvider`, atomic cert holder, listener wiring (env + file)

**Depends on: nothing · blocks: 03, 04 · size: M**

Read [00-implementation-guide.md](00-implementation-guide.md) first (decisions, verification commands, what you cannot test off-macOS).

| File | Contents |
|---|---|
| `src/security/tlsprovider/provider.go` (new) | `CertificateProvider`, `CertInfo`, `Holder` (`atomic.Pointer[tls.Certificate]`, `GetCertificate`) |
| `src/security/tlsprovider/env.go`, `file.go` (new) | base64 (today's behaviour) and PEM-path providers |
| `src/security/tlsprovider/validate.go` (new) | key matches leaf, chain parses, validity window, not-older-than-current |
| `src/restapi/http_listener.go` | replace `Certificates: []tls.Certificate{cert}` (`:435`) with `GetCertificate`; keep the `Clone()` for http2 (`:445-460`) |
| `src/constants/main.go`, `src/config/network.go` | `TLS_CERTIFICATE_SOURCE`, `TLS_CERTIFICATE_FILE`, `TLS_PRIVATE_KEY_FILE`, `TLS_CERT_RELOAD_INTERVAL` |
| `*_test.go` | table tests; concurrent handshake while swapping (`-race`) |

**`file` provider specifics (Let's Encrypt/certbot, cert-manager, Kubernetes secret mounts; all OSes):**
- Both paths required together; `TLS_CERTIFICATE_FILE` should be the **full chain** (`fullchain.pem`: leaf first, intermediates after), key in `TLS_PRIVATE_KEY_FILE`. `tls.X509KeyPair` already loads the whole chain from one PEM.
- Follow symlinks: certbot's `live/<name>/fullchain.pem` and Kubernetes `..data` mounts are symlinks that are swapped on renewal. Use `os.Stat`/`os.ReadFile` (they follow links); never `Lstat`.
- Unencrypted PEM only. Passphrase-protected keys are **not supported**: reject with a clear message (D9 spirit: the service never holds a passphrase).
- Permission error on the key (certbot keys are `0600 root`) must say which file and which user the service runs as.
- Paths are resolved like other config paths; reject non-regular files and empty files.

Rules: default source stays `env` when `TLS_CERTIFICATE` is set, so existing installs are unchanged. Reject unknown source and `keychain` on non-darwin **at startup validation**. Never log key material. Follow `src/restapi/AGENTS.md` and `src/config/AGENTS.md`.

Acceptance: swap under 1000 concurrent handshakes with zero failures; bad new cert keeps the old; existing `http_listener_tls_test.go` still passes.
