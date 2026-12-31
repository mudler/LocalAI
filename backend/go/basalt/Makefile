GOCMD=go

# The basalt backend is a Go program that drives the Basalt inference engine
# (https://github.com/jesdga95/basalt, MIT) as a child process. The engine is
# not compiled here: upstream publishes a release archive for Linux x86_64 and
# Linux arm64 (CUDA 13, NVIDIA Blackwell cards), and this Makefile fetches the
# one that matches the build, checks it against a pinned SHA-256 and unpacks
# it. The archive carries the engine binaries and Basalt's Python modules,
# which the backend's helper runs. See docs/content/models/engines/basalt.md.
#
# Targets:
#   basalt         the Go binary only (what `make -C backend/go/basalt` builds)
#   engine         the engine archive and a portable Python (Dockerfile.golang
#                  calls this in its own cacheable layer)
#   build          engine + basalt + package
#   package-stub   the backend with a stub engine, for tests/e2e-backends
#
# ---------------------------------------------------------------------------
# Pins. This is the one place that names a Basalt version. The values are
# rewritten by .github/bump_basalt.sh (the bump_deps.yaml job "bump-basalt");
# do not edit them by hand. The bot matches `^NAME?=` lines.
#
# BASALT_VERSION   the upstream release tag
# BASALT_COMMIT    the commit of that tag
# BASALT_SHA256_<platform>  SHA-256 of basalt-<version>-<platform>.tar.gz, as
#                  the release's release.json lists it
# ---------------------------------------------------------------------------
BASALT_VERSION?=v0.12.0
BASALT_COMMIT?=09a63c28966a905ba28752d74fd99a7ce970c961
BASALT_SHA256_linux_x64?=c8366c300cf896b3bf5221b9a15a52dae27735c1429af51ae7b4712e5f948244
BASALT_SHA256_linux_arm64?=90a45fb1c242c5e9cdc1ffe568cdab10bcc05a08d92501acb020b53fe53410e4

BASALT_REPO?=https://github.com/jesdga95/basalt

# Portable CPython for the helper (python-build-standalone). The backend image
# is built FROM scratch, so the host's Python cannot be assumed. Pinned by
# release date and SHA-256, one per platform. The Python packages the helper
# imports are pinned with hashes in requirements.txt.
PBS_RELEASE?=20261026
PBS_PYTHON?=3.12.16
PBS_SHA256_linux_x86_64?=ce4f6d0a6cfdb3bed6e44c2f9affd85943c76a42e25ad3a259002f31d6fb8a20
PBS_SHA256_linux_aarch64?=bb4b6392670c5d3f93876996fcaa19858a4a413a0c7720144c18b0d6f1f0db2d

# ---------------------------------------------------------------------------
# Which archive this build ships. Basalt is CUDA 13 only: the x86_64 archive is
# built for sm_120 (RTX 50 series, RTX PRO Blackwell), the arm64 one for sm_121
# (DGX Spark). An empty value means there is no archive for the target, and
# `make engine` stops with a message (at run time, so `make basalt`, `make
# test` and `make -n engine` still work everywhere).
# ---------------------------------------------------------------------------
BUILD_TYPE?=
CUDA_MAJOR_VERSION?=
UNAME_S:=$(shell uname -s)
UNAME_M:=$(shell uname -m)

ifeq ($(UNAME_S),Linux)
  ifeq ($(UNAME_M),x86_64)
    PBS_PLATFORM:=linux_x86_64
    ifeq ($(BUILD_TYPE)$(CUDA_MAJOR_VERSION),cublas13)
      BASALT_PLATFORM:=linux_x64
    endif
  else ifneq ($(filter aarch64 arm64,$(UNAME_M)),)
    PBS_PLATFORM:=linux_aarch64
    ifeq ($(BUILD_TYPE)$(CUDA_MAJOR_VERSION),cublas13)
      BASALT_PLATFORM:=linux_arm64
    endif
  endif
endif

BASALT_FILE=basalt-$(BASALT_VERSION)-$(subst _,-,$(BASALT_PLATFORM)).tar.gz
PBS_TRIPLE_linux_x86_64=x86_64-unknown-linux-gnu
PBS_TRIPLE_linux_aarch64=aarch64-unknown-linux-gnu
PBS_FILE=cpython-$(PBS_PYTHON)+$(PBS_RELEASE)-$(PBS_TRIPLE_$(PBS_PLATFORM))-install_only_stripped.tar.gz
STAMP=.stamp

.PHONY: basalt engine engine-archive engine-python build package package-stub test clean purge check-pins print-asset

basalt:
	CGO_ENABLED=0 $(GOCMD) build -ldflags "$(LD_FLAGS)" -tags "$(GO_TAGS)" -o basalt ./

print-asset:
	@echo "$(BASALT_FILE)"

# Fails with one clear line when a pin is malformed (handy before a bump PR).
check-pins:
	@fail=0; \
	echo '$(BASALT_VERSION)' | grep -Eq '^v[0-9][0-9.]*$$' || { echo "bad BASALT_VERSION" >&2; fail=1; }; \
	echo '$(BASALT_COMMIT)' | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad BASALT_COMMIT" >&2; fail=1; }; \
	$(foreach v,$(filter BASALT_SHA256_% PBS_SHA256_%,$(.VARIABLES)),echo '$($(v))' | grep -Eq '^[0-9a-f]{64}$$' || { echo 'bad pin $(v)' >&2; fail=1; }; ) \
	exit $$fail

engine: engine-archive engine-python

# The release archive for this target, verified and unpacked into engine/
# (bin/basalt, the Python modules in serve/ and tools/, the licences).
engine-archive:
	@if [ -z "$(BASALT_PLATFORM)" ]; then \
	  echo "basalt: Basalt has no release for BUILD_TYPE='$(BUILD_TYPE)' CUDA_MAJOR_VERSION='$(CUDA_MAJOR_VERSION)' on $(UNAME_S)/$(UNAME_M)." >&2; \
	  echo "basalt: it ships for NVIDIA CUDA 13 on Linux x86_64 (sm_120) and Linux arm64 (sm_121)." >&2; \
	  exit 1; \
	fi
	@set -e; \
	if [ -f engine/$(STAMP)-$(BASALT_VERSION) ]; then echo "==> engine is up to date"; exit 0; fi; \
	rm -rf engine; mkdir -p engine downloads; \
	echo "==> fetching $(BASALT_FILE)"; \
	sh ./fetch-asset.sh "$(BASALT_REPO)/releases/download/$(BASALT_VERSION)/$(BASALT_FILE)" "$(BASALT_SHA256_$(BASALT_PLATFORM))" "downloads/$(BASALT_FILE)"; \
	tar -xzf "downloads/$(BASALT_FILE)" -C engine --strip-components=1; \
	rm -f "downloads/$(BASALT_FILE)"; \
	test -x engine/bin/basalt && test -f engine/serve/service.py; \
	touch engine/$(STAMP)-$(BASALT_VERSION)

# Portable CPython plus the pinned, hash-checked packages the helper imports.
engine-python:
	@if [ -z "$(PBS_PLATFORM)" ]; then echo "basalt: no portable Python for $(UNAME_S)/$(UNAME_M)" >&2; exit 1; fi
	@set -e; \
	if [ -f python/$(STAMP)-$(PBS_RELEASE)-$(PBS_PYTHON) ]; then echo "==> python is up to date"; exit 0; fi; \
	rm -rf python; mkdir -p downloads; \
	echo "==> fetching $(PBS_FILE)"; \
	sh ./fetch-asset.sh "https://github.com/astral-sh/python-build-standalone/releases/download/$(PBS_RELEASE)/$(subst +,%2B,$(PBS_FILE))" "$(PBS_SHA256_$(PBS_PLATFORM))" "downloads/$(PBS_FILE)"; \
	tar -xzf "downloads/$(PBS_FILE)" -C .; \
	rm -f "downloads/$(PBS_FILE)"; \
	./python/bin/python3 -m pip install --no-cache-dir --disable-pip-version-check --require-hashes --only-binary=:all: --no-deps -r requirements.txt; \
	./python/bin/python3 -I -c "import regex, jinja2, numpy, yaml, tqdm, PIL, pypdf, psutil; print('==> python ok')"; \
	touch python/$(STAMP)-$(PBS_RELEASE)-$(PBS_PYTHON)

package:
	bash package.sh

# The backend with a stub engine and a synthetic model file, for the
# tests/e2e-backends suite. Needs no GPU, but it needs Basalt's Python modules
# (BASALT_ROOT, default sources/basalt fetched at BASALT_COMMIT) and a Python
# with requirements.txt installed (BASALT_PYTHON, default python3).
BASALT_ROOT?=$(CURDIR)/sources/basalt
BASALT_PYTHON?=python3

engine-source:
	@set -e; \
	if [ -f sources/basalt/$(STAMP)-$(BASALT_COMMIT) ]; then echo "==> sources/basalt is up to date"; exit 0; fi; \
	rm -rf sources/basalt; mkdir -p sources/basalt; \
	cd sources/basalt && git init -q && git remote add origin $(BASALT_REPO) && \
	git sparse-checkout init --no-cone && git sparse-checkout set /LICENSE /data /serve /tools && \
	git fetch -q --depth 1 --filter=blob:none origin $(BASALT_COMMIT) && git checkout -q FETCH_HEAD; \
	cd "$(CURDIR)"; touch sources/basalt/$(STAMP)-$(BASALT_COMMIT)

package-stub: basalt
	@if [ "$(BASALT_ROOT)" = "$(CURDIR)/sources/basalt" ]; then $(MAKE) engine-source; fi
	BASALT_ROOT="$(BASALT_ROOT)" BASALT_PYTHON="$(BASALT_PYTHON)" bash e2e/package-stub.sh

build: engine basalt package

test:
	CGO_ENABLED=0 $(GOCMD) test ./...

clean:
	rm -rf basalt package package-stub

# Also drops everything fetched: the engine, Python, sources and downloads.
purge: clean
	rm -rf engine python sources downloads
