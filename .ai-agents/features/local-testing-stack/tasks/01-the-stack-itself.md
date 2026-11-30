# 01 — The stack itself

**Depends on:** catalog local-HTTP endpoints (shipped in `catalog-local-http`). **Blocks:** 02.

## Steps

1. `developer/docker-compose.dev.yml` — three services. Postgres gets the only `environment:`
   block; `catalog` and `orchestrator` each get `command: ['api', '--config=/etc/devops/<node>.yaml']`,
   `env_file: ./config/keys/dev.keys`, `depends_on: postgres: condition: service_healthy`, and a
   `curl` healthcheck on `/api/health/probe`. `restart: unless-stopped` on Postgres only, so an
   application node that crashes stays visible instead of looping.
2. `developer/Dockerfile.dev` — alpine plus the release image's package list
   (`curl coreutils bash musl-utils ca-certificates`), `ARG BINARY`, `COPY out/binaries/${BINARY}`,
   `ENTRYPOINT` the binary. Keeping `curl` is not decoration: the healthcheck calls it.
3. `developer/config/{catalog,orchestrator,host}.yaml` — one file per node, every key in exactly
   one of them.
4. `developer/config/postgres-initdb/01-databases.sql` — `CREATE DATABASE` for both nodes.
5. `developer/data/**` — the tree plus `developer/data/.gitignore`, which ignores everything
   but itself. The two mount directories are created by `make dev-local-dirs` rather than
   committed with keep files: a placeholder inside the Postgres mount is `PGDATA` content,
   and the image refuses to initialise a cluster in a non-empty one.
6. Root `.gitignore` — `developer/config/keys/` and
   `!developer/config/postgres-initdb/*.sql`.
7. `Makefile` — `dev-local-keys`, `-build`, `-up`, `-down`, `-ps`, `-logs`, `-verify`, `-reset`;
   `dev-host-build`, `-run`, `-register`; `dev-services-up/down` kept as aliases so nothing that
   referenced them breaks.
8. Docs page, menu entry, CHANGELOG entry.

## Verified

- `go test -count=1 ./...` green, no failures (the change touches no Go source).
- Cross-compile step of `dev-local-build` produces `out/binaries/prl-devops-service-linux-amd64`.
- All four YAML files parse with `gopkg.in/yaml.v3`, the parser the service itself uses.
- Every new target dry-runs under `make -n`, recipe tabs intact, `GOARCH` derived from `uname -m`.
- gitignore rules checked with `git check-ignore`: initdb SQL tracked;
  `developer/data/postgres/PG_VERSION` and `config/keys/dev.keys` ignored; nothing but
  `.gitignore` tracked under `developer/data`.

## Not verified here

Docker is absent from this sandbox, so `docker compose up` has never run against these files. The
first `make dev-local-up` on a machine with Docker Desktop is the real acceptance step; expect it
to be the moment a wrong path or an unreachable DSN shows up.
