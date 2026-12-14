# Data Volume cloning with Smart-Cloning

## Introduction
Data Volumes (DV) can also be created by specifying a PVC as an input source. It will trigger a clone of the original PVC. See more details [here](datavolumes.md#pvc-source).

The initial CDI implementation of cloning a PVC was done with host assisted cloning by streaming the data from the source PVC and writing to the new PVC.

In order to improve the performance of the cloning process, we introduced Smart-Cloning where snapshots are used.

## Smart-Cloning
CDI uses the feature of creating a PVC from snapshot in order to clone PVCs more efficiently when a CSI plugin with snapshot capabilities is available.

The YAML structure and annotations of the DV are not changed.

### Create PVC from snapshot
Kubernetes v1.12 introduced a feature enabling the creation of a PVC from a volume snapshot. See more details [here](https://kubernetes.io/docs/concepts/storage/persistent-volumes/#volume-snapshot-and-restore-volume-from-snapshot-support)

Note: To enable support for restoring a volume from a volume snapshot data source, enable the `VolumeSnapshotDataSource` feature gate on the apiserver and controller-manager.


### Flow description
Here is a description of the flow of the Smart-Cloning:

- DataVolume is created with a PVC source
- Check if Smart-Cloning is possible:
  * The source and target PVCs must be in the same Storage Class
  * There must be a Snapshot Class associated with the Storage Class
- If Smart-Cloning is possible:
  * Ensure source PVC is not mounted by a Pod
  * Create a snapshot of the source PVC
  * Create a PVC from the created snapshot
  * Delete the snapshot
  * Expand the new PVC if requested size is larger than the snapshot
  * If the DataVolume is in a different namespace, "transfer" the PVC to the target namespace via [Namespace Transfer API](namespace-transfer.md)
- If Smart-Cloning is not possible:
  * Trigger a (slower) host-assisted clone

*Note: For some CSI driver when restoring from a snapshot, the new PVC size must equal the size of the PVC the snapshot was created from*

### Requesting the target size directly
By default the temporary clone (snapshot restore or CSI clone) is created with the source size and expanded afterwards.
If the provisioner can restore or clone into a larger volume, set `cloneSizing: target` in the StorageProfile of the target StorageClass to have the temporary claim request the target size up front and skip the separate expansion:
```yaml
apiVersion: cdi.kubevirt.io/v1beta1
kind: StorageProfile
metadata:
  name: <storage class name>
spec:
  cloneSizing: target
```
CDI sets it by default for provisioners known to support it, see [storageprofile](./storageprofile.md#clone-sizing).
This matters for replicated storage that refuses to resize a volume while a new replica is still syncing: with `target`, the provisioner sizes the volume before placing additional replicas, and the clone does not wait for that sync.
Only use it with provisioners that support it; otherwise provisioning of the temporary claim fails, or a `Filesystem` volume keeps the filesystem of the source size.

### Disabling smart cloning
If for some reason you don't want to use smart cloning and prefer using a host-assisted copy, you can disable smart cloning by editing the CDI object:
```bash
kubectl patch cdi cdi --type merge -p '{"spec":{"cloneStrategyOverride":"copy"}}'
```

To enable smart cloning again:
```bash
kubectl patch cdi cdi --type merge -p '{"spec":{"cloneStrategyOverride":"snapshot"}}'
```
