/*
Copyright the Velero contributors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package output

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	corev1api "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kbclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vmware-tanzu/velero/internal/volume"
	velerov1api "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	"github.com/vmware-tanzu/velero/pkg/cmd/util/cacert"
	"github.com/vmware-tanzu/velero/pkg/cmd/util/downloadrequest"
	"github.com/vmware-tanzu/velero/pkg/itemoperation"
	"github.com/vmware-tanzu/velero/pkg/util/boolptr"
	"github.com/vmware-tanzu/velero/pkg/util/results"
)

// DescribeRestoreInSF describes a restore in structured format.
func DescribeRestoreInSF(
	ctx context.Context,
	kbClient kbclient.Client,
	restore *velerov1api.Restore,
	podVolumeRestores []velerov1api.PodVolumeRestore,
	details bool,
	insecureSkipTLSVerify bool,
	caCertFile string,
	outputFormat string,
) string {
	return DescribeInSF(func(d *StructuredDescriber) {
		d.DescribeMetadata(restore.ObjectMeta)

		phase := restore.Status.Phase
		if phase == "" {
			phase = velerov1api.RestorePhaseNew
		}
		phaseString := string(phase)

		// Append "Deleting" to phaseString if deletionTimestamp is marked.
		if !restore.DeletionTimestamp.IsZero() {
			phaseString += " (Deleting)"
		}
		d.Describe("phase", phaseString)

		if restore.Status.Progress != nil {
			progress := make(map[string]any)
			if restore.Status.Phase == velerov1api.RestorePhaseInProgress {
				progress["estimatedTotalItemsToBeRestored"] = restore.Status.Progress.TotalItems
				progress["itemsRestoredSoFar"] = restore.Status.Progress.ItemsRestored
			} else {
				progress["totalItemsToBeRestored"] = restore.Status.Progress.TotalItems
				progress["itemsRestored"] = restore.Status.Progress.ItemsRestored
			}
			d.Describe("progress", progress)
		}

		// "<n/a>" output should only be applicable for restore that failed validation
		if restore.Status.StartTimestamp == nil || restore.Status.StartTimestamp.IsZero() {
			d.Describe("started", "<n/a>")
		} else {
			d.Describe("started", restore.Status.StartTimestamp.String())
		}

		if restore.Status.CompletionTimestamp == nil || restore.Status.CompletionTimestamp.IsZero() {
			d.Describe("completed", "<n/a>")
		} else {
			d.Describe("completed", restore.Status.CompletionTimestamp.String())
		}

		if len(restore.Status.ValidationErrors) > 0 {
			d.Describe("validationErrors", restore.Status.ValidationErrors)
		}

		describeRestoreResultsInSF(ctx, kbClient, d, restore, insecureSkipTLSVerify, caCertFile)

		d.Describe("backup", restore.Spec.BackupName)

		// describe namespaces
		namespaceInfo := make(map[string]any)
		var s string
		if len(restore.Spec.IncludedNamespaces) == 0 {
			s = "all namespaces found in the backup"
		} else if len(restore.Spec.IncludedNamespaces) == 1 && restore.Spec.IncludedNamespaces[0] == "*" {
			s = "all namespaces found in the backup"
		} else {
			s = strings.Join(restore.Spec.IncludedNamespaces, ", ")
		}
		namespaceInfo["included"] = s
		if len(restore.Spec.ExcludedNamespaces) == 0 {
			s = emptyDisplay
		} else {
			s = strings.Join(restore.Spec.ExcludedNamespaces, ", ")
		}
		namespaceInfo["excluded"] = s
		d.Describe("namespaces", namespaceInfo)

		// describe resources
		resourcesInfo := make(map[string]any)
		if len(restore.Spec.IncludedResources) == 0 {
			s = "*"
		} else {
			s = strings.Join(restore.Spec.IncludedResources, ", ")
		}
		resourcesInfo["included"] = s
		if len(restore.Spec.ExcludedResources) == 0 {
			s = emptyDisplay
		} else {
			s = strings.Join(restore.Spec.ExcludedResources, ", ")
		}
		resourcesInfo["excluded"] = s
		resourcesInfo["clusterScoped"] = BoolPointerString(restore.Spec.IncludeClusterResources, "excluded", "included", "auto")
		d.Describe("resources", resourcesInfo)

		d.Describe("namespaceMappings", restore.Spec.NamespaceMapping)

		s = emptyDisplay
		if restore.Spec.LabelSelector != nil {
			s = metav1.FormatLabelSelector(restore.Spec.LabelSelector)
		}
		d.Describe("labelSelector", s)

		if len(restore.Spec.OrLabelSelectors) == 0 {
			s = emptyDisplay
		} else {
			orLabelSelectors := []string{}
			for _, v := range restore.Spec.OrLabelSelectors {
				orLabelSelectors = append(orLabelSelectors, metav1.FormatLabelSelector(v))
			}
			s = strings.Join(orLabelSelectors, " or ")
		}
		d.Describe("orLabelSelector", s)

		d.Describe("restorePVs", BoolPointerString(restore.Spec.RestorePVs, "false", "true", "auto"))

		if len(podVolumeRestores) > 0 {
			describePodVolumeRestoresInSF(d, podVolumeRestores, details)
		}

		// Get BSL cacert if available
		bslCACert, err := cacert.GetCACertFromRestore(ctx, kbClient, restore.Namespace, restore)
		if err != nil {
			// Log the error but don't fail - we can still try to download without the BSL cacert
			d.Describe("warningGettingBSLCACert", fmt.Sprintf("Warning: Error getting cacert from BSL: %v", err))
			bslCACert = ""
		}

		buf := new(bytes.Buffer)
		if err := downloadrequest.StreamWithBSLCACert(ctx, kbClient, restore.Namespace, restore.Name, velerov1api.DownloadTargetKindRestoreVolumeInfo,
			buf, downloadRequestTimeout, insecureSkipTLSVerify, caCertFile, bslCACert); err == nil {
			var restoreVolInfo []volume.RestoreVolumeInfo
			if err := json.NewDecoder(buf).Decode(&restoreVolInfo); err != nil {
				d.Describe("restoreVolumeInfo", fmt.Sprintf("<error reading restore volume info: %v>", err))
			} else {
				describeCSISnapshotsRestoresInSF(d, restoreVolInfo, details)
			}
		} else if err != nil && !errors.Is(err, downloadrequest.ErrNotFound) {
			// For the restores by older versions of velero, it will see NotFound Error when downloading the volume info.
			// In that case, no errors will be printed.
			d.Describe("restoreVolumeInfo", fmt.Sprintf("<error getting restore volume info: %v>", err))
		}

		s = emptyDisplay
		if restore.Spec.ExistingResourcePolicy != "" {
			s = string(restore.Spec.ExistingResourcePolicy)
		}
		d.Describe("existingResourcePolicy", s)
		d.Describe("itemOperationTimeout", restore.Spec.ItemOperationTimeout.Duration.String())

		d.Describe("preserveServiceNodePorts", BoolPointerString(restore.Spec.PreserveNodePorts, "false", "true", "auto"))

		if restore.Spec.ResourceModifier != nil {
			DescribeResourceModifierInSF(d, restore.Spec.ResourceModifier)
		}

		describeUploaderConfigForRestoreInSF(d, restore.Spec)

		describeRestoreItemOperationsInSF(ctx, kbClient, d, restore, details, insecureSkipTLSVerify, caCertFile)

		if restore.Status.HookStatus != nil {
			hookStatus := make(map[string]any)
			hookStatus["hooksAttempted"] = restore.Status.HookStatus.HooksAttempted
			hookStatus["hooksFailed"] = restore.Status.HookStatus.HooksFailed
			d.Describe("hookStatus", hookStatus)
		}

		if details {
			describeRestoreResourceListInSF(ctx, kbClient, d, restore, insecureSkipTLSVerify, caCertFile)
		}
	}, outputFormat)
}

func describeUploaderConfigForRestoreInSF(d *StructuredDescriber, spec velerov1api.RestoreSpec) {
	if spec.UploaderConfig != nil {
		uploaderConfig := make(map[string]any)
		if boolptr.IsSetToTrue(spec.UploaderConfig.WriteSparseFiles) {
			uploaderConfig["writeSparseFiles"] = true
		}
		if spec.UploaderConfig.ParallelFilesDownload > 0 {
			uploaderConfig["parallelRestore"] = spec.UploaderConfig.ParallelFilesDownload
		}
		d.Describe("uploaderConfig", uploaderConfig)
	}
}

func describeRestoreItemOperationsInSF(ctx context.Context, kbClient kbclient.Client, d *StructuredDescriber, restore *velerov1api.Restore, details bool, insecureSkipTLSVerify bool, caCertPath string) {
	status := restore.Status
	if status.RestoreItemOperationsAttempted == 0 {
		return
	}

	if !details {
		restoreItemOperations := make(map[string]any)
		restoreItemOperations["completedSuccessfully"] = status.RestoreItemOperationsCompleted
		restoreItemOperations["attempted"] = status.RestoreItemOperationsAttempted
		restoreItemOperations["failed"] = status.RestoreItemOperationsFailed
		restoreItemOperations["specifyDetailsForMoreInformation"] = true
		d.Describe("restoreItemOperations", restoreItemOperations)
		return
	}

	// Get BSL cacert if available
	bslCACert, err := cacert.GetCACertFromRestore(ctx, kbClient, restore.Namespace, restore)
	if err != nil {
		// Log the error but don't fail - we can still try to download without the BSL cacert
		d.Describe("warningGettingBSLCACert", fmt.Sprintf("Warning: Error getting cacert from BSL: %v", err))
		bslCACert = ""
	}

	buf := new(bytes.Buffer)
	if err := downloadrequest.StreamWithBSLCACert(ctx, kbClient, restore.Namespace, restore.Name, velerov1api.DownloadTargetKindRestoreItemOperations, buf, downloadRequestTimeout, insecureSkipTLSVerify, caCertPath, bslCACert); err != nil {
		d.Describe("restoreItemOperations", fmt.Sprintf("<error getting operation info: %v>", err))
		return
	}

	var operations []*itemoperation.RestoreOperation
	if err := json.NewDecoder(buf).Decode(&operations); err != nil {
		d.Describe("restoreItemOperations", fmt.Sprintf("<error reading operation info: %v>", err))
		return
	}

	operationsInfo := make([]map[string]any, 0)
	for _, operation := range operations {
		operationsInfo = append(operationsInfo, describeRestoreItemOperationInSF(operation))
	}
	d.Describe("restoreItemOperations", operationsInfo)
}

func describeRestoreItemOperationInSF(operation *itemoperation.RestoreOperation) map[string]any {
	operationInfo := make(map[string]any)
	operationInfo["resourceIdentifier"] = fmt.Sprintf("%s %s/%s", operation.Spec.ResourceIdentifier, operation.Spec.ResourceIdentifier.Namespace, operation.Spec.ResourceIdentifier.Name)
	operationInfo["restoreItemActionPlugin"] = operation.Spec.RestoreItemAction
	operationInfo["operationID"] = operation.Spec.OperationID
	operationInfo["phase"] = operation.Status.Phase
	if operation.Status.Error != "" {
		operationInfo["operationError"] = operation.Status.Error
	}
	if operation.Status.NTotal > 0 || operation.Status.NCompleted > 0 {
		progress := make(map[string]any)
		progress["completed"] = operation.Status.NCompleted
		progress["total"] = operation.Status.NTotal
		progress["units"] = operation.Status.OperationUnits
		operationInfo["progress"] = progress
	}
	if operation.Status.Description != "" {
		operationInfo["progressDescription"] = operation.Status.Description
	}
	if operation.Status.Created != nil {
		operationInfo["created"] = operation.Status.Created.String()
	}
	if operation.Status.Started != nil {
		operationInfo["started"] = operation.Status.Started.String()
	}
	if operation.Status.Updated != nil {
		operationInfo["updated"] = operation.Status.Updated.String()
	}
	return operationInfo
}

func describeRestoreResultsInSF(ctx context.Context, kbClient kbclient.Client, d *StructuredDescriber, restore *velerov1api.Restore, insecureSkipTLSVerify bool, caCertPath string) {
	if restore.Status.Warnings == 0 && restore.Status.Errors == 0 {
		return
	}

	// Get BSL cacert if available
	bslCACert, err := cacert.GetCACertFromRestore(ctx, kbClient, restore.Namespace, restore)
	if err != nil {
		// Log the error but don't fail - we can still try to download without the BSL cacert
		d.Describe("warningGettingBSLCACert", fmt.Sprintf("Warning: Error getting cacert from BSL: %v", err))
		bslCACert = ""
	}

	var buf bytes.Buffer
	var resultMap map[string]results.Result

	warnings, errorsMap := make(map[string]any), make(map[string]any)
	defer func() {
		d.Describe("warnings", warnings)
		d.Describe("errors", errorsMap)
	}()

	if err := downloadrequest.StreamWithBSLCACert(ctx, kbClient, restore.Namespace, restore.Name, velerov1api.DownloadTargetKindRestoreResults, &buf, downloadRequestTimeout, insecureSkipTLSVerify, caCertPath, bslCACert); err != nil {
		warnings["error"] = fmt.Sprintf("<error getting warnings: %v>", err)
		errorsMap["error"] = fmt.Sprintf("<error getting errors: %v>", err)
		return
	}

	if err := json.NewDecoder(&buf).Decode(&resultMap); err != nil {
		warnings["error"] = fmt.Sprintf("<error decoding warnings: %v>", err)
		errorsMap["error"] = fmt.Sprintf("<error decoding errors: %v>", err)
		return
	}

	if restore.Status.Warnings > 0 {
		describeResultInSF(warnings, resultMap["warnings"])
	}
	if restore.Status.Errors > 0 {
		describeResultInSF(errorsMap, resultMap["errors"])
	}
}

// describePodVolumeRestoresInSF describes pod volume restores in structured format.
func describePodVolumeRestoresInSF(d *StructuredDescriber, restores []velerov1api.PodVolumeRestore, details bool) {
	// Get the type of pod volume uploader. Since the uploader only comes from a single source, we can
	// take the uploader type from the first element of the array.
	var uploaderType string
	if len(restores) > 0 {
		uploaderType = restores[0].Spec.UploaderType
	} else {
		return
	}

	podVolumeRestoresInfo := make(map[string]any)
	podVolumeRestoresInfo["uploaderType"] = uploaderType

	if !details {
		podVolumeRestoresInfo["specifyDetailsForMoreInformation"] = true
	}

	// separate restores by phase (combining <none> and New into a single group)
	restoresByPhase := groupRestoresByPhase(restores)

	restoresByPhaseInfo := make(map[string]any)
	// go through phases in a specific order
	for _, phase := range []string{
		string(velerov1api.PodVolumeRestorePhaseCompleted),
		string(velerov1api.PodVolumeRestorePhaseCanceled),
		string(velerov1api.PodVolumeRestorePhaseFailed),
		"In Progress",
		string(velerov1api.PodVolumeRestorePhasePrepared),
		string(velerov1api.PodVolumeRestorePhaseAccepted),
		string(velerov1api.PodVolumeRestorePhaseNew),
	} {
		if len(restoresByPhase[phase]) == 0 {
			continue
		}

		// if we're not printing details, just report the phase and count
		if !details {
			restoresByPhaseInfo[phase] = len(restoresByPhase[phase])
			continue
		}

		restoresByPod := new(volumesByPod)
		for _, restore := range restoresByPhase[phase] {
			restoresByPod.Add(restore.Spec.Pod.Namespace, restore.Spec.Pod.Name, restore.Spec.Volume, phase, restore.Status.Progress, 0)
		}

		volumes := make([]string, 0)
		for _, restoreGroup := range restoresByPod.Sorted() {
			sort.Strings(restoreGroup.volumes)
			volumes = append(volumes, fmt.Sprintf("%s: %s", restoreGroup.label, strings.Join(restoreGroup.volumes, ", ")))
		}
		restoresByPhaseInfo[phase] = volumes
	}
	podVolumeRestoresInfo["restoresByPhase"] = restoresByPhaseInfo

	d.Describe("podVolumeRestores", podVolumeRestoresInfo)
}

// describeCSISnapshotsRestoresInSF describes PVC restored via CSISnapshots, incl. data-movement, in structured format.
func describeCSISnapshotsRestoresInSF(d *StructuredDescriber, restoreVolInfo []volume.RestoreVolumeInfo, details bool) {
	var nonDMInfoList, dmInfoList []volume.RestoreVolumeInfo
	for _, info := range restoreVolInfo {
		if info.RestoreMethod != volume.CSISnapshot {
			continue
		}
		if info.SnapshotDataMoved {
			dmInfoList = append(dmInfoList, info)
		} else {
			nonDMInfoList = append(nonDMInfoList, info)
		}
	}
	if len(nonDMInfoList) == 0 && len(dmInfoList) == 0 {
		d.Describe("csiSnapshotRestores", "<none included>")
		return
	}

	csiSnapshotRestores := make(map[string]any)
	nonDMInfo := make(map[string]any)
	for _, info := range nonDMInfoList {
		// All CSI snapshots are restored via PVC
		snapshotInfo := make(map[string]any)
		if details {
			snapshotInfo["snapshotContentName"] = info.CSISnapshotInfo.VSCName
			snapshotInfo["storageSnapshotID"] = info.CSISnapshotInfo.SnapshotHandle
			snapshotInfo["csiDriver"] = info.CSISnapshotInfo.Driver
		} else {
			snapshotInfo["specifyDetailsForMoreInformation"] = true
		}
		nonDMInfo[fmt.Sprintf("%s/%s", info.PVCNamespace, info.PVCName)] = snapshotInfo
	}
	csiSnapshotRestores["nonDataMoved"] = nonDMInfo

	dmInfo := make(map[string]any)
	for _, info := range dmInfoList {
		dataMovementInfo := make(map[string]any)
		if details {
			dataMovementInfo["operationID"] = info.SnapshotDataMovementInfo.OperationID
			dataMovementInfo["dataMover"] = info.SnapshotDataMovementInfo.DataMover
			dataMovementInfo["uploaderType"] = info.SnapshotDataMovementInfo.UploaderType
		} else {
			dataMovementInfo["specifyDetailsForMoreInformation"] = true
		}
		dmInfo[fmt.Sprintf("%s/%s", info.PVCNamespace, info.PVCName)] = dataMovementInfo
	}
	csiSnapshotRestores["dataMoved"] = dmInfo

	d.Describe("csiSnapshotRestores", csiSnapshotRestores)
}

func describeRestoreResourceListInSF(ctx context.Context, kbClient kbclient.Client, d *StructuredDescriber, restore *velerov1api.Restore, insecureSkipTLSVerify bool, caCertPath string) {
	// Get BSL cacert if available
	bslCACert, err := cacert.GetCACertFromRestore(ctx, kbClient, restore.Namespace, restore)
	if err != nil {
		// Log the error but don't fail - we can still try to download without the BSL cacert
		d.Describe("warningGettingBSLCACert", fmt.Sprintf("Warning: Error getting cacert from BSL: %v>", err))
		bslCACert = ""
	}

	buf := new(bytes.Buffer)
	if err := downloadrequest.StreamWithBSLCACert(ctx, kbClient, restore.Namespace, restore.Name, velerov1api.DownloadTargetKindRestoreResourceList, buf, downloadRequestTimeout, insecureSkipTLSVerify, caCertPath, bslCACert); err != nil {
		if err == downloadrequest.ErrNotFound {
			d.Describe("resourceList", "<restore resource list not found>")
		} else {
			d.Describe("resourceList", fmt.Sprintf("<error getting restore resource list: %v>", err))
		}
		return
	}

	var resourceList map[string][]string
	if err := json.NewDecoder(buf).Decode(&resourceList); err != nil {
		d.Describe("resourceList", fmt.Sprintf("<error reading restore resource list: %v>", err))
		return
	}

	d.Describe("resourceList", resourceList)
}

// DescribeResourceModifierInSF describes resource modifier in structured format
func DescribeResourceModifierInSF(d *StructuredDescriber, resModifier *corev1api.TypedLocalObjectReference) {
	resourceModifierInfo := make(map[string]any)
	resourceModifierInfo["type"] = resModifier.Kind
	resourceModifierInfo["name"] = resModifier.Name
	d.Describe("resourceModifier", resourceModifierInfo)
}
