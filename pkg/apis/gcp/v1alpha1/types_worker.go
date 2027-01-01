// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	extensionsv1alpha1 "github.com/gardener/gardener/pkg/apis/extensions/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// WorkerConfig contains configuration settings for the worker nodes.
type WorkerConfig struct {
	metav1.TypeMeta `json:",inline"`

	// GPU contains configuration for the GPU attached to VMs.
	// +optional
	GPU *GPU `json:"gpu,omitempty"`

	// Volume contains general configuration for the disks attached to VMs.
	// +optional
	Volume *Volume `json:"volume,omitempty"`

	// BootVolume contains configuration for the root disks attached to VMs.
	// +optional
	BootVolume *BootVolume `json:"bootVolume,omitempty"`

	// DataVolumes contains configuration for the additional disks attached to VMs.
	// +optional
	DataVolumes []DataVolume `json:"dataVolumes,omitempty"`

	// MinCpuPlatform is the name of the minimum CPU platform that is to be
	// requested for the VM.
	// +optional
	MinCpuPlatform *string `json:"minCpuPlatform,omitempty"`

	// Service account, with their specified scopes, authorized for this worker.
	// Service accounts generate access tokens that can be accessed through
	// the metadata server and used to authenticate applications on the
	// instance.
	// This service account should be created in advance.
	// +optional
	ServiceAccount *ServiceAccount `json:"serviceAccount,omitempty"`

	// NodeTemplate contains resource information of the machine which is used by Cluster Autoscaler to generate nodeTemplate during scaling a nodeGroup from zero.
	// +optional
	NodeTemplate *extensionsv1alpha1.NodeTemplate `json:"nodeTemplate,omitempty"`

	// AdvancedMachineFeatures contains settings for advanced machine features.
	// +optional
	AdvancedMachineFeatures *AdvancedMachineFeatures `json:"advancedMachineFeatures,omitempty"`

	// ResourcePolicies are existing GCE resource policies, e.g. a compact placement policy, to attach to the VMs.
	// Each entry is either a policy name in the shoot's project and region, or a resource policy URL.
	// The policies are not managed by Gardener and must exist in the shoot's region.
	// +optional
	ResourcePolicies []string `json:"resourcePolicies,omitempty"`
}

// AdvancedMachineFeatures contains advanced configuration for GCP VM instances.
type AdvancedMachineFeatures struct {
	// EnableNestedVirtualization enables nested virtualization for the VM.
	// +optional
	EnableNestedVirtualization *bool `json:"enableNestedVirtualization,omitempty"`
}

// Volume contains general configuration for all disks attached to VMs.
type Volume struct {
	// LocalSSDInterface is the interface of that the local ssd disk supports.
	// +optional
	LocalSSDInterface *string `json:"interface,omitempty"`

	// Encryption refers to the disk encryption details
	// +optional
	Encryption *DiskEncryption `json:"encryption,omitempty"`
}

// DiskSettings stores single disk specific information.
type DiskSettings struct {
	// ProvisionedIops of disk to create.
	// Only for certain types of disk, see worker.AllowedTypesIops
	// The IOPS must be specified within defined limits.
	// If not set gcp calculates a default value taking the disk size into consideration.
	// Hyperdisk Extreme volumes can't be used as boot disks.
	// +optional
	ProvisionedIops *int64 `json:"provisionedIops,omitempty"`

	// ProvisionedThroughput of disk to create.
	// Only for certain types of disk, see worker.AllowedTypesThroughput
	// measured in MiB per second, that the disk can handle.
	// The throughput must be specified within defined limits.
	// If not set gcp calculates a default value taking the disk size into consideration.
	// Hyperdisk Throughput volumes can't be used as boot disks.
	// +optional
	ProvisionedThroughput *int64 `json:"provisionedThroughput,omitempty"`

	// StoragePool in which the new disk is created.
	// +optional
	StoragePool *string `json:"storagePool,omitempty"`
}

// BootVolume contains configuration for the boot volume attached to VMs.
type BootVolume struct {
	DiskSettings
}

// DataVolume contains configuration for data volumes attached to VMs.
type DataVolume struct {
	// Name is the name of the data volume this configuration applies to.
	Name string `json:"name"`

	// SourceImage is the image to create this disk
	// However, this parameter should only be used with particular caution.
	// For example GardenLinux works with filesystem LABELs only and creating
	// another disk form the very same image causes the LABELs to be duplicated.
	// See: https://github.com/gardener/gardener-extension-provider-gcp/issues/323
	// +optional
	SourceImage *string `json:"sourceImage,omitempty"`

	DiskSettings
}

// DiskEncryption encapsulates the encryption configuration for a disk.
type DiskEncryption struct {
	// KmsKeyName specifies the customer-managed encryption key (CMEK) used for encryption of the volume.
	// For creating keys, see https://cloud.google.com/kms/docs/create-key.
	// For using keys to encrypt resources, see:
	// https://cloud.google.com/compute/docs/disks/customer-managed-encryption#encrypt_a_new_persistent_disk_with_your_own_keys
	// This field is being kept optional since this would allow CSEK fields in future in lieu of CMEK fields
	// +optional
	KmsKeyName *string `json:"kmsKeyName"`

	// KmsKeyServiceAccount specifies the service account granted the `roles/cloudkms.cryptoKeyEncrypterDecrypter` for the key name.
	// If nil/empty, then the role should be given to the Compute Engine Service Agent Account. The CESA usually has the format
	// service-PROJECT_NUMBER@compute-system.iam.gserviceaccount.com.
	//  See: https://cloud.google.com/iam/docs/service-agents#compute-engine-service-agent
	// One can add IAM roles using the gcloud CLI:
	//  gcloud projects add-iam-policy-binding projectId --member
	//	serviceAccount:name@projectIdgserviceaccount.com --role roles/cloudkms.cryptoKeyEncrypterDecrypter
	// +optional
	KmsKeyServiceAccount *string `json:"kmsKeyServiceAccount,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// WorkerStatus contains information about created worker resources.
type WorkerStatus struct {
	metav1.TypeMeta `json:",inline"`

	// MachineImages is a list of machine images that have been used in this worker. Usually, the extension controller
	// gets the mapping from name/version to the provider-specific machine image data in its componentconfig. However, if
	// a version that is still in use gets removed from this componentconfig it cannot reconcile anymore existing `Worker`
	// resources that are still using this version. Hence, it stores the used versions in the provider status to ensure
	// reconciliation is possible.
	// +optional
	MachineImages []MachineImage `json:"machineImages,omitempty"`
}

// GPU is the configuration of the GPU to be attached
type GPU struct {
	// AcceleratorType is the type of accelerator to be attached
	AcceleratorType string `json:"acceleratorType"`
	// Count is the number of accelerator to be attached
	Count int32 `json:"count"`
}

// MachineImage is a mapping from logical names and versions to GCP-specific identifiers.
type MachineImage struct {
	// Name is the logical name of the machine image.
	Name string `json:"name"`
	// Version is the logical version of the machine image.
	Version string `json:"version"`
	// Image is the path to the image.
	Image string `json:"image"`
	// TODO @Roncossek add "// deprecated" once gcp cloudprofiles are migrated to use CapabilityFlavors

	// Architecture is the CPU architecture of the machine image.
	// +optional
	Architecture *string `json:"architecture,omitempty"`
	// Capabilities of the machine image.
	Capabilities gardencorev1beta1.Capabilities `json:"capabilities,omitempty"`
}

// ServiceAccount is a GCP service account.
type ServiceAccount struct {
	// Email is the address of the service account.
	Email string `json:"email"`

	// Scopes is the list of scopes to be made available for this service.
	// account.
	Scopes []string `json:"scopes"`
}
