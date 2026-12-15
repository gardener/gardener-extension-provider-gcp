// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const (
	// MaxGCPLabels is the maximum number of labels GCP allows per resource. The worker pool labels are converted into
	// GCP labels on the VMs and disks and rendered into the MachineClass once per disk, so this also bounds the size of
	// the rendered MachineClass.
	MaxGCPLabels = 64
	// MaxDataVolumes is the maximum number of data volumes per worker pool. GCP allows at most 128 persistent disks per
	// instance, including the boot disk.
	MaxDataVolumes = 127
	// MaxLabelCopies is the maximum number of label copies rendered into the MachineClasses of all worker pools.
	// The GCP labels of a pool are copied onto every disk and the MachineClass itself, once per zone.
	// With at most ~140 bytes per label, this bounds the labels in the rendered machineclass chart to ~14 MB.
	MaxLabelCopies = 100_000

	// maxReportedPools is the number of largest pools named in the error message if MaxLabelCopies is exceeded.
	maxReportedPools = 3
)

// systemGCPLabelKeys are the GCP labels which are always added to the VMs and disks of a worker pool, see getGCPPoolLabels.
var systemGCPLabelKeys = []string{"name", "k8s-cluster-name"}

// CountGCPLabels returns the number of GCP labels the VMs and disks of a worker pool with the given labels get,
// i.e. the pool labels converted to GCP's format plus the labels which are always added by the extension.
// The pool labels must include the node labels managed by Gardener, as in the Worker resource.
func CountGCPLabels(poolLabels map[string]string) int {
	keys := make(map[string]struct{}, len(poolLabels)+len(systemGCPLabelKeys))
	for _, k := range systemGCPLabelKeys {
		keys[k] = struct{}{}
	}
	for k := range poolLabels {
		if key := SanitizeGcpLabel(k); key != "" {
			keys[key] = struct{}{}
		}
	}
	return len(keys)
}

// TooManyLabelsMessage returns the error message for a worker pool whose labels result in more than MaxGCPLabels GCP labels.
// count is the number of GCP labels as returned by CountGCPLabels.
func TooManyLabelsMessage(count int) string {
	return fmt.Sprintf("the VMs and disks of the worker pool would get %d GCP labels, but GCP allows at most %d. "+
		"They consist of the worker pool labels, the node labels added by Gardener (e.g. worker.gardener.cloud/pool) and %d labels added by the GCP extension, "+
		"counted after converting the label keys to GCP's format. Remove worker pool labels",
		count, MaxGCPLabels, len(systemGCPLabelKeys))
}

// TooManyDataVolumesMessage returns the error message for a worker pool with more than MaxDataVolumes data volumes.
func TooManyDataVolumesMessage(count int) string {
	return fmt.Sprintf("at most %d data volumes are allowed per worker pool (GCP allows 128 persistent disks per instance including the boot disk), got %d",
		MaxDataVolumes, count)
}

// PoolLabelCopies describes how often the GCP labels of a worker pool are copied into the rendered MachineClasses.
type PoolLabelCopies struct {
	// Name is the name of the worker pool.
	Name string
	// Labels is the number of GCP labels of the worker pool, see CountGCPLabels.
	Labels int
	// Disks is the number of disks of the worker pool's machines (boot disk plus data volumes).
	Disks int
	// Zones is the number of zones of the worker pool.
	Zones int
}

// Copies returns the number of label copies the worker pool renders: the labels are copied onto every disk and
// the MachineClass itself, and there is one MachineClass per zone.
func (p PoolLabelCopies) Copies() int {
	return p.Labels * (p.Disks + 1) * p.Zones
}

// ValidateLabelCopies returns an error naming the largest contributors if the worker pools together render more than
// MaxLabelCopies label copies.
func ValidateLabelCopies(pools []PoolLabelCopies) error {
	total := 0
	for _, p := range pools {
		total += p.Copies()
	}
	if total <= MaxLabelCopies {
		return nil
	}

	largest := slices.SortedStableFunc(slices.Values(pools), func(a, b PoolLabelCopies) int {
		return cmp.Compare(b.Copies(), a.Copies())
	})
	contributors := make([]string, 0, maxReportedPools)
	for _, p := range largest[:min(maxReportedPools, len(largest))] {
		contributors = append(contributors, fmt.Sprintf("%q (%d: %d labels × (%d disks + 1) × %d zones)", p.Name, p.Copies(), p.Labels, p.Disks, p.Zones))
	}

	return fmt.Errorf("the worker pools would generate machine classes that are too large (%d label copies, at most %d allowed). "+
		"Each pool's labels are copied onto every disk and the machine class itself, in every zone. Largest contributors: %s. "+
		"Reduce labels, data volumes or zones in these pools, or remove worker pools",
		total, MaxLabelCopies, strings.Join(contributors, ", "))
}
