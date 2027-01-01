// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package validation_test

import (
	"fmt"

	"github.com/gardener/gardener/pkg/apis/core"
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	gutil "github.com/gardener/gardener/pkg/utils/gardener"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	. "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp/validation"
	gcpworker "github.com/gardener/gardener-extension-provider-gcp/pkg/controller/worker"
)

var _ = Describe("Shoot validation", func() {
	Describe("#ValidateNetworking", func() {
		networkingPath := field.NewPath("spec", "networking")

		It("should return no error because nodes CIDR was provided", func() {
			networking := &core.Networking{
				Nodes: ptr.To("1.2.3.4/5"),
			}

			errorList := ValidateNetworking(networking, networkingPath)

			Expect(errorList).To(BeEmpty())
		})

		It("should return an error because no nodes CIDR was provided", func() {
			networking := &core.Networking{}

			errorList := ValidateNetworking(networking, networkingPath)

			Expect(errorList).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeRequired),
					"Field": Equal("spec.networking.nodes"),
				})),
			))
		})

		Describe("dual-stack", func() {
			var (
				networking *core.Networking
			)

			BeforeEach(func() {
				networking = &core.Networking{
					Nodes: ptr.To("1.2.3.4/5"),
					IPFamilies: []core.IPFamily{
						core.IPFamilyIPv4,
						core.IPFamilyIPv6,
					},
				}
			})

			It("should pass dual-stack", func() {
				networking.ProviderConfig = &runtime.RawExtension{
					Raw: []byte(`{"overlay":{"enabled":false}}`),
				}

				errorList := ValidateNetworking(networking, networkingPath)

				Expect(errorList).To(BeEmpty())
			})

			It("should deny with dual-stack networking and overlay explicitly enabled", func() {
				networking.ProviderConfig = &runtime.RawExtension{
					Raw: []byte(`{"overlay":{"enabled":true}}`),
				}

				errorList := ValidateNetworking(networking, networkingPath)
				Expect(errorList).To(ConsistOf(PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("spec.networking.providerConfig.overlay.enabled"),
				}))))
			})

			It("should deny with dual-stack networking and overlay implicitly enabled", func() {
				networking.ProviderConfig = &runtime.RawExtension{
					Raw: []byte(`{}`),
				}
				errorList := ValidateNetworking(networking, networkingPath)
				Expect(errorList).To(ConsistOf(PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("spec.networking.ipFamilies"),
				}))))
			})
		})
	})
	Describe("#ValidateWorkers", func() {
		It("should pass successfully", func() {
			workers := []core.Worker{
				{
					Name: "foo",
					Volume: &core.Volume{
						Type:       ptr.To("some-type"),
						VolumeSize: "40Gi",
					},
					Zones: []string{"zone1"},
				},
				{
					Name: "bar",
					Volume: &core.Volume{
						Type:       ptr.To("some-type"),
						VolumeSize: "40Gi",
					},
					Zones: []string{"zone1"},
				},
			}

			errorList := ValidateWorkers(workers, field.NewPath(""))

			Expect(errorList).To(BeEmpty())
		})

		It("should fail without at least one zone", func() {
			workers := []core.Worker{
				{
					Name: "bar",
					Volume: &core.Volume{
						Type:       ptr.To("some-type"),
						VolumeSize: "40Gi",
					},
					Zones: []string{},
				},
			}

			errorList := ValidateWorkers(workers, field.NewPath("workers"))

			Expect(errorList).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeRequired),
					"Field": Equal("workers[0].zones"),
				})),
			))
		})
	})

	Describe("#ValidateWorkers label and data volume limits", func() {
		newWorker := func(name string, dataVolumeCount int, zones ...string) core.Worker {
			w := core.Worker{
				Name:   name,
				Labels: map[string]string{},
				Volume: &core.Volume{
					Type:       ptr.To("some-type"),
					VolumeSize: "40Gi",
				},
				Zones: zones,
			}
			for i := range dataVolumeCount {
				w.DataVolumes = append(w.DataVolumes, core.DataVolume{Name: fmt.Sprintf("dv%d", i), VolumeSize: "10Gi"})
			}
			return w
		}

		addLabels := func(w *core.Worker, count int) {
			for i := range count {
				w.Labels[fmt.Sprintf("label%d", i)] = "value"
			}
		}

		// reservedLabels returns the number of GCP labels the worker pool gets without user-specified labels,
		// i.e. the node labels managed by Gardener plus the labels added by the GCP extension.
		reservedLabels := func(w core.Worker) int {
			w.Labels = nil
			v1beta1Worker := &gardencorev1beta1.Worker{}
			Expect(gardencorev1beta1.Convert_core_Worker_To_v1beta1_Worker(&w, v1beta1Worker, nil)).To(Succeed())
			return gcpworker.CountGCPLabels(gutil.NodeLabelsForWorkerPool(*v1beta1Worker, false, "", ""))
		}

		// newMaxWorker returns a worker pool with the maximum number of user-specified labels and data volumes.
		newMaxWorker := func(name string, zones ...string) core.Worker {
			w := newWorker(name, gcpworker.MaxDataVolumes, zones...)
			addLabels(&w, gcpworker.MaxGCPLabels-reservedLabels(w))
			return w
		}

		It("should allow the maximum number of labels and data volumes", func() {
			workers := []core.Worker{newMaxWorker("foo", "zone1")}

			Expect(ValidateWorkers(workers, field.NewPath("workers"))).To(BeEmpty())
		})

		It("should not count labels which collapse to the same GCP label twice", func() {
			w := newMaxWorker("foo", "zone1")
			w.Labels["LABEL0"] = "value"
			w.Labels["1label1"] = "value"
			w.Labels["name"] = "value"
			w.Labels["Worker.Gardener.Cloud/Pool"] = "value"

			Expect(ValidateWorkers([]core.Worker{w}, field.NewPath("workers"))).To(BeEmpty())
		})

		It("should count the node labels added by Gardener for container runtimes", func() {
			w := newMaxWorker("foo", "zone1")
			reservedWithoutCRI := reservedLabels(w)
			w.CRI = &core.CRI{Name: core.CRINameContainerD, ContainerRuntimes: []core.ContainerRuntime{{Type: "gvisor"}}}
			additionalLabels := reservedLabels(w) - reservedWithoutCRI
			Expect(additionalLabels).To(BeNumerically(">", 0))

			Expect(ValidateWorkers([]core.Worker{w}, field.NewPath("workers"))).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeForbidden),
					"Field":  Equal("workers[0].labels"),
					"Detail": ContainSubstring(fmt.Sprintf("would get %d GCP labels, but GCP allows at most 64", gcpworker.MaxGCPLabels+additionalLabels)),
				})),
			))
		})

		It("should forbid too many labels and data volumes", func() {
			w := newWorker("foo", gcpworker.MaxDataVolumes+1, "zone1")
			addLabels(&w, gcpworker.MaxGCPLabels-reservedLabels(w)+1)

			Expect(ValidateWorkers([]core.Worker{w}, field.NewPath("workers"))).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeForbidden),
					"Field":  Equal("workers[0].labels"),
					"Detail": ContainSubstring("would get 65 GCP labels, but GCP allows at most 64"),
				})),
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeForbidden),
					"Field":  Equal("workers[0].dataVolumes"),
					"Detail": ContainSubstring("at most 127 data volumes are allowed per worker pool"),
				})),
			))
		})

		It("should allow four maximum-sized worker pools in three zones", func() {
			var workers []core.Worker
			for i := range 4 {
				workers = append(workers, newMaxWorker(fmt.Sprintf("pool%d", i), "zone1", "zone2", "zone3"))
			}

			Expect(ValidateWorkers(workers, field.NewPath("workers"))).To(BeEmpty())
		})

		It("should forbid worker pools which together render too many label copies", func() {
			var workers []core.Worker
			for i := range 5 {
				workers = append(workers, newMaxWorker(fmt.Sprintf("pool%d", i), "zone1", "zone2", "zone3"))
			}

			// 5 pools × 64 labels × (128 disks + 1) × 3 zones
			Expect(ValidateWorkers(workers, field.NewPath("workers"))).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeForbidden),
					"Field":  Equal("workers"),
					"Detail": ContainSubstring("123840 label copies, at most 100000 allowed"),
				})),
			))
		})
	})

	Describe("#ValidateWorkersUpdate", func() {
		var workers []core.Worker
		BeforeEach(func() {
			workers = []core.Worker{
				{
					Name: "foo",
					Volume: &core.Volume{
						Type:       ptr.To("some-type"),
						VolumeSize: "40Gi",
					},
					Zones: []string{"zone1", "zone2"},
				},
				{
					Name: "bar",
					Volume: &core.Volume{
						Type:       ptr.To("some-type"),
						VolumeSize: "40Gi",
					},
					Zones: []string{"zone1", "zone2"},
				},
			}
		})

		It("should pass because workers are unchanged", func() {
			newWorkers := copyWorkers(workers)
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(BeEmpty())
		})

		It("should allow adding workers", func() {
			newWorkers := append(workers[:0:0], workers...)
			workers = workers[:1]
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(BeEmpty())
		})

		It("should allow adding a zone to a worker", func() {
			newWorkers := copyWorkers(workers)
			newWorkers[0].Zones = append(newWorkers[0].Zones, "another-zone")
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(BeEmpty())
		})

		It("should forbid removing a zone from a worker", func() {
			newWorkers := copyWorkers(workers)
			newWorkers[1].Zones = newWorkers[1].Zones[1:]
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("workers[1].zones"),
				})),
			))
		})

		It("should forbid changing the zone order", func() {
			newWorkers := copyWorkers(workers)
			newWorkers[0].Zones[0] = workers[0].Zones[1]
			newWorkers[0].Zones[1] = workers[0].Zones[0]
			newWorkers[1].Zones[0] = workers[1].Zones[1]
			newWorkers[1].Zones[1] = workers[1].Zones[0]
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("workers[0].zones"),
				})),
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("workers[1].zones"),
				})),
			))
		})

		It("should forbid adding a zone while changing an existing one", func() {
			newWorkers := copyWorkers(workers)
			newWorkers = append(newWorkers, core.Worker{Name: "worker3", Zones: []string{"zone1"}})
			newWorkers[1].Zones[0] = workers[1].Zones[1]
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(field.ErrorTypeInvalid),
					"Field": Equal("workers[1].zones"),
				})),
			))
		})

		It("should forbid changing the providerConfig if the update strategy is in-place", func() {
			workers[0].UpdateStrategy = ptr.To(core.AutoInPlaceUpdate)
			workers[0].ProviderConfig = &runtime.RawExtension{
				Raw: []byte(`{"foo":"bar"}`),
			}

			workers[1].Name = "worker2"
			workers[1].UpdateStrategy = ptr.To(core.ManualInPlaceUpdate)
			workers[1].ProviderConfig = &runtime.RawExtension{
				Raw: []byte(`{"zoo":"dash"}`),
			}

			// provider config changed but update strategy is not in-place
			workers = append(workers, core.Worker{
				Name:           "worker3",
				UpdateStrategy: ptr.To(core.AutoRollingUpdate),
				ProviderConfig: &runtime.RawExtension{
					Raw: []byte(`{"bar":"foo"}`),
				},
			})

			// no change in provider config
			workers = append(workers, core.Worker{
				Name:           "worker4",
				UpdateStrategy: ptr.To(core.AutoInPlaceUpdate),
				ProviderConfig: &runtime.RawExtension{
					Raw: []byte(`{"bar":"foo"}`),
				},
			})

			newWorkers := copyWorkers(workers)
			newWorkers[0].ProviderConfig = &runtime.RawExtension{
				Raw: []byte(`{"foo":"baz"}`),
			}
			newWorkers[1].ProviderConfig = &runtime.RawExtension{
				Raw: []byte(`{"zoo":"bash"}`),
			}
			newWorkers[2].ProviderConfig = &runtime.RawExtension{
				Raw: []byte(`{"bar":"baz"}`),
			}

			Expect(ValidateWorkersUpdate(workers, newWorkers, field.NewPath("spec", "provider", "workers"))).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeInvalid),
					"Field":  Equal("spec.provider.workers[0].providerConfig"),
					"Detail": Equal("providerConfig is immutable when update strategy is in-place"),
				})),
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeInvalid),
					"Field":  Equal("spec.provider.workers[1].providerConfig"),
					"Detail": Equal("providerConfig is immutable when update strategy is in-place"),
				})),
			))
		})

		It("should forbid changing the data volumes if the update strategy is in-place", func() {
			workers[0].UpdateStrategy = ptr.To(core.AutoInPlaceUpdate)
			workers[0].DataVolumes = []core.DataVolume{
				{
					Name:       "foo",
					VolumeSize: "20Gi",
					Type:       ptr.To("foo"),
				},
			}

			workers[1].Name = "worker2"
			workers[1].UpdateStrategy = ptr.To(core.ManualInPlaceUpdate)
			workers[1].DataVolumes = []core.DataVolume{
				{
					Name:       "bar",
					VolumeSize: "30Gi",
					Type:       ptr.To("bar"),
				},
			}

			newWorkers := copyWorkers(workers)
			newWorkers[0].DataVolumes = []core.DataVolume{
				{
					Name:       "baz",
					VolumeSize: "40Gi",
					Type:       ptr.To("baz"),
				},
			}
			newWorkers[1].DataVolumes = []core.DataVolume{
				{
					Name:       "qux",
					VolumeSize: "50Gi",
					Type:       ptr.To("qux"),
				},
			}

			Expect(ValidateWorkersUpdate(workers, newWorkers, field.NewPath("spec", "provider", "workers"))).To(ConsistOf(
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeInvalid),
					"Field":  Equal("spec.provider.workers[0].dataVolumes"),
					"Detail": Equal("dataVolumes are immutable when update strategy is in-place"),
				})),
				PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":   Equal(field.ErrorTypeInvalid),
					"Field":  Equal("spec.provider.workers[1].dataVolumes"),
					"Detail": Equal("dataVolumes are immutable when update strategy is in-place"),
				})),
			))
		})

		It("should allow adding in-place workers", func() {
			newWorkers := append(workers[:0:0], workers...)
			newWorkers[1].UpdateStrategy = ptr.To(core.AutoInPlaceUpdate)
			workers = workers[:1]
			errorList := ValidateWorkersUpdate(workers, newWorkers, field.NewPath("workers"))
			Expect(errorList).To(BeEmpty())
		})
	})
})
