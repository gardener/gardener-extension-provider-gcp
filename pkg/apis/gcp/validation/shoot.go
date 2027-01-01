// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/gardener/gardener/pkg/api/core/helper"
	"github.com/gardener/gardener/pkg/apis/core"
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	gutil "github.com/gardener/gardener/pkg/utils/gardener"
	validationutils "github.com/gardener/gardener/pkg/utils/validation"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"

	gcpworker "github.com/gardener/gardener-extension-provider-gcp/pkg/controller/worker"
)

const (
	overlayKey = "overlay"
	enabledKey = "enabled"
)

// ValidateNetworking validates the network settings of a Shoot.
func ValidateNetworking(networking *core.Networking, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}

	if networking.Nodes == nil {
		allErrs = append(allErrs, field.Required(fldPath.Child("nodes"), "a nodes CIDR must be provided for GCP shoots"))
	}

	if core.IsIPv6SingleStack(networking.IPFamilies) {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("ipFamilies"), networking.IPFamilies, "IPv6 single-stack networking is not supported"))
	}

	if networking.IPFamilies != nil && slices.Contains(networking.IPFamilies, core.IPFamilyIPv6) {
		allErrs = append(allErrs, validateIPv6(networking, fldPath)...)
	}

	return allErrs
}

// ValidateWorkers validates the workers of a Shoot.
func ValidateWorkers(workers []core.Worker, fldPath *field.Path) field.ErrorList {
	var (
		allErrs     = field.ErrorList{}
		labelCopies = make([]gcpworker.PoolLabelCopies, 0, len(workers))
	)

	for i, worker := range workers {
		workerFldPath := fldPath.Index(i)

		if worker.Volume == nil {
			allErrs = append(allErrs, field.Required(workerFldPath.Child("volume"), "must not be nil"))
		} else {
			allErrs = append(allErrs, validateVolume(worker.Volume, workerFldPath.Child("volume"))...)
		}

		if len(worker.Zones) == 0 {
			allErrs = append(allErrs, field.Required(workerFldPath.Child("zones"), "at least one zone must be configured"))
			continue
		}

		if len(worker.Zones) > math.MaxInt32 {
			allErrs = append(allErrs, field.Invalid(workerFldPath.Child("zones"), len(worker.Zones), "too many zones"))
		}

		// The GCP labels are rendered into the MachineClass once per disk and zone, so both counts must be bounded.
		poolLabels, err := workerPoolLabels(worker)
		if err != nil {
			allErrs = append(allErrs, field.InternalError(workerFldPath.Child("labels"), err))
			continue
		}
		gcpLabels := gcpworker.CountGCPLabels(poolLabels)
		if gcpLabels > gcpworker.MaxGCPLabels {
			allErrs = append(allErrs, field.Forbidden(workerFldPath.Child("labels"), gcpworker.TooManyLabelsMessage(gcpLabels)))
		}
		if len(worker.DataVolumes) > gcpworker.MaxDataVolumes {
			allErrs = append(allErrs, field.Forbidden(workerFldPath.Child("dataVolumes"), gcpworker.TooManyDataVolumesMessage(len(worker.DataVolumes))))
		}

		disks := len(worker.DataVolumes)
		if worker.Volume != nil {
			disks++
		}
		labelCopies = append(labelCopies, gcpworker.PoolLabelCopies{Name: worker.Name, Labels: gcpLabels, Disks: disks, Zones: len(worker.Zones)})
	}

	if err := gcpworker.ValidateLabelCopies(labelCopies); err != nil {
		allErrs = append(allErrs, field.Forbidden(fldPath, err.Error()))
	}

	return allErrs
}

// workerPoolLabels returns the labels of the worker pool as gardenlet writes them into the Worker resource, i.e. the
// user-specified labels plus the node labels managed by Gardener. All of them are propagated to the GCP VMs and disks.
func workerPoolLabels(worker core.Worker) (map[string]string, error) {
	v1beta1Worker := &gardencorev1beta1.Worker{}
	if err := gardencorev1beta1.Convert_core_Worker_To_v1beta1_Worker(&worker, v1beta1Worker, nil); err != nil {
		return nil, fmt.Errorf("could not convert worker pool: %w", err)
	}
	// Only the label keys matter for counting, the remaining parameters only influence label values.
	return gutil.NodeLabelsForWorkerPool(*v1beta1Worker, false, "", ""), nil
}

func validateVolume(vol *core.Volume, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	if vol.Type == nil {
		allErrs = append(allErrs, field.Required(fldPath.Child("type"), "must not be empty"))
	}
	if vol.Type != nil && *vol.Type == gcpworker.VolumeTypeScratch {
		allErrs = append(allErrs, field.Invalid(
			fldPath.Child("type"), gcpworker.VolumeTypeScratch, fmt.Sprintf("type %s is not allowed as boot disk", gcpworker.VolumeTypeScratch),
		))
	}
	if vol.VolumeSize == "" {
		allErrs = append(allErrs, field.Required(fldPath.Child("size"), "must not be empty"))
	}
	return allErrs
}

// ValidateWorkersUpdate validates updates on Workers.
func ValidateWorkersUpdate(oldWorkers, newWorkers []core.Worker, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	for i, newWorker := range newWorkers {
		workerFldPath := fldPath.Index(i)
		oldWorker := helper.FindWorkerByName(oldWorkers, newWorker.Name)

		if oldWorker != nil {
			if validationutils.ShouldEnforceImmutability(newWorker.Zones, oldWorker.Zones) {
				allErrs = append(allErrs, apivalidation.ValidateImmutableField(newWorker.Zones, oldWorker.Zones, workerFldPath.Child("zones"))...)
			}

			// Changing these fields will cause a change in the calculation of the WorkerPool hash. Currently machine-controller-manager does not provide an UpdateMachine call to update the
			// data volumes or provider config in-place. gardener-node-agent cannot update the provider config in-place either. So we disallow changing these fields if the update strategy is in-place.
			if helper.IsUpdateStrategyInPlace(newWorker.UpdateStrategy) {
				if !apiequality.Semantic.DeepEqual(newWorker.ProviderConfig, oldWorker.ProviderConfig) {
					allErrs = append(allErrs, field.Invalid(workerFldPath.Child("providerConfig"), newWorker.ProviderConfig, "providerConfig is immutable when update strategy is in-place"))
				}

				if !apiequality.Semantic.DeepEqual(newWorker.DataVolumes, oldWorker.DataVolumes) {
					allErrs = append(allErrs, field.Invalid(workerFldPath.Child("dataVolumes"), newWorker.DataVolumes, "dataVolumes are immutable when update strategy is in-place"))
				}
			}
		}
	}
	return allErrs
}

func decodeNetworkConfig(network *runtime.RawExtension) (map[string]interface{}, error) {
	var networkConfig map[string]interface{}
	if network == nil || network.Raw == nil {
		return map[string]interface{}{}, nil
	}
	if err := json.Unmarshal(network.Raw, &networkConfig); err != nil {
		return nil, err
	}
	return networkConfig, nil
}

func validateIPv6(networking *core.Networking, fldPath *field.Path) field.ErrorList {
	allErrs := field.ErrorList{}
	networkConfig, err := decodeNetworkConfig(networking.ProviderConfig)
	if err != nil {
		return append(allErrs, field.Invalid(fldPath.Child("providerConfig"), networking.ProviderConfig, fmt.Sprintf("failed to decode networking provider config: %v", err)))
	}

	if _, ok := networkConfig[overlayKey]; ok {
		if overlay, ok := networkConfig[overlayKey].(map[string]interface{}); ok {
			if enabled, ok := overlay[enabledKey].(bool); ok && enabled {
				allErrs = append(allErrs, field.Invalid(fldPath.Child("providerConfig").Child(overlayKey).Child(enabledKey), enabled, "overlay must be set to false in conjunction with IPv6"))
			}
		}
	} else {
		allErrs = append(allErrs, field.Invalid(fldPath.Child("ipFamilies"), networking.IPFamilies, "overlay must be set to false in conjunction with IPv6"))
	}

	return allErrs
}
