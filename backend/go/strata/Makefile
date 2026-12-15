GOCMD=go

# The strata backend is a Go program that drives the Strata inference engine
# (https://github.com/Niko1221/Strata, MIT) as a child process. The engine is
# not compiled here. Upstream publishes ready-made engine packages for every
# target it supports, and this Makefile fetches the one that matches the build
# (BUILD_TYPE, CUDA_MAJOR_VERSION and the CPU architecture), checks it against a
# pinned SHA-256 and unpacks it. See docs/content/models/engines/strata.md.
#
# Targets:
#   strata   the Go binary only (what `make -C backend/go/strata` builds)
#   engine   everything the image needs besides the Go binary: the engine
#            package(s), a portable Python and the Strata Python modules.
#            Dockerfile.golang calls this in its own cacheable layer.
#   build    engine + strata + package
#
# ---------------------------------------------------------------------------
# Pins. This is the one place that names a Strata version. Everything below is
# rewritten by .github/bump_strata.sh (the bump_deps.yaml job "bump-strata");
# do not edit the values by hand. The bot matches `^NAME?=` lines.
#
# Upstream versions each platform on its own and does not attach every package
# to every release, so each package carries its own release tag, version and
# SHA-256. Packages of different versions and tags side by side are normal.
#
# STRATA_VERSION   the newest upstream release tag
# STRATA_COMMIT    the commit of that tag; the Python modules the backend
#                  needs (tokenizer, chat template) are fetched at it
#
# Per package of the engine (file strata-engine-...):
#   STRATA_ENGINE_TAG_<pkg>      release the package is downloaded from
#   STRATA_ENGINE_VERSION_<pkg>  the version in the package file name
#   STRATA_ENGINE_SHA256_<pkg>   SHA-256 of the .tar.gz
# The URL is $(STRATA_REPO)/releases/download/<TAG>/<file name>.
# Tencent Hy4-Flash runs on its own engine program, strata-hy4, shipped as
# separate packages (file strata-hy4-...) with the same targets. Its pins are
# STRATA_HY4_TAG_<pkg>, STRATA_HY4_VERSION_<pkg> and STRATA_HY4_SHA256_<pkg>.
# Thinking Machines Inkling 2 Mini likewise runs on its own engine program,
# strata-inkling (file strata-inkling-...), with the pins STRATA_INKLING_TAG_<pkg>,
# STRATA_INKLING_VERSION_<pkg> and STRATA_INKLING_SHA256_<pkg>.
# ---------------------------------------------------------------------------
STRATA_VERSION?=v0.2.32
STRATA_COMMIT?=5b5df5c206da229f3b68069034b8f85d7eff482b

# Qwen engine
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda12?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda12?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda12?=d7281ecc6abe1bc9848e3e70ce24a363dd494f2381f9d880dbc40779cab9c7a6
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda13?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda13?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda13?=c1089cb0d2a724dd8a3dbcb30b6873efdf6e6c6b758c59ce7e3cd8863886434c
STRATA_ENGINE_TAG_linux_aarch64_cuda_cuda13?=v0.2.32
STRATA_ENGINE_VERSION_linux_aarch64_cuda_cuda13?=0.1.81
STRATA_ENGINE_SHA256_linux_aarch64_cuda_cuda13?=9d59478eb11d71652359f01fd7e4dd0799ccb26938dcfa6b0973fcf229095273
STRATA_ENGINE_TAG_linux_x86_64_hip_rx9070?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx9070?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx9070?=222e93defa6098fb824338858e0c550e74e2ba82eedbbc05074c433629bdaebb
STRATA_ENGINE_TAG_linux_x86_64_hip_rx7900?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx7900?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx7900?=74cb38584469ed7bf3a715a6940c344a95e4374f92e8b28d4c1d377c0020376d
STRATA_ENGINE_TAG_linux_x86_64_hip_rx6000?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx6000?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx6000?=b27866486c81dd0deeabd520cd52b3c7b2829c5a8749edc60a271561ba167797
STRATA_ENGINE_TAG_linux_x86_64_hip_halo?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_hip_halo?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_hip_halo?=d1a0fd264febb8038d82de2ac1f3c5c01f05954a806fe04fd127ffd07026659f
STRATA_ENGINE_TAG_linux_x86_64_sycl?=v0.2.32
STRATA_ENGINE_VERSION_linux_x86_64_sycl?=0.1.81
STRATA_ENGINE_SHA256_linux_x86_64_sycl?=bcd088e2119584efa5df7ec1fe0b9c058e3617b12dd0cdd0d33c9fd6b457c77a
STRATA_ENGINE_TAG_macos_arm64_metal?=v0.2.32
STRATA_ENGINE_VERSION_macos_arm64_metal?=0.1.81
STRATA_ENGINE_SHA256_macos_arm64_metal?=af0b831c071893e87c071cd5eb117a689c482ce19be467ec199aca3750bac210

# Hy4-Flash engine (strata-hy4, a separate program; same packages per target)
STRATA_HY4_TAG_linux_x86_64_cuda_cuda12?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda12?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda12?=d5a5d1e8733a07860c7d99941f9a72a2e726e333e729e935c86bf38f36bbc4f8
STRATA_HY4_TAG_linux_x86_64_cuda_cuda13?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda13?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda13?=5bde6be5f79a61ec17973be9536d31b2ea9fd59ea759ee9faa941b9b1479baaa
STRATA_HY4_TAG_linux_aarch64_cuda_cuda13?=v0.2.32
STRATA_HY4_VERSION_linux_aarch64_cuda_cuda13?=0.1.81
STRATA_HY4_SHA256_linux_aarch64_cuda_cuda13?=959544003d1b38a19526d4bf23ccca74729732f13a852aae331562cc5c9805cd
STRATA_HY4_TAG_linux_x86_64_hip_rx9070?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_hip_rx9070?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_hip_rx9070?=c15e988585fe823e3e6e686099b85a8a1f22be860a65b20c43226d9f4afd49d0
STRATA_HY4_TAG_linux_x86_64_hip_rx7900?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_hip_rx7900?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_hip_rx7900?=60502ea4b33296252a388eef6d674693b2a6898535a92ff737a7912384a0b273
STRATA_HY4_TAG_linux_x86_64_hip_rx6000?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_hip_rx6000?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_hip_rx6000?=a92edbbf7e84a96b01c4eee3fd46d4c39bbe87d2dd949e10ec0f563e4df6fcd1
STRATA_HY4_TAG_linux_x86_64_hip_halo?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_hip_halo?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_hip_halo?=0b6f8439bca25b2e30a2e1a79c429cf2dd5c5d1e5d0df12ecd3dcc0b9770fa4a
STRATA_HY4_TAG_linux_x86_64_sycl?=v0.2.32
STRATA_HY4_VERSION_linux_x86_64_sycl?=0.1.81
STRATA_HY4_SHA256_linux_x86_64_sycl?=64d8fddfa1b460027f512db4f9fd25f8bce51401374617d1cae256d662c66af4
STRATA_HY4_TAG_macos_arm64_metal?=v0.2.32
STRATA_HY4_VERSION_macos_arm64_metal?=0.1.81
STRATA_HY4_SHA256_macos_arm64_metal?=e99ee3750c0d831559778c75275ac2f0264801a85631616a4e21389de72570ad

# Inkling 2 Mini engine (strata-inkling, a separate program; same packages per target)
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda12?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda12?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda12?=248e3f64c577d571665efe6fcdaa5dec84b10c2ec493e56a285c134d8d5b6c3b
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda13?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda13?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda13?=ebbef639d1279f30ad89eca32f358cff895e923092fd0afdb03435bba5f6283a
STRATA_INKLING_TAG_linux_aarch64_cuda_cuda13?=v0.2.32
STRATA_INKLING_VERSION_linux_aarch64_cuda_cuda13?=0.1.81
STRATA_INKLING_SHA256_linux_aarch64_cuda_cuda13?=07532f96350122fbf2f0b05173e8daabc8eceffbf0eacc72d26e1b5bf292a177
STRATA_INKLING_TAG_linux_x86_64_hip_rx9070?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_hip_rx9070?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_hip_rx9070?=7f87863c0b51eca823f08aec6ad3ee053333c8aef72cdc84d73b9b462a652d16
STRATA_INKLING_TAG_linux_x86_64_hip_rx7900?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_hip_rx7900?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_hip_rx7900?=0670efc19d8dbf051bf00b9ccfff7c24b177788973394763a210c892835e210f
STRATA_INKLING_TAG_linux_x86_64_hip_rx6000?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_hip_rx6000?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_hip_rx6000?=987bd76b166b05cdb4a351dbf5339cfa9d8cc6fec018cdf8df1794f9f6c8f3f7
STRATA_INKLING_TAG_linux_x86_64_hip_halo?=v0.2.32
STRATA_INKLING_VERSION_linux_x86_64_hip_halo?=0.1.81
STRATA_INKLING_SHA256_linux_x86_64_hip_halo?=49a0666a06fb7c3a7a524e8d4168048ee6cc22b9fa1bf0d15d710d466734fa3a
STRATA_INKLING_TAG_linux_x86_64_sycl?=v0.2.25
STRATA_INKLING_VERSION_linux_x86_64_sycl?=0.1.73
STRATA_INKLING_SHA256_linux_x86_64_sycl?=405665dbee08296b0e85ee2786eab4e98318dc5cb06a3c8c4635622858014de6
STRATA_INKLING_TAG_macos_arm64_metal?=v0.2.32
STRATA_INKLING_VERSION_macos_arm64_metal?=0.1.81
STRATA_INKLING_SHA256_macos_arm64_metal?=cdb6ce2974504a0ac53a362b01282f86f618c09ede7aa37950085a27eb63ac40

STRATA_REPO?=https://github.com/Niko1221/Strata

# llama.cpp, for its gguf-py folder only (the pack tool dequantizes with it).
# The commit is the one Strata's setup.py pins as LLAMA_CPP_COMMIT.
LLAMA_CPP_REPO?=https://github.com/ggml-org/llama.cpp
LLAMA_CPP_COMMIT?=3cf03257f219afbe7334045ff7c6a06ac68c627d

# Portable CPython for the tokenizer helper (python-build-standalone). The
# backend image is built FROM scratch, so the host's Python cannot be assumed.
# Pinned by release date and SHA-256, one per platform. The Python packages the
# helper imports are pinned with hashes in requirements.txt.
PBS_RELEASE?=20261026
PBS_PYTHON?=3.12.16
PBS_SHA256_linux_x86_64?=ce4f6d0a6cfdb3bed6e44c2f9affd85943c76a42e25ad3a259002f31d6fb8a20
PBS_SHA256_linux_aarch64?=bb4b6392670c5d3f93876996fcaa19858a4a413a0c7720144c18b0d6f1f0db2d
PBS_SHA256_macos_arm64?=353d5f1b4fd2715e7053f12f068435d5bbad16b91e057006b5d01e0925709a7e

# ---------------------------------------------------------------------------
# Which engine package(s) this build ships. The result is a list of upstream
# package keys; an empty list means Strata has no engine for the target, and
# `make engine` stops with a message (at run time, not at parse time, so that
# `make strata`, `make test` and `make -n engine` still work everywhere).
# ---------------------------------------------------------------------------
BUILD_TYPE?=
CUDA_MAJOR_VERSION?=
UNAME_S:=$(shell uname -s)
UNAME_M:=$(shell uname -m)

ifeq ($(UNAME_S),Darwin)
  ifeq ($(UNAME_M),arm64)
    PBS_PLATFORM:=macos_arm64
    STRATA_PACKAGES:=macos_arm64_metal
  endif
else ifeq ($(UNAME_S),Linux)
  ifeq ($(UNAME_M),x86_64)
    PBS_PLATFORM:=linux_x86_64
  else ifneq ($(filter aarch64 arm64,$(UNAME_M)),)
    PBS_PLATFORM:=linux_aarch64
  endif
  ifeq ($(BUILD_TYPE),cublas)
    ifeq ($(UNAME_M),x86_64)
      ifeq ($(CUDA_MAJOR_VERSION),12)
        STRATA_PACKAGES:=linux_x86_64_cuda_cuda12
      else ifeq ($(CUDA_MAJOR_VERSION),13)
        STRATA_PACKAGES:=linux_x86_64_cuda_cuda13
      endif
    else ifneq ($(filter aarch64 arm64,$(UNAME_M)),)
      # Upstream's arm64 package is built for the DGX Spark (sm_121, CUDA 13).
      ifeq ($(CUDA_MAJOR_VERSION),13)
        STRATA_PACKAGES:=linux_aarch64_cuda_cuda13
      endif
    endif
  else ifeq ($(BUILD_TYPE),hipblas)
    ifeq ($(UNAME_M),x86_64)
      # One package per GPU family; strata-engine picks the one that matches the
      # card at run time (RDNA4, RDNA3, RDNA2, Strix Halo).
      STRATA_PACKAGES:=linux_x86_64_hip_rx9070 linux_x86_64_hip_rx7900 linux_x86_64_hip_rx6000 linux_x86_64_hip_halo
    endif
  else ifneq ($(filter sycl_f16 sycl_f32 intel,$(BUILD_TYPE)),)
    ifeq ($(UNAME_M),x86_64)
      STRATA_PACKAGES:=linux_x86_64_sycl
    endif
  endif
endif

# Package key -> directory name inside the image (engines/<name>).
engine_dir=$(patsubst linux_x86_64_cuda_%,%,$(patsubst linux_aarch64_cuda_%,%,$(patsubst linux_x86_64_hip_%,hip-%,$(patsubst linux_x86_64_sycl,sycl,$(patsubst macos_arm64_metal,metal,$(1))))))
# Package key -> upstream file name: linux_x86_64_hip_halo -> linux-x86_64-hip-halo
asset_name=strata-engine-$(STRATA_ENGINE_VERSION_$(1))-$(subst x86-64,x86_64,$(subst _,-,$(1))).tar.gz
asset_name_hy4=strata-hy4-$(STRATA_HY4_VERSION_$(1))-$(subst x86-64,x86_64,$(subst _,-,$(1))).tar.gz
asset_name_inkling=strata-inkling-$(STRATA_INKLING_VERSION_$(1))-$(subst x86-64,x86_64,$(subst _,-,$(1))).tar.gz

PBS_TRIPLE_linux_x86_64=x86_64-unknown-linux-gnu
PBS_TRIPLE_linux_aarch64=aarch64-unknown-linux-gnu
PBS_TRIPLE_macos_arm64=aarch64-apple-darwin
PBS_FILE=cpython-$(PBS_PYTHON)+$(PBS_RELEASE)-$(PBS_TRIPLE_$(PBS_PLATFORM))-install_only_stripped.tar.gz

SRC_DIR=sources/strata
LLAMA_DIR=sources/llama.cpp
STAMP=.stamp

.PHONY: strata package-stub engine engine-packages engine-packages-hy4 engine-packages-inkling engine-python engine-source build package test clean purge print-packages print-asset check-pins check-serve-modules

strata:
	CGO_ENABLED=0 $(GOCMD) build -ldflags "$(LD_FLAGS)" -tags "$(GO_TAGS)" -o strata ./

print-packages:
	@echo "$(STRATA_PACKAGES)"

print-asset:
	@echo "$(call asset_name,$(PKG))"

print-asset-hy4:
	@echo "$(call asset_name_hy4,$(PKG))"

print-asset-inkling:
	@echo "$(call asset_name_inkling,$(PKG))"

# Fails with one clear line when a pin is malformed (used by
# scripts/build/strata-pins_test.sh and handy before a bump PR).
# No recipe below uses $(MAKE): Dockerfile.golang probes `make -n engine`, and
# make still runs recipe lines that mention $(MAKE) under -n.
check-pins:
	@fail=0; \
	$(foreach v,$(filter STRATA_ENGINE_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_HY4_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_INKLING_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_ENGINE_SHA256_% STRATA_HY4_SHA256_% STRATA_INKLING_SHA256_% PBS_SHA256_%,$(.VARIABLES)),echo '$($(v))' | grep -Eq '^[0-9a-f]{64}$$' || { echo 'bad pin $(v)' >&2; fail=1; }; ) \
	echo "$(STRATA_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad STRATA_COMMIT" >&2; fail=1; }; \
	echo "$(LLAMA_CPP_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad LLAMA_CPP_COMMIT" >&2; fail=1; }; \
	exit $$fail

engine: engine-packages engine-packages-hy4 engine-packages-inkling engine-python engine-source

# The upstream engine package(s) for this target, verified and unpacked into
# engines/<name>/. Each archive is deleted after unpacking to keep the layer small.
engine-packages:
	@if [ -z "$(STRATA_PACKAGES)" ]; then \
	  echo "strata: Strata has no engine package for BUILD_TYPE='$(BUILD_TYPE)' CUDA_MAJOR_VERSION='$(CUDA_MAJOR_VERSION)' on $(UNAME_S)/$(UNAME_M)." >&2; \
	  echo "strata: supported targets are NVIDIA CUDA 12 and 13 (x86_64), NVIDIA CUDA 13 on arm64 (DGX Spark), AMD ROCm (x86_64), Intel SYCL (x86_64) and Apple Silicon (Metal)." >&2; \
	  exit 1; \
	fi
	@set -e; \
	$(foreach pkg,$(STRATA_PACKAGES),sh ./fetch-engine.sh '$(call engine_dir,$(pkg))' '$(call asset_name,$(pkg))' '$(STRATA_ENGINE_SHA256_$(pkg))' '$(STRATA_REPO)/releases/download/$(STRATA_ENGINE_TAG_$(pkg))' '$(STRATA_ENGINE_VERSION_$(pkg))'; )

# The Hy4-Flash engine package(s) for the same target, into engines-hy4/<name>/.
# Same package set as above, so the check there already refused an unsupported target.
engine-packages-hy4:
	@if [ -z "$(STRATA_PACKAGES)" ]; then exit 1; fi
	@set -e; \
	$(foreach pkg,$(STRATA_PACKAGES),sh ./fetch-engine.sh '$(call engine_dir,$(pkg))' '$(call asset_name_hy4,$(pkg))' '$(STRATA_HY4_SHA256_$(pkg))' '$(STRATA_REPO)/releases/download/$(STRATA_HY4_TAG_$(pkg))' '$(STRATA_HY4_VERSION_$(pkg))' engines-hy4 strata-hy4; )

# The Inkling 2 Mini engine package(s) for the same target, into engines-inkling/<name>/.
engine-packages-inkling:
	@if [ -z "$(STRATA_PACKAGES)" ]; then exit 1; fi
	@set -e; \
	$(foreach pkg,$(STRATA_PACKAGES),sh ./fetch-engine.sh '$(call engine_dir,$(pkg))' '$(call asset_name_inkling,$(pkg))' '$(STRATA_INKLING_SHA256_$(pkg))' '$(STRATA_REPO)/releases/download/$(STRATA_INKLING_TAG_$(pkg))' '$(STRATA_INKLING_VERSION_$(pkg))' engines-inkling strata-inkling; )

# Portable CPython plus the pinned, hash-checked packages the helper imports.
engine-python:
	@if [ -z "$(PBS_PLATFORM)" ]; then echo "strata: no portable Python for $(UNAME_S)/$(UNAME_M)" >&2; exit 1; fi
	@set -e; \
	if [ -f python/$(STAMP)-$(PBS_RELEASE)-$(PBS_PYTHON) ]; then echo "==> python is up to date"; exit 0; fi; \
	rm -rf python; mkdir -p downloads; \
	echo "==> fetching $(PBS_FILE)"; \
	sh ./fetch-asset.sh "https://github.com/astral-sh/python-build-standalone/releases/download/$(PBS_RELEASE)/$(subst +,%2B,$(PBS_FILE))" "$(PBS_SHA256_$(PBS_PLATFORM))" "downloads/$(PBS_FILE)"; \
	tar -xzf "downloads/$(PBS_FILE)" -C .; \
	rm -f "downloads/$(PBS_FILE)"; \
	./python/bin/python3 -m pip install --no-cache-dir --disable-pip-version-check --require-hashes --only-binary=:all: --no-deps -r requirements.txt; \
	./python/bin/python3 -I -c "import regex, jinja2, numpy, yaml, tqdm; print('==> python ok: regex', regex.__version__, 'jinja2', jinja2.__version__, 'numpy', numpy.__version__)"; \
	touch python/$(STAMP)-$(PBS_RELEASE)-$(PBS_PYTHON)

# Fails when a shipped Python file imports a Strata module that is not shipped.
# Without it the miss shows up only when a model is loaded ("cannot import name
# ... from 'serve'"). A serve module is one named by `from serve import`; a
# tools module is any imported name that has a file in the tools/ folder of the
# pinned Strata tree.
define check_modules
set -e; \
p=; if [ -d $(SRC_DIR)/terminal/tools ]; then p=terminal/; fi; \
known=$$(git -C $(SRC_DIR) ls-tree --name-only HEAD $${p}tools/ | sed -n 's|.*/\([A-Za-z0-9_]*\)\.py$$|\1|p'); \
if [ -z "$$known" ]; then echo "strata: cannot list the tools modules in $(SRC_DIR)" >&2; exit 1; fi; \
missing=; \
for m in $$(grep -ho 'from serve import [a-z0-9_]*' strata-src/serve/*.py | awk '{print $$4}' | sort -u); do \
  [ -f strata-src/serve/$$m.py ] || missing="$$missing serve/$$m.py"; \
done; \
for m in $$(sed -n -E 's/^[[:space:]]*(from|import)[[:space:]]+([A-Za-z0-9_]+).*/\2/p' strata-src/tools/*.py strata-src/serve/*.py | sort -u); do \
  if echo "$$known" | grep -qx "$$m" && [ ! -f strata-src/tools/$$m.py ]; then missing="$$missing tools/$$m.py"; fi; \
done; \
if [ -n "$$missing" ]; then echo "strata: modules imported but not shipped:$$missing" >&2; exit 1; fi; \
echo "==> every Strata module that is imported is shipped"
endef

# The Strata files the backend uses, fetched at the pinned commit (the commit
# hash is the integrity check): the three the tokenizer helper imports
# (tools/strata_tokenizer.py, serve/frontend.py and the serve package marker),
# the pack tools that build a model's pack from its GGUF files on the first
# load (tools/iq_pack.py with gguf_reader.py, _paths.py and exit_with_parent.py,
# which iq_pack.py imports since v0.2.23, and the strata_gguf,
# strata_gguf_core, strata_quants and strata_quant_tables modules it uses as
# its GGUF library),
# and the licence.
# From Strata v0.2.16 the Python sources are in the terminal/ folder of the
# repository (terminal/tools, terminal/serve); before, they were at the top.
# Both places are fetched and the files are copied from the one that exists,
# to the same tools/ and serve/ folders of strata-src.
# Strata v0.2.15 no longer carries any DeepSeek code (serve/dsml.py, the V4.1
# chat template and tools/dsv41/pack_gguf.py are gone), so none is fetched.
# Hy4-Flash adds tools/hy4_tokenizer.py (the tokenizer directory from a model
# file), serve/hy4_dialect.py (its tagged reasoning and tool-call tokens) and
# serve/toolformat.py (which parser a chat template needs); serve/frontend.py
# imports the last two when it runs a Hy4 template.
# Inkling 2 Mini adds tools/inkling_tokenizer.py and serve/inkling_dialect.py
# (its channel tokens, the prompt opener and the forced tool-call text).
# serve/frontend.py imports serve/qwen4_dialect.py when it inspects a Qwen4
# chat template and serve/ling32_dialect.py when it inspects a Ling 3.2 one,
# so both files ship too (Strata v0.2.27).
# Since v0.2.15 iq_pack.py uses strata_gguf by default. llama.cpp's gguf-py,
# fetched at the commit Strata pins into third_party/llama.cpp/gguf-py under
# the Strata tree, stays available as the STRATA_GGUF_PY alternative.
engine-source:
	@set -e; \
	if [ -f strata-src/$(STAMP)-$(STRATA_COMMIT) ]; then echo "==> strata-src is up to date"; exit 0; fi; \
	rm -rf $(SRC_DIR) strata-src; mkdir -p $(SRC_DIR) strata-src; \
	cd $(SRC_DIR) && git init -q && git remote add origin $(STRATA_REPO) && \
	git sparse-checkout init --no-cone && \
	git sparse-checkout set /LICENSE /tools/strata_tokenizer.py /tools/iq_pack.py /tools/exit_with_parent.py /tools/gguf_reader.py /tools/_paths.py /tools/strata_gguf.py /tools/strata_gguf_core.py /tools/strata_quants.py /tools/strata_quant_tables.py /serve/__init__.py /serve/frontend.py /serve/hy4_dialect.py /serve/toolformat.py /serve/qwen4_dialect.py /serve/ling32_dialect.py /tools/hy4_tokenizer.py /serve/inkling_dialect.py /tools/inkling_tokenizer.py /terminal/tools/strata_tokenizer.py /terminal/tools/iq_pack.py /terminal/tools/exit_with_parent.py /terminal/tools/gguf_reader.py /terminal/tools/_paths.py /terminal/tools/strata_gguf.py /terminal/tools/strata_gguf_core.py /terminal/tools/strata_quants.py /terminal/tools/strata_quant_tables.py /terminal/serve/__init__.py /terminal/serve/frontend.py /terminal/serve/hy4_dialect.py /terminal/serve/toolformat.py /terminal/serve/qwen4_dialect.py /terminal/serve/ling32_dialect.py /terminal/tools/hy4_tokenizer.py /terminal/serve/inkling_dialect.py /terminal/tools/inkling_tokenizer.py && \
	git fetch -q --depth 1 --filter=blob:none origin $(STRATA_COMMIT) && \
	git checkout -q FETCH_HEAD; \
	cd "$(CURDIR)"; \
	rm -rf $(LLAMA_DIR); mkdir -p $(LLAMA_DIR); \
	cd $(LLAMA_DIR) && git init -q && git remote add origin $(LLAMA_CPP_REPO) && \
	git sparse-checkout init --no-cone && \
	git sparse-checkout set /gguf-py/gguf /LICENSE && \
	git fetch -q --depth 1 --filter=blob:none origin $(LLAMA_CPP_COMMIT) && \
	git checkout -q FETCH_HEAD; \
	cd "$(CURDIR)"; \
	mkdir -p strata-src/tools strata-src/serve strata-src/third_party/llama.cpp; \
	cp $(SRC_DIR)/LICENSE strata-src/LICENSE; \
	PYSRC=$(SRC_DIR); [ -d $(SRC_DIR)/terminal/tools ] && PYSRC=$(SRC_DIR)/terminal; \
	cp $$PYSRC/tools/hy4_tokenizer.py $$PYSRC/tools/inkling_tokenizer.py $$PYSRC/tools/strata_tokenizer.py $$PYSRC/tools/iq_pack.py $$PYSRC/tools/exit_with_parent.py $$PYSRC/tools/gguf_reader.py $$PYSRC/tools/_paths.py $$PYSRC/tools/strata_gguf.py $$PYSRC/tools/strata_gguf_core.py $$PYSRC/tools/strata_quants.py $$PYSRC/tools/strata_quant_tables.py strata-src/tools/; \
	cp -r $(LLAMA_DIR)/gguf-py strata-src/third_party/llama.cpp/gguf-py; \
	cp $(LLAMA_DIR)/LICENSE strata-src/third_party/llama.cpp/LICENSE; \
	cp $$PYSRC/serve/__init__.py $$PYSRC/serve/frontend.py $$PYSRC/serve/hy4_dialect.py $$PYSRC/serve/inkling_dialect.py $$PYSRC/serve/qwen4_dialect.py $$PYSRC/serve/ling32_dialect.py $$PYSRC/serve/toolformat.py strata-src/serve/; \
	touch strata-src/$(STAMP)-$(STRATA_COMMIT)
	@$(check_modules)

package:
	bash package.sh

# The backend with a stub engine and a synthetic tokenizer pack, for the
# tests/e2e-backends suite. Needs no engine package and no GPU, but the
# Python on PATH needs regex and jinja2.
package-stub: strata engine-source
	bash e2e/package-stub.sh

build: engine strata package

# The same check engine-source ends with, on an already fetched tree.
check-serve-modules:
	@$(check_modules)

test:
	CGO_ENABLED=0 $(GOCMD) test ./...

clean:
	rm -rf strata package package-stub

# Also drops everything fetched: engines, Python, sources and downloads.
purge: clean
	rm -rf engines engines-hy4 engines-inkling python strata-src sources downloads
