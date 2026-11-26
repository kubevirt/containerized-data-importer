#!/usr/bin/env bash

#Copyright 2019 The CDI Authors.
#
#Licensed under the Apache License, Version 2.0 (the "License");
#you may not use this file except in compliance with the License.
#You may obtain a copy of the License at
#
#    http://www.apache.org/licenses/LICENSE-2.0
#
#Unless required by applicable law or agreed to in writing, software
#distributed under the License is distributed on an "AS IS" BASIS,
#WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
#See the License for the specific language governing permissions and
#limitations under the License.

# Usage: bazel-build-builder.sh [build|push]
#   build: build a native-architecture builder image into local storage only.
#   push:  build the (multi-arch) builder image and push it to the registry (default).
#
# CDI_CENTOS_STREAM_VERSION (9 or 10) selects the CentOS Stream of the builder.
# It must be set to a non-empty value in both modes: this script builds or
# publishes a single stream. "make builder-push" runs it for CentOS Stream 9 and
# then for 10 when the variable is not set.

set -ex

MODE="${1:-push}"
if [ "$#" -gt 1 ] || { [ "${MODE}" != "build" ] && [ "${MODE}" != "push" ]; }; then
    echo "Usage: $0 [build|push]" >&2
    exit 1
fi

# This must be checked before config.sh, which defaults the variable to 9 for
# every other consumer.
if [ -z "${CDI_CENTOS_STREAM_VERSION:-}" ]; then
    echo "ERROR: CDI_CENTOS_STREAM_VERSION must be set to 9 or 10 and must not be empty." >&2
    echo "Run 'make builder-push' without CDI_CENTOS_STREAM_VERSION to publish both builders." >&2
    exit 1
fi

script_dir="$(cd "$(dirname "$0")" && pwd -P)"
source "${script_dir}"/common.sh
source "${script_dir}"/config.sh

if [ "${MODE}" = "push" ] && [ "${CDI_CONTAINER_BUILDCMD}" = "buildah" ]; then
    BUILDAH_PLATFORM_FLAG="--platform linux/amd64"

    if rpm -qa | grep -q qemu-user-static-aarch64; then
        BUILDAH_PLATFORM_FLAG="${BUILDAH_PLATFORM_FLAG},linux/arm64"
    fi

    if rpm -qa | grep -q qemu-user-static-s390x; then
        BUILDAH_PLATFORM_FLAG="${BUILDAH_PLATFORM_FLAG},linux/s390x"
    fi

    uname -a
    rpm -q qemu-user-static-aarch64 qemu-user-static-s390x buildah podman crun runc || true

    echo "Building with $BUILDAH_PLATFORM_FLAG"
    for binfmt_entry in /proc/sys/fs/binfmt_misc/*; do
        case "${binfmt_entry}" in
            */register|*/status) continue ;;
            *) ;;
        esac
        if [[ -f "${binfmt_entry}" ]]; then
            echo "binfmt registration: ${binfmt_entry}"
            cat "${binfmt_entry}" || echo "Unable to read binfmt registration: ${binfmt_entry}" >&2
        fi
    done
fi

# Instead of hard-coding the UNTAGGED_BUILDER_IMAGE, we're going
# to use DOCKER_PREFIX as it is set in config.sh and used elsewhere in
# the build system, to introduce a little more consistency

BUILDER_SPEC="${BUILD_DIR}/docker/builder"
UNTAGGED_BUILDER_IMAGE="${DOCKER_PREFIX}/kubevirt-cdi-bazel-builder"
if [ "${MODE}" = "build" ]; then
    # Never reuse the registry repository for local images, so that a local
    # image cannot be confused with or accidentally pushed to the registry.
    UNTAGGED_BUILDER_IMAGE="localhost/kubevirt-cdi-bazel-builder"
fi
BUILDER_TAG=$(date +"%y%m%d%H%M")-$(git rev-parse --short HEAD)-cs${CDI_CENTOS_STREAM_VERSION}
BUILDER_MANIFEST=${UNTAGGED_BUILDER_IMAGE}:${BUILDER_TAG}
echo "export BUILDER_IMAGE=$BUILDER_MANIFEST"

if [ "${MODE}" = "push" ] && [ "${CDI_CONTAINER_BUILDCMD}" = "buildah" ]; then
    # buildah build --manifest appends to an existing list, so never reuse one.
    # "manifest exists" checks local storage only: 0 = exists, 1 = absent, other = error.
    manifest_rc=0
    buildah manifest exists "${BUILDER_MANIFEST}" || manifest_rc=$?
    case "${manifest_rc}" in
        0)
            echo "ERROR: local manifest ${BUILDER_MANIFEST} already exists (same variant, minute and commit)." >&2
            echo "Wait for the next minute or remove that manifest manually." >&2
            exit 1
            ;;
        1) ;;
        *)
            echo "ERROR: 'buildah manifest exists ${BUILDER_MANIFEST}' failed with exit code ${manifest_rc}" >&2
            exit "${manifest_rc}"
            ;;
    esac
fi

#Build the encapsulated compile and test container
if [ "${MODE}" = "build" ]; then
    # Native platform only: no QEMU, no binfmt_misc, no manifest, no push.
    case "${HOST_ARCHITECTURE}" in
        x86_64) native_platform=linux/amd64 ;;
        aarch64|arm64) native_platform=linux/arm64 ;;
        s390x) native_platform=linux/s390x ;;
        *)
            echo "ERROR: unsupported host architecture ${HOST_ARCHITECTURE}" >&2
            exit 1
            ;;
    esac
    if [ "${CDI_CONTAINER_BUILDCMD}" = "buildah" ]; then
        # buildah and podman share containers-storage, docker does not see buildah images.
        if [ "${CDI_CRI}" != "podman" ]; then
            echo "ERROR: 'build' with buildah requires CDI_CRI=podman (set KUBEVIRTCI_RUNTIME=podman), got '${CDI_CRI}'" >&2
            exit 1
        fi
        LOCAL_IMAGE_CMD=podman
    else
        LOCAL_IMAGE_CMD=docker
    fi
    if ${LOCAL_IMAGE_CMD} image inspect "${BUILDER_MANIFEST}" >/dev/null 2>&1; then
        echo "ERROR: ${BUILDER_MANIFEST} already exists locally (same minute and commit)." >&2
        echo "Wait for the next minute or remove the image manually." >&2
        exit 1
    fi
    if [ "${CDI_CONTAINER_BUILDCMD}" = "buildah" ]; then
        (cd ${BUILDER_SPEC} && buildah build --platform ${native_platform} --build-arg CENTOS_STREAM_VERSION=${CDI_CENTOS_STREAM_VERSION} --build-arg ARCH=${ARCH} --tag ${BUILDER_MANIFEST} .)
    else
        (cd ${BUILDER_SPEC} && docker build --build-arg CENTOS_STREAM_VERSION=${CDI_CENTOS_STREAM_VERSION} --build-arg ARCH=${ARCH} --tag ${BUILDER_MANIFEST} .)
    fi
    echo "Image: ${BUILDER_MANIFEST}"
    echo "Use it with:"
    echo "CDI_CENTOS_STREAM_VERSION=${CDI_CENTOS_STREAM_VERSION} CDI_BUILDER_PULL_POLICY=never BUILDER_IMAGE=${BUILDER_MANIFEST} make <target>"
    exit 0
elif [ "${CDI_CONTAINER_BUILDCMD}" = "buildah" ]; then
    case "${HOST_ARCHITECTURE}" in
        x86_64) host_platform=linux/amd64 ;;
        aarch64|arm64) host_platform=linux/arm64 ;;
        *) host_platform=linux/${HOST_ARCHITECTURE} ;;
    esac
    needs_emulation=0
    IFS=, read -r -a platforms <<< "${BUILDAH_PLATFORM_FLAG#--platform }"
    for platform in "${platforms[@]}"; do
        [[ "${platform}" = "${host_platform}" ]] || needs_emulation=1
    done

    if [[ "${needs_emulation}" = "1" ]]; then
        # Set up QEMU for foreign architectures using KubeVirt's registration command.
        # This replaces all visible qemu-* handlers.
        QEMU_STATIC_IMAGE="quay.io/linuxserver.io/qemu-static"
        if [[ -z "${CDI_CRI}" ]]; then
            echo "ERROR: no container runtime available to register QEMU interpreters" >&2
            exit 1
        fi
        qemu_rc=0
        "${CDI_CRI}" run --rm --privileged "${QEMU_STATIC_IMAGE}" --reset -p yes || qemu_rc=$?
        if [[ "${qemu_rc}" -ne 0 ]]; then
            echo "ERROR: QEMU registration failed (exit ${qemu_rc}); qemu-* handlers may be partially modified" >&2
            exit "${qemu_rc}"
        fi
        if [[ ! -f /proc/sys/fs/binfmt_misc/register ]]; then
            mount -t binfmt_misc binfmt_misc /proc/sys/fs/binfmt_misc \
                || echo "WARNING: unable to mount binfmt_misc; cannot show the registered handlers" >&2
        fi
        for handler in /proc/sys/fs/binfmt_misc/qemu-s390x /proc/sys/fs/binfmt_misc/qemu-aarch64; do
            if [[ -f "${handler}" ]]; then
                echo "binfmt registration after QEMU setup: ${handler}"
                cat "${handler}" || true
            fi
        done
    fi

    (cd ${BUILDER_SPEC} && buildah build ${BUILDAH_PLATFORM_FLAG} --build-arg CENTOS_STREAM_VERSION=${CDI_CENTOS_STREAM_VERSION} --build-arg ARCH=${ARCH} --manifest ${BUILDER_MANIFEST} .)
    buildah manifest push --all ${BUILDER_MANIFEST} docker://${BUILDER_MANIFEST}
    DIGEST=$(podman inspect $(podman images | grep ${UNTAGGED_BUILDER_IMAGE} | grep ${BUILDER_TAG} | awk '{ print $3 }') | jq '.[]["Digest"]')
else
    (cd ${BUILDER_SPEC} && docker build --build-arg CENTOS_STREAM_VERSION=${CDI_CENTOS_STREAM_VERSION} --build-arg ARCH=${ARCH} --tag ${BUILDER_MANIFEST} .)
    docker push ${BUILDER_MANIFEST}
    DIGEST=$(docker images --digests | grep ${UNTAGGED_BUILDER_IMAGE} | grep ${BUILDER_TAG} | awk '{ print $4 }')
fi

echo "Image: ${BUILDER_MANIFEST}"
echo "Digest: ${DIGEST}"
