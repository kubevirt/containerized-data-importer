#!/bin/sh
set -e

export BUILD_ARCH=s390x,aarch64,x86_64

# Publish CDI images using CentOS Stream 10 by default.
export CDI_CENTOS_STREAM_VERSION="${CDI_CENTOS_STREAM_VERSION:-10}"

make bazel-push-images
