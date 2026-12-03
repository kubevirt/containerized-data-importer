/*
Copyright 2021 The CDI Authors.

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
	"context"
	"fmt"
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v6/apis/volumesnapshot/v1"
	ocpconfigv1 "github.com/openshift/api/config/v1"

	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	storagehelpers "k8s.io/component-helpers/storage/volume"
	"k8s.io/utils/ptr"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	runtimemetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	cdiv1 "kubevirt.io/containerized-data-importer-api/pkg/apis/core/v1beta1"
	"kubevirt.io/containerized-data-importer/pkg/common"
	. "kubevirt.io/containerized-data-importer/pkg/controller/common"
	metrics "kubevirt.io/containerized-data-importer/pkg/monitoring/metrics/cdi-controller"
	"kubevirt.io/containerized-data-importer/pkg/storagecapabilities"
)

const (
	storageClassName        = "testSC"
	scratchStorageClassName = "testScratchSC"
	snapshotClassName       = "testSnapClass"
	provisionerName         = "testProvisioner"
	cephProvisioner         = "rook-ceph.rbd.csi.ceph.com"
	mayastorProvisioner     = "io.openebs.csi-mayastor"
)

var (
	storageProfileLog = logf.Log.WithName("storageprofile-controller-test")
)

var _ = Describe("Storage profile controller reconcile loop", func() {
	var reconciler *StorageProfileReconciler

	AfterEach(func() {
		if reconciler != nil {
			close(reconciler.recorder.(*record.FakeRecorder).Events)
			reconciler = nil
		}
	})

	It("Should not requeue if storage class can not be found", func() {
		reconciler = createStorageProfileReconciler()
		res, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(res.Requeue).ToNot(BeTrue())
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(BeEmpty())
	})

	It("Should give correct results and not panic with isIncomplete", func() {
		storageProfile := cdiv1.StorageProfile{
			ObjectMeta: metav1.ObjectMeta{
				Name: storageClassName,
			},
			Spec: cdiv1.StorageProfileSpec{
				ClaimPropertySets: []cdiv1.ClaimPropertySet{
					{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}},
				},
			},
		}
		incomplete := isIncomplete(storageProfile.Status.ClaimPropertySets)
		Expect(incomplete).To(BeTrue())
		storageProfile = cdiv1.StorageProfile{
			ObjectMeta: metav1.ObjectMeta{
				Name: storageClassName,
			},
			Spec: cdiv1.StorageProfileSpec{
				ClaimPropertySets: []cdiv1.ClaimPropertySet{
					{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}},
				},
			},
			Status: cdiv1.StorageProfileStatus{},
		}
		incomplete = isIncomplete(storageProfile.Status.ClaimPropertySets)
		Expect(incomplete).To(BeTrue())
		storageProfile = cdiv1.StorageProfile{
			ObjectMeta: metav1.ObjectMeta{
				Name: storageClassName,
			},
			Spec: cdiv1.StorageProfileSpec{
				ClaimPropertySets: []cdiv1.ClaimPropertySet{
					{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: &BlockMode},
				},
			},
			Status: cdiv1.StorageProfileStatus{
				ClaimPropertySets: []cdiv1.ClaimPropertySet{
					{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: &BlockMode},
				},
			},
		}
		incomplete = isIncomplete(storageProfile.Status.ClaimPropertySets)
		Expect(incomplete).To(BeFalse())
	})

	It("Should delete storage profile when corresponding storage class gets deleted", func() {
		storageClass := CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"})
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		err = reconciler.client.Delete(context.TODO(), storageClass)
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(BeEmpty())
	})

	It("Should create storage profile without claim property set for storage class not in capabilitiesByProvisionerKey map", func() {
		reconciler = createStorageProfileReconciler(CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}))
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())
	})

	It("Should create storage profile with default claim property set for storage class", func() {
		scProvisioner := "rook-ceph.rbd.csi.ceph.com"
		reconciler = createStorageProfileReconciler(CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, map[string]string{}, scProvisioner))
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))

		claimPropertySets := []cdiv1.ClaimPropertySet{}
		capabilities := storagecapabilities.CapabilitiesByProvisionerKey[scProvisioner]
		for i := range capabilities {
			claimPropertySet := cdiv1.ClaimPropertySet{
				AccessModes: []v1.PersistentVolumeAccessMode{capabilities[i].AccessMode},
				VolumeMode:  &capabilities[i].VolumeMode,
			}
			claimPropertySets = append(claimPropertySets, claimPropertySet)
		}
		Expect(sp.Status.ClaimPropertySets).To(Equal(claimPropertySets))
	})

	It("Should find storage capabilities for no-provisioner storage class", func() {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, nil, storagehelpers.NotSupportedProvisioner)
		pv := CreatePv("my-pv", storageClassName)

		reconciler = createStorageProfileReconciler(storageClass, pv)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).ToNot(BeEmpty())
	})

	It("Should not have storage capabilities for no-provisioner storage class if there are no PVs for it", func() {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, nil, storagehelpers.NotSupportedProvisioner)

		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())
	})

	It("Should update storage profile with editted claim property sets", func() {
		reconciler = createStorageProfileReconciler(CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}))
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())

		claimPropertySets := []cdiv1.ClaimPropertySet{
			{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadOnlyMany}, VolumeMode: &BlockMode},
			{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: &FilesystemMode},
		}
		sp.Spec.ClaimPropertySets = claimPropertySets
		err = reconciler.client.Update(context.TODO(), sp.DeepCopy())
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList = &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		updatedSp := storageProfileList.Items[0]
		Expect(*updatedSp.Status.StorageClass).To(Equal(storageClassName))
		Expect(updatedSp.Spec.ClaimPropertySets).To(Equal(claimPropertySets))
		Expect(updatedSp.Status.ClaimPropertySets).To(Equal(claimPropertySets))
	})

	It("Should update storage profile with labels when the value changes", func() {
		reconciler = createStorageProfileReconciler(CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}))
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(sp.Labels[common.AppKubernetesPartOfLabel]).To(Equal("testing"))

		claimPropertySets := []cdiv1.ClaimPropertySet{
			{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadOnlyMany}, VolumeMode: &BlockMode},
			{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: &FilesystemMode},
		}
		sp.Spec.ClaimPropertySets = claimPropertySets
		reconciler.installerLabels[common.AppKubernetesPartOfLabel] = "newtesting"
		err = reconciler.client.Update(context.TODO(), sp.DeepCopy())
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList = &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		updatedSp := storageProfileList.Items[0]
		Expect(updatedSp.Labels[common.AppKubernetesPartOfLabel]).To(Equal("newtesting"))
	})

	DescribeTable("Should error when updating storage profile with missing", func(hasVolumeMode, hasAccessModes bool) {
		reconciler = createStorageProfileReconciler(CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}))
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())

		partialClaimPropertySet := cdiv1.ClaimPropertySet{}
		if hasVolumeMode {
			partialClaimPropertySet.VolumeMode = &FilesystemMode
		}
		if hasAccessModes {
			partialClaimPropertySet.AccessModes = []v1.PersistentVolumeAccessMode{v1.ReadWriteOncePod}
		}

		claimPropertySets := []cdiv1.ClaimPropertySet{
			{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadOnlyMany}, VolumeMode: &BlockMode},
			partialClaimPropertySet,
		}
		sp.Spec.ClaimPropertySets = claimPropertySets
		err = reconciler.client.Update(context.TODO(), sp.DeepCopy())
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("each ClaimPropertySet must provide both volume mode and access modes"))
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		updatedSp := storageProfileList.Items[0]
		Expect(*updatedSp.Status.StorageClass).To(Equal(storageClassName))
		Expect(updatedSp.Status.ClaimPropertySets).To(BeEmpty())
		Expect(updatedSp.Spec.ClaimPropertySets).To(Equal(claimPropertySets))
	},
		Entry("volume mode", false, true),
		Entry("access modes", true, false),
		Entry("both volume mode and access modes", false, false),
	)

	DescribeTable("should create clone strategy", func(cloneStrategy cdiv1.CDICloneStrategy) {
		storageClass := CreateStorageClass(storageClassName, map[string]string{AnnDefaultStorageClass: "true"})

		storageClass.Annotations["cdi.kubevirt.io/clone-strategy"] = string(cloneStrategy)
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})

		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))

		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(*sp.Status.CloneStrategy).To(Equal(cloneStrategy))
	},
		Entry("None", cdiv1.CloneStrategyHostAssisted),
		Entry("Snapshot", cdiv1.CloneStrategySnapshot),
		Entry("Clone", cdiv1.CloneStrategyCsiClone),
	)

	It("Should succeed when updating storage profile with specific SnapshotClass", func() {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, cephProvisioner)
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())

		for i := 0; i < 3; i++ {
			snapClass := createSnapshotClass(fmt.Sprintf("snapclass-%d", i), nil, cephProvisioner)
			err := reconciler.client.Create(context.TODO(), snapClass)
			Expect(err).ToNot(HaveOccurred())
		}

		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		snapName := "snapclass-1"
		sp.Spec.SnapshotClass = &snapName
		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(sp.Status.SnapshotClass).ToNot(BeNil())
		Expect(*sp.Status.SnapshotClass).To(Equal(snapName))
	})

	It("Should error when updating storage profile with non-existing SnapshotClass", func() {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, cephProvisioner)
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())

		snapClass := createSnapshotClass(snapshotClassName, nil, cephProvisioner)
		err := reconciler.client.Create(context.TODO(), snapClass)
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		noSuchSnapshotClassName := "no-such-snapshotclass"
		sp.Spec.SnapshotClass = &noSuchSnapshotClassName
		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(fmt.Sprintf("\"%s\" not found", noSuchSnapshotClassName)))
	})

	It("Should error when updating storage profile with existing SnapshotClass with mismatching driver", func() {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, cephProvisioner)
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())

		snapClass := createSnapshotClass(snapshotClassName, nil, "no-such-provisoner")
		err := reconciler.client.Create(context.TODO(), snapClass)
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		sp.Spec.SnapshotClass = ptr.To[string](snapshotClassName)
		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		Expect(sp.Status.SnapshotClass).To(BeNil())
	})

	DescribeTable("should set advised source format for dataimportcrons", func(provisioner string, expectedFormat cdiv1.DataImportCronSourceFormat, deploySnapClass bool) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, map[string]string{}, provisioner)
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())
		if deploySnapClass {
			snapClass := createSnapshotClass(snapshotClassName, nil, provisioner)
			err := reconciler.client.Create(context.TODO(), snapClass)
			Expect(err).ToNot(HaveOccurred())
		}
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})

		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))

		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(*sp.Status.DataImportCronSourceFormat).To(Equal(expectedFormat))
	},
		Entry("provisioners where snapshot source is more appropriate", "rook-ceph.rbd.csi.ceph.com", cdiv1.DataImportCronSourceFormatSnapshot, true),
		Entry("provisioners where snapshot source is more appropriate but lack volumesnapclass", "rook-ceph.rbd.csi.ceph.com", cdiv1.DataImportCronSourceFormatPvc, false),
		Entry("provisioners where there is no known preferred format", "format.unknown.provisioner.csi.com", cdiv1.DataImportCronSourceFormatPvc, false),
	)

	DescribeTable("should annotate minimum supported PVC size for", func(provisioner string, setAnnotation, expectedAnnotation *string) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		minSize, hasMinSize := storagecapabilities.GetMinimumSupportedPVCSize(storageClass)
		if hasMinSize {
			Expect(sp.Annotations[AnnMinimumSupportedPVCSize]).To(Equal(minSize))
		}

		if setAnnotation != nil {
			if sp.Annotations == nil {
				sp.Annotations = make(map[string]string)
			}
			sp.Annotations[AnnMinimumSupportedPVCSize] = *setAnnotation
		}

		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		if expectedAnnotation == nil {
			Expect(sp.Annotations).NotTo(HaveKey(AnnMinimumSupportedPVCSize))
		} else {
			Expect(sp.Annotations[AnnMinimumSupportedPVCSize]).To(Equal(*expectedAnnotation))
		}
	},
		Entry("provisioner with minimum and StorageProfile not annotated", "pd.csi.storage.gke.io/hyperdisk", nil, ptr.To("4Gi")),
		Entry("user-supplied equivalent minimum", "ebs.csi.aws.com/io2", ptr.To("4096Mi"), ptr.To("4096Mi")),
		Entry("minimum below recommendation", "ebs.csi.aws.com/io2", ptr.To("4095Mi"), ptr.To("4095Mi")),
		Entry("minimum above recommendation", "ebs.csi.aws.com/io2", ptr.To("4097Mi"), ptr.To("4097Mi")),
		Entry("empty minimum", "ebs.csi.aws.com/io1", ptr.To(""), ptr.To("")),
		Entry("malformed minimum", "ebs.csi.aws.com/io1", ptr.To("oops"), ptr.To("oops")),
		Entry("zero minimum", "ebs.csi.aws.com/io1", ptr.To("0"), ptr.To("0")),
		Entry("negative minimum", "ebs.csi.aws.com/io1", ptr.To("-1Gi"), ptr.To("-1Gi")),
		Entry("provisioner without minimum and StorageProfile annotated", "rbd.csi.ceph.com", ptr.To("1Mi"), ptr.To("1Mi")),
		Entry("provisioner without minimum and StorageProfile not annotated", "prov", nil, nil),
		Entry("HPE XP provisioner with minimum and StorageProfile not annotated", "xspc.csi.hpe.com", nil, ptr.To("1Gi")),
		Entry("Hitachi HSPC provisioner with minimum and StorageProfile not annotated", "hspc.csi.hitachi.com", nil, ptr.To("1Gi")),
	)

	DescribeTable("should report the minimum size comparison metric for", func(scName, provisioner string, setAnnotation *string, expectedComparison string) {
		storageClass := CreateStorageClassWithProvisioner(scName, nil, nil, provisioner)
		reconciler = createStorageProfileReconciler(storageClass)
		var reported storageProfileMetricLabels
		reconciler.reportStorageProfileStatus = func(labels storageProfileMetricLabels) { reported = labels }
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: scName}})
		Expect(err).ToNot(HaveOccurred())

		if setAnnotation != nil {
			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: scName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			if sp.Annotations == nil {
				sp.Annotations = make(map[string]string)
			}
			sp.Annotations[AnnMinimumSupportedPVCSize] = *setAnnotation
			err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
			Expect(err).ToNot(HaveOccurred())
			_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: scName}})
			Expect(err).ToNot(HaveOccurred())
		}

		Expect(reported.storageClass).To(Equal(scName))
		Expect(reported.provisioner).To(Equal(provisioner))
		Expect(reported.minimumSizeComparison).To(Equal(expectedComparison))
	},
		Entry("provisioner with minimum and StorageProfile not annotated", "comparison-default", "pd.csi.storage.gke.io/hyperdisk", nil, "equal"),
		Entry("user-supplied equivalent minimum", "comparison-equal", "ebs.csi.aws.com/io2", ptr.To("4096Mi"), "equal"),
		Entry("minimum below recommendation", "comparison-below", "ebs.csi.aws.com/io2", ptr.To("4095Mi"), "below"),
		Entry("minimum above recommendation", "comparison-above", "ebs.csi.aws.com/io2", ptr.To("4097Mi"), "above"),
		Entry("empty minimum", "comparison-empty", "ebs.csi.aws.com/io1", ptr.To(""), "none"),
		Entry("malformed minimum", "comparison-malformed", "ebs.csi.aws.com/io1", ptr.To("oops"), "none"),
		Entry("zero minimum", "comparison-zero", "ebs.csi.aws.com/io1", ptr.To("0"), "none"),
		Entry("negative minimum", "comparison-negative", "ebs.csi.aws.com/io1", ptr.To("-1Gi"), "none"),
		Entry("provisioner without minimum and StorageProfile annotated", "comparison-no-recommendation", "rbd.csi.ceph.com", ptr.To("1Mi"), "no_recommendation"),
		Entry("provisioner without minimum and StorageProfile not annotated", "comparison-none", "prov", nil, "none"),
		Entry("HPE XP provisioner with minimum and StorageProfile not annotated", "comparison-hpe", "xspc.csi.hpe.com", nil, "equal"),
		Entry("Hitachi HSPC provisioner with minimum and StorageProfile not annotated", "comparison-hitachi", "hspc.csi.hitachi.com", nil, "equal"),
	)

	It("Should keep only the current comparison series for a storage class", func() {
		Expect(metrics.SetupMetrics()).To(Succeed())

		staleSC := "comparison-stale"
		bystanderSC := "comparison-bystander"
		reconciler = createStorageProfileReconciler(
			CreateStorageClassWithProvisioner(staleSC, nil, nil, "ebs.csi.aws.com/io2"),
			CreateStorageClassWithProvisioner(bystanderSC, nil, nil, "pd.csi.storage.gke.io/hyperdisk"),
		)
		for _, scName := range []string{staleSC, bystanderSC} {
			_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: scName}})
			Expect(err).ToNot(HaveOccurred())
		}

		sp := &cdiv1.StorageProfile{}
		err := reconciler.client.Get(context.TODO(), types.NamespacedName{Name: staleSC}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())
		if sp.Annotations == nil {
			sp.Annotations = make(map[string]string)
		}
		sp.Annotations[AnnMinimumSupportedPVCSize] = "4095Mi"
		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())
		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: staleSC}})
		Expect(err).ToNot(HaveOccurred())

		Expect(storageProfileComparisons(staleSC)).To(Equal(map[string]int{"below": 1}))
		Expect(storageProfileComparisons(bystanderSC)).To(Equal(map[string]int{"equal": 1}))
	})

	DescribeTable("should fall back to the requested size for", func(scName, provisioner string, setAnnotation *string) {
		storageClass := CreateStorageClassWithProvisioner(scName, nil, nil, provisioner)
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: scName}})
		Expect(err).ToNot(HaveOccurred())

		if setAnnotation != nil {
			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: scName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			if sp.Annotations == nil {
				sp.Annotations = make(map[string]string)
			}
			sp.Annotations[AnnMinimumSupportedPVCSize] = *setAnnotation
			err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
			Expect(err).ToNot(HaveOccurred())
			_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: scName}})
			Expect(err).ToNot(HaveOccurred())
		}

		request := resource.MustParse("1Mi")
		effective, err := GetEffectiveVolumeSize(context.TODO(), reconciler.client, request, scName, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(effective.Equal(request)).To(BeTrue())
	},
		Entry("empty minimum", "fallback-empty", "ebs.csi.aws.com/io1", ptr.To("")),
		Entry("malformed minimum", "fallback-malformed", "ebs.csi.aws.com/io1", ptr.To("oops")),
		Entry("zero minimum", "fallback-zero", "ebs.csi.aws.com/io1", ptr.To("0")),
		Entry("negative minimum", "fallback-negative", "ebs.csi.aws.com/io1", ptr.To("-1Gi")),
		Entry("provisioner without minimum and StorageProfile not annotated", "fallback-none", "prov", nil),
	)

	Context("DataImportCron annotations", func() {
		It("Should set useReadWriteOnceForDataImportCron annotation for provisioners requiring RWO", func() {
			provisioner := "pd.csi.storage.gke.io/hyperdisk"
			storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
			reconciler = createStorageProfileReconciler(storageClass)
			_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
			Expect(err).ToNot(HaveOccurred())

			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(sp.Annotations).To(HaveKeyWithValue(AnnUseReadWriteOnceForDataImportCron, "true"))
		})

		It("Should set snapshotClassForDataImportCron annotation when matching VolumeSnapshotClass exists", func() {
			provisioner := "pd.csi.storage.gke.io/hyperdisk"
			storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
			vsc := createSnapshotClass(snapshotClassName, nil, provisioner)
			vsc.Parameters = map[string]string{
				"snapshot-type": "images",
			}
			reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd(), vsc)
			_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
			Expect(err).ToNot(HaveOccurred())

			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(sp.Annotations).To(HaveKeyWithValue(AnnUseReadWriteOnceForDataImportCron, "true"))
			Expect(sp.Annotations).To(HaveKeyWithValue(AnnSnapshotClassForDataImportCron, snapshotClassName))
		})

		It("Should not set snapshotClassForDataImportCron when no matching VolumeSnapshotClass exists", func() {
			provisioner := "pd.csi.storage.gke.io"
			storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
			vsc := createSnapshotClass(snapshotClassName, nil, provisioner)
			vsc.Parameters = map[string]string{
				"some-other-param": "value",
			}
			reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd(), vsc)
			_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
			Expect(err).ToNot(HaveOccurred())

			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			Expect(sp.Annotations).To(HaveKeyWithValue(AnnUseReadWriteOnceForDataImportCron, "true"))
			Expect(sp.Annotations).NotTo(HaveKey(AnnSnapshotClassForDataImportCron))
		})

		It("Should not set annotations for provisioners that don't require DataImportCron config", func() {
			provisioner := "some.other.provisioner"
			storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
			reconciler = createStorageProfileReconciler(storageClass)
			_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
			Expect(err).ToNot(HaveOccurred())

			sp := &cdiv1.StorageProfile{}
			err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
			Expect(err).ToNot(HaveOccurred())
			if sp.Annotations != nil {
				Expect(sp.Annotations).NotTo(HaveKey(AnnUseReadWriteOnceForDataImportCron))
				Expect(sp.Annotations).NotTo(HaveKey(AnnSnapshotClassForDataImportCron))
			}
		})
	})

	DescribeTable("should set cloneStrategy", func(provisioner string, expectedCloneStrategy cdiv1.CDICloneStrategy, deploySnapClass bool) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, map[string]string{}, provisioner)
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())
		if deploySnapClass {
			snapClass := createSnapshotClass(snapshotClassName, nil, provisioner)
			err := reconciler.client.Create(context.TODO(), snapClass)
			Expect(err).ToNot(HaveOccurred())
		}
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})

		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))

		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(*sp.Status.CloneStrategy).To(Equal(expectedCloneStrategy))
	},
		Entry("provisioner with volumesnapshotclass and no known advised strategy", "strategy.unknown.provisioner.csi.com", cdiv1.CloneStrategySnapshot, true),
		Entry("provisioner without volumesnapshotclass and no known advised strategy", "strategy.unknown.provisioner.csi.com", cdiv1.CloneStrategyHostAssisted, false),
		Entry("provisioner that is known to prefer csi clone", "csi-powermax.dellemc.com", cdiv1.CloneStrategyCsiClone, false),
	)

	DescribeTable("should set cloneStrategy for pxd.portworx.com according to backend parameter", func(scParameters map[string]string, expectedCloneStrategy cdiv1.CDICloneStrategy) {
		provisioner := "pxd.portworx.com"
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, map[string]string{}, provisioner)
		storageClass.Parameters = scParameters
		reconciler = createStorageProfileReconciler(storageClass, createVolumeSnapshotContentCrd(), createVolumeSnapshotClassCrd(), createVolumeSnapshotCrd())
		snapClass := createSnapshotClass(snapshotClassName, nil, provisioner)
		err := reconciler.client.Create(context.TODO(), snapClass)
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})

		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))

		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(*sp.Status.CloneStrategy).To(Equal(expectedCloneStrategy))
	},
		Entry("no backend parameter", map[string]string{}, cdiv1.CloneStrategyCsiClone),
		Entry("backend parameter set to pure_block", map[string]string{"backend": "pure_block"}, cdiv1.CloneStrategyCsiClone),
		Entry("backend parameter set to pure_fa_file", map[string]string{"backend": "pure_fa_file"}, cdiv1.CloneStrategyCsiClone),
	)

	DescribeTable("should set claimPropertySets for io.openebs.csi-mayastor according to rwxBlock parameter", func(scParameters map[string]string, expectedClaimPropertySets []cdiv1.ClaimPropertySet) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, mayastorProvisioner)
		storageClass.Parameters = scParameters
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		Expect(*sp.Status.Provisioner).To(Equal(mayastorProvisioner))
		Expect(sp.Status.ClaimPropertySets).To(Equal(expectedClaimPropertySets))
	},
		Entry("no parameters", nil, mayastorRwoClaimPropertySets()),
		Entry("rwxBlock parameter set to false", map[string]string{"rwxBlock": "false"}, mayastorRwoClaimPropertySets()),
		Entry("rwxBlock parameter set to true", map[string]string{"rwxBlock": "true"}, mayastorRwxBlockClaimPropertySets()),
	)

	DescribeTable("Should set the StorageProfileStatus metric correctly", func(provisioner string, isComplete bool) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, map[string]string{AnnDefaultStorageClass: "true"}, map[string]string{}, provisioner)
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		storageProfileList := &cdiv1.StorageProfileList{}
		err = reconciler.client.List(context.TODO(), storageProfileList, &client.ListOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(storageProfileList.Items).To(HaveLen(1))
		sp := storageProfileList.Items[0]
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())

		labels := createLabels(storageProfileMetricLabels{
			storageClass:          storageClassName,
			provisioner:           provisioner,
			minimumSizeComparison: "none",
			isComplete:            isComplete,
			isDefault:             true,
			isDegraded:            true,
		})
		Expect(int(metrics.GetStorageProfileStatus(labels))).To(Equal(1))
		labels = createLabels(storageProfileMetricLabels{
			storageClass:          storageClassName,
			provisioner:           provisioner,
			minimumSizeComparison: "none",
			isComplete:            !isComplete,
			isDefault:             true,
			isDegraded:            true,
		})
		Expect(int(metrics.GetStorageProfileStatus(labels))).To(Equal(0))
	},
		Entry("Noobaa (not supported)", storagecapabilities.ProvisionerNoobaa, true),
		Entry("Unknown provisioner", "unknown-provisioner", false),
	)

	DescribeTable("Should set the StorageProfileStatus degraded state correctly", func(accessMode v1.PersistentVolumeAccessMode, isSNO, isDegraded bool) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisionerName)
		driver := &storagev1.CSIDriver{ObjectMeta: metav1.ObjectMeta{Name: provisionerName}}
		clusterInfra := &ocpconfigv1.Infrastructure{}
		if isSNO {
			clusterInfra.Name = "cluster"
			clusterInfra.Status.ControlPlaneTopology = ocpconfigv1.SingleReplicaTopologyMode
			clusterInfra.Status.InfrastructureTopology = ocpconfigv1.SingleReplicaTopologyMode
		}
		reconciler = createStorageProfileReconciler(storageClass, driver, clusterInfra)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(*sp.Status.StorageClass).To(Equal(storageClassName))
		Expect(sp.Status.ClaimPropertySets).To(BeEmpty())

		sp.Spec.ClaimPropertySets = []cdiv1.ClaimPropertySet{
			{
				AccessModes: []v1.PersistentVolumeAccessMode{accessMode},
				VolumeMode:  &BlockMode,
			},
		}

		cloneStrategy := cdiv1.CloneStrategyCsiClone
		sp.Spec.CloneStrategy = &cloneStrategy
		err = reconciler.client.Update(context.TODO(), sp, &client.UpdateOptions{})
		Expect(err).ToNot(HaveOccurred())

		_, err = reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())
		Expect(sp.Status.ClaimPropertySets).ToNot(BeEmpty())

		labels := createLabels(storageProfileMetricLabels{
			storageClass:          storageClassName,
			provisioner:           provisionerName,
			minimumSizeComparison: "none",
			isComplete:            true,
			isRWX:                 accessMode == v1.ReadWriteMany,
			isSmartClone:          true,
			isDegraded:            isDegraded,
		})
		Expect(int(metrics.GetStorageProfileStatus(labels))).To(Equal(1))
	},
		Entry("With RWX, not degraded", v1.ReadWriteMany, false, false),
		Entry("Without RWX, degraded", v1.ReadWriteOnce, false, true),
		Entry("Without RWX, on SNO, not degraded", v1.ReadWriteOnce, true, false),
	)

	DescribeTable("Should set Recognized condition", func(provisioner string, scParameters map[string]string, expectedStatus v1.ConditionStatus, expectedReason, expectedMessage string) {
		storageClass := CreateStorageClassWithProvisioner(storageClassName, nil, nil, provisioner)
		storageClass.Parameters = scParameters
		reconciler = createStorageProfileReconciler(storageClass)
		_, err := reconciler.Reconcile(context.TODO(), reconcile.Request{NamespacedName: types.NamespacedName{Name: storageClassName}})
		Expect(err).ToNot(HaveOccurred())

		sp := &cdiv1.StorageProfile{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: storageClassName}, sp, &client.GetOptions{})
		Expect(err).ToNot(HaveOccurred())

		Expect(sp.Status.Conditions).To(HaveLen(1))
		cond := sp.Status.Conditions[0]
		Expect(cond.Type).To(Equal(cdiv1.StorageProfileRecognized))
		Expect(cond.Status).To(Equal(expectedStatus))
		Expect(cond.Reason).To(Equal(expectedReason))
		Expect(cond.Message).To(Equal(expectedMessage))
	},
		Entry("recognized provisioner",
			cephProvisioner, nil,
			v1.ConditionTrue, string(storagecapabilities.RecognizedProvisioner), recognizedProvisionerMessage),
		Entry("unrecognized provisioner",
			"unknown-provisioner", nil,
			v1.ConditionFalse, string(storagecapabilities.UnrecognizedProvisioner), unrecognizedProvisionerMessage),
		Entry("recognized provisioner with unrecognized parameters",
			"infinibox-csi-driver", map[string]string{"storage_protocol": "unsupported"},
			v1.ConditionFalse, string(storagecapabilities.UnrecognizedStorageClassParameters), unrecognizedStorageClassParametersMessage),
		Entry("recognized provisioner without rwxBlock parameter",
			mayastorProvisioner, nil,
			v1.ConditionTrue, string(storagecapabilities.RecognizedProvisioner), recognizedProvisionerMessage),
		Entry("recognized provisioner with rwxBlock parameter",
			mayastorProvisioner, map[string]string{"rwxBlock": "true"},
			v1.ConditionTrue, string(storagecapabilities.RecognizedProvisioner), recognizedProvisionerMessage),
	)

})

// mayastorRwoClaimPropertySets are the property sets expected for a Mayastor
// StorageClass that did not opt in to RWX block volumes
func mayastorRwoClaimPropertySets() []cdiv1.ClaimPropertySet {
	return []cdiv1.ClaimPropertySet{
		{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: ptr.To(v1.PersistentVolumeBlock)},
		{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}, VolumeMode: ptr.To(v1.PersistentVolumeFilesystem)},
	}
}

// mayastorRwxBlockClaimPropertySets are the property sets expected for a Mayastor
// StorageClass with rwxBlock enabled
func mayastorRwxBlockClaimPropertySets() []cdiv1.ClaimPropertySet {
	return append([]cdiv1.ClaimPropertySet{
		{AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadWriteMany}, VolumeMode: ptr.To(v1.PersistentVolumeBlock)},
	}, mayastorRwoClaimPropertySets()...)
}

func createStorageProfileReconciler(objects ...runtime.Object) *StorageProfileReconciler {
	objs := []runtime.Object{}
	objs = append(objs, objects...)
	objs = append(objs, MakeEmptyCDICR())
	// Append empty CDIConfig object that normally is created by the reconcile loop
	cdiConfig := MakeEmptyCDIConfigSpec(common.ConfigName)
	cdiConfig.Status = cdiv1.CDIConfigStatus{
		// ScratchSpaceStorageClass: storageClassName,
	}

	objs = append(objs, cdiConfig)
	// Register operator types with the runtime scheme.
	s := scheme.Scheme
	_ = cdiv1.AddToScheme(s)
	_ = snapshotv1.AddToScheme(s)
	_ = extv1.AddToScheme(s)
	_ = ocpconfigv1.Install(s)

	// Create a fake client to mock API calls.
	cl := fake.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objs...).WithStatusSubresource(&cdiv1.StorageProfile{}).Build()

	rec := record.NewFakeRecorder(10)
	// Create a ReconcileMemcached object with the scheme and fake client.
	r := &StorageProfileReconciler{
		client:         cl,
		uncachedClient: cl,
		scheme:         s,
		log:            storageProfileLog,
		recorder:       rec,
		installerLabels: map[string]string{
			common.AppKubernetesPartOfLabel:  "testing",
			common.AppKubernetesVersionLabel: "v0.0.0-tests",
		},
	}
	r.reportStorageProfileStatus = r.setStorageProfileStatus
	return r
}

// storageProfileComparisons gathers the registered StorageProfile gauge and
// returns the comparison label values of every series the storage class holds.
func storageProfileComparisons(scName string) map[string]int {
	families, err := runtimemetrics.Registry.Gather()
	ExpectWithOffset(1, err).ToNot(HaveOccurred())
	comparisons := map[string]int{}
	for _, family := range families {
		if family.GetName() != "kubevirt_cdi_storageprofile_info" {
			continue
		}
		for _, metric := range family.GetMetric() {
			var isClass bool
			comparison := ""
			for _, labelPair := range metric.GetLabel() {
				if labelPair.GetName() == counterLabelStorageClass && labelPair.GetValue() == scName {
					isClass = true
				}
				if labelPair.GetName() == metrics.MinimumSupportedSizeComparisonLabel {
					comparison = labelPair.GetValue()
				}
			}
			if isClass {
				comparisons[comparison]++
			}
		}
	}
	return comparisons
}

func CreatePv(name string, storageClassName string) *v1.PersistentVolume {
	volumeMode := v1.PersistentVolumeFilesystem
	pv := &v1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			UID:  types.UID(name),
		},
		Spec: v1.PersistentVolumeSpec{
			AccessModes: []v1.PersistentVolumeAccessMode{v1.ReadOnlyMany, v1.ReadWriteOnce},
			Capacity: v1.ResourceList{
				v1.ResourceStorage: resource.MustParse("1G"),
			},
			StorageClassName: storageClassName,
			VolumeMode:       &volumeMode,
		},
	}
	return pv
}

func createSnapshotClass(name string, annotations map[string]string, snapshotter string) *snapshotv1.VolumeSnapshotClass {
	return &snapshotv1.VolumeSnapshotClass{
		TypeMeta: metav1.TypeMeta{
			Kind:       "VolumeSnapshotClass",
			APIVersion: snapshotv1.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: annotations,
		},
		Driver: snapshotter,
	}
}

func createVolumeSnapshotContentCrd() *extv1.CustomResourceDefinition {
	pluralName := "volumesnapshotcontents"
	return &extv1.CustomResourceDefinition{
		TypeMeta: metav1.TypeMeta{
			Kind:       "CustomResourceDefinition",
			APIVersion: extv1.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: pluralName + "." + snapshotv1.GroupName,
		},
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: snapshotv1.GroupName,
			Scope: extv1.ClusterScoped,
			Names: extv1.CustomResourceDefinitionNames{
				Plural: pluralName,
				Kind:   reflect.TypeOf(snapshotv1.VolumeSnapshotContent{}).Name(),
			},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:   snapshotv1.SchemeGroupVersion.Version,
					Served: true,
				},
			},
		},
	}
}

func createVolumeSnapshotClassCrd() *extv1.CustomResourceDefinition {
	pluralName := "volumesnapshotclasses"
	return &extv1.CustomResourceDefinition{
		TypeMeta: metav1.TypeMeta{
			Kind:       "CustomResourceDefinition",
			APIVersion: extv1.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: pluralName + "." + snapshotv1.GroupName,
		},
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: snapshotv1.GroupName,
			Scope: extv1.ClusterScoped,
			Names: extv1.CustomResourceDefinitionNames{
				Plural: pluralName,
				Kind:   reflect.TypeOf(snapshotv1.VolumeSnapshotClass{}).Name(),
			},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:   snapshotv1.SchemeGroupVersion.Version,
					Served: true,
				},
			},
		},
	}
}

func createVolumeSnapshotCrd() *extv1.CustomResourceDefinition {
	pluralName := "volumesnapshots"
	return &extv1.CustomResourceDefinition{
		TypeMeta: metav1.TypeMeta{
			Kind:       "CustomResourceDefinition",
			APIVersion: extv1.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: pluralName + "." + snapshotv1.GroupName,
		},
		Spec: extv1.CustomResourceDefinitionSpec{
			Group: snapshotv1.GroupName,
			Scope: extv1.NamespaceScoped,
			Names: extv1.CustomResourceDefinitionNames{
				Plural: pluralName,
				Kind:   reflect.TypeOf(snapshotv1.VolumeSnapshot{}).Name(),
			},
			Versions: []extv1.CustomResourceDefinitionVersion{
				{
					Name:   snapshotv1.SchemeGroupVersion.Version,
					Served: true,
				},
			},
		},
	}
}
