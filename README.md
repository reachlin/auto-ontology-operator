# Auto Ontology Operator

A Kubernetes operator for [NVIDIA auto-ontology](https://github.com/NVIDIA/auto-ontology)
(via the fork [reachlin/auto-ontology](https://github.com/reachlin/auto-ontology)):
declarative source-DB connections and semantic-compilation runs, reconciled against
the backend's REST API.

Upstream ships a Helm chart for day-1 install; this operator adds the day-2 layer —
self-healing, declarative, k8s-native management with status conditions, events,
finalizers, and Prometheus metrics.

## Status

**Planning** — design in [PLAN.md](PLAN.md). No code yet.

## Planned CRDs

```yaml
apiVersion: ontology.the42.dev/v1alpha1
kind: OntologyConnection
spec:
  dsn:
    secretRef: {name: wwi-dsn}
  dialect: postgresql
status:
  conditions: [{type: Ready, status: "True"}, {type: Ingested, status: "True"}]
  ingestedTables: 51
```

| CRD | Reconciles |
|---|---|
| `OntologyConnection` | source DB lifecycle: upsert via API, trigger ingest, surface conditions |
| `SemanticCompilation` | compile runs: trigger, Running/Succeeded/Failed, retries |
| `AutoOntology` *(phase 2)* | full-stack deployment, upgrades, drift repair |
| `OntologyImport` *(phase 2)* | Ossie YAML import from ConfigMap |

## Quickstart (planned)

```bash
# inner loop — operator as a local process against the running compose stack
make run                        # talks to localhost:3001

# e2e — kind cluster with locally built images (no external registries needed)
kind create cluster
kind load docker-image auto-ontology:latest
make deploy                     # helm chart + CRDs + operator
kubectl apply -f config/samples/connection.yaml
```

## Layout (planned, kubebuilder conventions)

```
api/            # CRD types (connections, compilation)
internal/       # controllers, api client
config/         # CRDs, rbac, manager manifests
test/e2e/       # kind-based end-to-end
Makefile        # standard kubebuilder targets
```
