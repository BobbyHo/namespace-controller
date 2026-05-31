# Namespace Controller — Architecture

## Overview

The namespace-controller is a Kubernetes operator that automates NetworkPolicy management.
Cluster operators define reusable network profiles as **NamespaceClass** custom resources.
Application teams opt a Namespace into a profile by setting a single label.
The controller translates that declaration into a concrete **NetworkPolicy** inside the
namespace, and keeps it in sync as either the class definition or the namespace label changes.

```
┌─────────────────────────────────────────────────────────────────────┐
│  Cluster operator                                                    │
│  kubectl apply -f namespaceclass-public-network.yaml                │
└───────────────────────┬─────────────────────────────────────────────┘
                        │ creates NamespaceClass CR
                        ▼
          ┌─────────────────────────┐
          │   NamespaceClass CRD    │  (cluster-scoped)
          │   bobbyho.io/v1         │
          └────────────┬────────────┘
                       │ watched by
          ┌────────────▼────────────┐     signals via      ┌──────────────────────────┐
          │  NamespaceClass         │  ──GenericEvent──▶   │  Namespace               │
          │  Controller             │                      │  Controller              │
          └─────────────────────────┘                      └────────────┬─────────────┘
                                                                        │ creates / updates / deletes
                                                           ┌────────────▼─────────────┐
                                                           │  NetworkPolicy            │
                                                           │  (namespaced)             │
                                                           └──────────────────────────┘
```

---

## Components

### NamespaceClass CRD (`bobbyho.io/v1`)

A **cluster-scoped** custom resource that defines a named network profile.

```yaml
apiVersion: bobbyho.io/v1
kind: NamespaceClass
metadata:
  name: public-network
spec:
  security:
    networkRules:
      - ingress:
          - "0.0.0.0/0"
          - "::/0"
        egress:
          - "0.0.0.0/0"
          - "::/0"
```

Key fields:

| Field | Description |
|---|---|
| `spec.security.networkRules[].ingress` | CIDRs from which inbound traffic is allowed |
| `spec.security.networkRules[].egress` | CIDRs to which outbound traffic is allowed |
| `status.observedResourceVersion` | ResourceVersion at last successful reconcile; used to detect real spec changes and avoid redundant signals |
| finalizer `namespaceclass.bobbyho.io/finalizer` | Blocks API server deletion while any Namespace still references the class |

Namespaces opt in by setting the label `namespaceclass.bobbyho.io/name: <class-name>`.

---

### NamespaceClass Controller

**Watches:** `NamespaceClass` objects (create, spec-change, deletion).

**Responsibilities:**

1. **Finalizer management** — adds the finalizer on first creation so the object cannot be garbage-collected while Namespaces still reference it.
2. **Change detection** — compares `ResourceVersion` against `status.observedResourceVersion` to distinguish a real spec change from a status-only write (e.g. an earlier status update triggering a spurious reconcile).
3. **Signalling** — when the spec has genuinely changed, lists all Namespaces carrying the class label and sends a `GenericEvent` for each one via a shared in-memory channel, waking the Namespace controller to re-apply the updated rules.
4. **Deletion guard** — when a deletion is requested, lists referencing Namespaces; if any exist the reconciler returns an error (triggering exponential backoff) until all references are removed, then strips the finalizer.

---

### Namespace Controller

**Watches:**
- `Namespace` objects — filtered to events where the `namespaceclass.bobbyho.io/name` label changes.
- `NetworkPolicy` objects — filtered to policies carrying the `managed-by-namespaceclass` label; detects external drift or deletion.
- `GenericEvent` channel — receives signals from the NamespaceClass controller when a class definition changes.

**Responsibilities:**

1. Reads the `namespaceclass.bobbyho.io/name` label from the Namespace.
2. Fetches the referenced NamespaceClass and checks for ambiguous CIDRs (host bits set), logging a WARN-level entry for each.
3. Calls `networkpolicy.DeleteStale` to remove any NetworkPolicy left behind by a previous class (class switch scenario).
4. Calls `networkpolicy.Build` + `networkpolicy.Apply` to create or update the desired NetworkPolicy.
5. If the label is absent or removed, calls `networkpolicy.DeleteAll` to clean up every managed policy in the namespace.

---

### NetworkPolicy Management (`internal/networkpolicy`)

Three operations cover the full lifecycle:

| Function | When called | What it does |
|---|---|---|
| `Build(ns, nc)` | Every reconcile that needs a policy | Constructs the desired `NetworkPolicy` from the NamespaceClass spec. Sets `OwnerReference` to the Namespace so Kubernetes GC deletes it when the Namespace is deleted. |
| `Apply(ctx, client, desired)` | After `Build` | `CreateOrUpdate`: creates if absent, updates only when labels or spec have actually changed (skips no-op updates). |
| `DeleteStale(ctx, client, ns, class)` | When the class label switches | Deletes any managed NetworkPolicy whose `managed-by-namespaceclass` label value differs from the current class. |
| `DeleteAll(ctx, client, ns)` | When the class label is removed entirely | Deletes every NetworkPolicy that carries the `managed-by-namespaceclass` label key. |

NetworkPolicy naming convention: `namespaceclass-<class-name>` (e.g. `namespaceclass-public-network`).

---

### Inter-Controller Signalling

The two controllers are decoupled: the NamespaceClass controller does not call the Namespace controller directly.
Instead they share an `EventHandler` that owns an unbuffered `chan event.GenericEvent`.

```
NamespaceClass Reconciler          EventHandler              Namespace Reconciler
        │                               │                            │
        │── SignalNamespace(name) ──▶   │                            │
        │                          send GenericEvent ──────────────▶ │
        │                               │                    re-reconcile Namespace
```

The Namespace controller registers this channel as a `source.Channel` watch source at startup.
When a signal arrives the handler maps the embedded object name to a reconcile request for that Namespace.

---

## Reconcile Flows

### Flow 1 — Namespace opts into a class (label added)

```
User                API Server           Namespace Controller       NamespaceClass (API)   NetworkPolicy (API)
 │                      │                        │                           │                      │
 │─ kubectl label ns ──▶│                        │                           │                      │
 │  web-portal ...=     │                        │                           │                      │
 │  public-network      │── watch event ────────▶│                           │                      │
 │                      │   (label added)         │                           │                      │
 │                      │                        │── Get Namespace ─────────▶│                      │
 │                      │                        │◀─ ns{label=public-net} ───│                      │
 │                      │                        │── Get NamespaceClass ────────────────────────────│
 │                      │                        │◀─ nc{spec} ─────────────────────────────────────│
 │                      │                        │── DeleteStale ───────────────────────────────────│ (no-op, no stale)
 │                      │                        │── Build + Apply ─────────────────────────────────│
 │                      │                        │   Create NetworkPolicy ──────────────────────────▶│
 │                      │                        │◀─ OK ───────────────────────────────────────────│
```

### Flow 2 — NamespaceClass spec updated

```
User              API Server      NamespaceClass Controller    EventHandler    Namespace Controller    NetworkPolicy (API)
 │                    │                    │                       │                   │                       │
 │─ kubectl apply ───▶│                    │                       │                   │                       │
 │  (new CIDRs)       │── watch event ────▶│                       │                   │                       │
 │                    │                    │── Get NamespaceClass ─▶│                   │                       │
 │                    │                    │── HasSpecChanged? YES  │                   │                       │
 │                    │                    │── List referencing Ns ─▶│                  │                       │
 │                    │                    │── SignalNamespace ─────▶│                  │                       │
 │                    │                    │   (web-portal)          │── GenericEvent ──▶│                      │
 │                    │                    │── Update status.        │                   │── Get Namespace ─────▶│
 │                    │                    │   observedRV            │                   │── Get NamespaceClass ─▶│
 │                    │                    │                         │                   │── Build + Apply ──────▶│
 │                    │                    │                         │                   │   Update NetworkPolicy ▶│
```

### Flow 3 — Namespace switches class (label changed)

```
User              API Server       Namespace Controller        NetworkPolicy (API)
 │                    │                    │                          │
 │─ kubectl label ───▶│                    │                          │
 │  ns web-portal     │── watch event ────▶│                          │
 │  ...=internal-net  │   (label changed)  │                          │
 │                    │                    │── Get NamespaceClass     │
 │                    │                    │   (internal-network)     │
 │                    │                    │── DeleteStale ───────────▶│
 │                    │                    │   delete namespaceclass- │
 │                    │                    │   public-network         │
 │                    │                    │── Build + Apply ─────────▶│
 │                    │                    │   create namespaceclass- │
 │                    │                    │   internal-network       │
```

### Flow 4 — Namespace removes class label

```
User              API Server       Namespace Controller        NetworkPolicy (API)
 │                    │                    │                          │
 │─ kubectl label ───▶│                    │                          │
 │  ns web-portal     │── watch event ────▶│                          │
 │  ...=<remove>      │   (label removed)  │                          │
 │                    │                    │── className == ""        │
 │                    │                    │── DeleteAll ─────────────▶│
 │                    │                    │   delete all policies     │
 │                    │                    │   with managed-by label  │
```

### Flow 5 — Namespace deleted

```
User              API Server       Kubernetes GC         NetworkPolicy
 │                    │                  │                     │
 │─ kubectl delete ──▶│                  │                     │
 │  ns web-portal     │                  │                     │
 │                    │── OwnerRef GC ──▶│                     │
 │                    │                  │── delete ───────────▶│
 │                    │                  │   namespaceclass-    │
 │                    │                  │   public-network     │
```

NetworkPolicy carries an `OwnerReference` pointing to its Namespace, so the Kubernetes
garbage collector removes it automatically — no controller involvement needed.

### Flow 6 — NetworkPolicy deleted or mutated externally (drift correction)

```
External actor    API Server       Namespace Controller        NetworkPolicy (API)
 │                    │                    │                          │
 │─ kubectl delete ──▶│                    │                          │
 │  networkpolicy     │── watch event ────▶│                          │
 │  namespaceclass-   │   (delete on       │                          │
 │  public-network    │    managed NP)     │── Get Namespace ─────────▶│
 │                    │                    │── Get NamespaceClass      │
 │                    │                    │── Build + Apply ─────────▶│
 │                    │                    │   re-create NetworkPolicy │
```

The NetworkPolicy watcher uses predicates to filter only managed policies
(those carrying the `managed-by-namespaceclass` label), so external NetworkPolicies
are never enqueued.

### Flow 7 — NamespaceClass deletion blocked by references

```
User              API Server       NamespaceClass Controller
 │                    │                    │
 │─ kubectl delete ──▶│                    │
 │  nsc public-net    │── DeletionTimestamp│
 │                    │   set (finalizer   │
 │                    │   present) ───────▶│
 │                    │                    │── List Namespaces with label
 │                    │                    │   public-network → [web-portal]
 │                    │                    │── return error
 │                    │                    │   (exponential backoff retry)
 │                    │                    │   ...retries until label removed...
 │                    │                    │── List → []
 │                    │                    │── RemoveFinalizer
 │                    │                    │── Update NamespaceClass
 │                    │── GC deletes obj ──│
```

---

## Key Design Decisions

**Cluster-scoped OwnerReference not allowed.**
Kubernetes forbids a namespaced resource (NetworkPolicy) from declaring a cluster-scoped owner (Namespace) via the standard `EnqueueRequestForOwner` mechanism. Instead the NetworkPolicy watcher uses `TypedEnqueueRequestsFromMapFunc` that maps `np.GetNamespace()` back to the Namespace reconcile request — the same effect without violating the API server constraint.

**Change detection via `ObservedResourceVersion`.**
The NamespaceClass controller stores the last-reconciled `ResourceVersion` in `status.observedResourceVersion`. On each reconcile it compares the current value; if equal, the spec has not changed since the last successful signal and the controller skips fanning out to all referencing Namespaces. This avoids thundering-herd re-reconciles when a status write triggers a spurious watch event.

**Exponential backoff via error return.**
Both controllers achieve exponential backoff simply by returning a non-nil error. controller-runtime's work queue applies the rate limiter (default: 5 ms base, doubles up to 1000 s) automatically — no `RequeueAfter` timers or polling loops are needed.

**No-op update suppression in `CreateOrUpdate`.**
`k8sutils.CreateOrUpdate` diffs labels and spec via `reflect.DeepEqual` before calling `client.Update`. This prevents spurious ResourceVersion bumps that would otherwise create feedback loops between the two controllers.
