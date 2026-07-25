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

package controller

import (
	"sort"
	"strings"

	"github.com/vmware-tanzu/velero/internal/volume"
	velerov1api "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

func updateBackupStorageClassesAnnotation(backup *velerov1api.Backup, volumeInfos []*volume.BackupVolumeInfo) {
	storageClassSet := make(map[string]struct{})
	for _, info := range volumeInfos {
		if info == nil ||
			info.Result != volume.VolumeResultSucceeded ||
			info.PVInfo == nil ||
			info.PVInfo.StorageClassName == "" {
			continue
		}
		storageClassSet[info.PVInfo.StorageClassName] = struct{}{}
	}

	if len(storageClassSet) == 0 {
		delete(backup.Annotations, velerov1api.StorageClassesAnnotation)
		return
	}

	storageClasses := make([]string, 0, len(storageClassSet))
	for storageClass := range storageClassSet {
		storageClasses = append(storageClasses, storageClass)
	}
	sort.Strings(storageClasses)

	if backup.Annotations == nil {
		backup.Annotations = make(map[string]string)
	}
	backup.Annotations[velerov1api.StorageClassesAnnotation] = strings.Join(storageClasses, ",")
}
