# Auto Ontology Operator — Plan

**Status:** draft for review · 2026-12-09

A Kubernetes operator for [NVIDIA auto-ontology](https://github.com/NVIDIA/auto-ontology)
(via our fork [reachlin/auto-ontology](https://github.com/reachlin/auto-ontology)).
No operator exists upstream — official deployment is a Helm chart only, which covers
day-1 install but nothing after.

## Two goals, one project

1. **Product**: a k8s-native managed mode for the fork — declarative connections,
   compilation runs, and eventually the full stack — the day-2 layer Helm can't provide.
2. **Evidence**: Go + controller/operator authorship for the Apple ASE-Compute interview
   gap ("expert Go with controllers or operators that other teams depend on"). A real
   system, not a toy CRD.

## CRD scope, phased

| Phase | CRD | What it reconciles |
|---|---|---|
| 1 | `OntologyConnection` | A source database: creates/updates the connection via the backend REST API, triggers ingest, surfaces conditions + ingested table/column counts |
| 1 | `SemanticCompilation` | A compile run: triggers, tracks Running/Succeeded/Failed, lastFailure message, suspend/retry |
| 2 | `AutoOntology` | The full stack deployment (app + Postgres + model endpoints), upgrades, drift repair |
| 2 | `OntologyImport` | Ossie YAML import from a ConfigMap — ties into the Ossie interchange plan |

Phase 1 example:

```yaml
apiVersion: ontology.the42.dev/v1alpha1
kind: OntologyConnection
metadata:
  name: wideworldimporters
spec:
  dsn:
    secretRef: {name: wwi-dsn}          # never inline secrets
  dialect: postgresql
  tableFilter: ["sales.*", "warehouse.*"]
status:
  conditions:
    - type: Ready            status: "True"   # connection created + ingest ok
    - type: Ingested         status: "True"   # last ingest succeeded
  ingestedTables: 51
  ingestedColumns: 589
  lastIngestAt: "2026-12-09T12:26:37Z"
```

## Architecture decisions

- **Go + kubebuilder** (controller-runtime). Group `ontology.the42.dev`, one repo, two
  API groups (`connections`, `compilation`), status subresource + conditions on all CRs,
  finalizers (CR deletion → DELETE connection), events, leader election, controller-runtime
  Prometheus metrics.
- **Integration: REST API-first.** Controllers talk to the backend's HTTP API
  (`POST /api/connections`, `POST /api/semantic-compilation/trigger`, status GETs) rather
  than writing rows directly — respects their validation/RBAC and survives schema changes.
  Auth: API token from a Secret. Direct Postgres writes as a documented fallback only.
- **Reconcile pattern per CR**: observe (GET) → diff against spec → act (POST/PUT/DELETE)
  → update status conditions. Standard rate-limited retries with exponential backoff.
- **Versioning**: operator version tracks the fork's release versions independently
  (images pin the app version they target).

## Cheap Kubernetes for dev & e2e

| Option | Verdict |
|---|---|
| **kind** (Kubernetes-in-Docker) | ✅ **Recommended.** Free, 10s startup, standard for operator dev. Works with the Docker Desktop + registry mirrors we already configured. In-cluster images via `kind load docker-image` — our locally built app images load offline, no registry needed (important on this network) |
| k3d | ✅ Fine alternative (k3s in Docker), traefik built-in |
| minikube | ❌ Heavier VM; unnecessary |
| `make run` against the compose stack | ✅ **The fastest inner loop**: run the operator as a local Go process pointing at `localhost:3001` (the stack already running in Docker) — no cluster needed for controller logic; kind is for real e2e |

E2E plan: kind cluster → deploy the fork via its Helm chart with our locally built
images (`kind load docker-image` avoids both Docker Hub *and* NGC) → operator reconciles
`OntologyConnection` → assert conditions + rows in the backend.

## Confirmed decisions

- **Repo**: public (`auto-ontology-operator`), standalone Go module — not in the fork
- **Integration**: API-first (controllers talk to the backend REST API; Secret-held API token)
- **Domain**: `ontology.the42.dev`
- **Namespaces**: the operator runs in its own namespace
  (`auto-ontology-operator-system`, kubebuilder default); each stack instance gets
  its own namespace (`auto-ontology`, or per-instance). Rationale: RBAC blast
  radius, one-operator-many-instances (multi-tenant story), upgrade
  independence, and the convention of cloudnative-pg/cert-manager/external-dns.
  Consequences: (a) per-instance backend addressing — the `AutoOntology` CR
  carries `spec.backendService`, and `OntologyConnection`/`SemanticCompilation`
  CRs link to their instance via owner refs/labels (the single `BACKEND_URL`
  env stays for the one-stack MVP); (b) the operator's ClusterRole grants only
  `get/list/watch` on Secrets across namespaces.
- **References cloned** under `~/dev/private/tmp/` for conventions:
  [cloudnative-pg](https://github.com/cloudnative-pg/cloudnative-pg),
  [external-dns](https://github.com/kubernetes-sigs/external-dns),
  [cert-manager](https://github.com/cert-manager/cert-manager),
  [mongodb-kubernetes-operator](https://github.com/mongodb/mongodb-kubernetes-operator)

## Phase 2 — detailed design (2026-12-10)### `AutoOntology` CR (full-stack deployment)

Declares the whole stack: `spec.version` pins the fork release (chart + image
defaults), `spec.image` overrides per environment (defaults to our fork images
on ghcr), `spec.postgres` storage, `spec.modelEndpoints` per-role triplets with
SecretRefs, `spec.ingress`, and a `spec.values` passthrough escape hatch into
the chart. Status: conditions Deployed/Healthy/Upgrading + chartVersion.

Reconcile: Helm SDK as a library (`helm.sh/helm/v3` action+loader); desired =
{chartVersion, values} → Install/Upgrade → watch owned Deployments' Available
condition → status. Helm release Secrets give history/rollback for free
(`spec.version` revert = converge back). CR delete → helm Uninstall (keep-data
option for Postgres PVCs). RBAC: cluster-scoped rights to create Deployments/
Services/StatefulSets/Ingresses in target namespaces.

**Open decision 1 — chart sourcing**: embed the fork's chart in the operator
binary (`go:embed`, deterministic, offline/China-proof) first; `spec.chartRef`
(OCI) later. **Open decision 2 — credentials**: reference-only Secrets first;
operator-generated passwords later. **Open decision 3 — registry**: ghcr
first, `spec.image` overrides as the escape hatch (Aliyun ACR for China
customers later).

### `OntologyImport` CR (Ossie YAML import) — draft spec

Purpose: make ontology content declarative and portable — definitions live in
git as Ossie YAML, are delivered as ConfigMaps, and the operator reconciles
them into a running instance. Three use cases: **GitOps for ontologies**
(PR-reviewed changes, rollback = revert), **portability** (same definition
grounds dbt / Snowflake Semantic Views / auto-ontology via Ossie), and
**promotion pipelines** (dev → export Ossie → git → staging CR → prod CR).

```yaml
apiVersion: ontology.the42.dev/v1alpha1
kind: OntologyImport
metadata:
  name: finance-terms
spec:
  source:
    configMapRef: {name: finance-ossie-model}   # keys: semantic_model.yaml,
                                                # ontology.yaml, mapping.yaml
  target:
    instanceRef: {name: ontology-prod}          # which AutoOntology instance
  replace: false                                # false = merge (conflicts
                                                # surface), true = replace
status:
  conditions:
    - type: Imported    # True once the backend accepted the document
    - type: Synced      # True while lastAppliedHash == source hash
  lastAppliedHash: "sha256:…"    # ConfigMap change detection + drift signal
  lastImportAt: "…"
  conflicts:            # mirrored from the backend's typed 409 envelope
    - kind: imported_id_conflict
      path: semantic_layer/terms/0
      message: "…"
      existingIds: ["…"]
```

Reconcile semantics:

1. Resolve `target.instanceRef` → the instance's backend URL (per-instance
   addressing, see P4; before P4 the single `BACKEND_URL` env applies).
2. Hash the ConfigMap's three Ossie files. If equal to `lastAppliedHash` and
   `Imported=True`, nothing to do (slow requeue).
3. On change: POST `/api/model/import` with the Ossie payload (the backend
   auto-detects the format) and the `replace` flag.
4. Success → `Imported=True`, `Synced=True`, record hash + time.
5. Backend 409 (typed conflict envelope: `imported_id_conflict`,
   `natural_name_conflict`, `identity_path_mismatch`, …) → `Imported=False`
   with the conflict list mirrored into `status.conflicts` + a Warning event.
   **The operator never auto-resolves conflicts** — a human reads the
   envelope, fixes the document, and bumps the ConfigMap.
6. ConfigMap deleted or keys missing → `Synced=False` with a clear reason;
   existing imported content is untouched (imports are additive; deletion
   policy is out of scope for P3).

Validation (CRD markers): at least one of the three Ossie keys must be named
in the ConfigMap; `instanceRef.name` required; `replace` immutable after
creation (flip = delete + recreate, so a replace can never be toggled
accidentally mid-flight).

Testing: unit tests with the fake backend extended to serve `/api/model/import`
(success + 409 envelope); CI kind smoke: apply an OntologyImport with a tiny
sample Ossie ConfigMap against the fake backend, assert `Imported=True` and
the hash recorded; conflict path asserted with a pre-seeded conflict response.

Companion track (backend-native, backlogged as fork issue
[reachlin/auto-ontology#4](https://github.com/reachlin/auto-ontology/issues/4)):
**watched Ossie sources** — the fork polls a URL for an Ossie document and
re-imports on hash change, serving non-k8s deployments. Same import+conflict
core as this CR, different delivery. Whether to propose it upstream to NVIDIA
is an open call — dogfood it in the fork first.

### `spec.postgres.external` — bring-your-own Postgres (P4.5)

Real production teams bring an existing managed Postgres; the vendored chart
today always deploys its own (no `enabled` flag on postgres.yaml and
`POSTGRES_HOST` hardcoded). Design:

```yaml
spec:
  postgres:
    external:                    # omit -> bundled postgres, unchanged behavior
      host: my-pg.rds.amazonaws.com
      port: 5432                 # optional, default 5432
      database: auto_ontology    # must pre-exist
      sslMode: require           # optional
      credentialsSecretRef: {name: ext-pg-creds}   # keys: user, password
```

Changes: (1) chart patch — `postgres.enabled` conditional + `postgresHost`
value (backlogged as fork issue); (2) operator mapping — external set ->
enabled=false + host/port/db/credentials into values; (3) **preflight
condition** — check pgvector + halfvec extensions on the external DB and
surface `ExtensionMissing` with a clear message (RDS/CloudSQL support pgvector
but it is opt-in per instance). Production notes: migrations run automatically
against the external host; the database must pre-exist (the operator checks
connectivity, never provisions); one server can host many instances via
database names; `sslMode` needs a fork-backend investigation (no sslmode
plumbing found in the backend's Postgres config yet).

### Cross-cutting

1. Fork images published to ghcr (P1 — this is the fork-CI work, not the
   operator repo)
2. instanceRef linkage: OntologyConnection/SemanticCompilation gain
   `spec.instanceRef` → per-instance backend URL; owner refs for cascade
3. Operator distribution: own helm chart + dist/install.yaml, image to ghcr
4. Observability: reconcile metrics, release_state gauge, ServiceMonitor
5. Docs: per-CR examples, upgrade guide, China-deployment notes

### Phase 2 milestones

| # | What | Validate with |
|---|---|---|
| P1 | Fork images → ghcr (fork CI) | pull + run in kind |
| P2 | `AutoOntology` CR + embedded Helm SDK | kind CI: real stack in-cluster, catalog-only assertions, Healthy condition |
| P3 | `OntologyImport` CR + conflict surfacing | kind CI with sample Ossie ConfigMap |
| P4 | instanceRef linkage + operator helm chart + docs | multi-instance e2e |

## CI & testing workflow (GitHub Actions)

**Yes — Kubernetes runs fine in GitHub Actions.** Docker is available on ubuntu
runners, and `kind` is the standard tool (both CNPG and the MongoDB operator run
their e2e on kind in CI). Two-layer strategy, matching CNPG's pattern:

| Job | What | How |
|---|---|---|
| **lint** | golangci-lint, go vet, govulncheck | `golangci-lint-action`, `actions/setup-go` with `go-version-file` |
| **unit (UT)** | controller tests without a cluster | `envtest` (kube-apiserver + etcd binaries via `kubernetes-sigs/setup-envtest`), matrix over supported k8s versions via `ENVTEST_K8S_VERSION`, coverage to step summary |
| **install + smoke (e2e)** | real cluster, real operator | `helm/kind-action` (or raw kind binary, as mongodb-operator does) → `make deploy` (CRDs + RBAC + manager) → apply sample CRs → `kubectl wait` for Ready conditions → assert via `kubectl get -o json` or Go e2e tests |
| **release** | container image + manifests | `goreleaser`/ko or docker build → ghcr; git tags |

Action-pinning hygiene (CNPG convention): pin third-party actions to full commit
SHAs with renovate keeping them fresh; pin kind/kubectl versions explicitly.

Smoke-test content (phase 1): apply an `OntologyConnection` pointing at a Postgres
run inside the kind cluster (or the sample WWI seed), assert `Ready`/`Ingested`
conditions flip to `True` and `ingestedTables` > 0; apply `SemanticCompilation`,
assert the operator's reconcile behavior (trigger accepted, conditions reflect the
backend's actual state — including graceful failure capture).

**Registry mirrors: CI-local only, not needed on GitHub.** The daemon.json mirrors
configured on the dev machine exist because Docker Hub is unreachable from this
network; GitHub's ubuntu runners reach Docker Hub directly — the workflow must not
assume mirrors. Our own images use `kind load docker-image` (offline, no registry
call at all); only base images (kindest/node, postgres) pull from the hub.

**LLM keys: not needed for PR CI.** Catalog ingest (schema + profiling) is pure SQL —
no model calls, and it degrades gracefully without an embedding key (rows marked for
retry). Semantic compilation does need models, but the smoke test's job is to verify
the *operator* (trigger → status conditions → failure surfacing), not ontology
quality — so PR CI runs **without any model key** and asserts operator behavior.
Full-model e2e is a `workflow_dispatch` job using GitHub repo secrets
(`DEEPSEEK_API_KEY`, `MAAS_API_KEY`) for on-demand runs.

Key ownership boundary (important for a public project): the **operator itself never
holds model keys** — it holds only a backend API token from a Secret. Model keys live
in the auto-ontology deployment's env (Helm values), entirely outside the operator.

## Conventions adopted from the reference operators

- **kubebuilder layout** (`PROJECT` file, `api/`, `internal/controller/`, `config/`,
  `test/e2e/`) — domain, multi-group resources, CRD v1, namespaced resources
- **Makefile**: standard kubebuilder targets (`manifests`, `generate`, `test`,
  `run`, `install`) + `install-crd`, `deploy`; `test` = fmt + vet + manifests + envtest
- **Status discipline**: conditions on every CR, status subresource, finalizers for
  external-resource cleanup (CR delete → DELETE connection), events on transitions
- **CI**: envtest k8s matrix for UT, kind for e2e, pinned action SHAs, golangci-lint,
  govulncheck, license/supply-chain checks (scorecards) once public
- **Versioning**: semver tags; operator release notes pin the app version it targets

## Milestones (roughly your 3–4 week estimate)

- **M0** (day 1–2): repo, kubebuilder init, CI green (lint + envtest)
- **M1** (week 1): `OntologyConnection` CRD + controller + envtest suite
- **M2** (week 1–2): `SemanticCompilation` CRD + controller
- **M3** (week 2–3): kind e2e against the real stack
- **M4** (week 3–4): docs, examples, metrics, release + interview narrative
  ("shipped and owned an operator that teams use")

## Open questions (need your call)

1. ~~Group/domain~~ `ontology.the42.dev` — confirmed as default, awaiting your OK
2. ~~API-first vs direct Postgres~~ **API-first, confirmed**
3. ~~Repo visibility~~ **public, confirmed**
4. Phase 2 `AutoOntology` (full-stack deployment): wrap the Helm chart via the Helm SDK,
   or manage raw manifests? (Later decision, flagged now.)
5. Smoke tests: catalog-only assertions in PR CI with LLM steps skipped (my default), or
   real model calls behind a `workflow_dispatch` trigger — agree?
