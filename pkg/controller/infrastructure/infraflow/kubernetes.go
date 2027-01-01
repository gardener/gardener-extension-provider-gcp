// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package infraflow

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"google.golang.org/api/compute/v1"

	gcpclient "github.com/gardener/gardener-extension-provider-gcp/pkg/gcp/client"
)

// KubernetesFirewallNamePrefix is the name prefix that Kubernetes related firewall rules have.
const (
	KubernetesFirewallNamePrefix string = "k8s"
	ShootPrefix                  string = "shoot--"
)

// CreateRoutesListOpts creates the RouteListOpts options.
func CreateRoutesListOpts(network, shootSeedNamespace string) gcpclient.RouteListOpts {
	return gcpclient.RouteListOpts{
		ClientFilter: func(route *compute.Route) bool {
			// The route name is not matched against the full shoot namespace since the CCM truncates the
			// cluster name in route names.
			if !strings.HasPrefix(route.Name, ShootPrefix) || !isNetwork(route.Network, network) {
				return false
			}
			// Instances are named <shootSeedNamespace>-<pool>-... This is only a pre-filter: a shoot whose namespace
			// extends this one with a dash (e.g. shoot--proj--prod vs. shoot--proj--prod-2) still matches, so callers
			// must verify ownership of the next hop instance (see ListKubernetesRoutes).
			return strings.HasPrefix(path.Base(route.NextHopInstance), shootSeedNamespace+"-")
		},
	}
}

// isNetwork reports whether the given network URL (or plain name) refers to the network with the given name.
func isNetwork(networkURL, name string) bool {
	return path.Base(networkURL) == name
}

// ListKubernetesRoutes returns a list of all routes within the shoot network whose next hop instance belongs to the shoot.
// A route is considered to belong to the shoot if its next hop instance carries the shoot's cluster tag or does not exist
// anymore. Name-based matching alone is not sufficient, since the namespace of one shoot can be a string prefix of the
// namespace of another shoot (e.g. shoot--proj--prod and shoot--proj--prod-2) in the same VPC.
func ListKubernetesRoutes(ctx context.Context, client gcpclient.ComputeClient, network, shootSeedNamespace string) ([]*compute.Route, error) {
	opts := CreateRoutesListOpts(network, shootSeedNamespace)
	opts.Filter = fmt.Sprintf(`network eq ".*(%s).*"`, network)
	candidates, err := client.ListRoutes(ctx, opts)
	if err != nil {
		return nil, err
	}

	var routes []*compute.Route
	for _, route := range candidates {
		owned, err := isRouteOwnedByShoot(ctx, client, route, shootSeedNamespace)
		if err != nil {
			return nil, err
		}
		if owned {
			routes = append(routes, route)
		}
	}
	return routes, nil
}

// isRouteOwnedByShoot checks whether the next hop instance of the route belongs to the given shoot. Routes whose next
// hop instance does not exist anymore are considered owned, since they do not carry any traffic and need to be cleaned up.
func isRouteOwnedByShoot(ctx context.Context, client gcpclient.ComputeClient, route *compute.Route, shootSeedNamespace string) (bool, error) {
	zone, instanceName, err := parseInstanceURL(route.NextHopInstance)
	if err != nil {
		return false, err
	}

	instance, err := client.GetInstance(ctx, zone, instanceName)
	if err != nil {
		if gcpclient.IsErrorCode(err, http.StatusNotFound) {
			return true, nil
		}
		return false, fmt.Errorf("failed to get next hop instance of route %s: %w", route.Name, err)
	}

	if instance.Tags == nil {
		return false, nil
	}
	return slices.Contains(instance.Tags.Items, ClusterTag(shootSeedNamespace)), nil
}

// ClusterTag returns the network tag that all instances of the given shoot carry.
func ClusterTag(shootSeedNamespace string) string {
	return "kubernetes-io-cluster-" + shootSeedNamespace
}

// parseInstanceURL extracts zone and name from an instance URL like .../zones/<zone>/instances/<name>.
func parseInstanceURL(instanceURL string) (string, string, error) {
	parts := strings.Split(instanceURL, "/")
	if len(parts) < 4 || parts[len(parts)-4] != "zones" || parts[len(parts)-2] != "instances" {
		return "", "", fmt.Errorf("unexpected instance URL %q", instanceURL)
	}
	return parts[len(parts)-3], parts[len(parts)-1], nil
}

// DeleteFirewalls deletes the firewalls with the given names in the given project.
//
// If a deletion fails, it immediately returns the error of that deletion.
func DeleteFirewalls(ctx context.Context, client gcpclient.ComputeClient, firewalls []*compute.Firewall) error {
	for _, firewall := range firewalls {
		if err := client.DeleteFirewallRule(ctx, firewall.Name); err != nil {
			return err
		}
	}
	return nil
}

// DeleteRoutes deletes the route entries with the given names in the given project.
//
// If a deletion fails, it immediately returns the error of that deletion.
func DeleteRoutes(ctx context.Context, client gcpclient.ComputeClient, routes []*compute.Route) error {
	for _, route := range routes {
		if err := client.DeleteRoute(ctx, route.Name); err != nil {
			return err
		}
	}
	return nil
}
