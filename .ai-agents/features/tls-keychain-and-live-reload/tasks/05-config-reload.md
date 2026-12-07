# Task 05 — Config registry, atomic swap, Tier 1 reload

**Depends on: 01 (S2), 03 · blocks: 06 · size: M-L**

Read [00-implementation-guide.md](00-implementation-guide.md) first. Only 14 direct `c.config` uses exist, all in `config/main.go`: make the swap there (`sync.RWMutex` or `atomic.Pointer[ConfigFile]`), and make `Refresh()` goroutine-safe. Endpoint role: `SUPER_USER_ROLE`.

| File | Contents |
|---|---|
| `src/config/reload_registry.go` (new) | `key -> {Tier, Subscriber}` table; **test fails if any `constants` key is unclassified** |
| `src/config/main.go` | parse into a new `ConfigFile`, validate, diff, atomic pointer swap behind `Get()`; abort whole reload on any error |
| subscribers | one per cached value found in S2 (move startup-cached values to accessors or subscribers) |
| triggers | poll of `prldevops_config.yaml` (stat + SHA-256 every `CONFIG_RELOAD_INTERVAL`, default 5 s, rename-safe; no fsnotify), SIGHUP, `POST /v1/config/tools/reload` returning `{applied, softRestarted, needsProcessRestart}` |
| `src/controllers/config.go` | extend endpoint from 03 |

Two-step apply: `Prepare` (can veto, no side effect) then `Commit`. No half-applied state. Secrets in the diff are redacted in logs and in the response (org rule: never repeat secrets). Acceptance: invalid YAML and invalid values keep the old config; diff test per tier; `make test-race`.
