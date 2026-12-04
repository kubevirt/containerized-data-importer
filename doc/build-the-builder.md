# Build The KubeVirt CDI Builder Container

## Native Build toolchain

1. Install the [prerequisites](https://github.com/kubevirt/kubevirt/blob/main/docs/build-the-builder.md#prerequisites) as in the instructions for building the KubeVirt builder container.
2. Also install `jq` if the docker build utility you use is `podman-buildah`.  
3. Build the containerized data importer builder container if you haven't already


## Environment Variables and defaults
 
 
 | env variable | default | option or example |
 | ------------ | ------- | -------- |
 | BUILD_ARCH | amd64 | s390x arm64 amd64 |
 | DOCKER_PREFIX | quay.io/kubevirt | icr.io/kubevirt, docker.io/ibm, ... |
 | QUAY_REPOSITORY | kubevirt-cdi-bazel-builder |  |
 | UNTAGGED_BUILDER_IMAGE | quay.io/kubevirt/kubevirt-cdi-bazel-builder | ${DOCKER_PREFIX}/${QUAY_REPOSITORY} |
 | BUILDER_TAG | <nothing> | s390xTest01 |


An example of setting these environment variables would be:
```
export BUILD_ARCH=s390x
export DOCKER_PREFIX="icr.io/kubevirt"
export QUAY_REPOSITORY=kubevirt-cdi-bazel-builder
export UNTAGGED_BUILDER_IMAGE=${DOCKER_PREFIX}/${QUAY_REPOSITORY} 
export BUILDER_TAG=s390xTest01
```

## Manual build of the builder container

The point of this step is to build the CDI builder/helper container described in `hack/build/docker/builder/Dockerfile`. 

```
cd hack/build/docker/builder
```

The build can be conducted with either `podman-buildah` or `docker`.  

The Dockerfile requires the build argument `CENTOS_STREAM_VERSION`,
which selects the CentOS Stream base image. Set it before running the
commands below:

```
CENTOS_STREAM_VERSION=9 # Use 10 for CentOS Stream 10
```

The Make targets use `DOCKER_PREFIX` but compute their own image names
and tags.

### With Podman-buildah

With podman-buildah the builder image can be built and pushed with:

```
buildah build --platform linux/${BUILD_ARCH} --build-arg CENTOS_STREAM_VERSION="${CENTOS_STREAM_VERSION}" --manifest ${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG} .
buildah manifest push --all ${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG}  docker://${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG}
```
and you can check the digest with: 
```
podman inspect $(podman images | grep ${UNTAGGED_BUILDER_IMAGE} | grep ${BUILDER_TAG} | awk '{ print $3 }') |  jq '.[]["Digest"]'
```

### With docker

With docker, the builder image can be built and pushed with:

```
docker build --build-arg CENTOS_STREAM_VERSION="${CENTOS_STREAM_VERSION}" --tag ${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG} .
docker push "${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG}"
```
and you can check the digest with:
```
docker images --digests | grep ${UNTAGGED_BUILDER_IMAGE} | grep ${BUILDER_TAG} | awk '{ print $4 }'
```

## Make targets

Both CentOS Stream 9 and 10 builders are built from the same Dockerfile.
Run the following Make targets from the repository root.

The default pull policy (`always`) preserves the existing behavior:
`bazel-docker.sh` pulls the builder explicitly, while `in-docker.sh`
uses the container runtime's default pull behavior.

### Building and testing a builder locally

To build a CentOS Stream 10 builder:

```bash
CDI_CENTOS_STREAM_VERSION=10 make builder-build
```

Use `9` instead of `10` to build a CentOS Stream 9 builder.

This builds an image for the host architecture only, without registering QEMU interpreters or pushing to a registry.

When using Buildah, use Podman as the container runtime (`KUBEVIRTCI_RUNTIME=podman`).

The resulting image is tagged as:

```
localhost/kubevirt-cdi-bazel-builder:<timestamp>-<commit>-cs<version>
```

The build prints the image reference. Use it to build or test CDI:

```bash
CDI_CENTOS_STREAM_VERSION=10 \
CDI_BUILDER_PULL_POLICY=never \
BUILDER_IMAGE=localhost/kubevirt-cdi-bazel-builder:2612041800-4b1cb7f1f-cs10 \
make bazel-build
```

Replace the example image reference with the one printed by `builder-build`.

Setting `CDI_BUILDER_PULL_POLICY=never` prevents the container runtime from pulling the builder image. The image must already exist locally and must match the selected CentOS Stream version.

If a Bazel server is still running with a different builder image, stop it before retrying.

### Publishing builders

```bash
make builder-push
```

This builds and publishes the CentOS Stream 9 builder, followed by the CentOS Stream 10 builder. It stops at the first failure.

To publish only one builder:

```bash
CDI_CENTOS_STREAM_VERSION=9 make builder-push
CDI_CENTOS_STREAM_VERSION=10 make builder-push
```

Unlike `builder-push`, `builder-build` always requires an explicit CentOS Stream version. Empty or invalid stream values are rejected by both targets.

With Buildah, the published image supports amd64 and, when the corresponding QEMU packages are installed, arm64 and s390x. QEMU interpreters are registered when cross-architecture emulation is needed. With Docker, only the default platform is built.

Builders are published to `${DOCKER_PREFIX}/kubevirt-cdi-bazel-builder`
with tags in the format `<yymmddHHMM>-<short commit>-cs<N>`.

If an image or manifest with the generated name already exists locally and the build rejects it, retry in the next minute or remove it manually.

### Updating builder pins

Publishing a builder does not change the image used by CDI builds.

After verifying the published images, update `BUILDER_IMAGE_CS9` and `BUILDER_IMAGE_CS10` in `hack/build/config.sh` for the streams you want to adopt.
