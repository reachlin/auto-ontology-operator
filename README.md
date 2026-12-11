# Auto Ontology Operator

A Kubernetes operator for [NVIDIA auto-ontology](https://github.com/NVIDIA/auto-ontology)
(via the fork [reachlin/auto-ontology](https://github.com/reachlin/auto-ontology)):
deploy the whole stack, connect source databases, and drive semantic compilation —
all declaratively, all reconciled.

Upstream ships a Helm chart for day-1 install; this operator adds the day-2 layer:
self-healing, declarative, k8s-native management with status conditions, events,
finalizers, and Prometheus metrics.

## Quickstart

```bash
# 1. Install the operator (CRDs + RBAC + manager)
kubectl apply -f https://raw.githubusercontent.com/reachlin/auto-ontology-operator/v0.1.0/dist/install.yaml

# 2. Create the bootstrap credentials (never commit real values)
kubectl create secret generic ontology-creds \
  --from-literal=postgres-password='<generated>' \
  --from-literal=admin-email='admin@example.com' \
  --from-literal=admin-password='<generated>' \
  --from-literal=model-key='<api-key>'

# 3. Deploy the full stack (Postgres + backend + ingestion + frontend + MCP)
cat <<EOF | kubectl apply -f -
apiVersion: ontology.the42.dev/v1alpha1
kind: AutoOntology
metadata:
  name: ontology
spec:
  version: v0.1.0
  credentials:
    secretRef: {name: ontology-creds}
  postgres:
    storage: 20Gi
  modelEndpoints:
    default:
      endpoint: https://api.deepseek.com/v1
      model: deepseek-chat
      secretRef: {name: ontology-creds, key: model-key}
EOF

# 4. Watch it come up
kubectl get autoontology ontology -w      # Deployed=True, Healthy=True

# 5. Connect a source database (name = database name in the DSN)
kubectl create secret generic wwi-dsn \
  --from-literal=connection-string='postgresql://user:pass@host:5432/wideworldimporters'

cat <<EOF | kubectl apply -f -
apiVersion: ontology.the42.dev/v1alpha1
kind: OntologyConnection
metadata:
  name: wideworldimporters
spec:
  dialect: postgresql
  connectionStringSecretRef: {name: wwi-dsn, key: connection-string}
EOF

# 6. Trigger semantic compilation
cat <<EOF | kubectl apply -f -
apiVersion: ontology.the42.dev/v1alpha1
kind: SemanticCompilation
metadata:
  name: compile-all
EOF

kubectl get ontologyconnection,ontologyconnection wideworldimporters
```

Open the web console (`kubectl port-forward svc/ontology-frontend 3000:3000`) and ask
a question — answers come back with their SQL.

## CRDs

| CRD | Reconciles |
|---|---|
| `AutoOntology` | the full stack (embedded helm chart, ghcr images), Deployed/Healthy conditions |
| `OntologyConnection` | source DB lifecycle: upsert via API, ingest, Ingested condition with counts |
| `SemanticCompilation` | compile runs: trigger, Running/Succeeded conditions, suspend switch |
| `OntologyImport` | Ossie YAML import from a ConfigMap (the semantic model document), conflict surfacing, change detection via hash |

Design details: [PLAN.md](PLAN.md) · Release notes: [releases](https://github.com/reachlin/auto-ontology-operator/releases)

## Development

```bash
export PATH=~/sdk/go/bin:~/bin:$PATH
make test          # unit tests (fake k8s client + fake backend)
make install       # CRDs into the current cluster
make run           # operator as a local process (BACKEND_URL env)
```

CI: build + unit tests, kind smoke against a fake backend, and a kind e2e that
deploys the real stack from the CR.
