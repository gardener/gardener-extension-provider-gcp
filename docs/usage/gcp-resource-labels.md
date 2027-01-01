# GCP Resource Labels

This document describes the labels applied by `gardener-extension-provider-gcp` to GCP resources, and the label sanitization rules that apply to worker pool labels propagated to VM instances.

## Worker Nodes (Compute Engine VM Instances)

Worker node VMs receive labels from two sources: fixed labels set by the extension and labels derived from the worker pool configuration.

### Fixed Labels

| Label Key | Label Value                         | Description |
|---|-------------------------------------|---|
| `name` | `worker.name`                       | Identifies the shoot the node belongs to |
| `k8s-cluster-name` | Sanitized Technical ID of the Shoot | Ensures consistency with the label added to all disks by the CSI driver |

### Worker Pool Labels

All labels configured in the worker pool's `.spec.pools[].labels` field are propagated to the corresponding VM instances after sanitization (see [Label Sanitization](#label-sanitization) below).

Note that these are the labels of the `Worker` resource, which contain the labels specified in the Shoot's `.spec.provider.workers[].labels` plus the node labels managed by Gardener, e.g. `node.kubernetes.io/role`, `kubernetes.io/arch`, `worker.gardener.cloud/pool` or `worker.gardener.cloud/cri-name`.
See the [`Worker` resource contract](https://github.com/gardener/gardener/blob/master/docs/extensions/resources/worker.md) for an example, and [`NodeLabelsForWorkerPool`](https://github.com/gardener/gardener/blob/v1.156.0/pkg/utils/gardener/shoot.go#L167-L199) for the complete list of labels added by Gardener.

### VM Network Tags

In addition to labels, GCP VM network tags are set on worker node instances. Network tags are used by GCP firewall rules to control traffic.

| Tag | Description |
|---|---|
| `<shoot-technical-id>` | Technical ID of the Shoot; used by Gardener firewall rules to identify the cluster |
| `kubernetes-io-cluster-<shoot-technical-id>` | Cluster identifier following the Kubernetes GCP cloud-provider / CCM convention; required by components such as the GCP CCM and CSI driver that look up cluster resources by this tag |
| `kubernetes-io-role-node` | Marks the instance as a Kubernetes worker node |

### Disks

Boot volumes and data volumes attached to worker nodes receive the same labels as the VM instance they are attached to (i.e., the fixed labels and sanitized worker pool labels described above).

### Limits

Because the labels of a worker pool are copied onto every disk and into the `MachineClass` of every zone, the following limits are enforced, both when a Shoot is created or updated and when the `Worker` is reconciled:

| Limit | Value | Reason |
|---|---|---|
| GCP labels per worker pool | 64 | GCP allows at most 64 labels per resource. The count includes the user-specified labels, the node labels managed by Gardener and the 2 fixed labels, after sanitization. The number of labels managed by Gardener depends on the worker pool configuration (e.g. the CRI and container runtimes) and the Gardener version, so the number of labels left for the user varies. The validation computes the actual set of labels for each worker pool. |
| Data volumes per worker pool | 127 | GCP allows at most 128 persistent disks per instance, including the boot disk. |
| Label copies of all worker pools | 100,000 | Sum over all worker pools of `labels × (disks + 1) × zones`. This bounds the size of the rendered `MachineClass` resources. Four worker pools using the maximum number of labels and data volumes in three zones stay within this limit. |

## Bastion Instances

Bastion host VMs are created with a single network tag set to the bastion instance name. This tag is used to scope the dedicated firewall ingress and egress rules to the bastion instance only.

| Tag | Value |
|---|---|
| Network tag | `<cluster-name>-<bastion-name>-bastion-<5-char-hash>` |

## Label Sanitization

GCP labels have restrictions on allowed characters. Both label keys and values must:

- Contain only lowercase letters (`a-z`), digits (`0-9`), hyphens (`-`), and underscores (`_`)
- Be at most 63 characters long

The extension sanitizes worker pool label keys and values before applying them to VM instances and disks:

1. The key/value is converted to lowercase.
2. Any character not matching `[a-z0-9_-]` is replaced with an underscore (`_`).
3. For label keys only: leading digits and underscores are stripped, since GCP requires keys to start with a letter.
4. Keys or values that exceed 63 characters are truncated to 63 characters.
5. Keys that are empty after sanitization are dropped entirely.

### Key Collisions

Sanitization can cause key collisions in two situations:

- **Pool label collides with a fixed label** — if a pool label sanitizes to `name` or `k8s-cluster-name` (the fixed keys), the pool label silently overwrites the fixed value. For example, a pool label with key `name` would replace the shoot-name label.
- **Two pool labels sanitize to the same key** — different raw keys can produce the same sanitized key (e.g. `My-label` and `my_label` both become `my-label`). In that case one value silently overwrites the other (Go map iteration order is random, so the winning value is non-deterministic).

To avoid unexpected behavior, ensure pool label keys are unique after sanitization and do not clash with the fixed keys `name` and `k8s-cluster-name`.

### Example

Given a worker pool with the following labels in the Shoot spec:

```yaml
spec:
  provider:
    workers:
    - name: worker-pool-1
      labels:
        worker.gardener.cloud/pool: worker-pool-1
        node.gardener.cloud/critical-components-only: "true"
        example.com/my-label: my-value
```

The labels applied to the corresponding VM instances would be:

```text
worker_gardener_cloud_pool = worker-pool-1
node_gardener_cloud_critical-components-only = true
example_com_my-label = my-value
```
