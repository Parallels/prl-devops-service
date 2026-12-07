---
layout: page
title: Catalog
subtitle: Serving catalog machines over HTTP
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

# Serving catalog machines over HTTP

Every other storage provider in the catalog is somebody else's service: an S3 bucket, an
Azure account, an Artifactory, a MinIO cluster. That is the right arrangement for a
production fleet, and it is the wrong arrangement for testing one — it means the only way
to exercise a pull over a network is against infrastructure that has to exist, be
reachable and stay unchanged while the test runs.

This feature lets a node serve its own catalog directory to hosts over the same HTTP API
everything else uses. A host cannot tell the difference, which is the point: the code path
a host takes against a remote node is the code path it takes here, so a change to that
path can be tested before it reaches anybody's fleet.

Nothing is served until you turn it on. With the switch off, the routes are not
registered at all — a request to them is answered with the same `404` as any URL this
service does not have, rather than a `403` that announces the feature exists.

## Enabling it

Three settings control it, available both as environment variables and in the settings
catalog (see [Settings]({{ site.url }}{{ site.baseurl }}/docs/devops/settings/overview/)).
All three are read when the routes are registered, at boot, so a change needs a restart —
writing the setting stores it and tells you it needs a restart; it does not open the port.

| Setting | Default | Meaning |
|---------|---------|---------|
| `CATALOG_LOCAL_HTTP_ENABLED` | `false` | Register the endpoints at all. |
| `CATALOG_LOCAL_PATH` | empty | The one directory packs live in, and the only one the endpoints serve. |
| `CATALOG_LOCAL_MAX_UPLOAD_MB` | `51200` | Largest pack one upload may carry. `0` refuses uploads and keeps downloads working. |

Both the switch and a usable directory are required. An empty path, a relative path, or
`/` leaves the endpoints unregistered and logs why at boot — a node that serves the
filesystem root is not a node serving a catalog directory.

```bash
export CATALOG_LOCAL_HTTP_ENABLED=true
export CATALOG_LOCAL_PATH=/srv/catalog/machines
export CATALOG_LOCAL_MAX_UPLOAD_MB=51200
```

## Where the bytes live

One directory, chosen by the operator, is the whole universe these endpoints can see.
Inside it each machine lives in a folder named after its catalog id, holding the pack and
a `.meta` sidecar:

```text
/srv/catalog/machines/
└── ubuntu-2204/
    ├── ubuntu-2204-amd64-22.04.1.pdpack
    └── ubuntu-2204-amd64-22.04.1.meta
```

The file names follow the catalog's naming rule — the catalog id, the architecture and
the version, normalised — and the endpoints accept them as they are stored. The path a
manifest row carries is not consulted when deciding what to serve; the row's identity
(catalog id, version, architecture) is what addresses an artifact, and the node decides
where its bytes live. That is deliberate: the path column is operator-editable text, and
a transport that obeyed it would hand whatever sits at the end of `../../` to every host
that asked.

## The endpoints

Two artifacts per machine version, each with a read and a write route:

| Method | Path | Requires |
|--------|------|----------|
| `GET`, `HEAD` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/pack` | `PULL_CATALOG_MANIFEST_CLAIM` |
| `GET`, `HEAD` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/metadata` | `PULL_CATALOG_MANIFEST_CLAIM` |
| `PUT` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/pack` | `PUSH_CATALOG_MANIFEST_CLAIM` |
| `PUT` | `/api/v1/catalog/local/{catalog_id}/{version}/{architecture}/metadata` | `PUSH_CATALOG_MANIFEST_CLAIM` |

A download answers with `Content-Length`, `Content-Type`, and the checksum and size the
catalog publishes for that artifact in the `X-Package-Checksum` and `X-Package-Size`
headers. Range requests are honoured, so an interrupted download can resume. `HEAD`
answers the headers without the body, which is how a host decides whether to start a
pull at all.

The checksum is the one the catalog published when the machine was pushed — it comes from
the sidecar, not from a hash computed at request time. If the stored bytes no longer
match that promise, the host that pulls them finds out and throws them away rather than
booting a machine that is almost right.

There is no delete route. A machine is removed by removing its catalog manifest, which is
the act that carries the record of who removed what. A transport that deletes bytes
behind the catalog's back is how you end up with a manifest that promises a machine
nobody can download.

## Authenticating

These are ordinary API routes, so an `X-Api-Key` is required like anywhere else, and the
key must be bound to an account that holds the claim named above. Three outcomes are
worth distinguishing, because they mean different things to whoever is debugging:

* **No key, or a key that does not exist** — `401`. The request never got as far as an
  account.
* **A key that exists but belongs to nobody** — `403`, with a message saying the request
  is not bound to an account. Serving VM images to a credential that identifies no
  account is not something this endpoint does, whatever claims the key carries.
* **A key bound to an account without the claim** — `401`, with the missing claim named.
  Reads and writes are gated separately, so a build host can be given the right to push
  without the right to pull, or the reverse.

A request for a machine that does not exist, and a request for a machine that exists
outside this node's root, are answered identically: the same `404` and the same bytes.
Nothing here is a clue about what the node has.

A machine whose manifest version has been tainted cannot be downloaded (`400`); a
revoked one cannot be downloaded (`403`) and cannot be overwritten (`403`). The refusal
is on the read path as well as the write path, because a tainted machine that can still
be pulled is not a machine that has been taken out of service.

## Connecting a host to it

A host picks the transport by which half of the connection string it fills in. To read
machines from a directory on the machine itself:

```bash
provider=local-storage;catalog_path=/srv/catalog/machines
```

To read the same machines from another node over HTTP:

```bash
provider=local-storage;host=<key-name>:<secret>@<node-host>:<port>
```

or, equivalently, with the credential kept out of the host part:

```bash
provider=local-storage;host=<node-host>:<port>;api_key=<key-name>:<secret>
```

The credential is sent as `X-Api-Key`, base64 of `key-name:secret`, and appears nowhere
else: not in a URL, not in a log line, not in an error message. An error that names the
node names the node and the status, never the credential that failed.

It has to be an **API key of that node**, and specifically the value the API hands back as
`encoded` when the key is created — `AUTHENTICATE API_KEY` in a PDFile, `api_key=` in a
connection string. A username and a password are not one of these: these endpoints answer
to keys, and the node says so in the `401` instead of leaving the operator to guess why a
perfectly good password did not work.

Both are written as `provider=local-storage` — that is what the operator types and what
the node calls its directory — and the catalog service keeps them as two providers told
apart by which half of the connection is filled in: a connection that names a directory
is never answered over the network, and a connection that names a host never reads the
local disk. A connection that names **both** is the directory's, and that case is not
hypothetical: a PDFile carries the catalog endpoint as its host whatever it meant, so a
host is no evidence that anyone asked for a node, while `catalog_path=` is.

## Uploading

A push to these endpoints sends the pack and the sidecar as two `PUT`s, and the pack
carries its checksum in `X-Package-Checksum` so the node can say it received what it was
sent. A request that arrives without a length — a chunked body — is refused with `411`
rather than buffered, and one over the configured cap is refused with `413`. An upload
is written beside the real file and moved into place only after it is complete, so a
pack that is on disk is a pack that arrived whole.

Because the checksum a download is verified against lives in the sidecar, a pack pushed
without its sidecar would be served under the old promise. Push the pair together, the
way the catalog's own push flow does.

A machine's row must exist before its bytes are uploaded: an upload for a machine the
catalog has never registered is refused with `409`. The HTTP transport declares this
requirement to the push flow, which registers the manifest first and then sends bytes.
The row is registered with the file names its identity derives — the same names the
endpoints address the artifacts by — because that is what lets the node check an arriving
file against what it promised instead of storing whatever it was handed. If the bytes fail
to arrive after that, the row is left in place and a warning is recorded — an orphan row
that answers `404` is recoverable and visible; a half-written one silently replaced is not.

`developer/pdfile/push-to-local.pdfile` is this flow as a working file: an empty VM from
`~/Parallels`, pushed to the catalog node of the
[local testing stack]({{ site.url }}{{ site.baseurl }}/docs/devops/getting-started/local-testing-stack/),
with the key to mint and the checks to run written beside the directives it needs. It
lives under `developer/`, next to the config of the stack it pushes to, so that whoever
sets the stack up finds the machine that tests it in the same folder.

One trap in it is worth repeating here: address the node as `localhost` or by name, not as
`127.0.0.1`. A connection whose host is the literal `127.0.0.1` is taken to be a machine
that is its own catalog, and the manifest is then registered in the pushing client's local
database instead of on the node — the bytes land in the catalog directory and no catalog
knows about them, which is the invisible weight this whole ordering exists to avoid.

## What it is not

It is not a general file server. It serves the two artifacts of a machine version that
the catalog lists, from one directory, to accounts the operator has authorised. Folders
are not a concept here (`FolderExists` and `DeleteFolder` are errors, not omissions),
there is no delete, and the transport does not stream chunked transfer the way a
dedicated object store does — a host pulls the whole artifact and verifies it.

For production fleets an object store remains the right answer: it has the durability,
the multipart uploads and the bandwidth management this does not try to have. What this
is for is everything around that — a lab, a CI run, a single-node deployment, and most
of all the tests that would otherwise need somebody's cloud account to run.
