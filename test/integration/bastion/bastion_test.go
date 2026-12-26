// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package bastion_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gardener/gardener/extensions/pkg/controller"
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	extensionsv1alpha1 "github.com/gardener/gardener/pkg/apis/extensions/v1alpha1"
	"github.com/gardener/gardener/pkg/extensions"
	"github.com/gardener/gardener/pkg/logger"
	gardenerutils "github.com/gardener/gardener/pkg/utils"
	"github.com/go-logr/logr"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	apisgcp "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp"
	gcpinstall "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp/install"
	gcpv1alpha1 "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp/v1alpha1"
	bastionctrl "github.com/gardener/gardener-extension-provider-gcp/pkg/controller/bastion"
	"github.com/gardener/gardener-extension-provider-gcp/pkg/gcp"
	gcpclient "github.com/gardener/gardener-extension-provider-gcp/pkg/gcp/client"
)

const (
	imageName         = "gardenLinux"
	workersSubnetCIDR = "10.250.0.0/16"
	userDataConst     = "#!/bin/bash -eu"
)

var (
	serviceAccount = flag.String("service-account", "", "Service account containing credentials for the GCP API")
	region         = flag.String("region", "", "GCP region")
)

func validateFlags() {
	if len(*serviceAccount) == 0 {
		panic("--service-account flag is not specified")
	}
	if len(*region) == 0 {
		panic("--region flag is not specified")
	}
}

var (
	ctx              context.Context
	log              logr.Logger
	project          string
	computeService   *compute.Service
	gcpComputeClient gcpclient.ComputeClient
	testEnv          *envtest.Environment
	mgrCancel        context.CancelFunc
	c                client.Client
)

var _ = BeforeSuite(func() {
	ctx = context.Background()
	repoRoot := filepath.Join("..", "..", "..")

	// enable manager logs
	logf.SetLogger(logger.MustNewZapLogger(logger.DebugLevel, logger.FormatJSON, zap.WriteTo(GinkgoWriter)))

	log = logf.Log.WithName("bastion-test")

	DeferCleanup(func() {
		defer func() {
			By("stopping manager")
			mgrCancel()
		}()

		By("stopping test environment")
		Expect(testEnv.Stop()).To(Succeed())
	})

	By("starting test environment")
	testEnv = &envtest.Environment{
		UseExistingCluster: ptr.To(true),
		CRDInstallOptions: envtest.CRDInstallOptions{
			Paths: []string{
				filepath.Join(repoRoot, "example", "20-crd-extensions.gardener.cloud_bastions.yaml"),
				filepath.Join(repoRoot, "example", "20-crd-extensions.gardener.cloud_clusters.yaml"),
				filepath.Join(repoRoot, "example", "20-crd-extensions.gardener.cloud_infrastructures.yaml"),
			},
		},
	}

	cfg, err := testEnv.Start()
	Expect(err).ToNot(HaveOccurred())
	Expect(cfg).ToNot(BeNil())

	By("setup manager")
	mgr, err := manager.New(cfg, manager.Options{
		Metrics: server.Options{
			BindAddress: "0",
		},
	})
	Expect(err).ToNot(HaveOccurred())

	Expect(extensionsv1alpha1.AddToScheme(mgr.GetScheme())).To(Succeed())
	Expect(gcpinstall.AddToScheme(mgr.GetScheme())).To(Succeed())

	Expect(bastionctrl.AddToManager(ctx, mgr)).To(Succeed())

	var mgrContext context.Context
	mgrContext, mgrCancel = context.WithCancel(ctx)

	By("start manager")
	go func() {
		err := mgr.Start(mgrContext)
		Expect(err).NotTo(HaveOccurred())
	}()

	// test client should be uncached and independent of the tested manager
	c, err = client.New(cfg, client.Options{
		Scheme: mgr.GetScheme(),
		Mapper: mgr.GetRESTMapper(),
	})
	Expect(err).NotTo(HaveOccurred())
	Expect(c).NotTo(BeNil())

	flag.Parse()
	validateFlags()

	sa, err := gcp.GetCredentialsConfigFromJSON([]byte(*serviceAccount))
	project = sa.ProjectID
	Expect(err).NotTo(HaveOccurred())
	computeService, err = compute.NewService(ctx, option.WithCredentialsJSON([]byte(*serviceAccount)), option.WithScopes(compute.CloudPlatformScope))
	Expect(err).NotTo(HaveOccurred())
	gcpComputeClient, err = gcpclient.NewComputeClient(ctx, sa)
	Expect(err).NotTo(HaveOccurred())
})

var _ = Describe("Bastion tests", func() {
	DescribeTable("should successfully create and delete with different CloudProfile formats",
		func(createCloudProfileFunc func() *gardencorev1beta1.CloudProfile, testDescription string) {
			By(fmt.Sprintf("testing with %s", testDescription))

			By("generating randomized test resource identifiers")
			randString, err := randomString()
			Expect(err).NotTo(HaveOccurred())

			name := fmt.Sprintf("gcp-bastion-it--%s", randString)
			networkName := name + "-network"
			routerName := name + "-cloud-router"
			subnetName := name + "-nodes"

			infrastructure := createInfrastructure(name)
			infraStatus := createInfrastructureStatus(networkName, subnetName)

			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cloudprovider",
					Namespace: name,
				},
				Data: map[string][]byte{
					gcp.ServiceAccountJSONField: []byte(*serviceAccount),
				},
			}

			myPublicIP, err := getMyPublicIPWithMask()
			Expect(err).ToNot(HaveOccurred())

			// Create fresh cluster objects with the specified CloudProfile format
			cloudProfile := createCloudProfileFunc()
			infrastructureConfig := createInfrastructureConfig()
			infrastructureConfigJSON, _ := json.Marshal(&infrastructureConfig)
			shoot := createShoot(name, infrastructureConfigJSON)
			shootJSON, _ := json.Marshal(shoot)
			cloudProfileJSON, _ := json.Marshal(cloudProfile)

			testExtensionsCluster := &extensionsv1alpha1.Cluster{
				ObjectMeta: metav1.ObjectMeta{
					Name: name,
				},
				Spec: extensionsv1alpha1.ClusterSpec{
					CloudProfile: runtime.RawExtension{
						Object: cloudProfile,
						Raw:    cloudProfileJSON,
					},
					Seed: &runtime.RawExtension{
						Raw: []byte("{}"),
					},
					Shoot: runtime.RawExtension{
						Object: shoot,
						Raw:    shootJSON,
					},
				},
			}

			testControllerCluster := &controller.Cluster{
				ObjectMeta:   metav1.ObjectMeta{Name: name},
				Shoot:        shoot,
				CloudProfile: cloudProfile,
			}

			testBastion, testOptions := createBastion(ctx, testControllerCluster, name, project, networkName, subnetName, myPublicIP)

			By("setup Infrastructure")
			err = prepareNewNetwork(ctx, log, project, computeService, networkName, routerName, subnetName)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() {
				cleanupErr := teardownNetwork(ctx, log, project, computeService, networkName, routerName, subnetName)
				Expect(cleanupErr).NotTo(HaveOccurred())
			})

			By("create namespace for test execution")
			setupEnvironmentObjects(ctx, c, namespace(name), secret, testExtensionsCluster, infrastructure, infraStatus)
			DeferCleanup(func() {
				teardownShootEnvironment(ctx, c, namespace(name), secret, testExtensionsCluster, infrastructure)
			})

			By("setup bastion")
			err = c.Create(ctx, testBastion)
			Expect(err).NotTo(HaveOccurred())

			DeferCleanup(func() {
				teardownBastion(ctx, log, c, testBastion)

				By("verify bastion deletion")
				verifyDeletion(ctx, project, computeService, testOptions)
			})

			By("wait until bastion is reconciled")
			Expect(extensions.WaitUntilExtensionObjectReady(
				ctx,
				c,
				log,
				testBastion,
				extensionsv1alpha1.BastionResource,
				15*time.Second,
				60*time.Second,
				5*time.Minute,
				nil,
			)).To(Succeed())

			time.Sleep(60 * time.Second)
			verifyPort22IsOpen(ctx, c, testBastion)
			verifyPort42IsClosed(ctx, c, testBastion)

			By("verify cloud resources")
			verifyCreation(ctx, project, myPublicIP, computeService, testOptions)
		},
		Entry("with legacy architecture field format", createCloudProfileLegacy, "legacy architecture field"),
		Entry("with capability-based format", createCloudProfileWithCapabilities, "capability-based format"),
	)

	It("should successfully create and delete a bastion in BYO network mode", func() {
		By("generating randomized test resource identifiers")
		randString, err := randomString()
		Expect(err).NotTo(HaveOccurred())

		name := fmt.Sprintf("gcp-bastion-byo-it--%s", randString)
		networkName := name + "-network"
		routerName := name + "-cloud-router"
		subnetName := name + "-nodes"

		infrastructure := createInfrastructure(name)
		infraStatus := createInfrastructureStatus(networkName, subnetName)

		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "cloudprovider",
				Namespace: name,
			},
			Data: map[string][]byte{
				gcp.ServiceAccountJSONField: []byte(*serviceAccount),
			},
		}

		myPublicIP, err := getMyPublicIPWithMask()
		Expect(err).ToNot(HaveOccurred())

		cloudProfile := createCloudProfileWithCapabilities()
		// BYO mode: Workers is empty, SubnetWorkers references the pre-existing subnet by name.
		// The bastion actuator must look up the CIDR via the GCP API instead of reading it from the config.
		infrastructureConfig := createInfrastructureConfigBYO(subnetName)
		infrastructureConfigJSON, err := json.Marshal(&infrastructureConfig)
		Expect(err).NotTo(HaveOccurred())
		shoot := createShoot(name, infrastructureConfigJSON)
		shootJSON, _ := json.Marshal(shoot)
		cloudProfileJSON, _ := json.Marshal(cloudProfile)

		testExtensionsCluster := &extensionsv1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
			},
			Spec: extensionsv1alpha1.ClusterSpec{
				CloudProfile: runtime.RawExtension{
					Object: cloudProfile,
					Raw:    cloudProfileJSON,
				},
				Seed: &runtime.RawExtension{
					Raw: []byte("{}"),
				},
				Shoot: runtime.RawExtension{
					Object: shoot,
					Raw:    shootJSON,
				},
			},
		}

		testControllerCluster := &controller.Cluster{
			ObjectMeta:   metav1.ObjectMeta{Name: name},
			Shoot:        shoot,
			CloudProfile: cloudProfile,
		}

		By("setup Infrastructure")
		err = prepareNewNetwork(ctx, log, project, computeService, networkName, routerName, subnetName)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			cleanupErr := teardownNetwork(ctx, log, project, computeService, networkName, routerName, subnetName)
			Expect(cleanupErr).NotTo(HaveOccurred())
		})

		testBastion, testOptions := createBastion(ctx, testControllerCluster, name, project, networkName, subnetName, myPublicIP)

		By("create namespace for test execution")
		setupEnvironmentObjects(ctx, c, namespace(name), secret, testExtensionsCluster, infrastructure, infraStatus)
		DeferCleanup(func() {
			teardownShootEnvironment(ctx, c, namespace(name), secret, testExtensionsCluster, infrastructure)
		})

		By("setup bastion")
		err = c.Create(ctx, testBastion)
		Expect(err).NotTo(HaveOccurred())

		DeferCleanup(func() {
			teardownBastion(ctx, log, c, testBastion)

			By("verify bastion deletion")
			verifyDeletion(ctx, project, computeService, testOptions)
		})

		By("wait until bastion is reconciled")
		Expect(extensions.WaitUntilExtensionObjectReady(
			ctx,
			c,
			log,
			testBastion,
			extensionsv1alpha1.BastionResource,
			15*time.Second,
			60*time.Second,
			5*time.Minute,
			nil,
		)).To(Succeed())

		time.Sleep(60 * time.Second)
		verifyPort22IsOpen(ctx, c, testBastion)
		verifyPort42IsClosed(ctx, c, testBastion)

		By("verify cloud resources — egress firewall destination must match subnet CIDR fetched from GCP")
		verifyCreation(ctx, project, myPublicIP, computeService, testOptions)
		verifyEgressDestinationCIDR(ctx, project, computeService, testOptions, workersSubnetCIDR)
	})
})

func verifyPort22IsOpen(ctx context.Context, c client.Client, bastion *extensionsv1alpha1.Bastion) {
	By("check connection to port 22 open should not error")
	bastionUpdated := &extensionsv1alpha1.Bastion{}
	Expect(c.Get(ctx, client.ObjectKey{Namespace: bastion.Namespace, Name: bastion.Name}, bastionUpdated)).To(Succeed())

	ipAddress := bastionUpdated.Status.Ingress.IP
	address := net.JoinHostPort(ipAddress, "22")
	conn, err := net.DialTimeout("tcp", address, 60*time.Second)
	Expect(err).ShouldNot(HaveOccurred())
	Expect(conn).NotTo(BeNil())
}

func verifyPort42IsClosed(ctx context.Context, c client.Client, bastion *extensionsv1alpha1.Bastion) {
	By("check connection to port 42 which should fail")

	bastionUpdated := &extensionsv1alpha1.Bastion{}
	Expect(c.Get(ctx, client.ObjectKey{Namespace: bastion.Namespace, Name: bastion.Name}, bastionUpdated)).To(Succeed())

	ipAddress := bastionUpdated.Status.Ingress.IP
	address := net.JoinHostPort(ipAddress, "42")
	conn, err := net.DialTimeout("tcp", address, 3*time.Second)
	Expect(err).Should(HaveOccurred())
	Expect(conn).To(BeNil())
}

func prepareNewNetwork(ctx context.Context, log logr.Logger, project string, computeService *compute.Service, networkName string, routerName string, subnetName string) error {
	network := &compute.Network{
		Name:                  networkName,
		AutoCreateSubnetworks: false,
		RoutingConfig: &compute.NetworkRoutingConfig{
			RoutingMode: "REGIONAL",
		},
		Subnetworks:     []string{subnetName},
		ForceSendFields: []string{"AutoCreateSubnetworks"},
	}
	networkOp, err := computeService.Networks.Insert(project, network).Context(ctx).Do()
	if err != nil {
		return err
	}
	log.Info("Waiting until network is created...", "network ", networkName)
	if err := waitForOperation(ctx, project, computeService, networkOp); err != nil {
		return err
	}

	subnet := &compute.Subnetwork{
		Name:           subnetName,
		Region:         *region,
		Network:        fmt.Sprintf("projects/%s/global/networks/%s", project, networkName),
		IpCidrRange:    workersSubnetCIDR,
		GatewayAddress: "10.250.0.1",
		EnableFlowLogs: false,
	}

	resubnetOp, err := computeService.Subnetworks.Insert(project, *region, subnet).Context(ctx).Do()
	log.Info("Waiting until subnet is created...", "subnet ", networkName+"-nodes")
	if err != nil {
		return err
	}
	if err := waitForOperation(ctx, project, computeService, resubnetOp); err != nil {
		return err
	}

	router := &compute.Router{
		Name:    routerName,
		Network: networkOp.TargetLink,
	}
	routerOp, err := computeService.Routers.Insert(project, *region, router).Context(ctx).Do()
	if err != nil {
		return err
	}
	log.Info("Waiting until router is created...", "router ", routerName)

	err = waitForOperation(ctx, project, computeService, routerOp)
	if err != nil {
		return err
	}

	return nil
}

func teardownNetwork(ctx context.Context, log logr.Logger, project string, computeService *compute.Service, networkName string, routerName string, subnetName string) error {
	routerOp, err := computeService.Routers.Delete(project, *region, routerName).Context(ctx).Do()
	if err != nil {
		return err
	}

	log.Info("Waiting until router is deleted...", "router ", routerName)
	if err := waitForOperation(ctx, project, computeService, routerOp); err != nil {
		return err
	}

	subnetOp, err := computeService.Subnetworks.Delete(project, *region, subnetName).Context(ctx).Do()
	if err != nil {
		return err
	}

	log.Info("Waiting until subnet is deleted...", "subnet ", subnetName)
	if err := waitForOperation(ctx, project, computeService, subnetOp); err != nil {
		return err
	}

	networkOp, err := computeService.Networks.Delete(project, networkName).Context(ctx).Do()
	if err != nil {
		return err
	}

	log.Info("Waiting until network is deleted...", "network ", networkName)

	err = waitForOperation(ctx, project, computeService, networkOp)
	if err != nil {
		return err
	}

	return nil
}

func waitForOperation(ctx context.Context, project string, computeService *compute.Service, op *compute.Operation) error {
	return wait.PollUntilContextCancel(ctx, 5*time.Second, false, func(_ context.Context) (bool, error) {
		var (
			currentOp *compute.Operation
			err       error
		)

		if op.Region != "" {
			region := getResourceNameFromSelfLink(op.Region)
			currentOp, err = computeService.RegionOperations.Get(project, region, op.Name).Context(ctx).Do()
		} else {
			currentOp, err = computeService.GlobalOperations.Get(project, op.Name).Context(ctx).Do()
		}

		if err != nil {
			return false, err
		}
		return currentOp.Status == "DONE", nil
	})
}

func getResourceNameFromSelfLink(link string) string {
	parts := strings.Split(link, "/")
	return parts[len(parts)-1]
}

func createBastion(ctx context.Context, cluster *controller.Cluster, name, project, networkName, subnet, publicIP string) (*extensionsv1alpha1.Bastion, *bastionctrl.Options) {
	bastion := &extensionsv1alpha1.Bastion{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name + "-bastion",
			Namespace: name,
		},
		Spec: extensionsv1alpha1.BastionSpec{
			DefaultSpec: extensionsv1alpha1.DefaultSpec{
				Type: gcp.Type,
			},
			UserData: []byte(userDataConst),
			Ingress: []extensionsv1alpha1.BastionIngressPolicy{
				{IPBlock: networkingv1.IPBlock{
					CIDR: publicIP,
				}},
			},
		},
	}

	options, err := bastionctrl.NewOpts(ctx, bastion, cluster, gcpComputeClient, project, networkName, subnet)
	Expect(err).NotTo(HaveOccurred())

	return bastion, options
}

func createInfrastructureConfig() *gcpv1alpha1.InfrastructureConfig {
	return &gcpv1alpha1.InfrastructureConfig{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gcpv1alpha1.SchemeGroupVersion.String(),
			Kind:       "InfrastructureConfig",
		},
		Networks: gcpv1alpha1.NetworkConfig{
			Workers: workersSubnetCIDR,
		},
	}
}

func createInfrastructureConfigBYO(subnetName string) *gcpv1alpha1.InfrastructureConfig {
	return &gcpv1alpha1.InfrastructureConfig{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gcpv1alpha1.SchemeGroupVersion.String(),
			Kind:       "InfrastructureConfig",
		},
		Networks: gcpv1alpha1.NetworkConfig{
			SubnetWorkers: &gcpv1alpha1.SubnetReference{Name: subnetName},
		},
	}
}

func createInfrastructure(name string) *extensionsv1alpha1.Infrastructure {
	return &extensionsv1alpha1.Infrastructure{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: name,
		},
		Spec: extensionsv1alpha1.InfrastructureSpec{
			DefaultSpec: extensionsv1alpha1.DefaultSpec{
				Type: gcp.Type,
			},
			SecretRef: corev1.SecretReference{
				Name:      "secret",
				Namespace: name,
			},
			Region: *region,
		},
	}
}

func createInfrastructureStatus(vpcName, subnetName string) *gcpv1alpha1.InfrastructureStatus {
	return &gcpv1alpha1.InfrastructureStatus{
		TypeMeta: metav1.TypeMeta{
			APIVersion: gcpv1alpha1.SchemeGroupVersion.String(),
			Kind:       "InfrastructureStatus",
		},
		Networks: gcpv1alpha1.NetworkStatus{
			VPC: gcpv1alpha1.VPC{
				Name: vpcName,
			},
			Subnets: []gcpv1alpha1.Subnet{
				{
					Purpose: "fake",
					Name:    subnetName,
				},
				{
					Purpose: gcpv1alpha1.PurposeNodes,
					Name:    subnetName,
				},
			},
		},
	}
}

func createShoot(name string, infrastructureConfig []byte) *gardencorev1beta1.Shoot {
	return &gardencorev1beta1.Shoot{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "core.gardener.cloud/v1beta1",
			Kind:       "Shoot",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
		},

		Spec: gardencorev1beta1.ShootSpec{
			Region: *region,
			Provider: gardencorev1beta1.Provider{
				InfrastructureConfig: &runtime.RawExtension{
					Raw: infrastructureConfig,
				}},
		},
	}
}

// createCloudProfileWithCapabilities creates a CloudProfile using the new capability-based format
func createCloudProfileWithCapabilities() *gardencorev1beta1.CloudProfile {
	profileConfig := &apisgcp.CloudProfileConfig{MachineImages: []apisgcp.MachineImages{{
		Name: imageName,
		Versions: []apisgcp.MachineImageVersion{{
			Version: "1443.9.0",
			CapabilityFlavors: []apisgcp.MachineImageFlavor{
				{
					Capabilities: gardencorev1beta1.Capabilities{"architecture": []string{"amd64"}},
					Image:        "projects/sap-se-gcp-gardenlinux/global/images/gardenlinux-gcp-gardener-prod-amd64-1443-9-a9c614dc",
				},
				{
					Capabilities: gardencorev1beta1.Capabilities{"architecture": []string{"arm64"}},
					Image:        "projects/sap-se-gcp-gardenlinux/global/images/gardenlinux-gcp-gardener-prod-arm64-1443-9-a9c614dc",
				},
			},
		}},
	}}}

	profileConfigData, err := json.Marshal(profileConfig)
	Expect(err).NotTo(HaveOccurred())

	cloudProfile := &gardencorev1beta1.CloudProfile{
		Spec: gardencorev1beta1.CloudProfileSpec{
			MachineCapabilities: []gardencorev1beta1.CapabilityDefinition{
				{
					Name:   "architecture",
					Values: []string{"amd64", "arm64"},
				},
				{
					Name:   "cap-1",
					Values: []string{"value-1", "value-2"},
				},
			},
			Regions: []gardencorev1beta1.Region{
				{Name: *region},
				{Name: *region, Zones: []gardencorev1beta1.AvailabilityZone{
					{Name: *region + "-b"},
					{Name: *region + "-c"},
				}},
			},
			Bastion: &gardencorev1beta1.Bastion{
				MachineImage: &gardencorev1beta1.BastionMachineImage{
					Name: imageName,
				},
			},
			MachineTypes: []gardencorev1beta1.MachineType{{
				CPU:          resource.MustParse("1"),
				Name:         "n1-standard-1",
				Architecture: ptr.To("amd64"),
			}},
			MachineImages: []gardencorev1beta1.MachineImage{{
				Name: imageName,
				Versions: []gardencorev1beta1.MachineImageVersion{
					{
						ExpirableVersion: gardencorev1beta1.ExpirableVersion{
							Version:        "1443.9.0",
							Classification: ptr.To(gardencorev1beta1.ClassificationSupported),
						},
						CapabilityFlavors: []gardencorev1beta1.MachineImageFlavor{
							{Capabilities: gardencorev1beta1.Capabilities{"architecture": []string{"amd64"}}},
							{Capabilities: gardencorev1beta1.Capabilities{"architecture": []string{"arm64"}}},
						},
						Architectures: []string{"amd64", "arm64"},
					}},
			}},
			ProviderConfig: &runtime.RawExtension{
				Raw: profileConfigData,
			},
		},
	}
	return cloudProfile
}

// createCloudProfileLegacy creates a CloudProfile using the legacy architecture field format
func createCloudProfileLegacy() *gardencorev1beta1.CloudProfile {
	profileConfig := &apisgcp.CloudProfileConfig{MachineImages: []apisgcp.MachineImages{{
		Name: imageName,
		Versions: []apisgcp.MachineImageVersion{{
			Version:      "1443.9.0",
			Architecture: ptr.To("amd64"),
			Image:        "projects/sap-se-gcp-gardenlinux/global/images/gardenlinux-gcp-gardener-prod-amd64-1443-9-a9c614dc",
		}},
	}}}

	profileConfigData, err := json.Marshal(profileConfig)
	Expect(err).NotTo(HaveOccurred())

	cloudProfile := &gardencorev1beta1.CloudProfile{
		Spec: gardencorev1beta1.CloudProfileSpec{
			Regions: []gardencorev1beta1.Region{
				{Name: *region},
				{Name: *region, Zones: []gardencorev1beta1.AvailabilityZone{
					{Name: *region + "-b"},
					{Name: *region + "-c"},
				}},
			},
			Bastion: &gardencorev1beta1.Bastion{
				MachineImage: &gardencorev1beta1.BastionMachineImage{
					Name: imageName,
				},
			},
			MachineTypes: []gardencorev1beta1.MachineType{{
				CPU:          resource.MustParse("1"),
				Name:         "n1-standard-1",
				Architecture: ptr.To("amd64"),
			}},
			MachineImages: []gardencorev1beta1.MachineImage{{
				Name: imageName,
				Versions: []gardencorev1beta1.MachineImageVersion{
					{
						ExpirableVersion: gardencorev1beta1.ExpirableVersion{
							Version:        "1443.9.0",
							Classification: ptr.To(gardencorev1beta1.ClassificationSupported),
						},
						Architectures: []string{"amd64"},
					}},
			}},
			ProviderConfig: &runtime.RawExtension{
				Raw: profileConfigData,
			},
		},
	}
	return cloudProfile
}

func teardownBastion(ctx context.Context, log logr.Logger, c client.Client, bastion *extensionsv1alpha1.Bastion) {
	By("delete bastion")
	Expect(client.IgnoreNotFound(c.Delete(ctx, bastion))).To(Succeed())

	By("wait until bastion is deleted")
	err := extensions.WaitUntilExtensionObjectDeleted(ctx, c, log, bastion, extensionsv1alpha1.BastionResource, 10*time.Second, 16*time.Minute)
	Expect(err).NotTo(HaveOccurred())
}

func verifyCreation(ctx context.Context, project, publicIP string, computeService *compute.Service, options *bastionctrl.Options) {
	By("checkFirewallExists")
	// bastion firewall - Check Ingress / Egress firewalls created
	checkFirewallExists(ctx, project, computeService, bastionctrl.FirewallIngressAllowSSHResourceName(options.BastionInstanceName))
	checkFirewallExists(ctx, project, computeService, bastionctrl.FirewallEgressAllowOnlyResourceName(options.BastionInstanceName))
	checkFirewallExists(ctx, project, computeService, bastionctrl.FirewallEgressDenyAllResourceName(options.BastionInstanceName))

	By("checking Firewall-allow-ssh rule SSHPortOpen,Public Source Ranges")
	firewall, err := computeService.Firewalls.Get(project, bastionctrl.FirewallIngressAllowSSHResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
	Expect(firewall.Allowed[0].Ports[0]).To(Equal("22"))
	Expect(firewall.SourceRanges[0]).To(Equal(publicIP))

	By("checking Firewall-deny-all rule")
	firewall, err = computeService.Firewalls.Get(project, bastionctrl.FirewallEgressDenyAllResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
	Expect(firewall.Denied[0].IPProtocol).To(Equal("all"))
	Expect(firewall.DestinationRanges[0]).To(Equal("0.0.0.0/0"))

	By("checking Firewall-egress-worker rule")
	firewall, err = computeService.Firewalls.Get(project, bastionctrl.FirewallEgressAllowOnlyResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(err).NotTo(HaveOccurred())
	Expect(firewall.DestinationRanges[0]).To(Equal(options.WorkersCIDR))

	By("checking bastion instance")
	// bastion instance
	createdInstance, err := computeService.Instances.Get(project, options.Zone, options.BastionInstanceName).Context(ctx).Do()
	Expect(err).NotTo(HaveOccurred())
	Expect(createdInstance.Name).To(Equal(options.BastionInstanceName))

	By("checking bastion ingress IPs exist")
	// bastion ingress IPs exist
	networkInterfaces := createdInstance.NetworkInterfaces
	internalIP := &networkInterfaces[0].NetworkIP
	externalIP := &networkInterfaces[0].AccessConfigs[0].NatIP
	Expect(internalIP).NotTo(BeNil())
	Expect(externalIP).NotTo(BeNil())

	By("checking bastion disks exists")
	// bastion Disk exists
	createdDisk, err := computeService.Disks.Get(project, options.Zone, bastionctrl.DiskResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
	Expect(createdDisk.Name).To(Equal(bastionctrl.DiskResourceName(options.BastionInstanceName)))

	By("checking userData matches the constant")
	// userdata ssh-public-key validation
	Expect(*createdInstance.Metadata.Items[0].Value).To(Equal(userDataConst))
}

// verifyEgressDestinationCIDR asserts that the egress-allow firewall rule's destination CIDR
// matches expectedCIDR — critical for BYO mode where the CIDR is looked up from GCP rather than
// read directly from the shoot's InfrastructureConfig.
func verifyEgressDestinationCIDR(ctx context.Context, project string, computeService *compute.Service, options *bastionctrl.Options, expectedCIDR string) {
	By("checking egress firewall destination CIDR matches subnet CIDR from GCP")
	firewall, err := computeService.Firewalls.Get(project, bastionctrl.FirewallEgressAllowOnlyResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(err).NotTo(HaveOccurred())
	Expect(firewall.DestinationRanges).To(ContainElement(expectedCIDR))
}

func verifyDeletion(ctx context.Context, project string, computeService *compute.Service, options *bastionctrl.Options) { // bastion firewalls should be gone
	// Check Firewall for Ingress / Egress
	checkFirewallDoesNotExist(ctx, project, computeService, bastionctrl.FirewallIngressAllowSSHResourceName(options.BastionInstanceName))
	checkFirewallDoesNotExist(ctx, project, computeService, bastionctrl.FirewallEgressAllowOnlyResourceName(options.BastionInstanceName))
	checkFirewallDoesNotExist(ctx, project, computeService, bastionctrl.FirewallEgressDenyAllResourceName(options.BastionInstanceName))

	// instance should be terminated and not found
	_, err := computeService.Instances.Get(project, options.Zone, options.BastionInstanceName).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())

	// Disk should be terminated and not found
	_, err = computeService.Disks.Get(project, options.Zone, bastionctrl.DiskResourceName(options.BastionInstanceName)).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
}

func checkFirewallDoesNotExist(ctx context.Context, project string, computeService *compute.Service, firewallName string) {
	_, err := computeService.Firewalls.Get(project, firewallName).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
}

func checkFirewallExists(ctx context.Context, project string, computeService *compute.Service, firewallName string) {
	firewall, err := computeService.Firewalls.Get(project, firewallName).Context(ctx).Do()
	Expect(ignoreNotFoundError(err)).NotTo(HaveOccurred())
	Expect(firewall.Name).To(Equal(firewallName))
}

func namespace(name string) *corev1.Namespace {
	return &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
		},
	}
}

func setupEnvironmentObjects(ctx context.Context, c client.Client, namespace *corev1.Namespace, secret *corev1.Secret, cluster *extensionsv1alpha1.Cluster, infrastructure *extensionsv1alpha1.Infrastructure, infraStatus *gcpv1alpha1.InfrastructureStatus) {
	Expect(c.Create(ctx, namespace)).To(Succeed())
	Expect(c.Create(ctx, cluster)).To(Succeed())
	Expect(c.Create(ctx, secret)).To(Succeed())
	Expect(c.Create(ctx, infrastructure)).To(Succeed())

	infrastructureStatusJSON, err := json.Marshal(infraStatus)
	Expect(err).NotTo(HaveOccurred())

	patch := client.MergeFrom(infrastructure.DeepCopy())
	infrastructure.Status.ProviderStatus = &runtime.RawExtension{Raw: infrastructureStatusJSON}
	Expect(c.Status().Patch(ctx, infrastructure, patch)).To(Succeed())
}

func teardownShootEnvironment(ctx context.Context, c client.Client, namespace *corev1.Namespace, secret *corev1.Secret, cluster *extensionsv1alpha1.Cluster, infrastructure *extensionsv1alpha1.Infrastructure) {
	infrastructureCopy := infrastructure.DeepCopy()
	metav1.SetMetaDataAnnotation(&infrastructure.ObjectMeta, "confirmation.gardener.cloud/deletion", "true")
	Expect(c.Patch(ctx, infrastructure, client.MergeFrom(infrastructureCopy))).To(Succeed())

	Expect(client.IgnoreNotFound(c.Delete(ctx, infrastructure))).To(Succeed())
	Expect(client.IgnoreNotFound(c.Delete(ctx, secret))).To(Succeed())
	Expect(client.IgnoreNotFound(c.Delete(ctx, cluster))).To(Succeed())
	Expect(client.IgnoreNotFound(c.Delete(ctx, namespace))).To(Succeed())
}

func getMyPublicIPWithMask() (string, error) {
	resp, err := http.Get("https://api.ipify.org")

	if err != nil {
		return "", err
	}

	defer func() {
		err := resp.Body.Close()
		if err != nil {
			Expect(err).NotTo(HaveOccurred())
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	ip := net.ParseIP(string(body))
	var mask net.IPMask
	if ip.To4() == nil {
		return "", fmt.Errorf("not valid IPv4 address")
	}
	mask = net.CIDRMask(24, 32) // use a /24 net for IPv4

	cidr := net.IPNet{
		IP:   ip,
		Mask: mask,
	}

	full := cidr.String()

	_, ipnet, _ := net.ParseCIDR(full)

	return ipnet.String(), nil
}

func randomString() (string, error) {
	suffix, err := gardenerutils.GenerateRandomStringFromCharset(5, "0123456789abcdefghijklmnopqrstuvwxyz")
	if err != nil {
		return "", err
	}

	return suffix, nil
}

func ignoreNotFoundError(err error) error {
	if err == nil {
		return nil
	}
	var googleError *googleapi.Error
	if errors.As(err, &googleError) && googleError.Code == http.StatusNotFound {
		return nil
	}
	return err
}
