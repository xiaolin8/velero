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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/vmware-tanzu/velero/internal/volume"
	velerov1api "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	"github.com/vmware-tanzu/velero/pkg/builder"
)

func TestUpdateBackupStorageClassesAnnotation(t *testing.T) {
	successful := func(storageClass string) *volume.BackupVolumeInfo {
		return &volume.BackupVolumeInfo{
			Result: volume.VolumeResultSucceeded,
			PVInfo: &volume.PVInfo{StorageClassName: storageClass},
		}
	}

	tests := []struct {
		name                string
		initialAnnotations  map[string]string
		volumeInfos         []*volume.BackupVolumeInfo
		expectedAnnotations map[string]string
	}{
		{
			name:               "keeps only successful non-empty storage classes sorted and deduplicated",
			initialAnnotations: map[string]string{"example.com/keep": "value"},
			volumeInfos: []*volume.BackupVolumeInfo{
				successful("slow"),
				{Result: volume.VolumeResultFailed, PVInfo: &volume.PVInfo{StorageClassName: "failed"}},
				successful("fast"),
				successful("slow"),
				successful(""),
				{Result: volume.VolumeResultSucceeded},
				{PVInfo: &volume.PVInfo{StorageClassName: "unfinished"}},
			},
			expectedAnnotations: map[string]string{
				"example.com/keep":                   "value",
				velerov1api.StorageClassesAnnotation: "fast,slow",
			},
		},
		{
			name: "creates annotations map when needed",
			volumeInfos: []*volume.BackupVolumeInfo{
				successful("standard"),
			},
			expectedAnnotations: map[string]string{
				velerov1api.StorageClassesAnnotation: "standard",
			},
		},
		{
			name: "removes stale annotation when there are no successful classes",
			initialAnnotations: map[string]string{
				"example.com/keep":                   "value",
				velerov1api.StorageClassesAnnotation: "stale",
			},
			volumeInfos: []*volume.BackupVolumeInfo{
				{Result: volume.VolumeResultFailed, PVInfo: &volume.PVInfo{StorageClassName: "failed"}},
			},
			expectedAnnotations: map[string]string{"example.com/keep": "value"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			backup := builder.ForBackup("velero", "backup").
				ObjectMeta(builder.WithAnnotationsMap(test.initialAnnotations)).
				Result()

			updateBackupStorageClassesAnnotation(backup, test.volumeInfos)

			assert.Equal(t, test.expectedAnnotations, backup.Annotations)
		})
	}
}
