// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package infraflow

import (
	"context"
	"fmt"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"

	gcpclient "github.com/gardener/gardener-extension-provider-gcp/pkg/gcp/client"
	mockgcpclient "github.com/gardener/gardener-extension-provider-gcp/pkg/gcp/client/mock"
)

var _ = Describe("Infrastructure", func() {
	var ctrl *gomock.Controller

	BeforeEach(func() {
		ctrl = gomock.NewController(GinkgoT())
	})

	Describe("#ListKubernetesRoutes", func() {
		const (
			projectID          = "foo"
			network            = "bar"
			shootSeedNamespace = "shoot--proj--prod"
			// shoot in the same project whose namespace has shootSeedNamespace as prefix
			prefixShootSeedNamespace = "shoot--proj--prod-2"
		)

		var (
			ctx    context.Context
			client *mockgcpclient.MockComputeClient
		)

		BeforeEach(func() {
			ctx = context.TODO()
			client = mockgcpclient.NewMockComputeClient(ctrl)
		})

		instanceURL := func(name string) string {
			return fmt.Sprintf("https://www.googleapis.com/compute/v1/projects/%s/zones/zone-a/instances/%s", projectID, name)
		}
		route := func(name, instance string) *compute.Route {
			return &compute.Route{Name: name, Network: network, NextHopInstance: instanceURL(instance)}
		}
		expectListRoutes := func(routes ...*compute.Route) {
			client.EXPECT().ListRoutes(ctx, gomock.AssignableToTypeOf(gcpclient.RouteListOpts{})).
				DoAndReturn(func(_ context.Context, opts gcpclient.RouteListOpts) ([]*compute.Route, error) {
					Expect(opts.Filter).To(Equal(`network eq ".*(bar).*"`))
					var result []*compute.Route
					for _, r := range routes {
						if opts.ClientFilter(r) {
							result = append(result, r)
						}
					}
					return result, nil
				})
		}
		instance := func(name, technicalID string) *compute.Instance {
			return &compute.Instance{Name: name, Tags: &compute.Tags{Items: []string{technicalID, ClusterTag(technicalID), "kubernetes-io-role-node"}}}
		}

		It("should only return routes whose next hop instance belongs to the shoot", func() {
			var (
				ownInstance    = shootSeedNamespace + "-worker-z1-abc"
				prefixInstance = prefixShootSeedNamespace + "-worker-z1-abc"
				otherInstance  = "shoot--foo--other-worker-z1-abc"

				ownRoute    = route("shoot--proj--prod-uid1", ownInstance)
				prefixRoute = route("shoot--proj--prod-2-uid2", prefixInstance)
				otherRoute  = route("shoot--foo--other-uid3", otherInstance)
			)

			expectListRoutes(ownRoute, prefixRoute, otherRoute, &compute.Route{Name: "shoot--proj--prod-uid4", Network: network})
			client.EXPECT().GetInstance(ctx, "zone-a", ownInstance).Return(instance(ownInstance, shootSeedNamespace), nil)
			client.EXPECT().GetInstance(ctx, "zone-a", prefixInstance).Return(instance(prefixInstance, prefixShootSeedNamespace), nil)

			actual, err := ListKubernetesRoutes(ctx, client, network, shootSeedNamespace)

			Expect(err).NotTo(HaveOccurred())
			Expect(actual).To(ConsistOf(ownRoute))
		})

		It("should return routes whose next hop instance does not exist anymore", func() {
			goneRoute := route("shoot--proj--prod-uid1", shootSeedNamespace+"-worker-z1-gone")

			expectListRoutes(goneRoute)
			client.EXPECT().GetInstance(ctx, "zone-a", shootSeedNamespace+"-worker-z1-gone").
				Return(nil, &googleapi.Error{Code: http.StatusNotFound})

			actual, err := ListKubernetesRoutes(ctx, client, network, shootSeedNamespace)

			Expect(err).NotTo(HaveOccurred())
			Expect(actual).To(ConsistOf(goneRoute))
		})

		It("should not return routes whose next hop instance has no tags", func() {
			untaggedInstance := shootSeedNamespace + "-worker-z1-abc"

			expectListRoutes(route("shoot--proj--prod-uid1", untaggedInstance))
			client.EXPECT().GetInstance(ctx, "zone-a", untaggedInstance).Return(&compute.Instance{Name: untaggedInstance}, nil)

			actual, err := ListKubernetesRoutes(ctx, client, network, shootSeedNamespace)

			Expect(err).NotTo(HaveOccurred())
			Expect(actual).To(BeEmpty())
		})

		It("should fail if the next hop instance cannot be retrieved", func() {
			ownInstance := shootSeedNamespace + "-worker-z1-abc"

			expectListRoutes(route("shoot--proj--prod-uid1", ownInstance))
			client.EXPECT().GetInstance(ctx, "zone-a", ownInstance).Return(nil, &googleapi.Error{Code: http.StatusForbidden})

			_, err := ListKubernetesRoutes(ctx, client, network, shootSeedNamespace)

			Expect(err).To(HaveOccurred())
		})
	})

	Describe("#CreateRoutesListOpts", func() {
		const (
			network            = "bar"
			shootSeedNamespace = "shoot--proj--prod"
		)

		instanceURL := func(name string) string {
			return "https://www.googleapis.com/compute/v1/projects/foo/zones/zone-id/instances/" + name
		}
		networkURL := func(name string) string {
			return "https://www.googleapis.com/compute/v1/projects/foo/global/networks/" + name
		}

		DescribeTable("should only match routes of the given shoot in the given network",
			func(route *compute.Route, matcher OmegaMatcher) {
				Expect(CreateRoutesListOpts(network, shootSeedNamespace).ClientFilter(route)).To(matcher)
			},
			Entry("own route",
				&compute.Route{Name: "shoot--proj--prod-uid", Network: networkURL(network), NextHopInstance: instanceURL(shootSeedNamespace + "-worker-z1-abc")},
				BeTrue()),
			Entry("own route with truncated cluster name in route name",
				&compute.Route{Name: "shoot--proj--pr-uid", Network: networkURL(network), NextHopInstance: instanceURL(shootSeedNamespace + "-worker-z1-abc")},
				BeTrue()),
			Entry("route of shoot whose namespace has this namespace as prefix without delimiter",
				&compute.Route{Name: "shoot--proj--production-uid", Network: networkURL(network), NextHopInstance: instanceURL("shoot--proj--production-worker-z1-abc")},
				BeFalse()),
			Entry("route in network whose name has the network name as suffix",
				&compute.Route{Name: "shoot--proj--prod-uid", Network: networkURL("foo" + network), NextHopInstance: instanceURL(shootSeedNamespace + "-worker-z1-abc")},
				BeFalse()),
			Entry("route without shoot prefix",
				&compute.Route{Name: "default-route", Network: networkURL(network), NextHopInstance: instanceURL(shootSeedNamespace + "-worker-z1-abc")},
				BeFalse()),
			Entry("route without next hop instance",
				&compute.Route{Name: "shoot--proj--prod-uid", Network: networkURL(network)},
				BeFalse()),
		)
	})

	Describe("#DeleteFirewalls", func() {
		It("should delete all firewalls", func() {
			var (
				ctx           = context.TODO()
				firewallName  = fmt.Sprintf("%sfw", KubernetesFirewallNamePrefix)
				firewallRules = []*compute.Firewall{{Name: firewallName}}

				client = mockgcpclient.NewMockComputeClient(ctrl)
			)

			client.EXPECT().DeleteFirewallRule(ctx, firewallRules[0].Name).Return(nil)

			Expect(DeleteFirewalls(ctx, client, firewallRules)).To(Succeed())
		})
	})

	Describe("#DeleteRoutes", func() {
		It("should delete all routess", func() {
			var (
				ctx       = context.TODO()
				routeName = "shoot--foobar--gcp-2690fa98-450f-11e9-8ebe-ce2a79d67b14"
				routes    = []*compute.Route{{Name: routeName}}
				client    = mockgcpclient.NewMockComputeClient(ctrl)
			)

			client.EXPECT().DeleteRoute(ctx, routes[0].Name).Return(nil)

			Expect(DeleteRoutes(ctx, client, routes)).To(Succeed())
		})
	})
})
