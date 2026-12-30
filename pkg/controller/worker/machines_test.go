// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package worker_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	extensionscontroller "github.com/gardener/gardener/extensions/pkg/controller"
	"github.com/gardener/gardener/extensions/pkg/controller/worker"
	genericworkeractuator "github.com/gardener/gardener/extensions/pkg/controller/worker/genericactuator"
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	v1beta1constants "github.com/gardener/gardener/pkg/apis/core/v1beta1/constants"
	extensionsv1alpha1 "github.com/gardener/gardener/pkg/apis/extensions/v1alpha1"
	"github.com/gardener/gardener/pkg/client/kubernetes"
	mockkubernetes "github.com/gardener/gardener/pkg/client/kubernetes/mock"
	"github.com/gardener/gardener/pkg/utils"
	machinev1alpha1 "github.com/gardener/machine-controller-manager/pkg/apis/machine/v1alpha1"
	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gardener/gardener-extension-provider-gcp/charts"
	apisgcp "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp"
	apiv1alpha1 "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp/v1alpha1"
	. "github.com/gardener/gardener-extension-provider-gcp/pkg/controller/worker"
	"github.com/gardener/gardener-extension-provider-gcp/pkg/gcp"
)

var _ = Describe("Machines", func() {
	var (
		ctx = context.Background()

		ctrl         *gomock.Controller
		chartApplier *mockkubernetes.MockChartApplier

		workerDelegate genericworkeractuator.WorkerDelegate
		scheme         *runtime.Scheme
		decoder        runtime.Decoder
	)

	BeforeEach(func() {
		ctrl = gomock.NewController(GinkgoT())

		chartApplier = mockkubernetes.NewMockChartApplier(ctrl)

		scheme = runtime.NewScheme()
		_ = apisgcp.AddToScheme(scheme)
		_ = apiv1alpha1.AddToScheme(scheme)
		_ = corev1.AddToScheme(scheme)
		_ = extensionsv1alpha1.AddToScheme(scheme)
		decoder = serializer.NewCodecFactory(scheme, serializer.EnableStrict).UniversalDecoder()
	})

	Context("WorkerDelegate", func() {
		BeforeEach(func() {
			workerDelegate, _ = NewWorkerDelegate(nil, scheme, nil, "", nil, nil)
		})

		DescribeTableSubtree("#GenerateMachineDeployments, #DeployMachineClasses", func(hasCloudProfileCapabilities bool) {
			var (
				name             string
				namespace        string
				technicalID      string
				cloudProfileName string

				region string

				machineImageName    string
				machineImageVersion string
				machineImage        string

				serviceAccountEmail            string
				machineNameAMD, machineNameARM string
				userData                       []byte
				userDataSecretName             string
				userDataSecretDataKey          string
				nodeAgentSecretName            string
				subnetName                     string

				volumeType string
				volumeSize int

				minCPUPlatform string

				localVolumeType      string
				localVolumeInterface string

				namePool1           string
				minPool1            int32
				maxPool1            int32
				maxSurgePool1       intstr.IntOrString
				maxUnavailablePool1 intstr.IntOrString

				namePool2           string
				minPool2            int32
				maxPool2            int32
				priorityPool2       int32
				maxSurgePool2       intstr.IntOrString
				maxUnavailablePool2 intstr.IntOrString

				namePool3           string
				minPool3            int32
				maxPool3            int32
				maxSurgePool3       intstr.IntOrString
				maxUnavailablePool3 intstr.IntOrString

				zone1 string
				zone2 string

				archAMD  string
				archARM  string
				archFAKE string

				acceleratorTypeName string
				acceleratorCount    int32

				poolLabels map[string]string

				nodeCapacity           corev1.ResourceList
				nodeTemplatePool1Zone1 machinev1alpha1.NodeTemplate
				nodeTemplatePool2Zone1 machinev1alpha1.NodeTemplate
				nodeTemplatePool1Zone2 machinev1alpha1.NodeTemplate
				nodeTemplatePool2Zone2 machinev1alpha1.NodeTemplate
				nodeTemplatePool3Zone1 machinev1alpha1.NodeTemplate
				nodeTemplatePool3Zone2 machinev1alpha1.NodeTemplate
				machineConfiguration   *machinev1alpha1.MachineConfiguration

				workerPoolHash1 string
				workerPoolHash2 string
				workerPoolHash3 string

				shootVersionMajorMinor string
				shootVersion           string
				clusterWithoutImages   *extensionscontroller.Cluster
				cluster                *extensionscontroller.Cluster
				w                      *extensionsv1alpha1.Worker
				c                      client.Client
			)

			BeforeEach(func() {
				name = "my-shoot"
				namespace = "control-plane-namespace"
				technicalID = "shoot--foobar--gcp"
				cloudProfileName = "gcp"

				region = "eu-west-1"

				machineImageName = "my-os"
				machineImageVersion = "123.4.5-foo+bar123"
				machineImage = "path/to/project/machine/image"

				serviceAccountEmail = "service@account.com"
				machineNameAMD = "large"
				machineNameARM = "small"
				userData = []byte("some-user-data")
				userDataSecretName = "userdata-secret-name"
				userDataSecretDataKey = "userdata-secret-key"
				nodeAgentSecretName = "node-agent-secret-name"
				subnetName = "subnet-nodes"

				volumeType = "normal"
				volumeSize = 20

				minCPUPlatform = "Foo"

				localVolumeType = VolumeTypeScratch
				localVolumeInterface = "SCSI"

				namePool1 = "pool-1"
				minPool1 = 5
				maxPool1 = 10
				maxSurgePool1 = intstr.FromInt(3)
				maxUnavailablePool1 = intstr.FromInt(2)

				namePool2 = "pool-2"
				minPool2 = 30
				maxPool2 = 45
				priorityPool2 = 100
				maxSurgePool2 = intstr.FromInt(10)
				maxUnavailablePool2 = intstr.FromInt(15)

				namePool3 = "pool-3"
				minPool3 = 5
				maxPool3 = 10
				maxSurgePool3 = intstr.FromInt(3)
				maxUnavailablePool3 = intstr.FromInt(2)

				zone1 = region + "a"
				zone2 = region + "b"

				archAMD = "amd64"
				archARM = "arm64"
				archFAKE = "fake"

				acceleratorTypeName = "FooAccelerator"
				acceleratorCount = 1

				poolLabels = map[string]string{"component": "TiDB"}

				nodeCapacity = corev1.ResourceList{
					"cpu":    resource.MustParse("8"),
					"gpu":    resource.MustParse("0"),
					"memory": resource.MustParse("128Gi"),
				}
				nodeTemplatePool1Zone1 = machinev1alpha1.NodeTemplate{
					Capacity:     InitializeCapacity(nodeCapacity, acceleratorCount),
					InstanceType: machineNameAMD,
					Region:       region,
					Zone:         zone1,
					Architecture: &archAMD,
				}

				nodeTemplatePool1Zone2 = machinev1alpha1.NodeTemplate{
					Capacity:     InitializeCapacity(nodeCapacity, acceleratorCount),
					InstanceType: machineNameAMD,
					Region:       region,
					Zone:         zone2,
					Architecture: &archAMD,
				}

				nodeTemplatePool2Zone1 = machinev1alpha1.NodeTemplate{
					Capacity:     nodeCapacity,
					InstanceType: machineNameARM,
					Region:       region,
					Zone:         zone1,
					Architecture: &archARM,
				}

				nodeTemplatePool2Zone2 = machinev1alpha1.NodeTemplate{
					Capacity:     nodeCapacity,
					InstanceType: machineNameARM,
					Region:       region,
					Zone:         zone2,
					Architecture: &archARM,
				}

				nodeTemplatePool3Zone1 = machinev1alpha1.NodeTemplate{
					Capacity:     InitializeCapacity(nodeCapacity, acceleratorCount),
					InstanceType: machineNameAMD,
					Region:       region,
					Zone:         zone1,
					Architecture: ptr.To(archAMD),
				}

				nodeTemplatePool3Zone2 = machinev1alpha1.NodeTemplate{
					Capacity:     InitializeCapacity(nodeCapacity, acceleratorCount),
					InstanceType: machineNameAMD,
					Region:       region,
					Zone:         zone2,
					Architecture: ptr.To(archAMD),
				}

				machineConfiguration = &machinev1alpha1.MachineConfiguration{}

				shootVersionMajorMinor = "1.30"
				shootVersion = shootVersionMajorMinor + ".14"

				var capabilityDefinitions []gardencorev1beta1.CapabilityDefinition
				var providerImages []apiv1alpha1.MachineImages
				var machineTypeAMD, machineTypeARM gardencorev1beta1.MachineType
				if hasCloudProfileCapabilities {
					capabilityDefinitions = []gardencorev1beta1.CapabilityDefinition{
						{
							Name:   v1beta1constants.ArchitectureName,
							Values: []string{"amd64"},
						},
					}
					providerImages = []apiv1alpha1.MachineImages{
						{
							Name: machineImageName,
							Versions: []apiv1alpha1.MachineImageVersion{
								{
									Version: machineImageVersion,
									CapabilityFlavors: []apiv1alpha1.MachineImageFlavor{
										{
											Image:        machineImage,
											Capabilities: gardencorev1beta1.Capabilities{v1beta1constants.ArchitectureName: []string{archAMD}},
										},
										{
											Image:        machineImage,
											Capabilities: gardencorev1beta1.Capabilities{v1beta1constants.ArchitectureName: []string{archARM}},
										},
									},
								},
							},
						},
					}
					machineTypeAMD = gardencorev1beta1.MachineType{
						Name: machineNameAMD,
						Capabilities: gardencorev1beta1.Capabilities{
							v1beta1constants.ArchitectureName: []string{archAMD},
						},
					}
					machineTypeARM = gardencorev1beta1.MachineType{
						Name: machineNameARM,
						Capabilities: gardencorev1beta1.Capabilities{
							v1beta1constants.ArchitectureName: []string{archARM},
						},
					}
				} else {
					providerImages = []apiv1alpha1.MachineImages{
						{
							Name: machineImageName,
							Versions: []apiv1alpha1.MachineImageVersion{
								{
									Version:      machineImageVersion,
									Image:        machineImage,
									Architecture: ptr.To(archAMD),
								},
								{
									Version:      machineImageVersion,
									Image:        machineImage,
									Architecture: ptr.To(archARM),
								},
							},
						},
					}
					machineTypeAMD = gardencorev1beta1.MachineType{
						Name: machineNameAMD,
					}
					machineTypeARM = gardencorev1beta1.MachineType{
						Name:         machineNameARM,
						Architecture: ptr.To(archARM),
					}
				}
				clusterWithoutImages = &extensionscontroller.Cluster{
					Shoot: &gardencorev1beta1.Shoot{
						Spec: gardencorev1beta1.ShootSpec{
							Kubernetes: gardencorev1beta1.Kubernetes{
								Version: shootVersion,
							},
							Networking: &gardencorev1beta1.Networking{IPFamilies: []gardencorev1beta1.IPFamily{gardencorev1beta1.IPFamilyIPv4}},
						},
						Status: gardencorev1beta1.ShootStatus{
							TechnicalID: technicalID,
						},
					},
					CloudProfile: &gardencorev1beta1.CloudProfile{
						Spec: gardencorev1beta1.CloudProfileSpec{
							MachineCapabilities: capabilityDefinitions,
							MachineTypes:        []gardencorev1beta1.MachineType{machineTypeAMD},
						},
					},
				}

				cloudProfileConfig := &apiv1alpha1.CloudProfileConfig{
					TypeMeta: metav1.TypeMeta{
						APIVersion: apiv1alpha1.SchemeGroupVersion.String(),
						Kind:       "CloudProfileConfig",
					},
					MachineImages: providerImages,
				}
				cloudProfileConfigJSON, _ := json.Marshal(cloudProfileConfig)
				cluster = &extensionscontroller.Cluster{
					CloudProfile: &gardencorev1beta1.CloudProfile{
						ObjectMeta: metav1.ObjectMeta{
							Name: cloudProfileName,
						},
						Spec: gardencorev1beta1.CloudProfileSpec{
							MachineCapabilities: capabilityDefinitions,
							MachineTypes: []gardencorev1beta1.MachineType{
								machineTypeAMD, machineTypeARM,
							},
							ProviderConfig: &runtime.RawExtension{
								Raw: cloudProfileConfigJSON,
							},
						},
					},
					Shoot: clusterWithoutImages.Shoot,
				}

				w = &extensionsv1alpha1.Worker{
					ObjectMeta: metav1.ObjectMeta{
						Name:      name,
						Namespace: namespace,
					},
					Spec: extensionsv1alpha1.WorkerSpec{
						SecretRef: corev1.SecretReference{
							Name:      "secret",
							Namespace: namespace,
						},
						Region: region,
						InfrastructureProviderStatus: &runtime.RawExtension{
							Raw: encode(&apisgcp.InfrastructureStatus{
								ServiceAccountEmail: serviceAccountEmail,
								Networks: apisgcp.NetworkStatus{
									Subnets: []apisgcp.Subnet{
										{
											Name:    subnetName,
											Purpose: apisgcp.PurposeNodes,
										},
									},
								},
							}),
						},
						Pools: []extensionsv1alpha1.WorkerPool{
							{
								Name:           namePool1,
								Minimum:        minPool1,
								Maximum:        maxPool1,
								MaxSurge:       maxSurgePool1,
								MaxUnavailable: maxUnavailablePool1,
								MachineType:    machineNameAMD,
								Architecture:   ptr.To(archAMD),
								MachineImage: extensionsv1alpha1.MachineImage{
									Name:    machineImageName,
									Version: machineImageVersion,
								},
								NodeTemplate: &extensionsv1alpha1.NodeTemplate{
									Capacity: nodeCapacity,
								},
								UserDataSecretRef: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
									Key:                  userDataSecretDataKey,
								},
								Volume: &extensionsv1alpha1.Volume{
									Type: &volumeType,
									Size: fmt.Sprintf("%dGi", volumeSize),
								},
								DataVolumes: []extensionsv1alpha1.DataVolume{
									{
										Type: &localVolumeType,
										Size: fmt.Sprintf("%dGi", volumeSize),
									},
								},
								ProviderConfig: &runtime.RawExtension{
									Raw: encode(&apisgcp.WorkerConfig{
										Volume: &apisgcp.Volume{
											LocalSSDInterface: &localVolumeInterface,
										},
										MinCpuPlatform: &minCPUPlatform,
										GPU: &apisgcp.GPU{
											AcceleratorType: acceleratorTypeName,
											Count:           acceleratorCount,
										},
									}),
								},
								Zones: []string{
									zone1,
									zone2,
								},
								Labels:              poolLabels,
								NodeAgentSecretName: &nodeAgentSecretName,
							},
							{
								Name:           namePool2,
								Minimum:        minPool2,
								Architecture:   ptr.To(archARM),
								Maximum:        maxPool2,
								Priority:       ptr.To(priorityPool2),
								MaxSurge:       maxSurgePool2,
								MaxUnavailable: maxUnavailablePool2,
								MachineType:    machineNameARM,
								MachineImage: extensionsv1alpha1.MachineImage{
									Name:    machineImageName,
									Version: machineImageVersion,
								},
								NodeTemplate: &extensionsv1alpha1.NodeTemplate{
									Capacity: nodeCapacity,
								},
								ProviderConfig: &runtime.RawExtension{
									Raw: encode(&apisgcp.WorkerConfig{
										Volume: &apisgcp.Volume{
											LocalSSDInterface: &localVolumeInterface,
										},
										ServiceAccount: &apisgcp.ServiceAccount{
											Email:  "foo",
											Scopes: []string{"bar"},
										},
										MinCpuPlatform: &minCPUPlatform,
									}),
								},
								UserDataSecretRef: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
									Key:                  userDataSecretDataKey,
								},
								Volume: &extensionsv1alpha1.Volume{
									Type: &volumeType,
									Size: fmt.Sprintf("%dGi", volumeSize),
								},
								DataVolumes: []extensionsv1alpha1.DataVolume{
									{
										Type: &localVolumeType,
										Size: fmt.Sprintf("%dGi", volumeSize),
									},
								},
								Zones: []string{
									zone1,
									zone2,
								},
								Labels:              poolLabels,
								NodeAgentSecretName: &nodeAgentSecretName,
							},
							{
								Name:              namePool3,
								Minimum:           minPool3,
								Maximum:           maxPool3,
								MaxSurge:          maxSurgePool3,
								MaxUnavailable:    maxUnavailablePool3,
								MachineType:       machineNameAMD,
								Architecture:      ptr.To(archAMD),
								UpdateStrategy:    ptr.To(gardencorev1beta1.AutoInPlaceUpdate),
								KubernetesVersion: ptr.To(shootVersion),
								MachineImage: extensionsv1alpha1.MachineImage{
									Name:    machineImageName,
									Version: machineImageVersion,
								},
								NodeTemplate: &extensionsv1alpha1.NodeTemplate{
									Capacity: nodeCapacity,
								},
								UserDataSecretRef: corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
									Key:                  userDataSecretDataKey,
								},
								Volume: &extensionsv1alpha1.Volume{
									Type: &volumeType,
									Size: fmt.Sprintf("%dGi", volumeSize),
								},
								DataVolumes: []extensionsv1alpha1.DataVolume{
									{
										Type: &localVolumeType,
										Size: fmt.Sprintf("%dGi", volumeSize),
									},
								},
								ProviderConfig: &runtime.RawExtension{
									Raw: encode(&apisgcp.WorkerConfig{
										Volume: &apisgcp.Volume{
											LocalSSDInterface: &localVolumeInterface,
										},
										MinCpuPlatform: &minCPUPlatform,
										GPU: &apisgcp.GPU{
											AcceleratorType: acceleratorTypeName,
											Count:           acceleratorCount,
										},
									}),
								},
								Zones: []string{
									zone1,
									zone2,
								},
								Labels:              poolLabels,
								NodeAgentSecretName: &nodeAgentSecretName,
							},
						},
					},
				}

				// Mirror generateWorkerPoolHash: prepend the sorted data-volume fields (name, size, type)
				// to the WorkerPoolHashDataV2 output, so the expected machine class names never drift
				// from what the controller computes.
				dataVolumePrefix := []string{"", fmt.Sprintf("%dGi", volumeSize), localVolumeType}

				additionalData1V2, _ := WorkerPoolHashDataV2(w.Spec.Pools[0], &apisgcp.WorkerConfig{
					Volume: &apisgcp.Volume{
						LocalSSDInterface: &localVolumeInterface,
					},
					MinCpuPlatform: &minCPUPlatform,
					GPU: &apisgcp.GPU{
						AcceleratorType: acceleratorTypeName,
						Count:           acceleratorCount,
					},
				})
				additionalData2V2, _ := WorkerPoolHashDataV2(w.Spec.Pools[1], &apisgcp.WorkerConfig{
					Volume: &apisgcp.Volume{
						LocalSSDInterface: &localVolumeInterface,
					},
					ServiceAccount: &apisgcp.ServiceAccount{
						Email:  "foo",
						Scopes: []string{"bar"},
					},
					MinCpuPlatform: &minCPUPlatform,
				})
				workerPoolHash1, _ = worker.WorkerPoolHash(w.Spec.Pools[0], cluster, append(slices.Clone(dataVolumePrefix), additionalData1V2...), nil)
				workerPoolHash2, _ = worker.WorkerPoolHash(w.Spec.Pools[1], cluster, append(slices.Clone(dataVolumePrefix), additionalData2V2...), nil)
				workerPoolHash3, _ = worker.WorkerPoolHash(w.Spec.Pools[2], cluster, nil, nil)

				c = fakeclient.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(w).WithObjects(
					w,
					&corev1.Secret{
						ObjectMeta: metav1.ObjectMeta{Name: userDataSecretName, Namespace: namespace},
						Data:       map[string][]byte{userDataSecretDataKey: userData},
					},
				).Build()
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, clusterWithoutImages)
			})

			Describe("machine images", func() {
				var (
					defaultMachineClass map[string]interface{}
					machineDeployments  worker.MachineDeployments
					machineClasses      map[string]interface{}
				)

				setup := func(disableExternalIP bool) {
					instanceLabels := map[string]interface{}{
						"name":             name,
						"k8s-cluster-name": technicalID,
					}
					for k, v := range poolLabels {
						instanceLabels[SanitizeGcpLabel(k)] = SanitizeGcpLabelValue(v)
					}
					defaultMachineClass = map[string]interface{}{
						"region":             region,
						"canIpForward":       true,
						"deletionProtection": false,
						"description":        fmt.Sprintf("Machine of Shoot %s created by machine-controller-manager.", name),
						"disks": []map[string]interface{}{
							{
								"autoDelete": true,
								"boot":       true,
								"sizeGb":     volumeSize,
								"type":       volumeType,
								"image":      machineImage,
								"labels":     instanceLabels,
							},
							{
								"autoDelete": true,
								"boot":       false,
								"sizeGb":     volumeSize,
								"type":       localVolumeType,
								"interface":  localVolumeInterface,
								"labels":     instanceLabels,
							},
						},
						"labels": instanceLabels,
						"metadata": []map[string]string{
							{
								"key":   "block-project-ssh-keys",
								"value": "TRUE",
							},
						},
						"machineType":    machineNameAMD,
						"minCpuPlatform": minCPUPlatform,
						"networkInterfaces": []map[string]interface{}{
							{
								"subnetwork":        subnetName,
								"disableExternalIP": disableExternalIP,
							},
						},
						"scheduling": map[string]interface{}{
							"automaticRestart":  true,
							"onHostMaintenance": "TERMINATE",
							"preemptible":       false,
						},
						"secret": map[string]interface{}{
							"cloudConfig": string(userData),
						},
						"serviceAccounts": []map[string]interface{}{
							{
								"email": serviceAccountEmail,
								"scopes": []string{
									"https://www.googleapis.com/auth/compute",
								},
							},
						},
						"tags": []string{
							technicalID,
							fmt.Sprintf("kubernetes-io-cluster-%s", technicalID),
							"kubernetes-io-role-node",
						},
						"operatingSystem": map[string]interface{}{
							"operatingSystemName":    machineImageName,
							"operatingSystemVersion": strings.ReplaceAll(machineImageVersion, "+", "_"),
						},
						"gpu": map[string]interface{}{
							"acceleratorType": acceleratorTypeName,
							"count":           acceleratorCount,
						},
					}

					// Copy default case and prepare the copy with the differences to the defaults above
					machineClassPool2 := useDefaultMachineClass(defaultMachineClass,
						"serviceAccounts",
						[]map[string]interface{}{{"email": "foo", "scopes": []string{"bar"}}},
					)
					machineClassPool2 = useDefaultMachineClass(machineClassPool2,
						"machineType",
						machineNameARM,
					)
					machineClassPool2["scheduling"] = map[string]interface{}{"automaticRestart": true, "onHostMaintenance": "MIGRATE", "preemptible": false}
					delete(machineClassPool2, "gpu")

					var (
						machineClassPool1Zone1 = useDefaultMachineClass(defaultMachineClass, "zone", zone1)
						machineClassPool1Zone2 = useDefaultMachineClass(defaultMachineClass, "zone", zone2)
						machineClassPool2Zone1 = useDefaultMachineClass(machineClassPool2, "zone", zone1)
						machineClassPool2Zone2 = useDefaultMachineClass(machineClassPool2, "zone", zone2)
						machineClassPool3Zone1 = useDefaultMachineClass(defaultMachineClass, "zone", zone1)
						machineClassPool3Zone2 = useDefaultMachineClass(defaultMachineClass, "zone", zone2)

						machineClassNamePool1Zone1 = fmt.Sprintf("%s-%s-z1", technicalID, namePool1)
						machineClassNamePool1Zone2 = fmt.Sprintf("%s-%s-z2", technicalID, namePool1)
						machineClassNamePool2Zone1 = fmt.Sprintf("%s-%s-z1", technicalID, namePool2)
						machineClassNamePool2Zone2 = fmt.Sprintf("%s-%s-z2", technicalID, namePool2)
						machineClassNamePool3Zone1 = fmt.Sprintf("%s-%s-z1", technicalID, namePool3)
						machineClassNamePool3Zone2 = fmt.Sprintf("%s-%s-z2", technicalID, namePool3)

						machineClassWithHashPool1Zone1 = fmt.Sprintf("%s-%s", machineClassNamePool1Zone1, workerPoolHash1)
						machineClassWithHashPool1Zone2 = fmt.Sprintf("%s-%s", machineClassNamePool1Zone2, workerPoolHash1)
						machineClassWithHashPool2Zone1 = fmt.Sprintf("%s-%s", machineClassNamePool2Zone1, workerPoolHash2)
						machineClassWithHashPool2Zone2 = fmt.Sprintf("%s-%s", machineClassNamePool2Zone2, workerPoolHash2)
						machineClassWithHashPool3Zone1 = fmt.Sprintf("%s-%s", machineClassNamePool3Zone1, workerPoolHash3)
						machineClassWithHashPool3Zone2 = fmt.Sprintf("%s-%s", machineClassNamePool3Zone2, workerPoolHash3)
					)

					addNameAndSecretToMachineClass(machineClassPool1Zone1, machineClassWithHashPool1Zone1, w.Spec.SecretRef)
					addNameAndSecretToMachineClass(machineClassPool1Zone2, machineClassWithHashPool1Zone2, w.Spec.SecretRef)
					addNameAndSecretToMachineClass(machineClassPool2Zone1, machineClassWithHashPool2Zone1, w.Spec.SecretRef)
					addNameAndSecretToMachineClass(machineClassPool2Zone2, machineClassWithHashPool2Zone2, w.Spec.SecretRef)
					addNameAndSecretToMachineClass(machineClassPool3Zone1, machineClassWithHashPool3Zone1, w.Spec.SecretRef)
					addNameAndSecretToMachineClass(machineClassPool3Zone2, machineClassWithHashPool3Zone2, w.Spec.SecretRef)

					addNodeTemplateToMachineClass(machineClassPool1Zone1, nodeTemplatePool1Zone1)
					addNodeTemplateToMachineClass(machineClassPool1Zone2, nodeTemplatePool1Zone2)
					addNodeTemplateToMachineClass(machineClassPool2Zone1, nodeTemplatePool2Zone1)
					addNodeTemplateToMachineClass(machineClassPool2Zone2, nodeTemplatePool2Zone2)
					addNodeTemplateToMachineClass(machineClassPool3Zone1, nodeTemplatePool3Zone1)
					addNodeTemplateToMachineClass(machineClassPool3Zone2, nodeTemplatePool3Zone2)

					machineClasses = map[string]interface{}{"machineClasses": []map[string]interface{}{
						machineClassPool1Zone1,
						machineClassPool1Zone2,
						machineClassPool2Zone1,
						machineClassPool2Zone2,
						machineClassPool3Zone1,
						machineClassPool3Zone2,
					}}

					emptyClusterAutoscalerAnnotations := map[string]string{
						"autoscaler.gardener.cloud/max-node-provision-time":              "",
						"autoscaler.gardener.cloud/scale-down-gpu-utilization-threshold": "",
						"autoscaler.gardener.cloud/scale-down-unneeded-time":             "",
						"autoscaler.gardener.cloud/scale-down-unready-time":              "",
						"autoscaler.gardener.cloud/scale-down-utilization-threshold":     "",
					}

					labelsZone1 := utils.MergeStringMaps(poolLabels, map[string]string{gcp.CSIDiskDriverTopologyKey: zone1})
					labelsZone2 := utils.MergeStringMaps(poolLabels, map[string]string{gcp.CSIDiskDriverTopologyKey: zone2})
					machineDeployments = worker.MachineDeployments{
						{
							Name:       machineClassNamePool1Zone1,
							PoolName:   namePool1,
							ClassName:  machineClassWithHashPool1Zone1,
							SecretName: machineClassWithHashPool1Zone1,
							Minimum:    worker.DistributeOverZones(0, minPool1, 2),
							Maximum:    worker.DistributeOverZones(0, maxPool1, 2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.RollingUpdateMachineDeploymentStrategyType,
								RollingUpdate: &machinev1alpha1.RollingUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(0, maxSurgePool1, 2, maxPool1)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(0, maxUnavailablePool1, 2, minPool1)),
									},
								},
							},
							Labels:                       labelsZone1,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
						{
							Name:       machineClassNamePool1Zone2,
							PoolName:   namePool1,
							ClassName:  machineClassWithHashPool1Zone2,
							SecretName: machineClassWithHashPool1Zone2,
							Minimum:    worker.DistributeOverZones(1, minPool1, 2),
							Maximum:    worker.DistributeOverZones(1, maxPool1, 2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.RollingUpdateMachineDeploymentStrategyType,
								RollingUpdate: &machinev1alpha1.RollingUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(1, maxSurgePool1, 2, maxPool1)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(1, maxUnavailablePool1, 2, minPool1)),
									},
								},
							},
							Labels:                       labelsZone2,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
						{
							Name:       machineClassNamePool2Zone1,
							PoolName:   namePool2,
							ClassName:  machineClassWithHashPool2Zone1,
							SecretName: machineClassWithHashPool2Zone1,
							Minimum:    worker.DistributeOverZones(0, minPool2, 2),
							Maximum:    worker.DistributeOverZones(0, maxPool2, 2),
							Priority:   ptr.To(priorityPool2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.RollingUpdateMachineDeploymentStrategyType,
								RollingUpdate: &machinev1alpha1.RollingUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(0, maxSurgePool2, 2, maxPool2)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(0, maxUnavailablePool2, 2, minPool2)),
									},
								},
							},
							Labels:                       labelsZone1,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
						{
							Name:       machineClassNamePool2Zone2,
							PoolName:   namePool2,
							ClassName:  machineClassWithHashPool2Zone2,
							SecretName: machineClassWithHashPool2Zone2,
							Minimum:    worker.DistributeOverZones(1, minPool2, 2),
							Maximum:    worker.DistributeOverZones(1, maxPool2, 2),
							Priority:   ptr.To(priorityPool2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.RollingUpdateMachineDeploymentStrategyType,
								RollingUpdate: &machinev1alpha1.RollingUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(1, maxSurgePool2, 2, maxPool2)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(1, maxUnavailablePool2, 2, minPool2)),
									},
								},
							},
							Labels:                       labelsZone2,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
						{
							Name:       machineClassNamePool3Zone1,
							PoolName:   namePool3,
							ClassName:  machineClassWithHashPool3Zone1,
							SecretName: machineClassWithHashPool3Zone1,
							Minimum:    worker.DistributeOverZones(0, minPool3, 2),
							Maximum:    worker.DistributeOverZones(0, maxPool3, 2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.InPlaceUpdateMachineDeploymentStrategyType,
								InPlaceUpdate: &machinev1alpha1.InPlaceUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(0, maxSurgePool3, 2, maxPool3)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(0, maxUnavailablePool3, 2, minPool3)),
									},
									OrchestrationType: machinev1alpha1.OrchestrationTypeAuto,
								},
							},
							Labels:                       labelsZone1,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
						{
							Name:       machineClassNamePool3Zone2,
							PoolName:   namePool3,
							ClassName:  machineClassWithHashPool3Zone2,
							SecretName: machineClassWithHashPool3Zone2,
							Minimum:    worker.DistributeOverZones(1, minPool3, 2),
							Maximum:    worker.DistributeOverZones(1, maxPool3, 2),
							Strategy: machinev1alpha1.MachineDeploymentStrategy{
								Type: machinev1alpha1.InPlaceUpdateMachineDeploymentStrategyType,
								InPlaceUpdate: &machinev1alpha1.InPlaceUpdateMachineDeployment{
									UpdateConfiguration: machinev1alpha1.UpdateConfiguration{
										MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(1, maxSurgePool3, 2, maxPool3)),
										MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(1, maxUnavailablePool3, 2, minPool3)),
									},
									OrchestrationType: machinev1alpha1.OrchestrationTypeAuto,
								},
							},
							Labels:                       labelsZone2,
							MachineConfiguration:         machineConfiguration,
							ClusterAutoscalerAnnotations: emptyClusterAutoscalerAnnotations,
						},
					}
				}

				It("should return the expected machine deployments when disableExternal IP is true with profile image types", func() {
					setup(true)
					workerCloudRouter := w
					workerCloudRouter.Spec.InfrastructureProviderStatus = &runtime.RawExtension{
						Raw: encode(&apisgcp.InfrastructureStatus{
							ServiceAccountEmail: serviceAccountEmail,
							Networks: apisgcp.NetworkStatus{
								VPC: apisgcp.VPC{
									CloudRouter: &apisgcp.CloudRouter{
										Name: "my-cloudrouter",
									},
								},
								Subnets: []apisgcp.Subnet{
									{
										Name:    subnetName,
										Purpose: apisgcp.PurposeNodes,
									},
								},
							},
						}),
					}
					workerDelegateCloudRouter, _ := NewWorkerDelegate(fakeclient.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workerCloudRouter).WithObjects(
						workerCloudRouter,
						&corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{Name: userDataSecretName, Namespace: namespace},
							Data:       map[string][]byte{userDataSecretDataKey: userData},
						},
					).Build(), scheme, chartApplier, "", workerCloudRouter, cluster)

					// Test WorkerDelegate.DeployMachineClasses()
					chartApplier.EXPECT().ApplyFromEmbeddedFS(
						ctx,
						charts.InternalChart,
						filepath.Join("internal", "machineclass"),
						namespace,
						"machineclass",
						kubernetes.Values(machineClasses),
					)
					err := workerDelegateCloudRouter.DeployMachineClasses(ctx)
					Expect(err).NotTo(HaveOccurred())

					var expectedImages []apiv1alpha1.MachineImage
					if hasCloudProfileCapabilities {
						expectedImages = []apiv1alpha1.MachineImage{
							{
								Name:    machineImageName,
								Version: machineImageVersion,
								Image:   machineImage,
								Capabilities: gardencorev1beta1.Capabilities{
									v1beta1constants.ArchitectureName: []string{archAMD},
								},
							},
							{
								Name:    machineImageName,
								Version: machineImageVersion,
								Image:   machineImage,
								Capabilities: gardencorev1beta1.Capabilities{
									v1beta1constants.ArchitectureName: []string{archARM},
								},
							},
						}
					} else {
						// Without CloudProfile capabilities, the status stores Architecture field (legacy format)
						expectedImages = []apiv1alpha1.MachineImage{
							{
								Name:         machineImageName,
								Version:      machineImageVersion,
								Image:        machineImage,
								Architecture: ptr.To(archAMD),
							},
							{
								Name:         machineImageName,
								Version:      machineImageVersion,
								Image:        machineImage,
								Architecture: ptr.To(archARM),
							},
						}
					}

					// Test WorkerDelegate.UpdateMachineDeployments()
					expectedStatus := &apiv1alpha1.WorkerStatus{
						TypeMeta: metav1.TypeMeta{
							APIVersion: apiv1alpha1.SchemeGroupVersion.String(),
							Kind:       "WorkerStatus",
						},
						MachineImages: expectedImages,
					}
					workerWithExpectedImages := w.DeepCopy()
					workerWithExpectedImages.Status.ProviderStatus = &runtime.RawExtension{
						Object: expectedStatus,
					}
					err = workerDelegateCloudRouter.UpdateMachineImagesStatus(ctx)
					Expect(err).NotTo(HaveOccurred())

					// Test WorkerDelegate.GenerateMachineDeployments()
					result, err := workerDelegateCloudRouter.GenerateMachineDeployments(ctx)
					Expect(err).NotTo(HaveOccurred())
					Expect(result).To(Equal(machineDeployments), "diff: %s", cmp.Diff(machineDeployments, result))
				})
			})

			It("should succeed with ipv4 cluster", func() {
				cluster.Shoot.Spec.Networking.IPFamilies = []gardencorev1beta1.IPFamily{gardencorev1beta1.IPFamilyIPv4}
				wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
				Expect(err).NotTo(HaveOccurred())
				_, err = wd.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				workerDelegate := wd.(*WorkerDelegate)
				mClasses := workerDelegate.GetMachineClasses()
				for _, mClz := range mClasses {
					Expect(mClz["networkInterfaces"]).To(Equal([]map[string]interface{}{{
						"subnetwork":        subnetName,
						"disableExternalIP": true,
					}}))
				}
			})

			It("should succeed with dual-stack cluster", func() {
				cluster.Shoot.Spec.Networking.IPFamilies = []gardencorev1beta1.IPFamily{gardencorev1beta1.IPFamilyIPv4, gardencorev1beta1.IPFamilyIPv6}
				w.Spec.InfrastructureProviderStatus = &runtime.RawExtension{
					Raw: encode(&apisgcp.InfrastructureStatus{
						ServiceAccountEmail: serviceAccountEmail,
						Networks: apisgcp.NetworkStatus{
							Subnets: []apisgcp.Subnet{
								{
									Name:    subnetName,
									Purpose: apisgcp.PurposeNodes,
								},
							},
							IPFamilies: []gardencorev1beta1.IPFamily{gardencorev1beta1.IPFamilyIPv4, gardencorev1beta1.IPFamilyIPv6},
						},
					}),
				}
				wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
				Expect(err).NotTo(HaveOccurred())
				_, err = wd.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				workerDelegate := wd.(*WorkerDelegate)
				mClasses := workerDelegate.GetMachineClasses()
				for _, mClz := range mClasses {
					Expect(mClz["networkInterfaces"]).To(Equal([]map[string]interface{}{{
						"subnetwork":          subnetName,
						"disableExternalIP":   true,
						"stackType":           "IPV4_IPV6",
						"ipv6accessType":      "EXTERNAL",
						"ipCidrRange":         "/24",
						"subnetworkRangeName": "ipv4-pod-cidr",
						"useAliasIPs":         true,
					}}))
				}
			})

			It("should fail because the version is invalid", func() {
				w.Spec.Pools[2].KubernetesVersion = ptr.To("invalid")
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(result).To(BeNil())
			})

			It("should fail because the infrastructure status cannot be decoded", func() {
				w.Spec.InfrastructureProviderStatus = &runtime.RawExtension{}

				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(result).To(BeNil())
			})

			It("should fail because the nodes subnet cannot be found", func() {
				w.Spec.InfrastructureProviderStatus = &runtime.RawExtension{
					Raw: encode(&apisgcp.InfrastructureStatus{}),
				}

				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(result).To(BeNil())
			})

			It("should fail because the machine image for given architecture cannot be found", func() {
				if hasCloudProfileCapabilities {
					// with capabilities the architecture of the machineType is used directly instead of the one from the worker pool
					cluster.CloudProfile.Spec.MachineTypes[0].Capabilities = gardencorev1beta1.Capabilities{
						v1beta1constants.ArchitectureName: []string{archFAKE},
					}
				} else {
					w.Spec.Pools[0].Architecture = ptr.To(archFAKE)
				}

				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(result).To(BeNil())
			})

			It("should fail because the machine image cannot be found", func() {
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, clusterWithoutImages)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).NotTo(ContainSubstring("machine type \"large\" not found in cloud profile \"\""))
				Expect(result).To(BeNil())
			})

			It("should fail because the machine type cannot be found", func() {
				clusterWithoutImages.CloudProfile.Spec.MachineTypes = []gardencorev1beta1.MachineType{}
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, clusterWithoutImages)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("machine type \"large\" not found in cloud profile \"\""))
				Expect(result).To(BeNil())
			})

			It("should fail because the volume size cannot be decoded", func() {
				w.Spec.Pools[0].Volume.Size = "not-decodeable"

				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).To(HaveOccurred())
				Expect(result).To(BeNil())
			})

			It("should set expected machineControllerManager settings on machine deployment", func() {
				testDrainTimeout := metav1.Duration{Duration: 10 * time.Minute}
				testHealthTimeout := metav1.Duration{Duration: 20 * time.Minute}
				testCreationTimeout := metav1.Duration{Duration: 30 * time.Minute}
				testMaxEvictRetries := int32(30)
				testNodeConditions := []string{"ReadonlyFilesystem", "KernelDeadlock", "DiskPressure"}
				w.Spec.Pools[0].MachineControllerManagerSettings = &gardencorev1beta1.MachineControllerManagerSettings{
					MachineDrainTimeout:    &testDrainTimeout,
					MachineCreationTimeout: &testCreationTimeout,
					MachineHealthTimeout:   &testHealthTimeout,
					MaxEvictRetries:        &testMaxEvictRetries,
					NodeConditions:         testNodeConditions,
				}

				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				resultSettings := result[0].MachineConfiguration
				resultNodeConditions := strings.Join(testNodeConditions, ",")

				Expect(err).NotTo(HaveOccurred())
				Expect(resultSettings.MachineDrainTimeout).To(Equal(&testDrainTimeout))
				Expect(resultSettings.MachineCreationTimeout).To(Equal(&testCreationTimeout))
				Expect(resultSettings.MachineHealthTimeout).To(Equal(&testHealthTimeout))
				Expect(resultSettings.MaxEvictRetries).To(Equal(&testMaxEvictRetries))
				Expect(resultSettings.NodeConditions).To(Equal(&resultNodeConditions))
			})

			It("should return generate machine classes with core, extended and virtual resources in the nodeTemplate", func() {
				dongleName := corev1.ResourceName("resources.com/dongle")
				virtualResourceName := corev1.ResourceName("subdomain.domain.com/virtual-resource-name")
				customResources := corev1.ResourceList{
					corev1.ResourceEphemeralStorage: resource.MustParse("30Gi"),
					dongleName:                      resource.MustParse("4"),
				}
				customVirtualResources := corev1.ResourceList{
					virtualResourceName: resource.MustParse("1024"),
				}
				w.Spec.Pools[0].ProviderConfig = &runtime.RawExtension{
					Raw: encode(&apisgcp.WorkerConfig{
						NodeTemplate: &extensionsv1alpha1.NodeTemplate{
							Capacity:        customResources,
							VirtualCapacity: customVirtualResources,
						},
					}),
				}

				expectedCapacity := w.Spec.Pools[0].NodeTemplate.Capacity.DeepCopy()
				maps.Copy(expectedCapacity, customResources)

				wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
				Expect(err).NotTo(HaveOccurred())
				_, err = wd.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				workerDelegate := wd.(*WorkerDelegate)
				mClasses := workerDelegate.GetMachineClasses()
				for _, mClass := range mClasses {
					className := mClass["name"].(string)
					if strings.Contains(className, namePool1) {
						nt := mClass["nodeTemplate"].(machinev1alpha1.NodeTemplate)
						Expect(nt.Capacity).To(Equal(expectedCapacity))
						Expect(nt.VirtualCapacity).To(Equal(customVirtualResources))
					}
				}
			})

			It("should set expected cluster-autoscaler annotations on the machine deployment", func() {
				w.Spec.Pools[0].ClusterAutoscaler = &extensionsv1alpha1.ClusterAutoscalerOptions{
					MaxNodeProvisionTime:             ptr.To(metav1.Duration{Duration: time.Minute}),
					ScaleDownGpuUtilizationThreshold: ptr.To("0.4"),
					ScaleDownUnneededTime:            ptr.To(metav1.Duration{Duration: 2 * time.Minute}),
					ScaleDownUnreadyTime:             ptr.To(metav1.Duration{Duration: 3 * time.Minute}),
					ScaleDownUtilizationThreshold:    ptr.To("0.5"),
				}
				w.Spec.Pools[1].ClusterAutoscaler = nil
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				Expect(result).NotTo(BeNil())

				Expect(result[0].ClusterAutoscalerAnnotations).NotTo(BeNil())
				Expect(result[1].ClusterAutoscalerAnnotations).NotTo(BeNil())

				for k, v := range result[2].ClusterAutoscalerAnnotations {
					Expect(v).To(BeEmpty(), "entry for key %v is not empty", k)
				}
				for k, v := range result[3].ClusterAutoscalerAnnotations {
					Expect(v).To(BeEmpty(), "entry for key %v is not empty", k)
				}

				Expect(result[0].ClusterAutoscalerAnnotations[extensionsv1alpha1.MaxNodeProvisionTimeAnnotation]).To(Equal("1m0s"))
				Expect(result[0].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownGpuUtilizationThresholdAnnotation]).To(Equal("0.4"))
				Expect(result[0].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUnneededTimeAnnotation]).To(Equal("2m0s"))
				Expect(result[0].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUnreadyTimeAnnotation]).To(Equal("3m0s"))
				Expect(result[0].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUtilizationThresholdAnnotation]).To(Equal("0.5"))

				Expect(result[1].ClusterAutoscalerAnnotations[extensionsv1alpha1.MaxNodeProvisionTimeAnnotation]).To(Equal("1m0s"))
				Expect(result[1].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownGpuUtilizationThresholdAnnotation]).To(Equal("0.4"))
				Expect(result[1].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUnneededTimeAnnotation]).To(Equal("2m0s"))
				Expect(result[1].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUnreadyTimeAnnotation]).To(Equal("3m0s"))
				Expect(result[1].ClusterAutoscalerAnnotations[extensionsv1alpha1.ScaleDownUtilizationThresholdAnnotation]).To(Equal("0.5"))
			})

			It("should distribute autoPreserveFailedMachineMax across zones", func() {
				w.Spec.Pools[0].MachineControllerManagerSettings = &gardencorev1beta1.MachineControllerManagerSettings{
					AutoPreserveFailedMachineMax: new(int32(4)),
				}
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				Expect(result).NotTo(BeNil())
				Expect(result[0].AutoPreserveFailedMachineMax).To(Equal(int32(2)))
				Expect(result[1].AutoPreserveFailedMachineMax).To(Equal(int32(2)))
			})

			It("should set autoPreserveFailedMachineMax to 0 per zone when machineControllerManagerSettings is nil", func() {
				w.Spec.Pools[0].MachineControllerManagerSettings = nil
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				Expect(result).NotTo(BeNil())
				Expect(result[0].AutoPreserveFailedMachineMax).To(Equal(int32(0)))
				Expect(result[1].AutoPreserveFailedMachineMax).To(Equal(int32(0)))
			})

			It("should set autoPreserveFailedMachineMax to 0 per zone when autoPreserveFailedMachineMax is nil", func() {
				w.Spec.Pools[0].MachineControllerManagerSettings = &gardencorev1beta1.MachineControllerManagerSettings{
					AutoPreserveFailedMachineMax: nil,
				}
				workerDelegate, _ = NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)

				result, err := workerDelegate.GenerateMachineDeployments(ctx)
				Expect(err).NotTo(HaveOccurred())
				Expect(result).NotTo(BeNil())
				Expect(result[0].AutoPreserveFailedMachineMax).To(Equal(int32(0)))
				Expect(result[1].AutoPreserveFailedMachineMax).To(Equal(int32(0)))
			})

			DescribeTable("Set correct onHostMaintenance option for specific machine types",
				func(machineType string, expectedOnHostMaintenance string) {
					cluster.CloudProfile.Spec.MachineTypes = append(
						cluster.CloudProfile.Spec.MachineTypes,
						gardencorev1beta1.MachineType{Name: machineType},
					)
					w.Spec.Pools = []extensionsv1alpha1.WorkerPool{
						{
							Name:           namePool1,
							Minimum:        minPool1,
							Maximum:        maxPool1,
							MaxSurge:       maxSurgePool1,
							MaxUnavailable: maxUnavailablePool1,
							MachineType:    machineType,
							Architecture:   ptr.To(archAMD),
							MachineImage: extensionsv1alpha1.MachineImage{
								Name:    machineImageName,
								Version: machineImageVersion,
							},
							NodeTemplate: &extensionsv1alpha1.NodeTemplate{
								Capacity: nodeCapacity,
							},
							UserDataSecretRef: corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
								Key:                  userDataSecretDataKey,
							},
							Volume: &extensionsv1alpha1.Volume{
								Type: &volumeType,
								Size: fmt.Sprintf("%dGi", volumeSize),
							},
							Zones: []string{
								zone1,
							},
							Labels:              poolLabels,
							NodeAgentSecretName: &nodeAgentSecretName,
						},
					}

					wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
					Expect(err).NotTo(HaveOccurred())
					_, err = wd.GenerateMachineDeployments(ctx)
					Expect(err).NotTo(HaveOccurred())
					workerDelegate := wd.(*WorkerDelegate)
					mClasses := workerDelegate.GetMachineClasses()
					Expect(mClasses).To(HaveLen(1))
					scheduling, ok := mClasses[0]["scheduling"].(map[string]interface{})
					Expect(ok).To(BeTrue())
					Expect(scheduling["onHostMaintenance"]).To(Equal(expectedOnHostMaintenance))
					Expect(scheduling["automaticRestart"]).To(BeTrue())
					Expect(scheduling["preemptible"]).To(BeFalse())
				},
				Entry("MIGRATE for general purpose machine types", "n4-standard-8", "MIGRATE"),
				Entry("TERMINATE for bare metal machine types", "c3-highcpu-192-metal", "TERMINATE"),
				Entry("TERMINATE for H4D machine types", "h4d-standard-192", "TERMINATE"),
				Entry("MIGRATE for Z3 machines with low storage", "z3-highmem-8-highlssd", "MIGRATE"),
				Entry("TERMINATE for Z3 machines with high storage", "z3-highmem-88-highlssd", "TERMINATE"),
				Entry("TERMINATE for machines with TPUs", "ct6e-standard-4t", "TERMINATE"),
			)

			DescribeTable("should render advancedMachineFeatures.enableNestedVirtualization into the machine class spec",
				func(workerConfig *apisgcp.WorkerConfig, expectPresent bool, expectedValue bool) {
					w.Spec.Pools = []extensionsv1alpha1.WorkerPool{
						{
							Name:           namePool1,
							Minimum:        minPool1,
							Maximum:        maxPool1,
							MaxSurge:       maxSurgePool1,
							MaxUnavailable: maxUnavailablePool1,
							MachineType:    machineNameAMD,
							Architecture:   ptr.To(archAMD),
							MachineImage: extensionsv1alpha1.MachineImage{
								Name:    machineImageName,
								Version: machineImageVersion,
							},
							NodeTemplate: &extensionsv1alpha1.NodeTemplate{
								Capacity: nodeCapacity,
							},
							ProviderConfig: &runtime.RawExtension{
								Raw: encode(workerConfig),
							},
							UserDataSecretRef: corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
								Key:                  userDataSecretDataKey,
							},
							Volume: &extensionsv1alpha1.Volume{
								Type: &volumeType,
								Size: fmt.Sprintf("%dGi", volumeSize),
							},
							Zones: []string{
								zone1,
							},
							Labels:              poolLabels,
							NodeAgentSecretName: &nodeAgentSecretName,
						},
					}

					wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
					Expect(err).NotTo(HaveOccurred())
					_, err = wd.GenerateMachineDeployments(ctx)
					Expect(err).NotTo(HaveOccurred())
					workerDelegate := wd.(*WorkerDelegate)

					mClasses := workerDelegate.GetMachineClasses()
					Expect(mClasses).To(HaveLen(1))

					if !expectPresent {
						Expect(mClasses[0]).NotTo(HaveKey("advancedMachineFeatures"))
						return
					}

					advancedMachineFeatures, ok := mClasses[0]["advancedMachineFeatures"].(map[string]interface{})
					Expect(ok).To(BeTrue(), "advancedMachineFeatures should be a map")
					Expect(advancedMachineFeatures).To(HaveKeyWithValue("enableNestedVirtualization", expectedValue))
				},
				Entry("enableNestedVirtualization=true",
					&apisgcp.WorkerConfig{
						AdvancedMachineFeatures: &apisgcp.AdvancedMachineFeatures{
							EnableNestedVirtualization: ptr.To(true),
						},
					}, true, true),
				Entry("enableNestedVirtualization=false",
					&apisgcp.WorkerConfig{
						AdvancedMachineFeatures: &apisgcp.AdvancedMachineFeatures{
							EnableNestedVirtualization: ptr.To(false),
						},
					}, true, false),
				Entry("advancedMachineFeatures nil -> key omitted",
					&apisgcp.WorkerConfig{}, false, false),
			)

			DescribeTable("should render resourcePolicies into the machine class spec",
				func(workerConfig *apisgcp.WorkerConfig, expected []string) {
					w.Spec.Pools = []extensionsv1alpha1.WorkerPool{
						{
							Name:           namePool1,
							Minimum:        minPool1,
							Maximum:        maxPool1,
							MaxSurge:       maxSurgePool1,
							MaxUnavailable: maxUnavailablePool1,
							MachineType:    machineNameAMD,
							Architecture:   ptr.To(archAMD),
							MachineImage: extensionsv1alpha1.MachineImage{
								Name:    machineImageName,
								Version: machineImageVersion,
							},
							NodeTemplate: &extensionsv1alpha1.NodeTemplate{
								Capacity: nodeCapacity,
							},
							ProviderConfig: &runtime.RawExtension{
								Raw: encode(workerConfig),
							},
							UserDataSecretRef: corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: userDataSecretName},
								Key:                  userDataSecretDataKey,
							},
							Volume: &extensionsv1alpha1.Volume{
								Type: &volumeType,
								Size: fmt.Sprintf("%dGi", volumeSize),
							},
							Zones: []string{
								zone1,
							},
							Labels:              poolLabels,
							NodeAgentSecretName: &nodeAgentSecretName,
						},
					}

					wd, err := NewWorkerDelegate(c, scheme, chartApplier, "", w, cluster)
					Expect(err).NotTo(HaveOccurred())
					_, err = wd.GenerateMachineDeployments(ctx)
					Expect(err).NotTo(HaveOccurred())
					workerDelegate := wd.(*WorkerDelegate)

					mClasses := workerDelegate.GetMachineClasses()
					Expect(mClasses).To(HaveLen(1))

					if expected == nil {
						Expect(mClasses[0]).NotTo(HaveKey("resourcePolicies"))
						return
					}
					Expect(mClasses[0]).To(HaveKeyWithValue("resourcePolicies", expected))
				},
				Entry("resourcePolicies set",
					&apisgcp.WorkerConfig{
						ResourcePolicies: []string{"my-compact-policy"},
					}, []string{"my-compact-policy"}),
				Entry("resourcePolicies nil -> key omitted",
					&apisgcp.WorkerConfig{}, nil),
			)

			DescribeTable("should generate same worker pool hash even when virtualCapacity is newly added or changed", Label("virtualCapacity"),
				func(w1Def string, w2Def string) {
					var w1, w2 extensionsv1alpha1.Worker
					var w1Config, w2Config *apisgcp.WorkerConfig
					err := loadDecodeWorker(decoder, w1Def, &w1)
					Expect(err).ToNot(HaveOccurred())

					err = loadDecodeWorker(decoder, w2Def, &w2)
					Expect(err).ToNot(HaveOccurred())

					w1Config, err = decodePoolProviderConfig(decoder, w1.Spec.Pools[0])
					Expect(err).ToNot(HaveOccurred())

					w2Config, err = decodePoolProviderConfig(decoder, w2.Spec.Pools[0])
					Expect(err).ToNot(HaveOccurred())

					w1PoolHashDataV2, err := WorkerPoolHashDataV2(w1.Spec.Pools[0], w1Config)
					Expect(err).ToNot(HaveOccurred())

					w2PoolHashDataV2, err := WorkerPoolHashDataV2(w2.Spec.Pools[0], w2Config)
					Expect(err).ToNot(HaveOccurred())

					w1Hash, err := worker.WorkerPoolHash(w1.Spec.Pools[0], cluster, w1PoolHashDataV2, nil)
					Expect(err).ToNot(HaveOccurred())

					w2Hash, err := worker.WorkerPoolHash(w2.Spec.Pools[0], cluster, w2PoolHashDataV2, nil)
					Expect(err).ToNot(HaveOccurred())

					Expect(w1Hash).To(Equal(w2Hash), fmt.Sprintf("w1Def: %q, w2Def:%q, w1Hash: %q, w2Hash: %q", w1Def, w2Def, w1Hash, w2Hash))
				},
				Entry("with existing providerConfig but no existing nodeTemplate", "testdata/worker-a1.yaml", "testdata/worker-a2.yaml"),
				Entry("with existing providerConfig and nodeTemplate", "testdata/worker-b1.yaml", "testdata/worker-b2.yaml"),
				Entry("with existing virtualCapacity that changes", "testdata/worker-c1.yaml", "testdata/worker-c2.yaml"))

			Describe("ComputeAdditionalHashDataV2", func() {
				var (
					workerConfig     apisgcp.WorkerConfig
					workerConfigData []byte
					pool             extensionsv1alpha1.WorkerPool
				)

				BeforeEach(func() {
					pool = extensionsv1alpha1.WorkerPool{
						Name: "pool1",
						Volume: &extensionsv1alpha1.Volume{
							Encrypted: ptr.To(true),
						},
						DataVolumes: []extensionsv1alpha1.DataVolume{
							{
								Name:      "data-volume-1",
								Encrypted: ptr.To(true),
								Size:      "10Gi",
								Type:      ptr.To("type1"),
							},
							{
								Name:      "data-volume-2",
								Encrypted: ptr.To(false),
								Size:      "20Gi",
								Type:      ptr.To("type2"),
							},
						},
					}
					workerConfig = apisgcp.WorkerConfig{
						GPU: &apisgcp.GPU{
							AcceleratorType: "gpu-accel",
							Count:           4,
						},
						Volume: &apisgcp.Volume{
							LocalSSDInterface: ptr.To("ssd-interface"),
							Encryption: &apisgcp.DiskEncryption{
								KmsKeyName:           ptr.To("vol-enc-kms-name"),
								KmsKeyServiceAccount: ptr.To("vol-enc-kms-sa"),
							},
						},
						MinCpuPlatform: ptr.To("min-cpu-platform"),
						ServiceAccount: &apisgcp.ServiceAccount{
							Email: serviceAccountEmail,
							Scopes: []string{
								"scope-a",
								"scope-b",
							},
						},
					}
					workerConfigData = encode(&workerConfig)
					pool.ProviderConfig = &runtime.RawExtension{
						Raw: workerConfigData,
					}
				})

				It("should return the expected hash data when k8s version >= 1.35 ", func() {
					pool.KubernetesVersion = ptr.To("1.35.0") // new hash data strategy for ProviderConfig beginning from 1.35.0 onwards
					workerConfig.NodeTemplate = &extensionsv1alpha1.NodeTemplate{
						Capacity: w.Spec.Pools[0].NodeTemplate.Capacity.DeepCopy(),
					}
					got, err := WorkerPoolHashDataV2(pool, &workerConfig)
					Expect(err).NotTo(HaveOccurred())
					want := []string{
						"cpu=8",
						"gpu=0",
						"memory=137438953472",
						"gpu-accel",
						"4",
						"ssd-interface",
						"vol-enc-kms-name",
						"vol-enc-kms-sa",
						"min-cpu-platform",
						"service@account.com",
						"scope-a",
						"scope-b",
					}
					Expect(got).To(Equal(want))

					// Now add some virtual resources to workerConfig.NodeTemplate.VirtualCapacity
					// This should not change the hash data.
					virtualResourceName := corev1.ResourceName("subdomain.domain.com/virtual-resource-name")
					virtualResourceQuant := resource.MustParse("1024")
					customVirtualResources := corev1.ResourceList{
						virtualResourceName: virtualResourceQuant,
					}
					workerConfig.NodeTemplate.VirtualCapacity = customVirtualResources.DeepCopy()

					got, err = WorkerPoolHashDataV2(pool, &workerConfig)
					Expect(err).NotTo(HaveOccurred())
					Expect(got).To(Equal(want))
				})
			})
		},
			Entry("cloudprofile with capabilities", true),
			Entry("cloudprofile without capabilities", false),
		)
	})

	Describe("WorkerPoolHashDataV2 with AdvancedMachineFeatures", func() {
		var pool extensionsv1alpha1.WorkerPool

		BeforeEach(func() {
			pool = extensionsv1alpha1.WorkerPool{
				KubernetesVersion: ptr.To("1.35.0"),
			}
		})

		It("should include enableNestedVirtualization=true in hash data when set", func() {
			cfg := &apisgcp.WorkerConfig{
				AdvancedMachineFeatures: &apisgcp.AdvancedMachineFeatures{
					EnableNestedVirtualization: ptr.To(true),
				},
			}
			got, err := WorkerPoolHashDataV2(pool, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(ContainElement("enableNestedVirtualization=true"))
		})

		It("should include enableNestedVirtualization=false in hash data when set", func() {
			cfg := &apisgcp.WorkerConfig{
				AdvancedMachineFeatures: &apisgcp.AdvancedMachineFeatures{
					EnableNestedVirtualization: ptr.To(false),
				},
			}
			got, err := WorkerPoolHashDataV2(pool, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(ContainElement("enableNestedVirtualization=false"))
		})

		It("should not include advancedMachineFeatures in hash data when nil", func() {
			cfg := &apisgcp.WorkerConfig{}
			got, err := WorkerPoolHashDataV2(pool, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeEmpty())
		})
	})

	Describe("WorkerPoolHashDataV2 with ResourcePolicies", func() {
		var pool extensionsv1alpha1.WorkerPool

		BeforeEach(func() {
			pool = extensionsv1alpha1.WorkerPool{
				KubernetesVersion: ptr.To("1.35.0"),
			}
		})

		It("should include resource policies in hash data when set", func() {
			cfg := &apisgcp.WorkerConfig{
				ResourcePolicies: []string{"my-compact-policy", "other-policy"},
			}
			got, err := WorkerPoolHashDataV2(pool, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal([]string{"resourcePolicy=my-compact-policy", "resourcePolicy=other-policy"}))
		})

		It("should not include resource policies in hash data when not set", func() {
			cfg := &apisgcp.WorkerConfig{}
			got, err := WorkerPoolHashDataV2(pool, cfg)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeEmpty())
		})
	})

	Describe("sanitize gcp label/value ", func() {
		It("gcp label must start with lowercase character", func() {
			Expect(SanitizeGcpLabel("////Abcd-efg")).To(Equal("abcd-efg"))
			Expect(SanitizeGcpLabel("1Abcd-efg")).To(Equal("abcd-efg"))
		})
		It("gcp label value can  start with '-' ", func() {
			Expect(SanitizeGcpLabelValue("////Abcd-efg")).To(Equal("____abcd-efg"))
			Expect(SanitizeGcpLabelValue("1Abcd-efg")).To(Equal("1abcd-efg"))
		})
		It("label can be at most 63 characters long", func() {
			Expect(SanitizeGcpLabel("abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz0123456789abcd")).To(Equal("abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz0123456789a"))
		})
	})
})

func encode(obj runtime.Object) []byte {
	data, _ := json.Marshal(obj)
	return data
}

func useDefaultMachineClass(def map[string]interface{}, key string, value interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(def)+1)

	for k, v := range def {
		out[k] = v
	}

	out[key] = value
	return out
}

func addNodeTemplateToMachineClass(class map[string]interface{}, nodeTemplate machinev1alpha1.NodeTemplate) {
	class["nodeTemplate"] = nodeTemplate
}

func addNameAndSecretToMachineClass(class map[string]interface{}, name string, credentialsSecretRef corev1.SecretReference) {
	class["name"] = name
	class["resourceLabels"] = map[string]string{
		v1beta1constants.GardenerPurpose: v1beta1constants.GardenPurposeMachineClass,
	}
	class["credentialsSecretRef"] = map[string]interface{}{
		"name":      credentialsSecretRef.Name,
		"namespace": credentialsSecretRef.Namespace,
	}
}

func loadDecodeWorker(decoder runtime.Decoder, filePath string, w *extensionsv1alpha1.Worker) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	_, _, err = decoder.Decode(data, nil, w)
	if err != nil {
		return err
	}
	return nil
}

func decodePoolProviderConfig(decoder runtime.Decoder, pool extensionsv1alpha1.WorkerPool) (workerConfig *apisgcp.WorkerConfig, err error) {
	workerConfig = &apisgcp.WorkerConfig{}
	if pool.ProviderConfig != nil && pool.ProviderConfig.Raw != nil {
		if _, _, err = decoder.Decode(pool.ProviderConfig.Raw, nil, workerConfig); err != nil {
			err = fmt.Errorf("could not decode provider config: %+v", err)
			return
		}
	}
	return
}
