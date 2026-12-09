---
layout: page
title: Getting Started
subtitle: Kubernetes
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

If you want to run only the DevOps service [Catalog]({{ site.url }}{{ site.baseurl }}/docs/catalog/overview/), [Orchestrator]({{ site.url }}{{ site.baseurl }}/docs/orchestrator/overview/) or the [Reverse Proxy]({{ site.url }}{{ site.baseurl }}/docs/reverse-poxy/overview/) in a kubernetes cluster we provide a helm chart. This allows you to quickly spin up the service in a cluster by just passing the configuration options as values.

## Prerequisites

- [Helm](https://helm.sh/)
- [Kubernetes](https://kubernetes.io/)
- [kubectl](https://kubernetes.io/docs/tasks/tools/install-kubectl/)

## Running the DevOps Service

### Add the Helm Repository

To add the helm repository run the following command:

```powershell
helm repo add prl-devops https://parallels.github.io/prl-devops-service/charts
```

once the repository is added you can install the chart

### Install the Chart

To install the chart run the following command:

```powershell
helm install prl-devops prl-devops/prl-devops-service
```

you can also pass a chart configuration file to the install command:

```powershell
helm install prl-devops prl-devops/prl-devops-service -f values.yaml
```

## Configuration values.yaml

Below is an example of a configuration file.

```yaml
replicaCount: 1

image:
  repository: ghcr.io/parallels/prl-devops-service
  pullPolicy: IfNotPresent
  tag: "latest"

imagePullSecrets: []
nameOverride: ""
fullnameOverride: ""

serviceAccount:
  create: true
  automount: true
  name: ""

podAnnotations: {}
podLabels: {}

podSecurityContext: {}
  # fsGroup: 2000

securityContext: {}
  # capabilities:
  #   drop:
  #   - ALL
  # readOnlyRootFilesystem: true
  # runAsNonRoot: true
  # runAsUser: 1000

storage:
  node_name: ''
  databasePath: '/go/bin/db'

security:
  jwt:
    rsa_private_key: ""
    hmac_secret: ""
    duration: "15m"
    signing_method: "HS256"
  password:
    min_password_length: 12
    max_password_length: 40
    require_uppercase: true
    require_lowercase: true
    require_numbers: true
    require_special_characters: true
    salt_password: true
  brute_force:
    max_login_attempts: 5
    lockout_duration: 10s
    increment_lockout_duration: true
  encryption_private_key: ""
  root_password: ""

service:
  type: ClusterIP
  port: 80
  targetPort: 80

logLevel: info

config:
  mode: "api"
  disableCatalogCaching: false

ingress:
  istio: false
  prefix: parallels
  enabled: true
  annotations: {}
  gateway: ""
  host: ""
  apiPort: 80
  apiPrefix: /api
  tls:
    enabled: false
    port: 443
    certificate:
    privateKey:
    

resources: {}
  # We usually recommend not to specify default resources and to leave this as a conscious
  # choice for the user. This also increases chances charts run on environments with little
  # resources, such as Minikube. If you do want to specify resources, uncomment the following
  # lines, adjust them as necessary, and remove the curly braces after 'resources:'.
  # limits:
  #   cpu: 100m
  #   memory: 128Mi
  # requests:
  #   cpu: 100m
  #   memory: 128Mi

autoscaling:
  enabled: false
  minReplicas: 1
  maxReplicas: 100
  targetCPUUtilizationPercentage: 80

nodeSelector: {}

tolerations: []

affinity: {}

# SQL database backend (#417/#420); empty values defer to the service
# defaults, so stock installs are unchanged.
database:
  type: ""          # "" (service default: sqlite) | postgres
  path: ""          # sqlite file path; "" = service default
  autoMigrate: ""   # "" (default true) | "true" | "false"
  dsn: ""           # postgres DSN — stored in the chart Secret
  dsnSecret:
    name: ""        # existing Secret name (takes precedence over dsn)
    key: ""         # key holding the DSN inside that Secret
```

### Storage with SQLite

With SQLite (the default) the database file lives on the chart's PersistentVolumeClaim, mounted at
`storage.databasePath`. Two settings protect it:

- **The claim is kept on uninstall.** It is annotated `helm.sh/resource-policy: keep`, so `helm uninstall`
  leaves it, and the volume behind it, in place. Installing again under the same release name and
  namespace reuses it. Delete the claim yourself when you really want the data gone.
- **Pods are replaced, not rolled.** The Deployment uses the `Recreate` strategy, so the old pod stops
  before the new one starts. A rolling update would run both against the same SQLite file, and the new
  pod's schema migration could fail on the lock. Expect a short outage during each upgrade.

Keep `database.path` empty, or inside `storage.databasePath`: a database file anywhere else is on the
container's own filesystem and is lost whenever the pod is replaced.

### Storage with PostgreSQL

With `database.type: postgres` the chart no longer creates the local PersistentVolumeClaim and the
pod no longer mounts it, because the data lives in PostgreSQL. `storage.databasePath` keeps its
meaning for SQLite and legacy installs.

Switching an existing release from SQLite to PostgreSQL does **not** delete its PVC: when the claim
already exists in the cluster the chart keeps rendering it, still annotated `helm.sh/resource-policy: keep`,
so Helm leaves it in place on upgrade and on uninstall. Delete it yourself once you no longer need
the old SQLite data. The existing-claim check uses Helm's `lookup`, so it only takes effect against a
live cluster (`helm upgrade`, or `helm template --dry-run=server`); a plain offline `helm template`
renders no claim.

Set `security.encryption_private_key` (or supply it through `envFrom`) on every release. Credentials the
service stores, such as host authentication and catalog manager credentials, are encrypted with it and are
refused without it, on both SQLite and PostgreSQL.
