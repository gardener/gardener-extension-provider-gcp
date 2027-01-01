// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// SeedConfig contains provider-specific configuration for a Seed.
type SeedConfig struct {
	metav1.TypeMeta `json:",inline"`

	// ETCD contains configuration for the etcds of the shoot control planes running in the seed.
	// +optional
	ETCD *SeedETCD `json:"etcd,omitempty"`
}

// SeedETCD contains configuration for the etcds of the shoot control planes running in the seed.
type SeedETCD struct {
	// Storage contains configuration for the StorageClass used by etcd-main.
	// +optional
	Storage *SeedETCDStorage `json:"storage,omitempty"`
}

// SeedETCDStorage contains configuration for the StorageClass used by etcd-main.
// Each field overrides the corresponding parameter of the extension-wide StorageClass configuration.
type SeedETCDStorage struct {
	// Type is the GCP disk type, e.g. hyperdisk-balanced.
	// +optional
	Type *string `json:"type,omitempty"`
	// ProvisionedIops is the number of I/O operations per second provisioned for new disks.
	// Only supported by disk types with provisioned performance, e.g. hyperdisk-balanced.
	// +optional
	ProvisionedIops *int64 `json:"provisionedIops,omitempty"`
	// ProvisionedThroughput is the throughput per second provisioned for new disks, e.g. 250Mi.
	// Only supported by disk types with provisioned performance, e.g. hyperdisk-balanced.
	// +optional
	ProvisionedThroughput *resource.Quantity `json:"provisionedThroughput,omitempty"`
}
