// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"

	apisgcp "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp"
)

var (
	// diskTypesWithoutProvisionedPerformance are disk types that do not support provisioned IOPS or throughput.
	diskTypesWithoutProvisionedPerformance = sets.New("pd-standard", "pd-balanced", "pd-ssd")
	// minProvisionedThroughput guards against quantities without unit (e.g. "250"), which the PD CSI driver
	// interprets as bytes per second and rounds up to 1 MiB/s.
	minProvisionedThroughput = resource.MustParse("1Mi")
)

// ValidateSeedConfig validates a SeedConfig object.
func ValidateSeedConfig(config *apisgcp.SeedConfig, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	if config == nil || config.ETCD == nil || config.ETCD.Storage == nil {
		return allErrs
	}

	storage := config.ETCD.Storage
	storagePath := fldPath.Child("etcd", "storage")

	if storage.Type != nil && *storage.Type == "" {
		allErrs = append(allErrs, field.Required(storagePath.Child("type"), "must not be empty if set"))
	}

	// Without an explicit type, the extension-wide default type (pd-ssd) would be combined with the provisioned
	// performance parameters, which results in a StorageClass that cannot provision volumes.
	if storage.Type == nil && (storage.ProvisionedIops != nil || storage.ProvisionedThroughput != nil) {
		allErrs = append(allErrs, field.Required(storagePath.Child("type"), "must be set when provisionedIops or provisionedThroughput is set"))
	}

	if storage.ProvisionedIops != nil && *storage.ProvisionedIops <= 0 {
		allErrs = append(allErrs, field.Invalid(storagePath.Child("provisionedIops"), *storage.ProvisionedIops, "must be greater than 0"))
	}

	if storage.ProvisionedThroughput != nil && storage.ProvisionedThroughput.Cmp(minProvisionedThroughput) < 0 {
		allErrs = append(allErrs, field.Invalid(storagePath.Child("provisionedThroughput"), storage.ProvisionedThroughput.String(), "must be at least 1Mi (MiB per second), did you forget the unit?"))
	}

	if storage.Type != nil && diskTypesWithoutProvisionedPerformance.Has(*storage.Type) {
		if storage.ProvisionedIops != nil {
			allErrs = append(allErrs, field.Forbidden(storagePath.Child("provisionedIops"), "not supported for disk type "+*storage.Type))
		}
		if storage.ProvisionedThroughput != nil {
			allErrs = append(allErrs, field.Forbidden(storagePath.Child("provisionedThroughput"), "not supported for disk type "+*storage.Type))
		}
	}

	return allErrs
}
