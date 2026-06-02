# namespace-controller

A Kubernetes controller that automates NetworkPolicy management through a `NamespaceClass` abstraction.

Cluster operators define reusable network profiles as **NamespaceClass** custom resources. Application teams opt a Namespace into a profile by setting a single label. The controller then creates and maintains the corresponding NetworkPolicy inside that namespace — and keeps it in sync as the class definition or the namespace label changes.

```yaml
# 1. Define a network profile
apiVersion: bobbyho.io/v1
kind: NamespaceClass
metadata:
  name: public-network
spec:
  security:
    networkRules:
      - ingress:
          - "0.0.0.0/0"
        egress:
          - "0.0.0.0/0"

# 2. Opt a namespace into it
apiVersion: v1
kind: Namespace
metadata:
  name: web-portal
  labels:
    namespaceclass.bobbyho.io/name: public-network
```

When `web-portal` is created, the controller creates a `NetworkPolicy` named `namespaceclass-public-network` inside it, derived from the class spec. If the class is later updated, all referencing namespaces are automatically reconciled.

## Current scope and extensibility

The current implementation manages **NetworkPolicies**. The NamespaceClass spec exposes a `security.networkRules` field that maps directly to Kubernetes `NetworkPolicy` ingress and egress rules.

The design is intentionally extensible. Supporting additional resource types (e.g. `ServiceAccount`, `RoleBinding`, `LimitRange`) would require two steps:

1. **Extend the CRD spec** — add new fields to `NamespaceClassSpec` in `pkg/api/v1/namespaceclass_type.go` (or switch to an embedded `[]runtime.RawExtension` approach for fully generic templates), then regenerate the CRD with `make manifests`.
2. **Extend the reconciler** — add corresponding create/update/delete logic in the Namespace controller (`internal/controllers/namespace/reconciller.go`), following the same pattern as the existing `networkpolicy` package.

The inter-controller signalling, drift detection, class-switching, and deletion-guard logic all generalise without changes.

---

## Design

See [docs/architecture.md](docs/architecture.md) for a full description of the system architecture, including component responsibilities, the inter-controller signalling mechanism, and sequence diagrams for every reconcile scenario.

---

## Building

### Dependencies

| Tool | Minimum version | Purpose |
|---|---|---|
| Go | 1.26 | Compile the controller |
| Docker | 20.10+ | Build and push the container image |
| kubectl | 1.28+ | Apply CRDs and interact with the cluster |
| Helm | 3.12+ | Package and deploy the controller |
| kind | 0.20+ | Run a local Kubernetes cluster for testing |
| make | any | Orchestrate all build targets |

`controller-gen` and `kustomize` are downloaded automatically by `make` into `./bin/` the first time they are needed — no manual installation required.

### Build the manager binary

```bash
make build
```

This runs `controller-gen` to regenerate CRD manifests and DeepCopy implementations, formats the code, then compiles the binary to `./bin/manager`.

### Build and push a container image

The image is assembled from three variables — `REGISTRY`, `IMAGE_NAME`, and `IMAGE_TAG`:

| Variable | Default | Description |
|---|---|---|
| `REGISTRY` | `ghcr.io/bobbyho` | Registry and org prefix (e.g. `docker.io/myuser`, `123456789.dkr.ecr.us-east-1.amazonaws.com`) |
| `IMAGE_NAME` | `namespace-controller` | Image name within the registry |
| `IMAGE_TAG` | output of `git describe` | Image tag; falls back to `v0.1.0` if no git tags exist |
| `IMAGE` | `$(REGISTRY)/$(IMAGE_NAME):$(IMAGE_TAG)` | Full image reference; override this to bypass the above three |

#### Option 1 — override.yaml (recommended for local development)

Copy the example file, fill in your values, and every subsequent `make` invocation picks them up automatically:

```bash
cp override.yaml.example override.yaml
# edit override.yaml with your REGISTRY and IMAGE_TAG
make docker-build
make docker-push
```

`override.yaml` is gitignored so it stays local to your machine and is never committed.

#### Option 2 — command-line variables

Pass values inline. These take precedence over anything in `override.yaml`:

```bash
# Docker Hub
make docker-build docker-push REGISTRY=docker.io/myuser IMAGE_TAG=v0.1.0

# AWS ECR
make docker-build docker-push \
  REGISTRY=123456789.dkr.ecr.us-east-1.amazonaws.com \
  IMAGE_TAG=v0.1.0

# Override the full reference in one shot
make docker-build docker-push \
  IMAGE=myregistry.example.com/myteam/namespace-controller:v0.1.0
```

The container is a two-stage build (`Dockerfile.sh`): a `cgr.dev/chainguard/go` builder stage compiles a statically linked binary, and a `cgr.dev/chainguard/static` runtime stage packages only the binary. The resulting image has no shell, no package manager, and a near-zero CVE surface.

> **Note:** You must be logged in to your registry before pushing (`docker login ghcr.io` for GHCR). For GHCR, the image package must be set to **Public** for clusters to pull it without an `imagePullSecret`.

---

## Running the controller

### Option A — Run locally against a kind cluster

This is the fastest path for development and testing. The controller runs as a local process on your machine, connecting to the kind cluster via `kubeconfig`.

**1. Create a kind cluster**

```bash
kind create cluster --name namespaceclass-controller-test
```

**2. Install CRDs and start the controller**

```bash
make run
```

This builds the binary, installs the CRDs into the cluster, and starts the controller with development defaults (debug logging, no leader election). Stop it with `Ctrl+C`.

Override any flag as needed:

```bash
make run ZAP_LOG_LEVEL=info LEADER_ELECT=false
```

**3. Apply sample resources**

In a separate terminal:

```bash
# Create a NamespaceClass
kubectl apply -f samples/namespaceclass-public-network.yaml

# Create a Namespace that opts into it
kubectl apply -f samples/namespace-web-portal.yaml

# Verify the NetworkPolicy was created
kubectl get networkpolicy -n web-portal
```

---

### Option B — Deploy as a Deployment in-cluster

This runs the controller as a Kubernetes `Deployment` managed by Helm, which is the production deployment model.

**1. Create a kind cluster (or use an existing cluster)**

```bash
kind create cluster --name namespaceclass-controller-test
```

**2. Build and push the image to your registry**

```bash
make docker-build docker-push \
  REGISTRY=ghcr.io/<your-org> \
  IMAGE_TAG=v0.1.0
```

**3. Install the CRD (if not already installed)**

The Helm chart bundles the CRD and installs it as part of `make deploy`. If you are deploying for the first time on a fresh cluster the CRD will be created automatically. However, if the cluster already has a copy of the CRD installed outside of Helm (e.g. from a previous `make install-crds` run), `make deploy` handles the adoption automatically.

If you want to install only the CRD without deploying the controller:

```bash
make install-crds
```

**4. Deploy**

```bash
make deploy \
  IMAGE_TAG=v0.1.0 \
  NAMESPACE=namespace-controller
```

This creates the `namespace-controller` namespace, adopts any previously kubectl-installed CRD into the Helm release, then runs `helm upgrade --install` to apply the CRD, RBAC (ClusterRole, ClusterRoleBinding, Role, RoleBinding), ServiceAccount, Deployment, and metrics Service.

To use a custom registry, also override `REGISTRY`:

```bash
make deploy \
  REGISTRY=ghcr.io/<your-org> \
  IMAGE_TAG=v0.1.0
```

**5. Verify**

```bash
kubectl get pods -n namespace-controller
kubectl logs -n namespace-controller \
  -l app.kubernetes.io/name=namespace-controller -f
```

**6. Force a pod restart (same image tag)**

```bash
make deploy IMAGE_TAG=v0.1.0 FORCE=true
```

**7. Apply sample resources**

```bash
kubectl apply -f samples/namespaceclass-public-network.yaml
kubectl apply -f samples/namespace-web-portal.yaml
kubectl get networkpolicy -n web-portal
```

**8. Tear down**

```bash
make undeploy
kind delete cluster --name namespaceclass-controller-test
```
