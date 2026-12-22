# hack/build/bazel-build-builder.sh registers QEMU interpreters when building
# for architectures other than the host architecture.
# CENTOS_STREAM_VERSION (9 or 10) is a mandatory build-arg that selects the base image.
ARG CENTOS_STREAM_VERSION
FROM quay.io/centos/centos:stream${CENTOS_STREAM_VERSION}
LABEL maintainer="The KubeVirt Project <kubevirt-dev@googlegroups.com>"

ARG CENTOS_STREAM_VERSION
ARG ARCH

# Fail early if the build-arg is missing or does not match the base image.
RUN test -n "${CENTOS_STREAM_VERSION}" && . /etc/os-release && test "${VERSION_ID%%.*}" = "${CENTOS_STREAM_VERSION}"

# Print each command to help diagnose package installation failures.
RUN set -ex; \
	echo "Starting builder package installation"; \
	uname -m; \
	dnf --version; \
	set --; \
	if [ "$(uname -m)" = "x86_64" ]; then \
		set -- libnbd-devel; \
	fi; \
	dnf -y install dnf-plugins-core && \
	dnf config-manager --set-enable crb && dnf update -y && \
	dnf install -y \
	cpio \
	diffutils \
	git \
	python3-pip \
	python3-devel \
	gcc \
	gcc-c++ \
	glibc-devel \
	findutils \
	autoconf \
	automake \
	libtool \
	jq \
	rsync-daemon \
	rsync \
	patch \
	"$@" \
	nbdkit-devel \
	unzip \
	java-21-openjdk-devel \
	rubygems \
	skopeo \
	&& dnf clean all

# Necessary for generation of HTML-formatted API docs (.adoc)
RUN gem install asciidoctor

# Generates Asciidoc files from swagger.json
ADD https://storage.googleapis.com/builddeps/swagger2markup-cli-1.3.3.jar /opt/swagger2markup-cli/swagger2markup-cli-1.3.3.jar

ENV JAVA_HOME=/usr/lib/jvm/java-21

ENV GIMME_GO_VERSION=1.26.11 GOPATH="/go" GO111MODULE="on"

RUN mkdir -p /gimme && curl -sL https://raw.githubusercontent.com/travis-ci/gimme/master/gimme | HOME=/gimme bash >> /etc/profile.d/gimme.sh

# Limit Go parallelism on arm64/s390x to mitigate hangs under QEMU.
# See https://github.com/kubevirt/project-infra/pull/4654.
RUN set -x; \
	source /etc/profile.d/gimme.sh && \
	case "$(uname -m)" in \
		aarch64|s390x) export GOMAXPROCS=3 ;; \
		*) ;; \
	esac && \
	eval $(go env) && \
	go install -v mvdan.cc/sh/cmd/shfmt@latest && \
	go install -v github.com/mattn/goveralls@latest && \
	go install -v github.com/rmohr/go-swagger-utils/swagger-doc@latest && \
	go install -v sigs.k8s.io/controller-tools/cmd/controller-gen@v0.17.2 && \
	rm -rf "${GOPATH}/pkg"

ENV BAZEL_VERSION=6.5.0

COPY output-bazel-arch.sh /output-bazel-arch.sh

# Consider using multi-stage builds here instead
RUN if test "${ARCH}" != "s390x" && test "${ARCH}" != "ppc64le"; then \
		curl -L -o /usr/bin/bazel https://github.com/bazelbuild/bazel/releases/download/${BAZEL_VERSION}/bazel-${BAZEL_VERSION}-linux-$(sh /output-bazel-arch.sh) && \
		chmod +x /usr/bin/bazel; \
    fi


# Enable s390x cross-compilation on the amd64 builder.
RUN if test "$(sh /output-bazel-arch.sh)" = x86_64; then \
      dnf install -y --setopt=install_weak_deps=False  --installroot /usr/s390x-linux-gnu/sys-root --forcearch s390x --releasever "${CENTOS_STREAM_VERSION}" \
          glibc-devel \
          glibc-static && \
      if test "${CENTOS_STREAM_VERSION}" = 10; then \
        dnf install -y --setopt=install_weak_deps=False \
          --installroot /usr/powerpc64le-linux-gnu/sys-root --forcearch ppc64le --releasever 10 \
          glibc-devel \
          glibc-static; \
      fi && \
      dnf install -y epel-release && \
      dnf install -y --setopt=install_weak_deps=False \
          gcc-s390x-linux-gnu && \
      if test "${CENTOS_STREAM_VERSION}" = 10; then \
        dnf install -y --setopt=install_weak_deps=False gcc-powerpc64le-linux-gnu; \
      fi && \
      dnf clean -y all; \
    fi

# Until we use a version including the fix for this Bazel issue:

# https://github.com/bazelbuild/bazel/issues/11554
RUN ln -s /usr/bin/python3 /usr/bin/python

ADD entrypoint.sh /entrypoint.sh

ADD entrypoint-bazel.sh /entrypoint-bazel.sh

COPY rsyncd.conf /etc/rsyncd.conf

ENTRYPOINT ["/entrypoint.sh"]
