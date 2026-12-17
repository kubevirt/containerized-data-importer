# Security Context Constraints on OpenShift

CDI worker Pods (importer, upload server, clone source, populator and related Pods) run as UID 107. Most of them also set fsGroup 107 when their containers mount volumes. Some set no fsGroup, for example Pods that only attach a block device. The `restricted-v2` SCC rejects these fixed IDs.

## Authorization

The `cdi` ClusterRole, which is bound to the `cdi-sa` ServiceAccount, contains this rule:

```yaml
- apiGroups: ["security.openshift.io"]
  resources: ["securitycontextconstraints"]
  resourceNames: ["nonroot-v2"]
  verbs: ["use"]
```

The operator's own role contains the same rule, so that the operator can create and update the `cdi` ClusterRole without the RBAC `escalate` permission. On Kubernetes clusters without the `security.openshift.io` API the rule has no effect.

RBAC authorization does not guarantee admission. CDI creates worker Pods as `cdi-sa`. OpenShift admits a Pod only with an SCC that `cdi-sa` or the Pod's ServiceAccount is allowed to use and whose constraints the Pod satisfies. The CDI infrastructure Deployments and the DataImportCron poller CronJobs require `restricted-v2` through the `openshift.io/required-scc` annotation.

## The legacy `containerized-data-importer` SCC

Earlier CDI releases created an SCC named `containerized-data-importer` and listed `cdi-sa` and `cdi-cronjob` in its `users`. CDI releases that grant `use` on `nonroot-v2` as described above do not create, update, watch or delete it.

On fresh installations CDI does not create the SCC. On upgraded installations the SCC stays until an administrator removes it. While it exists and lists `cdi-sa`, OpenShift may still select it for new worker Pods.

If the SCC has an ownerReference to the CDI CR, Kubernetes garbage collection deletes the SCC when the CDI CR is deleted. This is not done by the operator and does not happen during an upgrade.

## Removing the legacy SCC

Run the commands in Bash with `set -o pipefail`. Check the exit status and output after each command. Stop if a command fails or its output differs from the expected result, unless the step explicitly describes that failure as expected. Do not delete the SCC until every precondition passes.

```bash
set -o pipefail
CDI_NS=cdi   # namespace where CDI is installed, for example openshift-cnv on OpenShift Virtualization
```

OpenShift documents how SCC access works in "Managing security context constraints", in the Authentication and authorization guide of the [OpenShift documentation](https://docs.redhat.com/en/documentation/openshift_container_platform/) for your version.

### Preconditions

1. The upgrade to the new CDI release is complete and CDI is healthy:

   ```bash
   oc get cdi -o json | jq -r '.items[] | "\(.metadata.name) phase=\(.status.phase) observed=\(.status.observedVersion) target=\(.status.targetVersion)", (.status.conditions[]? | "  \(.type)=\(.status)")'
   oc get deployment cdi-operator cdi-deployment -n "$CDI_NS"
   ```

   Expected: one CDI CR with `phase=Deployed`, and `observed` and `target` both equal to the release you upgraded to. Its conditions are `Available=True`, `Progressing=False` and `Degraded=False`. Both Deployments show all replicas ready. On OLM installations, the ClusterServiceVersion of the target release must also have phase `Succeeded`.

2. The `cdi` ClusterRole contains the rule shown above:

   ```bash
   oc get clusterrole cdi -o json | jq -cS '.rules[] | select((.apiGroups // []) | any(.[]; . == "security.openshift.io" or . == "*"))'
   ```

   Expected: exactly one line, `{"apiGroups":["security.openshift.io"],"resourceNames":["nonroot-v2"],"resources":["securitycontextconstraints"],"verbs":["use"]}`.

3. RBAC authorizes `cdi-sa` to use `nonroot-v2`:

   ```bash
   oc auth can-i use securitycontextconstraints/nonroot-v2 \
     --as="system:serviceaccount:${CDI_NS}:cdi-sa" \
     --as-group=system:serviceaccounts \
     --as-group="system:serviceaccounts:${CDI_NS}" \
     --as-group=system:authenticated
   ```

   Expected: `yes`.

4. The constraints of `nonroot-v2` accept what CDI worker Pods request:

   ```bash
   oc get scc nonroot-v2 -o json | jq '{runAsUser: .runAsUser.type, fsGroup: .fsGroup.type, allowPrivilegeEscalation, requiredDropCapabilities, seccompProfiles, volumes}'
   ```

   Expected, as found on a tested OpenShift cluster:
   * `runAsUser` is `MustRunAsNonRoot` and `fsGroup` is `RunAsAny`, so UID 107 and fsGroup 107 are allowed;
   * `allowPrivilegeEscalation` is `false`;
   * `requiredDropCapabilities` is `["ALL"]`, which CDI worker Pods already drop;
   * `seccompProfiles` contains `runtime/default`;
   * `volumes` contains `configMap`, `emptyDir`, `persistentVolumeClaim`, `projected` and `secret`, plus `image` if you import from registries with `pullMethod: node`.

   `projected` is needed for the ServiceAccount token volume that Kubernetes adds to the Pods. If any value differs, stop and find out whether CDI worker Pods can still be admitted.

5. Nobody else depends on the legacy SCC. Check four things:

   Users and groups listed directly in the SCC:

   ```bash
   oc get scc containerized-data-importer -o json | jq '{users, groups}'
   ```

   Expected: `users` contains only `system:serviceaccount:<CDI namespace>:cdi-sa` and `system:serviceaccount:<CDI namespace>:cdi-cronjob`, and `groups` is `null` or `[]`. If the command reports `NotFound`, the SCC is already gone. Set `DELETED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)` and go to the post-removal checks.

   Users and groups that RBAC allows to use the SCC:

   ```bash
   (
     set -e
     namespaces=$(oc get namespaces -o jsonpath='{.items[*].metadata.name}')
     test -n "$namespaces"
     for ns in $namespaces; do
       oc adm policy who-can use scc containerized-data-importer -n "$ns"
     done
   )
   ```

   Check every namespace because RBAC grants can be namespace-scoped. Cluster administrators and system components with broad permissions may appear in the output. Investigate any unexpected user or group and determine whether its workloads depend on the legacy SCC.

   `oc adm policy who-can` and `oc auth can-i` evaluate RBAC only. They do not show the users and groups listed in the SCC itself, which is why the previous check is separate.

   Existing Pods admitted with the SCC:

   ```bash
   oc get pods -A -o json | jq -r '.items[] | select(.metadata.annotations["openshift.io/scc"] == "containerized-data-importer") | "\(.metadata.namespace)/\(.metadata.name) app=\(.metadata.labels.app // "<none>") phase=\(.status.phase)"'
   ```

   Expected: no output, or only CDI worker Pods (`app=containerized-data-importer`). The output can include completed Pods retained for debugging. Running Pods are not affected by the deletion.

   Workload templates that require the SCC:

   ```bash
   oc get deployments,statefulsets,daemonsets,replicasets,jobs,cronjobs -A -o json | jq -r '.items[] | select(((.spec.template // .spec.jobTemplate.spec.template).metadata.annotations["openshift.io/required-scc"]) == "containerized-data-importer") | "\(.kind) \(.metadata.namespace)/\(.metadata.name)"'
   ```

   Expected: no output.

   Investigate every unexpected user, group, Pod or workload with its owner before you continue. These checks show the current state only. A workload that is created later, or that uses the SCC without requiring it by name, can still depend on it.

6. The DataImportCron poller CronJobs and Jobs require `restricted-v2`. They run as the `cdi-cronjob` ServiceAccount in the CDI namespace:

   ```bash
   oc get cronjobs,jobs -n "$CDI_NS" -o json | jq -r '.items[] | (.spec.jobTemplate.spec.template // .spec.template) as $t | select($t.spec.serviceAccountName == "cdi-cronjob") | "\(.kind)/\(.metadata.name) required-scc=\($t.metadata.annotations["openshift.io/required-scc"] // "<missing>")"'
   ```

   Expected: every line ends with `required-scc=restricted-v2`. No output means there are no poller workloads, which is fine if the command exited with status 0.

   A CronJob with another value or no value must be explained before you continue. CDI rewrites the CronJob template when it reconciles the DataImportCron, so the value may not have been updated yet, but it may also have been changed by someone else. Do not continue until it shows `restricted-v2`.

   A Job with another value was created from an older template. A Job's Pod template cannot be changed and CDI does not update Jobs. Wait until the Job finishes and is removed (poller Jobs set `ttlSecondsAfterFinished: 10`), or delete it once you have confirmed that it is no longer needed. Do not continue while it exists.

### Removal

```bash
oc delete scc containerized-data-importer &&
  DELETED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
```

### Post-removal checks

1. CDI reconciles without recreating the SCC. After a successful pass the operator reconciles the CDI CR again about a minute later, and it logs `Finished degraded check` at the end of every complete pass. The message and the interval come from the controller-lifecycle-operator-sdk that CDI uses; they are implementation details and can change in later releases. After a few minutes, run:

   ```bash
   oc logs deployment/cdi-operator -n "$CDI_NS" --since-time="$DELETED_AT" | grep -c 'Finished degraded check'
   oc get scc containerized-data-importer
   ```

   Expected for the first command: exit status 0 and a count of 2 or more. Two passes are needed because the first one may have started before the deletion. A non-zero exit status means the check failed, whatever count is printed: `oc logs` failed, or no matching line was found. A count of 1 means that two complete passes have not been observed yet; it does not mean that CDI has not reconciled. Wait and run it again. If the count does not grow, look for errors in the operator log. If the operator runs more than one replica, read the logs of the replica that holds the leader lease.

   Expected for the second command: it fails with `Error from server (NotFound)`. Any other error means the check failed.

2. CDI is healthy. Run precondition 1 again; the expected result is the same, including the three conditions.

### Recommended additional verification

The following checks are not required to complete the removal. They show that new worker Pods are admitted after the removal and that their data is intact, and are recommended on clusters where you can create test DataVolumes.

1. New worker Pods are admitted. Create a new namespace for the test, and create three DataVolumes in it, one at a time, from a raw image whose SHA-256 you know:
   * an import ([datavolumes.md](datavolumes.md));
   * an upload ([upload.md](upload.md));
   * a host-assisted clone of the imported DataVolume.

   For the clone, use a StorageClass whose StorageProfile sets `cloneStrategy: copy` ([storageprofile.md](storageprofile.md)). After the clone, the DataVolume must carry `cdi.kubevirt.io/cloneType: copy` ([efficient-cloning.md](efficient-cloning.md)). A CSI or snapshot clone does not start worker Pods and proves nothing here.

   Annotate each DataVolume with `cdi.kubevirt.io/storage.pod.retainAfterCompletion: "true"` to request retention of its worker Pods ([debug.md](debug.md)). After each DataVolume reaches `Succeeded`, run:

   ```bash
   TEST_NS=cdi-scc-check   # the new test namespace
   oc get datavolumes -n "$TEST_NS" -o json | jq -r '.items[] | "\(.metadata.name) phase=\(.status.phase) cloneType=\(.metadata.annotations["cdi.kubevirt.io/cloneType"] // "<none>")"'
   oc get pods -n "$TEST_NS" -l app=containerized-data-importer -o json | jq -r '.items[] | "\(.metadata.labels["cdi.kubevirt.io"] // "<missing>") \(.metadata.name) scc=\(.metadata.annotations["openshift.io/scc"] // "<missing>")"'
   ```

   The first word of each Pod line is the worker role. Expected new Pods:
   * after the import: one `importer` Pod;
   * after the upload: one `cdi-upload-server` Pod;
   * after the clone: one `cdi-clone-source` Pod and one more `cdi-upload-server` Pod, which receives the data as the clone target. The clone must also show `cloneType=copy`.

   Every new Pod must show `scc=nonroot-v2`, or another SCC that you deliberately provide for CDI. If a Pod for a role is missing, the check is incomplete. Depending on the import path and its cleanup behavior, worker Pods may be deleted despite the retention annotation. If a required Pod is missing, repeat the test while capturing Pod events, or use an import source that does not require scratch space or direct I/O.

2. The data is intact. For each of the three target PVCs, start a Pod that mounts the PVC read-only. Compute the SHA-256 of the first N bytes of the disk, where N is the size of the source image: `/data/disk.img` when the PVC is mounted at `/data` (Filesystem volume mode), or the device path (Block volume mode). Each checksum must equal the checksum of the source image. CDI may enlarge the disk to the PVC size, which is why only the first N bytes are compared.

   The verifier Pod must be able to read what CDI wrote. Run it with the same identity as the CDI worker Pods, `runAsUser: 107`, and for Filesystem volumes also `fsGroup: 107`:
   * Filesystem: CDI writes `disk.img` owned by UID 107 and GID 107 with mode 0660, so a Pod with another UID and no group 107 gets `Permission denied`.
   * Block: the verifier needs read access to the device, and who can open it depends on the container runtime configuration ([block_cri_ownership_config.md](block_cri_ownership_config.md)). Running the verifier with the same UID and group settings as the CDI worker helps it get the same access.

   A Pod with a fixed UID 107 needs an SCC that allows it, such as `nonroot-v2`, which cluster administrators can already use. Do not grant additional SCCs to other users for this check, and do not use a privileged Pod. A `Permission denied` error means the verifier cannot read the disk; it does not indicate corrupted data.

Deleting an SCC does not affect running Pods. Pods created afterwards, including replacements of existing Pods, must be admitted by one of the SCCs that remain.

This document does not cover downgrades. CDI releases that still manage the legacy SCC recreate it during reconciliation if it is missing.
