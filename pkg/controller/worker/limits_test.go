// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package worker_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/gardener/gardener-extension-provider-gcp/pkg/controller/worker"
)

var _ = Describe("Limits", func() {
	Describe("#CountGCPLabels", func() {
		It("should count the system labels if no pool labels are given", func() {
			Expect(CountGCPLabels(nil)).To(Equal(2))
		})

		It("should count labels collapsing to the same GCP label once and ignore empty keys", func() {
			Expect(CountGCPLabels(map[string]string{
				"foo":  "a",
				"Foo":  "b",
				"1foo": "c",
				"name": "d",
				"123":  "e",
				"bar":  "f",
			})).To(Equal(4))
		})
	})

	Describe("#ValidateLabelCopies", func() {
		It("should allow label copies up to the limit", func() {
			// 64 × (128 + 1) × 3 = 24,768 copies per pool
			pool := PoolLabelCopies{Name: "pool", Labels: 64, Disks: 128, Zones: 3}
			Expect(pool.Copies()).To(Equal(24768))

			Expect(ValidateLabelCopies([]PoolLabelCopies{pool, pool, pool, pool})).To(Succeed())
		})

		It("should name the largest contributors if the limit is exceeded", func() {
			pools := []PoolLabelCopies{
				{Name: "small", Labels: 7, Disks: 2, Zones: 3},
				{Name: "pool-a", Labels: 64, Disks: 128, Zones: 3},
				{Name: "pool-b", Labels: 64, Disks: 128, Zones: 3},
				{Name: "pool-c", Labels: 64, Disks: 128, Zones: 2},
				{Name: "pool-d", Labels: 64, Disks: 128, Zones: 3},
				{Name: "pool-e", Labels: 64, Disks: 128, Zones: 3},
			}

			err := ValidateLabelCopies(pools)
			Expect(err).To(MatchError(And(
				ContainSubstring("(115647 label copies, at most 100000 allowed)"),
				ContainSubstring(`Largest contributors: "pool-a" (24768: 64 labels × (128 disks + 1) × 3 zones), "pool-b" (24768: `),
				ContainSubstring(`"pool-d" (24768: `),
				Not(ContainSubstring("pool-c")),
				Not(ContainSubstring("small")),
			)))
		})
	})
})
