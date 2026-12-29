// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// SeedConfig contains provider-specific configuration for a Seed.
type SeedConfig struct {
	metav1.TypeMeta

	// ETCD contains configuration for the etcds of the shoot control planes running in the seed.
	ETCD *SeedETCD
}

// SeedETCD contains configuration for the etcds of the shoot control planes running in the seed.
type SeedETCD struct {
	// Storage contains configuration for the StorageClass used by etcd-main.
	Storage *SeedETCDStorage
}

// SeedETCDStorage contains configuration for the StorageClass used by etcd-main.
// Each field overrides the corresponding parameter of the extension-wide StorageClass configuration.
type SeedETCDStorage struct {
	// Type is the GCP disk type, e.g. hyperdisk-balanced.
	Type *string
	// ProvisionedIops is the number of I/O operations per second provisioned for new disks.
	ProvisionedIops *int64
	// ProvisionedThroughput is the throughput per second provisioned for new disks, e.g. 250Mi.
	ProvisionedThroughput *resource.Quantity
}
