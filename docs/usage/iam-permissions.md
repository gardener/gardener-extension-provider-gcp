# Least-privilege IAM permissions for GCP shoots

This page describes the minimal Google Cloud IAM permissions that the shoot credentials (the GCP service account behind the `Secret` or `WorkloadIdentity` referenced by the shoot's `CredentialsBinding`) need.
It is a tighter alternative to the predefined roles listed in [Using the GCP provider extension](usage.md#gcp-service-account-credentials), which grant `roles/compute.admin` and project-wide `roles/iam.serviceAccountUser`.

> [!WARNING]
> These custom roles were derived from the Google Cloud API calls in the code of the components listed below, and have not yet been verified end-to-end.
> Test them in a non-productive project before using them, and check the Cloud Audit Logs for `PERMISSION_DENIED` errors, see [Verifying the roles](#verifying-the-roles).

## Components using the shoot credentials

All of these run in the shoot's control plane namespace in the seed.

| Component | Version checked |
|---|---|
| gardener-extension-provider-gcp (Infrastructure, Bastion) | this repo |
| machine-controller-manager-provider-gcp (MCM) | v0.29.1 |
| cloud-controller-manager (CCM) | v32.2.4 – v37.0.1 |
| gcp-compute-persistent-disk-csi-driver (controller) | v1.27.1 |
| gcp-filestore-csi-driver (controller, opt-in) | v1.12.2 |
| ingress-gce (L4 NetLB controller, dual-stack only) | v1.38.2 |

Not covered here, because they use other credentials:

- **Backups** (`BackupBucket`, `BackupEntry`, etcd-backup-restore) use the Seed's backup credentials. See [Permissions for GCP Cloud Storage](../operations/operations.md#permissions-for-gcp-cloud-storage).
- **DNS records** use the DNS provider's credentials.
- **The CSI node plugins** run on the shoot's nodes and only use the metadata server.

## Notes on the roles

- **No `roles/compute.admin`.** The [base role](#base-role) contains the about 100 Compute Engine permissions that the components actually use.
- **No project-wide Service Account User.** `iam.serviceAccounts.actAs` is only needed on the service accounts that worker nodes run as (`.spec.provider.workers[].providerConfig.serviceAccount`): MCM attaches them to the VMs and the CSI driver attaches disks to those VMs.
  Grant `roles/iam.serviceAccountUser` on these service accounts only, see [Node service accounts](#node-service-accounts).
- **No Service Account Admin.** The extension only creates a service account for the nodes if the deprecated `DisableGardenerServiceAccountCreation` feature gate is disabled, or if it created one for the shoot in the past. Only then add the [optional role for Gardener-managed node service accounts](#gardener-managed-node-service-account).
- **No Service Account Token Creator.** None of the components creates tokens for other service accounts.
  With Workload Identity Federation, the federated principal needs `roles/iam.workloadIdentityUser` on the shoot service account, see [GCP Workload Identity Federation](usage.md#gcp-workload-identity-federation).
- **CMEK keys need no permission on the shoot service account.** For encrypted boot, data and CSI volumes, Compute Engine uses its service agent `service-<project-number>@compute-system.iam.gserviceaccount.com`, which needs `roles/cloudkms.cryptoKeyEncrypterDecrypter` on the key.
  For Filestore instances, it is the Filestore service agent `service-<project-number>@cloud-filer.iam.gserviceaccount.com`.
- **The ingress-gce NEG controller is not covered.** It is enabled by default but stays idle unless a `Service` has the standalone NEG annotation `cloud.google.com/neg`. Services with this annotation fail to create NEGs with the roles on this page.

## Permissions by component

**Extension, Infrastructure controller:**
VPC networks, subnets, Cloud Routers (including Cloud NAT, which is part of the router), firewall rules: `create`, `get`, `update` (`subnetworks.expandIpCidrRange` to grow the worker subnet), `delete`. `compute.networks.updatePolicy` is needed to create, update and delete firewall rules.
`compute.addresses.get`, `compute.addresses.list` and `compute.addresses.use` for user-managed Cloud NAT IP addresses. `compute.subnetworks.use` for the NAT configuration.
When the shoot is deleted, it deletes leftover CCM routes and firewall rules: `compute.routes.list`, `compute.routes.delete`, `compute.firewalls.list`, `compute.firewalls.delete`.
When a shoot is migrated to dual-stack, it moves the pod routes to alias IP ranges of the nodes: `compute.instances.get`, `compute.instances.updateNetworkInterface` (see [dual-stack role](#dual-stack-shoots)).

**Extension, Bastion controller:** a VM with an external IP address, a boot disk and three firewall rules.
`compute.instances.create`, `get`, `delete`, `setMetadata`, `setTags`, `compute.disks.create`, `get`, `delete`, `compute.images.useReadOnly`, `compute.networks.use`, `compute.subnetworks.use`, `compute.subnetworks.useExternalIp`, `compute.regions.get`, and the firewall permissions above.

**Machine-controller-manager (MCM):** `compute.instances.create`, `delete`, `list`, `setMetadata`, `setTags`, `setLabels`, `setServiceAccount`, `compute.disks.create`, `compute.disks.setLabels`, `compute.images.useReadOnly` (the machine image may be in another project), `compute.subnetworks.use`, `compute.zoneOperations.get`.
Disks are deleted together with the VM (`autoDelete`), so MCM does not need `compute.disks.delete`. With a `serviceAccount` in the `WorkerConfig`, it also needs `iam.serviceAccounts.actAs` on that service account.

**Cloud-controller-manager (CCM):**
- Node controllers: `compute.instances.get`, `compute.instances.list`, `compute.zones.list`.
- External load balancers (target pools): forwarding rules, external addresses, target pools, legacy HTTP health checks, firewall rules, plus `compute.instances.use` to add the nodes to the target pool.
- Internal load balancers: forwarding rules, internal addresses, regional backend services, health checks, unmanaged instance groups, firewall rules, plus `compute.subnetworks.use` and `compute.networks.use`.
- Routes (only without overlay networking): `compute.routes.list`, `create`, `delete`.

**PD CSI driver, controller:** `compute.disks.*` (create, get, list, delete, resize, update, setLabels, use, useReadOnly), `compute.instances.get`, `attachDisk`, `detachDisk`, `compute.zones.list`,
and for volume snapshots `compute.disks.createSnapshot`, `compute.snapshots.create`, `get`, `list`, `delete`, `useReadOnly`.
`compute.disks.update` is needed to change the IOPS or throughput of Hyperdisk volumes (`VolumeAttributesClass`). Attaching a disk to a VM that runs as a service account needs `iam.serviceAccounts.actAs` on that service account.

**ingress-gce (dual-stack only):** regional health checks, regional backend services, forwarding rules, external addresses, instance groups and firewall rules for `Service`s of type `LoadBalancer`. The permissions not already in the base role are in the [dual-stack role](#dual-stack-shoots).

**Filestore CSI driver (opt-in), controller:** Filestore instances, backups (volume snapshots) and operations, see [Filestore](#filestore).

All components wait for the operations they start, which needs `compute.globalOperations.get`, `compute.regionOperations.get` and `compute.zoneOperations.get`.

## Base role

Required for every shoot.
Save it as `gardener-shoot.yaml` and create the custom role in the shoot's project, then grant it to the shoot service account:

```bash
gcloud iam roles create gardener.shoot --project=<project-id> --file=gardener-shoot.yaml
gcloud projects add-iam-policy-binding <project-id> \
  --member=serviceAccount:<shoot-service-account-email> \
  --role=projects/<project-id>/roles/gardener.shoot
```

> [!NOTE]
> `compute.addresses.createInternal`, `compute.addresses.deleteInternal`, `compute.addresses.useInternal` and `compute.networks.update` have the support level `TESTING` in custom roles.
> They can be used, but `gcloud` prints a warning when you create the role.

```yaml
title: Gardener Shoot
description: Least-privilege permissions for Gardener GCP shoots
stage: GA
includedPermissions:
# Operations, regions and zones
- compute.globalOperations.get
- compute.regionOperations.get
- compute.zoneOperations.get
- compute.regions.get
- compute.zones.list
# VPC networks, subnets, Cloud Routers and Cloud NAT (extension)
- compute.networks.create
- compute.networks.delete
- compute.networks.get
- compute.networks.update
- compute.networks.updatePolicy
- compute.networks.use
- compute.subnetworks.create
- compute.subnetworks.delete
- compute.subnetworks.expandIpCidrRange
- compute.subnetworks.get
- compute.subnetworks.update
- compute.subnetworks.use
- compute.subnetworks.useExternalIp
- compute.routers.create
- compute.routers.delete
- compute.routers.get
- compute.routers.update
# Firewall rules (extension, bastion, CCM, ingress-gce)
- compute.firewalls.create
- compute.firewalls.delete
- compute.firewalls.get
- compute.firewalls.list
- compute.firewalls.update
# Routes (CCM without overlay networking, extension cleanup)
- compute.routes.create
- compute.routes.delete
- compute.routes.list
# VMs (MCM, bastion, CCM, CSI)
- compute.instances.attachDisk
- compute.instances.create
- compute.instances.delete
- compute.instances.detachDisk
- compute.instances.get
- compute.instances.list
- compute.instances.setLabels
- compute.instances.setMetadata
- compute.instances.setServiceAccount
- compute.instances.setTags
- compute.instances.use
- compute.images.useReadOnly
# Disks and snapshots (MCM, bastion, PD CSI driver)
- compute.disks.create
- compute.disks.createSnapshot
- compute.disks.delete
- compute.disks.get
- compute.disks.list
- compute.disks.resize
- compute.disks.setLabels
- compute.disks.update
- compute.disks.use
- compute.disks.useReadOnly
- compute.snapshots.create
- compute.snapshots.delete
- compute.snapshots.get
- compute.snapshots.list
- compute.snapshots.useReadOnly
# IP addresses (extension, CCM, ingress-gce)
- compute.addresses.create
- compute.addresses.createInternal
- compute.addresses.delete
- compute.addresses.deleteInternal
- compute.addresses.get
- compute.addresses.list
- compute.addresses.use
- compute.addresses.useInternal
# Load balancers (CCM, ingress-gce)
- compute.forwardingRules.create
- compute.forwardingRules.delete
- compute.forwardingRules.get
- compute.targetPools.addInstance
- compute.targetPools.create
- compute.targetPools.delete
- compute.targetPools.get
- compute.targetPools.removeInstance
- compute.targetPools.use
- compute.httpHealthChecks.create
- compute.httpHealthChecks.delete
- compute.httpHealthChecks.get
- compute.httpHealthChecks.update
- compute.httpHealthChecks.useReadOnly
- compute.healthChecks.create
- compute.healthChecks.delete
- compute.healthChecks.get
- compute.healthChecks.update
- compute.healthChecks.useReadOnly
- compute.backendServices.use
- compute.regionBackendServices.create
- compute.regionBackendServices.delete
- compute.regionBackendServices.get
- compute.regionBackendServices.update
- compute.regionBackendServices.use
- compute.instanceGroups.create
- compute.instanceGroups.delete
- compute.instanceGroups.get
- compute.instanceGroups.update
- compute.instanceGroups.use
```

`compute.backendServices.use` is listed because the API reference names it for the `backendService` field of internal forwarding rules, even though the CCM references a regional backend service.

## Node service accounts

If worker pools run as a service account (`serviceAccount` in the `WorkerConfig`), grant the shoot service account `roles/iam.serviceAccountUser` on each of these service accounts, instead of on the project:

```bash
gcloud iam service-accounts add-iam-policy-binding <node-service-account-email> \
  --member=serviceAccount:<shoot-service-account-email> \
  --role=roles/iam.serviceAccountUser
```

If the shoot uses Workload Identity Federation without service account impersonation, use the federated principal (`principal://iam.googleapis.com/...`) as the member here and in the role bindings above.

## Optional roles

Create the roles for the features you use in the same way as the base role, and grant them to the shoot service account in addition to it.

### Dual-stack shoots

For shoots with `IPv4` and `IPv6` in `.spec.networking.ipFamilies`, and for shoots migrated from dual-stack to single-stack.
ingress-gce manages the load balancers with regional health checks, and the extension needs `compute.instances.updateNetworkInterface` to migrate a shoot to dual-stack.
ingress-gce lists the backend services when it starts (`compute.backendServices.list`). It tolerates a denied request, but logs an error.

```yaml
title: Gardener Shoot Dual-Stack
description: Additional permissions for dual-stack Gardener GCP shoots
stage: GA
includedPermissions:
- compute.backendServices.list
- compute.instances.updateNetworkInterface
- compute.regionHealthChecks.create
- compute.regionHealthChecks.delete
- compute.regionHealthChecks.get
- compute.regionHealthChecks.update
- compute.regionHealthChecks.useReadOnly
```

### Filestore

For `storage.csiFilestore.enabled: true` in the `ControlPlaneConfig`. It replaces `roles/file.editor`.
`file.instances.list` is only needed for storage classes with the `reserved-ipv4-cidr` parameter, the `file.backups` permissions only for volume snapshots.

```yaml
title: Gardener Shoot Filestore
description: Additional permissions for the Filestore CSI driver of Gardener GCP shoots
stage: GA
includedPermissions:
- file.backups.create
- file.backups.delete
- file.backups.get
- file.backups.useReadOnly
- file.instances.create
- file.instances.delete
- file.instances.get
- file.instances.list
- file.instances.update
- file.operations.get
- file.operations.list
```

### Gardener-managed node service account

Only needed if the deprecated feature gate `DisableGardenerServiceAccountCreation` is disabled, or for shoots for which the extension created a node service account in the past.
The extension creates a service account named after the shoot's technical ID, and MCM attaches it to the VMs.
Because the service account does not exist before the shoot is created, `iam.serviceAccounts.actAs` has to be granted on the project, which allows attaching any service account of the project to VMs.

```yaml
title: Gardener Shoot Node Service Account
description: Permissions to manage the Gardener-created node service account
stage: GA
includedPermissions:
- iam.serviceAccounts.actAs
- iam.serviceAccounts.create
- iam.serviceAccounts.delete
- iam.serviceAccounts.get
```

### Other features

Add these permissions to a custom role if you use the feature:

| Feature | Permissions |
|---|---|
| Storage pools (`storagePool` in the `WorkerConfig`, or `storage-pools` in a storage class) | `compute.storagePools.use` |
| Image snapshots (`snapshot-type: images` in a `VolumeSnapshotClass`) | `compute.images.create`, `compute.images.delete`, `compute.images.get`, `compute.images.list` |
| Labels on volume snapshots (`labels` in a `VolumeSnapshotClass`) | `compute.snapshots.setLabels` |
| Resource Manager tags on CSI volumes and snapshots (`resource-tags` parameter) | `resourcemanager.tagValues.get`, `resourcemanager.tagValueBindings.create`, `compute.disks.createTagBinding`, `compute.snapshots.createTagBinding`, `compute.snapshots.listEffectiveTags` |

## Security considerations

> [!IMPORTANT]
> The shoot credentials can create VMs (`compute.instances.create`, `compute.instances.setMetadata`) and attach every service account they have `iam.serviceAccounts.actAs` for.
> Anyone with the credentials can therefore get the permissions of these service accounts.
> Grant `roles/iam.serviceAccountUser` only on dedicated node service accounts with minimal permissions, not on the project.
>
> The roles also allow changing all VPC networks, firewall rules and routes in the project.
> Use a dedicated GCP project per Gardener project or shoot.

## Verifying the roles

Use a service account that has only these roles in a test project. Then go through the full shoot lifecycle: create, reconcile, hibernate and wake up, rolling update of the workers, and delete.
Cover the features you use, for example:

- user-managed VPCs and Cloud NAT IP addresses, dual-stack, bastion
- `Service`s of type `LoadBalancer`, external and internal
- `PersistentVolumeClaim`s: create, expand, snapshot and restore, Hyperdisk, Filestore
- encrypted volumes

Search the Cloud Audit Logs for denied requests:

```bash
gcloud logging read 'protoPayload.status.code=7' --project=<project-id> --freshness=1d
```

Denied write requests are logged in the Admin Activity audit logs. To also see denied read requests, enable the Data Access audit logs for Compute Engine.
