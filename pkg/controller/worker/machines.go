// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/gardener/gardener/extensions/pkg/controller/worker"
	genericworkeractuator "github.com/gardener/gardener/extensions/pkg/controller/worker/genericactuator"
	gardencorev1beta1helper "github.com/gardener/gardener/pkg/api/core/v1beta1/helper"
	extensionsv1alpha1helper "github.com/gardener/gardener/pkg/api/extensions/v1alpha1/helper"
	gardencorev1beta1 "github.com/gardener/gardener/pkg/apis/core/v1beta1"
	v1beta1constants "github.com/gardener/gardener/pkg/apis/core/v1beta1/constants"
	"github.com/gardener/gardener/pkg/apis/extensions/v1alpha1"
	"github.com/gardener/gardener/pkg/client/kubernetes"
	"github.com/gardener/gardener/pkg/utils"
	versionutils "github.com/gardener/gardener/pkg/utils/version"
	machinev1alpha1 "github.com/gardener/machine-controller-manager/pkg/apis/machine/v1alpha1"
	computev1 "google.golang.org/api/compute/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gardener/gardener-extension-provider-gcp/charts"
	apisgcp "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp"
	gcpapihelper "github.com/gardener/gardener-extension-provider-gcp/pkg/apis/gcp/helper"
	"github.com/gardener/gardener-extension-provider-gcp/pkg/controller/infrastructure/infraflow"
	"github.com/gardener/gardener-extension-provider-gcp/pkg/gcp"
)

var labelRegex = regexp.MustCompile(`[^a-z0-9_-]`)

// InitializeCapacity is a handle to make the function accessible to the tests.
var InitializeCapacity = initializeCapacity

const (
	maxGcpLabelCharactersSize = 63
	// ResourceGPU is the GPU resource. It should be a non-negative integer.
	ResourceGPU corev1.ResourceName = "gpu"
	// VolumeTypeScratch is the gcp SCRATCH volume type
	VolumeTypeScratch = "SCRATCH"
)

var (
	// AllowedTypesIops are the volume types for which iops can be configured
	AllowedTypesIops = []string{gcp.PersistentDiskExtreme, gcp.HyperDiskExtreme, gcp.HyperDiskBalanced}
	// AllowedTypesThroughput are the volume types for which throughput can be configured
	AllowedTypesThroughput = []string{gcp.HyperDiskThroughput, gcp.HyperDiskBalanced}
)

// MachineClassKind yields the name of the machine class kind used by GCP provider.
func (w *WorkerDelegate) MachineClassKind() string {
	return "MachineClass"
}

// MachineClass yields a newly initialized machine class object.
func (w *WorkerDelegate) MachineClass() client.Object {
	return &machinev1alpha1.MachineClass{}
}

// MachineClassList yields a newly initialized MachineClassList object.
func (w *WorkerDelegate) MachineClassList() client.ObjectList {
	return &machinev1alpha1.MachineClassList{}
}

// DeployMachineClasses generates and creates the GCP specific machine classes.
func (w *WorkerDelegate) DeployMachineClasses(ctx context.Context) error {
	if w.machineClasses == nil {
		if err := w.generateMachineConfig(ctx); err != nil {
			return err
		}
	}

	return w.seedChartApplier.ApplyFromEmbeddedFS(ctx, charts.InternalChart, filepath.Join(charts.InternalChartsPath, "machineclass"), w.worker.Namespace, "machineclass", kubernetes.Values(map[string]interface{}{"machineClasses": w.machineClasses}))
}

// GenerateMachineDeployments generates the configuration for the desired machine deployments.
func (w *WorkerDelegate) GenerateMachineDeployments(ctx context.Context) (worker.MachineDeployments, error) {
	if w.machineDeployments == nil {
		if err := w.generateMachineConfig(ctx); err != nil {
			return nil, err
		}
	}
	return w.machineDeployments, nil
}

func formatNodeCIDRMask(val *int32, defaultVal int) string {
	return fmt.Sprintf("/%d", ptr.Deref(val, int32(defaultVal))) // #nosec: G115 -- netmask is limited in size
}

func (w *WorkerDelegate) generateMachineConfig(ctx context.Context) error {
	var (
		machineDeployments = worker.MachineDeployments{}
		machineClasses     []map[string]interface{}
		machineImages      []apisgcp.MachineImage
		labelCopies        = make([]PoolLabelCopies, 0, len(w.worker.Spec.Pools))
		// The limits are not enforced during deletion, so that Workers created before the limits were introduced can
		// still be deleted (the machine classes are deployed again to refresh the credentials before the cleanup).
		// The Shoot spec cannot be changed once its deletion has started, so no new oversized pools can be added.
		enforceLimits = w.worker.DeletionTimestamp == nil
	)

	// Normalize capability definitions once at the entry point.
	// This ensures all downstream code can assume capabilities are always present.
	capabilityDefinitions := gcpapihelper.NormalizeCapabilityDefinitions(w.cluster.CloudProfile.Spec.MachineCapabilities)

	infrastructureStatus := &apisgcp.InfrastructureStatus{}
	if _, _, err := w.decoder.Decode(w.worker.Spec.InfrastructureProviderStatus.Raw, nil, infrastructureStatus); err != nil {
		return err
	}

	nodesSubnet, err := gcpapihelper.FindSubnetByPurpose(infrastructureStatus.Networks.Subnets, apisgcp.PurposeNodes)
	if err != nil {
		return err
	}

	// Determine the pod secondary range name: use PodSecondaryRangeName from BYO config if available,
	// otherwise fall back to the hardcoded managed default.
	podSecondaryRangeName := infraflow.DefaultSecondarySubnetName
	if w.cluster.Shoot.Spec.Provider.InfrastructureConfig != nil {
		infraConfig := &apisgcp.InfrastructureConfig{}
		if _, _, err := w.decoder.Decode(w.cluster.Shoot.Spec.Provider.InfrastructureConfig.Raw, nil, infraConfig); err != nil {
			return err
		}
		if infraConfig.Networks.SubnetWorkers != nil && infraConfig.Networks.SubnetWorkers.PodSecondaryRangeName != nil {
			podSecondaryRangeName = *infraConfig.Networks.SubnetWorkers.PodSecondaryRangeName
		}
	}

	for _, pool := range w.worker.Spec.Pools {
		zoneLen := int32(len(pool.Zones)) // #nosec: G115 - We check if pool zones exceeds max_int32.

		workerConfig := &apisgcp.WorkerConfig{}
		if pool.ProviderConfig != nil && pool.ProviderConfig.Raw != nil {
			if _, _, err := w.decoder.Decode(pool.ProviderConfig.Raw, nil, workerConfig); err != nil {
				return fmt.Errorf("could not decode provider config: %+v", err)
			}
		}

		workerPoolHash, err := w.generateWorkerPoolHash(pool, *workerConfig)
		if err != nil {
			return err
		}

		poolLabels := getGCPPoolLabels(w.worker, pool, w.cluster.Shoot.Status.TechnicalID)

		// The GCP labels are rendered into the MachineClass once per disk and zone. Fail early instead of rendering
		// a huge chart that could exhaust the memory of the extension.
		if enforceLimits && len(poolLabels) > MaxGCPLabels {
			return fmt.Errorf("worker pool %q: %s", pool.Name, TooManyLabelsMessage(len(poolLabels)))
		}
		if enforceLimits && len(pool.DataVolumes) > MaxDataVolumes {
			return fmt.Errorf("worker pool %q: %s", pool.Name, TooManyDataVolumesMessage(len(pool.DataVolumes)))
		}

		machineTypeFromCloudProfile := gardencorev1beta1helper.FindMachineTypeByName(w.cluster.CloudProfile.Spec.MachineTypes, pool.MachineType)
		if machineTypeFromCloudProfile == nil {
			return fmt.Errorf("machine type %q not found in cloud profile %q", pool.MachineType, w.cluster.CloudProfile.Name)
		}

		workerArchitecture := ptr.Deref(pool.Architecture, v1beta1constants.ArchitectureAMD64)
		// Normalize machine type capabilities to include architecture
		machineTypeCapabilities := gcpapihelper.NormalizeMachineTypeCapabilities(machineTypeFromCloudProfile.Capabilities, &workerArchitecture, capabilityDefinitions)

		machineImage, err := w.selectMachineImageForWorkerPool(pool.MachineImage.Name, pool.MachineImage.Version, &workerArchitecture, machineTypeCapabilities, capabilityDefinitions)
		if err != nil {
			return err
		}

		// machineImages will be stored as worker status. So the original MachineCapabilities are required to determine the status format.
		machineImages = ensureUniformMachineImages(machineImages, w.cluster.CloudProfile.Spec.MachineCapabilities)
		machineImages = appendMachineImage(machineImages, *machineImage, w.cluster.CloudProfile.Spec.MachineCapabilities)

		disks := make([]map[string]interface{}, 0)
		// root volume
		if pool.Volume != nil {
			disk, err := createDiskSpecBootVolume(pool.Volume, machineImage.Image, workerConfig, poolLabels)
			if err != nil {
				return err
			}
			disks = append(disks, disk)
		}

		// additional volumes
		for _, volume := range pool.DataVolumes {
			disk, err := createDiskSpecDataVolume(volume, workerConfig, poolLabels)
			if err != nil {
				return err
			}
			disks = append(disks, disk)
		}

		labelCopies = append(labelCopies, PoolLabelCopies{Name: pool.Name, Labels: len(poolLabels), Disks: len(disks), Zones: len(pool.Zones)})

		serviceAccounts := make([]map[string]interface{}, 0)
		if workerConfig.ServiceAccount != nil {
			serviceAccounts = append(serviceAccounts, map[string]interface{}{
				"email":  workerConfig.ServiceAccount.Email,
				"scopes": workerConfig.ServiceAccount.Scopes,
			})
		} else if len(infrastructureStatus.ServiceAccountEmail) != 0 {
			serviceAccounts = append(serviceAccounts, map[string]interface{}{
				"email":  infrastructureStatus.ServiceAccountEmail,
				"scopes": []string{computev1.ComputeScope},
			})
		}

		userData, err := worker.FetchUserData(ctx, w.client, w.worker.Namespace, pool)
		if err != nil {
			return err
		}

		for zoneIndex, zone := range pool.Zones {
			zoneIdx := int32(zoneIndex) // #nosec: G115 - We check if pool zones exceeds max_int32.
			ipCidrRange := formatNodeCIDRMask(nil, 24)

			if kcc := w.cluster.Shoot.Spec.Kubernetes.KubeControllerManager; kcc != nil {
				ipCidrRange = formatNodeCIDRMask(kcc.NodeCIDRMaskSize, 24)
			}

			machineClassSpec := map[string]interface{}{
				"region":             w.worker.Spec.Region,
				"zone":               zone,
				"canIpForward":       true,
				"deletionProtection": false,
				"description":        fmt.Sprintf("Machine of Shoot %s created by machine-controller-manager.", w.worker.Name),
				"disks":              disks,
				"labels":             poolLabels,
				// TODO: make this configurable for the user
				"metadata": []map[string]string{
					{
						"key":   "block-project-ssh-keys",
						"value": "TRUE",
					},
				},
				"machineType": pool.MachineType,
				"networkInterfaces": []map[string]interface{}{
					{
						"subnetwork":        nodesSubnet.Name,
						"disableExternalIP": true,
					},
				},
				"secret": map[string]interface{}{
					"cloudConfig": string(userData),
				},
				"credentialsSecretRef": map[string]interface{}{
					"name":      w.worker.Spec.SecretRef.Name,
					"namespace": w.worker.Spec.SecretRef.Namespace,
				},
				"serviceAccounts": serviceAccounts,
				"tags": []string{
					w.cluster.Shoot.Status.TechnicalID,
					fmt.Sprintf("kubernetes-io-cluster-%s", w.cluster.Shoot.Status.TechnicalID),
					"kubernetes-io-role-node",
				},
			}

			if !gardencorev1beta1.IsIPv4SingleStack(infrastructureStatus.Networks.IPFamilies) {
				machineClassSpec["networkInterfaces"] = []map[string]interface{}{
					{
						"useAliasIPs":         true,
						"subnetwork":          nodesSubnet.Name,
						"disableExternalIP":   true,
						"stackType":           w.getStackType(),
						"ipv6accessType":      "EXTERNAL",
						"ipCidrRange":         ipCidrRange,
						"subnetworkRangeName": podSecondaryRangeName,
					},
				}
			}

			var (
				deploymentName = fmt.Sprintf("%s-%s-z%d", w.cluster.Shoot.Status.TechnicalID, pool.Name, zoneIndex+1)
				className      = fmt.Sprintf("%s-%s", deploymentName, workerPoolHash)
				gpuCount       int32
			)

			updateConfiguration := machinev1alpha1.UpdateConfiguration{
				MaxSurge:       ptr.To(worker.DistributePositiveIntOrPercent(zoneIdx, pool.MaxSurge, zoneLen, pool.Maximum)),
				MaxUnavailable: ptr.To(worker.DistributePositiveIntOrPercent(zoneIdx, pool.MaxUnavailable, zoneLen, pool.Minimum)),
			}

			machineDeploymentStrategy := machinev1alpha1.MachineDeploymentStrategy{
				Type: machinev1alpha1.RollingUpdateMachineDeploymentStrategyType,
				RollingUpdate: &machinev1alpha1.RollingUpdateMachineDeployment{
					UpdateConfiguration: updateConfiguration,
				},
			}

			if gardencorev1beta1helper.IsUpdateStrategyInPlace(pool.UpdateStrategy) {
				machineDeploymentStrategy = machinev1alpha1.MachineDeploymentStrategy{
					Type: machinev1alpha1.InPlaceUpdateMachineDeploymentStrategyType,
					InPlaceUpdate: &machinev1alpha1.InPlaceUpdateMachineDeployment{
						UpdateConfiguration: updateConfiguration,
						OrchestrationType:   machinev1alpha1.OrchestrationTypeAuto,
					},
				}

				if gardencorev1beta1helper.IsUpdateStrategyManualInPlace(pool.UpdateStrategy) {
					machineDeploymentStrategy.InPlaceUpdate.OrchestrationType = machinev1alpha1.OrchestrationTypeManual
				}
			}

			var preserveMax int32
			if pool.MachineControllerManagerSettings != nil {
				preserveMax = ptr.Deref(pool.MachineControllerManagerSettings.AutoPreserveFailedMachineMax, 0)
			}

			machineDeployments = append(machineDeployments, worker.MachineDeployment{
				Name:                         deploymentName,
				PoolName:                     pool.Name,
				ClassName:                    className,
				SecretName:                   className,
				Minimum:                      worker.DistributeOverZones(zoneIdx, pool.Minimum, zoneLen),
				Maximum:                      worker.DistributeOverZones(zoneIdx, pool.Maximum, zoneLen),
				Strategy:                     machineDeploymentStrategy,
				Priority:                     pool.Priority,
				Labels:                       addTopologyLabel(pool.Labels, zone),
				Annotations:                  pool.Annotations,
				Taints:                       pool.Taints,
				MachineConfiguration:         genericworkeractuator.ReadMachineConfiguration(pool),
				ClusterAutoscalerAnnotations: extensionsv1alpha1helper.GetMachineDeploymentClusterAutoscalerAnnotations(pool.ClusterAutoscaler),
				AutoPreserveFailedMachineMax: worker.DistributeOverZones(zoneIdx, preserveMax, zoneLen),
			})

			machineClassSpec["name"] = className
			machineClassSpec["resourceLabels"] = map[string]string{
				v1beta1constants.GardenerPurpose: v1beta1constants.GardenPurposeMachineClass,
			}

			if pool.MachineImage.Name != "" && pool.MachineImage.Version != "" {
				machineClassSpec["operatingSystem"] = map[string]interface{}{
					"operatingSystemName":    pool.MachineImage.Name,
					"operatingSystemVersion": strings.ReplaceAll(pool.MachineImage.Version, "+", "_"),
				}
			}

			if workerConfig.GPU != nil {
				machineClassSpec["gpu"] = map[string]interface{}{
					"acceleratorType": workerConfig.GPU.AcceleratorType,
					"count":           workerConfig.GPU.Count,
				}
				// using this gpu count for scale-from-zero cases
				gpuCount = workerConfig.GPU.Count
			}

			if workerConfig.MinCpuPlatform != nil {
				machineClassSpec["minCpuPlatform"] = *workerConfig.MinCpuPlatform
			}

			if workerConfig.AdvancedMachineFeatures != nil && workerConfig.AdvancedMachineFeatures.EnableNestedVirtualization != nil {
				machineClassSpec["advancedMachineFeatures"] = map[string]interface{}{
					"enableNestedVirtualization": *workerConfig.AdvancedMachineFeatures.EnableNestedVirtualization,
				}
			}
			var nodeTemplate *v1alpha1.NodeTemplate
			if pool.NodeTemplate != nil {
				nodeTemplate = pool.NodeTemplate.DeepCopy()
			}
			if workerConfig.NodeTemplate != nil {
				// Support extended resources by copying into nodeTemplate.Capacity and virtualCapacity, overriding if needed
				maps.Copy(nodeTemplate.Capacity, workerConfig.NodeTemplate.Capacity)
				if nodeTemplate.VirtualCapacity == nil {
					nodeTemplate.VirtualCapacity = corev1.ResourceList{}
				}
				maps.Copy(nodeTemplate.VirtualCapacity, workerConfig.NodeTemplate.VirtualCapacity)
			}
			hasGpus := false
			if nodeTemplate != nil {
				template := machinev1alpha1.NodeTemplate{
					// always overwrite the GPU count if it was provided in the WorkerConfig.
					Capacity:        initializeCapacity(nodeTemplate.Capacity, gpuCount),
					VirtualCapacity: nodeTemplate.VirtualCapacity,
					InstanceType:    pool.MachineType,
					Region:          w.worker.Spec.Region,
					Zone:            zone,
					Architecture:    ptr.To(workerArchitecture),
				}

				machineClassSpec["nodeTemplate"] = template
				numGpus := template.Capacity[ResourceGPU]
				hasGpus = !numGpus.IsZero()
			}

			onHostMaintenance := "MIGRATE"
			if !isLiveMigrationSupported(pool.MachineType, hasGpus) {
				onHostMaintenance = "TERMINATE"
			}
			machineClassSpec["scheduling"] = map[string]interface{}{
				"automaticRestart":  true,
				"onHostMaintenance": onHostMaintenance,
				"preemptible":       false,
			}

			machineClasses = append(machineClasses, machineClassSpec)
		}
	}

	// The machine classes only reference the label maps so far, they are copied when the chart is rendered.
	// Fail before rendering if the copies would become too large.
	if enforceLimits {
		if err := ValidateLabelCopies(labelCopies); err != nil {
			return err
		}
	}

	w.machineDeployments = machineDeployments
	w.machineClasses = machineClasses
	w.machineImages = machineImages

	return nil
}

func (w *WorkerDelegate) generateWorkerPoolHash(pool v1alpha1.WorkerPool, workerConfig apisgcp.WorkerConfig) (string, error) {
	var additionalData []string

	volumes := slices.Clone(pool.DataVolumes)
	slices.SortFunc(volumes, func(i, j v1alpha1.DataVolume) int {
		return strings.Compare(i.Name, j.Name)
	})
	for _, volume := range volumes {
		additionalData = append(additionalData, volume.Name, volume.Size)
		if volume.Type != nil {
			additionalData = append(additionalData, *volume.Type)
		}
		// We exclude volume.Encrypted from the hash calculation because GCP disks are encrypted by default,
		// and the field does not influence disk encryption behavior.
	}

	v2HashData, err := WorkerPoolHashDataV2(pool, &workerConfig)
	if err != nil {
		return "", err
	}
	additionalDataV2 := append(additionalData, v2HashData...)

	return worker.WorkerPoolHash(pool, w.cluster, additionalDataV2, []string{})
}

// WorkerPoolHashDataV2 computes additional hash data for the worker pool. It returns a slice of strings containing the
// additional data used for hashing.
func WorkerPoolHashDataV2(pool v1alpha1.WorkerPool, workerConfig *apisgcp.WorkerConfig) ([]string, error) {
	var useNewHashData bool
	if pool.KubernetesVersion != nil {
		poolK8sVersion, err := semver.NewVersion(*pool.KubernetesVersion)
		if err != nil {
			return nil, err
		}
		useNewHashData = versionutils.ConstraintK8sGreaterEqual135.Check(poolK8sVersion)
	}
	if useNewHashData && workerConfig != nil {
		return hashDataForWorkerConfig(workerConfig), nil
	}

	// Addition or Change in VirtualCapacity should NOT cause existing hash to change to prevent trigger of rollout.
	if workerConfig != nil && workerConfig.NodeTemplate != nil && workerConfig.NodeTemplate.VirtualCapacity != nil {
		modifiedWorkerConfigJSON := stripVirtualCapacity(pool.ProviderConfig.Raw)
		return []string{string(modifiedWorkerConfigJSON)}, nil
	}

	// in the future, we may not calculate a hash for the whole ProviderConfig
	// for example volume field changes could be done in place, but MCM needs to support it
	// see https://cloud.google.com/compute/docs/instances/update-instance-properties?hl=de#updatable-properties
	// for a list of properties that requires a restart.
	if pool.ProviderConfig != nil && pool.ProviderConfig.Raw != nil {
		return []string{string(pool.ProviderConfig.Raw)}, nil
	}

	return []string{}, nil
}

func createDiskSpecBootVolume(volume *v1alpha1.Volume, image string, workerConfig *apisgcp.WorkerConfig, labels map[string]interface{}) (map[string]interface{}, error) {
	var diskSettings *apisgcp.DiskSettings
	if workerConfig.BootVolume != nil {
		diskSettings = &workerConfig.BootVolume.DiskSettings
	}
	return createDiskSpec(volume.Size, true, &image, volume.Type, workerConfig.Volume, diskSettings, labels)
}

func createDiskSpecDataVolume(volume v1alpha1.DataVolume, workerConfig *apisgcp.WorkerConfig, labels map[string]interface{}) (map[string]interface{}, error) {
	dataVolumeConf := getDataVolumeWorkerConf(volume.Name, workerConfig.DataVolumes)
	return createDiskSpec(volume.Size, false, dataVolumeConf.SourceImage, volume.Type, workerConfig.Volume, &dataVolumeConf.DiskSettings, labels)
}

func createDiskSpec(size string, boot bool, image, volumeType *string, volumeConf *apisgcp.Volume, diskSettings *apisgcp.DiskSettings, labels map[string]interface{}) (map[string]interface{}, error) {
	volumeSize, err := worker.DiskSize(size)
	if err != nil {
		return nil, err
	}

	disk := map[string]interface{}{
		"autoDelete": true,
		"boot":       boot,
		"sizeGb":     volumeSize,
	}

	if len(labels) != 0 {
		disk["labels"] = labels
	}

	// Careful when setting machine image for data volumes. Any pre-existing data on the disk can interfere with the boot disk.
	// See https://github.com/gardener/gardener-extension-provider-gcp/issues/323
	if image != nil {
		disk["image"] = *image
	}

	if volumeType != nil {
		disk["type"] = *volumeType
	}

	if volumeConf != nil {
		// Only add encryption details for non-scratch disks, checked by worker validation
		addDiskEncryptionDetails(disk, volumeConf.Encryption)
		// only allowed if volume type is SCRATCH - checked by worker validation
		if volumeConf.LocalSSDInterface != nil && volumeType != nil && *volumeType == VolumeTypeScratch {
			disk["interface"] = *volumeConf.LocalSSDInterface
		}
	}

	if diskSettings != nil {
		if diskSettings.ProvisionedIops != nil && volumeType != nil && slices.Contains(AllowedTypesIops, *volumeType) {
			disk["provisionedIops"] = *diskSettings.ProvisionedIops
		}
		if diskSettings.ProvisionedThroughput != nil && volumeType != nil && slices.Contains(AllowedTypesThroughput, *volumeType) {
			disk["provisionedThroughput"] = *diskSettings.ProvisionedThroughput
		}
		if diskSettings.StoragePool != nil {
			disk["storagePool"] = *diskSettings.StoragePool
		}
	}

	return disk, nil
}

func addDiskEncryptionDetails(disk map[string]interface{}, encryption *apisgcp.DiskEncryption) {
	if encryption == nil {
		return
	}
	encryptionMap := make(map[string]interface{})
	if encryption.KmsKeyName != nil {
		encryptionMap["kmsKeyName"] = *encryption.KmsKeyName
	}
	if encryption.KmsKeyServiceAccount != nil {
		encryptionMap["kmsKeyServiceAccount"] = *encryption.KmsKeyServiceAccount
	}
	disk["encryption"] = encryptionMap
}

func getDataVolumeWorkerConf(volumeName string, dataVolumes []apisgcp.DataVolume) apisgcp.DataVolume {
	for _, dv := range dataVolumes {
		if dv.Name == volumeName {
			return dv
		}
	}
	return apisgcp.DataVolume{}
}

func getGCPPoolLabels(worker *v1alpha1.Worker, pool v1alpha1.WorkerPool, technicalID string) map[string]interface{} {
	gcpLabels := map[string]interface{}{
		"name": SanitizeGcpLabelValue(worker.Name),
		// Add shoot id to keep consistency with the label added to all disks by the csi-driver
		"k8s-cluster-name": SanitizeGcpLabelValue(technicalID),
	}
	for k, v := range pool.Labels {
		if label := SanitizeGcpLabel(k); label != "" {
			gcpLabels[label] = SanitizeGcpLabelValue(v)
		}
	}
	return gcpLabels
}

func initializeCapacity(capacityList corev1.ResourceList, gpuCount int32) corev1.ResourceList {
	resultCapacity := capacityList.DeepCopy()
	if gpuCount != 0 {
		resultCapacity[ResourceGPU] = *resource.NewQuantity(int64(gpuCount), resource.DecimalSI)
	}

	return resultCapacity
}

// isLiveMigrationSupported determines if live migration is supported by the selected machine type based on the
// GCP documentation: https://docs.cloud.google.com/compute/docs/instances/live-migration-process#limitations
func isLiveMigrationSupported(machineType string, hasGPU bool) bool {
	if hasGPU {
		return false
	}
	// bare metal machines don't support live migration
	if strings.HasSuffix(machineType, "-metal") {
		return false
	}
	// H4D machines don't support live migration
	if strings.HasPrefix(machineType, "h4d-") {
		return false
	}
	// Z3 machines with more than 18TiB of storage
	// https://docs.cloud.google.com/compute/docs/storage-optimized-machines#z3_limitations
	unsupportedZ3Machines := []string{"z3-highmem-176-standardlssd", "z3-highmem-88-highlssd", "z3-highmem-192-highlssd-metal"}
	if slices.Contains(unsupportedZ3Machines, machineType) {
		return false
	}
	// Machines with TPUs
	// https://docs.cloud.google.com/kubernetes-engine/docs/concepts/plan-tpus#standard
	tpuSuffixes := []string{"-1t", "-4t", "-8t"}
	for _, suffix := range tpuSuffixes {
		if strings.HasSuffix(machineType, suffix) {
			return false
		}
	}
	// TODO: Check for confidential VMs
	// https://docs.cloud.google.com/confidential-computing/confidential-vm/docs/supported-configurations#machine-type-cpu-zone
	// Since this is more complex we might want to use another mechanism like machine capibilities:
	// https://github.com/gardener/enhancements/tree/main/geps/0033-machine-image-capabilities

	return true
}

// SanitizeGcpLabel will sanitize the label base on the gcp label Restrictions
func SanitizeGcpLabel(label string) string {
	return sanitizeGcpLabelOrValue(label, true)
}

// SanitizeGcpLabelValue will sanitize the value base on the gcp label Restrictions
func SanitizeGcpLabelValue(value string) string {
	return sanitizeGcpLabelOrValue(value, false)
}

// sanitizeGcpLabelOrValue will sanitize the label/value base on the gcp label Restrictions
func sanitizeGcpLabelOrValue(label string, startWithCharacter bool) string {
	v := labelRegex.ReplaceAllString(strings.ToLower(label), "_")
	if startWithCharacter {
		v = strings.TrimLeftFunc(v, func(r rune) bool {
			if ('0' <= r && r <= '9') || r == '_' {
				return true
			}
			return false
		})
	}
	if len(v) > maxGcpLabelCharactersSize {
		return v[0:maxGcpLabelCharactersSize]
	}
	return v
}

func addTopologyLabel(labels map[string]string, zone string) map[string]string {
	return utils.MergeStringMaps(labels, map[string]string{gcp.CSIDiskDriverTopologyKey: zone})
}

func hashDataForWorkerConfig(workerConfig *apisgcp.WorkerConfig) (hashData []string) {
	if workerConfig.NodeTemplate != nil {
		keys := slices.Sorted(maps.Keys(workerConfig.NodeTemplate.Capacity)) // ensure order
		for _, k := range keys {
			q := workerConfig.NodeTemplate.Capacity[k]
			hashData = append(hashData, fmt.Sprintf("%s=%d", k, q.Value()))
		}
	}

	if workerConfig.GPU != nil {
		hashData = append(hashData, workerConfig.GPU.AcceleratorType)
		hashData = append(hashData, strconv.FormatInt(int64(workerConfig.GPU.Count), 10))
	}

	if workerConfig.Volume != nil {
		hashData = append(hashData, ptr.Deref(workerConfig.Volume.LocalSSDInterface, ""))
		if workerConfig.Volume.Encryption != nil {
			hashData = append(hashData, ptr.Deref(workerConfig.Volume.Encryption.KmsKeyName, ""))
			hashData = append(hashData, ptr.Deref(workerConfig.Volume.Encryption.KmsKeyServiceAccount, ""))
		}
	}

	if workerConfig.BootVolume != nil {
		if workerConfig.BootVolume.ProvisionedIops != nil {
			hashData = append(hashData, strconv.FormatInt(*workerConfig.BootVolume.ProvisionedIops, 10))
		}
		if workerConfig.BootVolume.ProvisionedThroughput != nil {
			hashData = append(hashData, strconv.FormatInt(*workerConfig.BootVolume.ProvisionedThroughput, 10))
		}
		hashData = append(hashData, ptr.Deref(workerConfig.BootVolume.StoragePool, ""))
	}

	if workerConfig.DataVolumes != nil {
		for _, dv := range workerConfig.DataVolumes {
			hashData = append(hashData, dv.Name)
			if dv.ProvisionedIops != nil {
				hashData = append(hashData, strconv.FormatInt(*dv.ProvisionedIops, 10))
			}
			if dv.ProvisionedThroughput != nil {
				hashData = append(hashData, strconv.FormatInt(*dv.ProvisionedThroughput, 10))
			}
			if dv.SourceImage != nil {
				hashData = append(hashData, *dv.SourceImage)
			}
		}
	}

	if workerConfig.MinCpuPlatform != nil {
		hashData = append(hashData, *workerConfig.MinCpuPlatform)
	}

	if workerConfig.AdvancedMachineFeatures != nil && workerConfig.AdvancedMachineFeatures.EnableNestedVirtualization != nil {
		hashData = append(hashData, "enableNestedVirtualization="+strconv.FormatBool(*workerConfig.AdvancedMachineFeatures.EnableNestedVirtualization))
	}

	if workerConfig.ServiceAccount != nil {
		hashData = append(hashData, workerConfig.ServiceAccount.Email)
		hashData = append(hashData, workerConfig.ServiceAccount.Scopes...)
	}

	return
}

// ensureUniformMachineImages ensures that all machine images are in the same format, either with or without Capabilities.
// Note: The original capabilityDefinition is required to determine which format to append to the worker status.
func ensureUniformMachineImages(images []apisgcp.MachineImage, capabilityDefinitions []gardencorev1beta1.CapabilityDefinition) []apisgcp.MachineImage {
	var uniformMachineImages []apisgcp.MachineImage

	if len(capabilityDefinitions) == 0 {
		// transform images that were added with Capabilities to the legacy format without Capabilities
		for _, img := range images {
			if len(img.Capabilities) == 0 {
				// image is already legacy format
				uniformMachineImages = appendMachineImage(uniformMachineImages, img, capabilityDefinitions)
				continue
			}
			// transform to legacy format by using the Architecture capability if it exists
			var architecture *string
			if len(img.Capabilities[v1beta1constants.ArchitectureName]) > 0 {
				architecture = &img.Capabilities[v1beta1constants.ArchitectureName][0]
			}
			uniformMachineImages = appendMachineImage(uniformMachineImages, apisgcp.MachineImage{
				Name:         img.Name,
				Version:      img.Version,
				Image:        img.Image,
				Architecture: architecture,
			}, capabilityDefinitions)
		}
		return uniformMachineImages
	}

	// transform images that were added without Capabilities to contain a MachineImageFlavor with defaulted Architecture
	for _, img := range images {
		if len(img.Capabilities) > 0 {
			// image is already in the new format with Capabilities
			uniformMachineImages = appendMachineImage(uniformMachineImages, img, capabilityDefinitions)
		} else {
			// transform image without Capabilities to capability format with defaulted Architecture
			architecture := ptr.Deref(img.Architecture, v1beta1constants.ArchitectureAMD64)
			uniformMachineImages = appendMachineImage(uniformMachineImages, apisgcp.MachineImage{
				Name:         img.Name,
				Version:      img.Version,
				Image:        img.Image,
				Capabilities: gardencorev1beta1.Capabilities{v1beta1constants.ArchitectureName: []string{architecture}},
			}, capabilityDefinitions)
		}
	}
	return uniformMachineImages
}
