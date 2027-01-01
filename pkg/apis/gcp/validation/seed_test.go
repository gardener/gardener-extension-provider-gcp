// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	apisgcp "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp"
)

var _ = Describe("Seed", func() {
	Describe("#ValidateSeedConfig", func() {
		var fldPath = field.NewPath("spec", "provider", "providerConfig")

		storageConfig := func(storage *apisgcp.SeedETCDStorage) *apisgcp.SeedConfig {
			return &apisgcp.SeedConfig{ETCD: &apisgcp.SeedETCD{Storage: storage}}
		}

		quantity := func(s string) *resource.Quantity {
			return ptr.To(resource.MustParse(s))
		}

		DescribeTable("valid configs",
			func(config *apisgcp.SeedConfig) {
				Expect(ValidateSeedConfig(config, fldPath)).To(BeEmpty())
			},
			Entry("nil config", nil),
			Entry("empty config", &apisgcp.SeedConfig{}),
			Entry("empty etcd", &apisgcp.SeedConfig{ETCD: &apisgcp.SeedETCD{}}),
			Entry("empty storage", storageConfig(&apisgcp.SeedETCDStorage{})),
			Entry("type only", storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("pd-ssd")})),
			Entry("hyperdisk with IOPS and throughput", storageConfig(&apisgcp.SeedETCDStorage{
				Type:                  ptr.To("hyperdisk-balanced"),
				ProvisionedIops:       ptr.To[int64](5000),
				ProvisionedThroughput: quantity("250Mi"),
			})),
			Entry("throughput as plain number of bytes", storageConfig(&apisgcp.SeedETCDStorage{
				Type:                  ptr.To("hyperdisk-balanced"),
				ProvisionedThroughput: quantity("262144000"),
			})),
		)

		DescribeTable("invalid configs",
			func(config *apisgcp.SeedConfig, errType field.ErrorType, errField string) {
				Expect(ValidateSeedConfig(config, fldPath)).To(ConsistOf(PointTo(MatchFields(IgnoreExtras, Fields{
					"Type":  Equal(errType),
					"Field": Equal(errField),
				}))))
			},
			Entry("empty type",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("")}),
				field.ErrorTypeRequired, "spec.provider.providerConfig.etcd.storage.type"),
			Entry("IOPS without type",
				storageConfig(&apisgcp.SeedETCDStorage{ProvisionedIops: ptr.To[int64](5000)}),
				field.ErrorTypeRequired, "spec.provider.providerConfig.etcd.storage.type"),
			Entry("throughput without type",
				storageConfig(&apisgcp.SeedETCDStorage{ProvisionedThroughput: quantity("1Gi")}),
				field.ErrorTypeRequired, "spec.provider.providerConfig.etcd.storage.type"),
			Entry("IOPS and throughput without type",
				storageConfig(&apisgcp.SeedETCDStorage{ProvisionedIops: ptr.To[int64](5000), ProvisionedThroughput: quantity("1Gi")}),
				field.ErrorTypeRequired, "spec.provider.providerConfig.etcd.storage.type"),
			Entry("zero IOPS",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("hyperdisk-balanced"), ProvisionedIops: ptr.To[int64](0)}),
				field.ErrorTypeInvalid, "spec.provider.providerConfig.etcd.storage.provisionedIops"),
			Entry("negative IOPS",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("hyperdisk-balanced"), ProvisionedIops: ptr.To[int64](-1)}),
				field.ErrorTypeInvalid, "spec.provider.providerConfig.etcd.storage.provisionedIops"),
			Entry("throughput without unit",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("hyperdisk-balanced"), ProvisionedThroughput: quantity("250")}),
				field.ErrorTypeInvalid, "spec.provider.providerConfig.etcd.storage.provisionedThroughput"),
			Entry("IOPS on pd-ssd",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("pd-ssd"), ProvisionedIops: ptr.To[int64](5000)}),
				field.ErrorTypeForbidden, "spec.provider.providerConfig.etcd.storage.provisionedIops"),
			Entry("throughput on pd-balanced",
				storageConfig(&apisgcp.SeedETCDStorage{Type: ptr.To("pd-balanced"), ProvisionedThroughput: quantity("250Mi")}),
				field.ErrorTypeForbidden, "spec.provider.providerConfig.etcd.storage.provisionedThroughput"),
		)
	})
})
