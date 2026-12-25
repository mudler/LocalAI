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
# Meta Muse-Glimmer 1.5 30B likewise runs on its own engine program, strata-glimmer
# (file strata-glimmer-...), with the pins STRATA_GLIMMER_TAG_<pkg>,
# STRATA_GLIMMER_VERSION_<pkg> and STRATA_GLIMMER_SHA256_<pkg>. Upstream publishes
# no Linux Intel (SYCL) package for it, so that target has no Glimmer pins and
# its engines-glimmer/ folder stays empty.
# ---------------------------------------------------------------------------
STRATA_VERSION?=v0.2.41
STRATA_COMMIT?=b931c30634583e5db46bb8ef95433b13d588c249

# Qwen engine
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda12?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda12?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda12?=de70c188affac0ca9fe46ef0e4d894af19fc945ed0ecbf43f3c61703d04f324e
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda13?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda13?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda13?=2f2a9242e6253c483e08f4e93eb78cb2af4a7caa1ade82642ac75a9b829bc9a8
STRATA_ENGINE_TAG_linux_aarch64_cuda_cuda13?=v0.2.41
STRATA_ENGINE_VERSION_linux_aarch64_cuda_cuda13?=0.1.93
STRATA_ENGINE_SHA256_linux_aarch64_cuda_cuda13?=f6f62d30d222e7f84304a586f2884c3f9e405c81bda20d18ec7c0ef7e40e47d5
STRATA_ENGINE_TAG_linux_x86_64_hip_rx9070?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx9070?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx9070?=cc8308f79873d4691cf79105cadcb25be79dd3205e9a69113d20be5f6e2403ed
STRATA_ENGINE_TAG_linux_x86_64_hip_rx7900?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx7900?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx7900?=079ed5dd9e8c870bf01dbbeef10c24ffc158c469e66a2d70aef40b36471881f7
STRATA_ENGINE_TAG_linux_x86_64_hip_rx6000?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx6000?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx6000?=91ff7d498d7d4dd1ba8df3e6853e9b0843202f77888124c63c9d9847f202b1bd
STRATA_ENGINE_TAG_linux_x86_64_hip_halo?=v0.2.41
STRATA_ENGINE_VERSION_linux_x86_64_hip_halo?=0.1.93
STRATA_ENGINE_SHA256_linux_x86_64_hip_halo?=1e7ac7a2e6a224e10564e696dfb001ec606ddf873d99b55139b30d1f9d9b590c
STRATA_ENGINE_TAG_linux_x86_64_sycl?=v0.2.34
STRATA_ENGINE_VERSION_linux_x86_64_sycl?=0.1.84
STRATA_ENGINE_SHA256_linux_x86_64_sycl?=ccb217c53d7a9ce7961321833891ef2531dd9176c682b179477434f487f506d2
STRATA_ENGINE_TAG_macos_arm64_metal?=v0.2.41
STRATA_ENGINE_VERSION_macos_arm64_metal?=0.1.93
STRATA_ENGINE_SHA256_macos_arm64_metal?=95c4b82c0add59993dc0e4fd0dabd16c9959c13871e1fc3a7e0bacf778faf329

# Hy4-Flash engine (strata-hy4, a separate program; same packages per target)
STRATA_HY4_TAG_linux_x86_64_cuda_cuda12?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda12?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda12?=df6327740f6d765248be1e9d3866a95b494939e274bea6186e0f4c646f707ccd
STRATA_HY4_TAG_linux_x86_64_cuda_cuda13?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda13?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda13?=70564e0ed272ac68e3ca3a84fc15c0e9c47e85fed957982f47851547893b647e
STRATA_HY4_TAG_linux_aarch64_cuda_cuda13?=v0.2.33
STRATA_HY4_VERSION_linux_aarch64_cuda_cuda13?=0.1.83
STRATA_HY4_SHA256_linux_aarch64_cuda_cuda13?=0066022eb6d64f961cee4fa0ee13417cefea22aa436cb39d50dfb5c3d3df6f73
STRATA_HY4_TAG_linux_x86_64_hip_rx9070?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_hip_rx9070?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_hip_rx9070?=13a7dd006e12eea5efd8c73c142e069b65abc228dda2264b46a121f3dc605258
STRATA_HY4_TAG_linux_x86_64_hip_rx7900?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_hip_rx7900?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_hip_rx7900?=f0375de3109d3f12a21c0d5c80f5c2e6a852d3407c690e34e09b10f6f14cba57
STRATA_HY4_TAG_linux_x86_64_hip_rx6000?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_hip_rx6000?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_hip_rx6000?=7a16267d114c4d02515cab5813355493ae16eae1a92b822e00a95353e55d88a4
STRATA_HY4_TAG_linux_x86_64_hip_halo?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_hip_halo?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_hip_halo?=db484cc7481514e733fa364c43b6b14433a0de1f8308133198397504e0ab98f9
STRATA_HY4_TAG_linux_x86_64_sycl?=v0.2.33
STRATA_HY4_VERSION_linux_x86_64_sycl?=0.1.83
STRATA_HY4_SHA256_linux_x86_64_sycl?=03b3a8a1dacf7eddf975d7438a394926d71d7e1864d2838311fcc0d02f37c322
STRATA_HY4_TAG_macos_arm64_metal?=v0.2.33
STRATA_HY4_VERSION_macos_arm64_metal?=0.1.83
STRATA_HY4_SHA256_macos_arm64_metal?=b9ce7726f2e0f12d28d23c6300438ee04a8a5feb52fed4aa4ea6b0533b7e4ea2

# Inkling 2 Mini engine (strata-inkling, a separate program; same packages per target)
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda12?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda12?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda12?=a8977153de50c06a6c2e13d72595435db4f7c87c335aadc27e082af5882b1467
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda13?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda13?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda13?=d2122af7192c21bc59660f2582f84bfb0232dca13b22f5d19103661e88e54e3a
STRATA_INKLING_TAG_linux_aarch64_cuda_cuda13?=v0.2.33
STRATA_INKLING_VERSION_linux_aarch64_cuda_cuda13?=0.1.83
STRATA_INKLING_SHA256_linux_aarch64_cuda_cuda13?=15663ab5e4ae177926e5e2ca18cf3fcd167a92096caa7bcd6a9c78e73669f3b9
STRATA_INKLING_TAG_linux_x86_64_hip_rx9070?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_hip_rx9070?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_hip_rx9070?=b16467023ad1826c2665368de1076d0331cde2a471f212b5a5eeededdfdd37a6
STRATA_INKLING_TAG_linux_x86_64_hip_rx7900?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_hip_rx7900?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_hip_rx7900?=c5cf87f2140573d1b0e33fcfc914cadf47b52ed5efbd32f714b8471f65d8edba
STRATA_INKLING_TAG_linux_x86_64_hip_rx6000?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_hip_rx6000?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_hip_rx6000?=18aa073fd30e7a94f1e0410534b042dc81e375ea72efab273c39fcb9d06513a3
STRATA_INKLING_TAG_linux_x86_64_hip_halo?=v0.2.33
STRATA_INKLING_VERSION_linux_x86_64_hip_halo?=0.1.83
STRATA_INKLING_SHA256_linux_x86_64_hip_halo?=a3d9a0560a9124b3dab36276d6d625ddd72cc3f9d43ca664c2a2c1c34d3120a5
STRATA_INKLING_TAG_linux_x86_64_sycl?=v0.2.25
STRATA_INKLING_VERSION_linux_x86_64_sycl?=0.1.73
STRATA_INKLING_SHA256_linux_x86_64_sycl?=405665dbee08296b0e85ee2786eab4e98318dc5cb06a3c8c4635622858014de6
STRATA_INKLING_TAG_macos_arm64_metal?=v0.2.33
STRATA_INKLING_VERSION_macos_arm64_metal?=0.1.83
STRATA_INKLING_SHA256_macos_arm64_metal?=37c7bf316cc3105ac2d5fb15b607c1ccf3a559ff87bef8d96c51f99ab438ae54

# Muse-Glimmer engine (strata-glimmer, a separate program; same packages per target, except SYCL)
STRATA_GLIMMER_TAG_linux_x86_64_cuda_cuda12?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_cuda_cuda12?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_cuda_cuda12?=71c06d8ff8fe3287929f6918dbf6ae1250900acea13c2e7ccd890a32ed35d372
STRATA_GLIMMER_TAG_linux_x86_64_cuda_cuda13?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_cuda_cuda13?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_cuda_cuda13?=1aed247eba2dd405cf4fac3a18a7fc4b7cecf4c71d949a849937310a643bcfdd
STRATA_GLIMMER_TAG_linux_aarch64_cuda_cuda13?=v0.2.41
STRATA_GLIMMER_VERSION_linux_aarch64_cuda_cuda13?=0.1.93
STRATA_GLIMMER_SHA256_linux_aarch64_cuda_cuda13?=3a4776ad327aa36b285e4a4f24661a2564f3db6d584f767e27636459b3d53f90
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx9070?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx9070?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx9070?=585a83beb5e308153446061c704e8abcae80fea4d1bb226fda5b87a8866a3338
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx7900?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx7900?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx7900?=06c0ee043da1cfefe18321e56aecddb844cebbe5d6ff014f4e5d3f4511b22e3b
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx6000?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx6000?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx6000?=a07ba00ff70a1f019fc8533022d4a8ee54ab694beb764f4812b3a0afeee90f9d
STRATA_GLIMMER_TAG_linux_x86_64_hip_halo?=v0.2.41
STRATA_GLIMMER_VERSION_linux_x86_64_hip_halo?=0.1.93
STRATA_GLIMMER_SHA256_linux_x86_64_hip_halo?=c5256ed521133c6be811d7e5ad2043b4ee7355570ed5c06604e1d6eab3f04fe1
STRATA_GLIMMER_TAG_macos_arm64_metal?=v0.2.41
STRATA_GLIMMER_VERSION_macos_arm64_metal?=0.1.93
STRATA_GLIMMER_SHA256_macos_arm64_metal?=358fa7f756acbd1047cd45ab9590bced5c9fb0f00fa13f384dc9fbd599544d3f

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
asset_name_glimmer=strata-glimmer-$(STRATA_GLIMMER_VERSION_$(1))-$(subst x86-64,x86_64,$(subst _,-,$(1))).tar.gz

PBS_TRIPLE_linux_x86_64=x86_64-unknown-linux-gnu
PBS_TRIPLE_linux_aarch64=aarch64-unknown-linux-gnu
PBS_TRIPLE_macos_arm64=aarch64-apple-darwin
PBS_FILE=cpython-$(PBS_PYTHON)+$(PBS_RELEASE)-$(PBS_TRIPLE_$(PBS_PLATFORM))-install_only_stripped.tar.gz

SRC_DIR=sources/strata
LLAMA_DIR=sources/llama.cpp
STAMP=.stamp

.PHONY: strata package-stub engine engine-packages engine-packages-hy4 engine-packages-inkling engine-packages-glimmer engine-python engine-source build package test clean purge print-packages print-asset check-pins check-serve-modules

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

print-asset-glimmer:
	@echo "$(call asset_name_glimmer,$(PKG))"

# Fails with one clear line when a pin is malformed (used by
# scripts/build/strata-pins_test.sh and handy before a bump PR).
# No recipe below uses $(MAKE): Dockerfile.golang probes `make -n engine`, and
# make still runs recipe lines that mention $(MAKE) under -n.
check-pins:
	@fail=0; \
	$(foreach v,$(filter STRATA_ENGINE_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_HY4_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_INKLING_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_GLIMMER_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; ) \
	$(foreach v,$(filter STRATA_ENGINE_SHA256_% STRATA_HY4_SHA256_% STRATA_INKLING_SHA256_% STRATA_GLIMMER_SHA256_% PBS_SHA256_%,$(.VARIABLES)),echo '$($(v))' | grep -Eq '^[0-9a-f]{64}$$' || { echo 'bad pin $(v)' >&2; fail=1; }; ) \
	echo "$(STRATA_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad STRATA_COMMIT" >&2; fail=1; }; \
	echo "$(LLAMA_CPP_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad LLAMA_CPP_COMMIT" >&2; fail=1; }; \
	exit $$fail

engine: engine-packages engine-packages-hy4 engine-packages-inkling engine-packages-glimmer engine-python engine-source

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

# The Muse-Glimmer engine package(s) for the same target, into engines-glimmer/<name>/.
# A package with no Glimmer pin (Linux SYCL: upstream has none) is left out, so that
# build gets an empty engines-glimmer/ and the launcher refuses the model with a message.
engine-packages-glimmer:
	@if [ -z "$(STRATA_PACKAGES)" ]; then exit 1; fi
	@set -e; mkdir -p engines-glimmer; \
	$(foreach pkg,$(STRATA_PACKAGES),$(if $(STRATA_GLIMMER_SHA256_$(pkg)),sh ./fetch-engine.sh '$(call engine_dir,$(pkg))' '$(call asset_name_glimmer,$(pkg))' '$(STRATA_GLIMMER_SHA256_$(pkg))' '$(STRATA_REPO)/releases/download/$(STRATA_GLIMMER_TAG_$(pkg))' '$(STRATA_GLIMMER_VERSION_$(pkg))' engines-glimmer strata-glimmer; ,echo 'strata: Strata has no Muse-Glimmer package for $(pkg); the image will not run that model'; ))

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
# The check lives in check-modules.sh so that it can be run on its own, and tested
# against a tree of any shape, without fetching the engine.
define check_modules
sh ./check-modules.sh $(SRC_DIR) strata-src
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
# serve/frontend.py also imports serve/nemochonk_dialect.py (Strata v0.2.37),
# so it ships. NemoChonk models are not supported: they also need upstream's
# strata_control package, which the backend does not ship.
# Since v0.2.38 serve/frontend.py also imports serve/muse_dialect.py (Muse tool
# calls), serve/dsml.py (the dsml output parser) and serve/server_parts/opencc_filter.py
# (the display-field filter); the last is the only file of that package that ships,
# with its __init__.py.
# Since v0.2.15 iq_pack.py uses strata_gguf by default. llama.cpp's gguf-py,
# fetched at the commit Strata pins into third_party/llama.cpp/gguf-py under
# the Strata tree, stays available as the STRATA_GGUF_PY alternative.
engine-source:
	@set -e; \
	if [ -f strata-src/$(STAMP)-$(STRATA_COMMIT) ]; then echo "==> strata-src is up to date"; exit 0; fi; \
	rm -rf $(SRC_DIR) strata-src; mkdir -p $(SRC_DIR) strata-src; \
	cd $(SRC_DIR) && git init -q && git remote add origin $(STRATA_REPO) && \
	git sparse-checkout init --no-cone && \
	git sparse-checkout set /LICENSE /tools/strata_tokenizer.py /tools/iq_pack.py /tools/exit_with_parent.py /tools/gguf_reader.py /tools/_paths.py /tools/strata_gguf.py /tools/strata_gguf_core.py /tools/strata_quants.py /tools/strata_quant_tables.py /serve/__init__.py /serve/frontend.py /serve/hy4_dialect.py /serve/toolformat.py /serve/qwen4_dialect.py /serve/ling32_dialect.py /tools/hy4_tokenizer.py /serve/inkling_dialect.py /tools/inkling_tokenizer.py /serve/nemochonk_dialect.py /serve/muse_dialect.py /serve/dsml.py /serve/server_parts/__init__.py /serve/server_parts/opencc_filter.py /terminal/tools/strata_tokenizer.py /terminal/tools/iq_pack.py /terminal/tools/exit_with_parent.py /terminal/tools/gguf_reader.py /terminal/tools/_paths.py /terminal/tools/strata_gguf.py /terminal/tools/strata_gguf_core.py /terminal/tools/strata_quants.py /terminal/tools/strata_quant_tables.py /terminal/serve/__init__.py /terminal/serve/frontend.py /terminal/serve/hy4_dialect.py /terminal/serve/toolformat.py /terminal/serve/qwen4_dialect.py /terminal/serve/ling32_dialect.py /terminal/tools/hy4_tokenizer.py /terminal/serve/inkling_dialect.py /terminal/tools/inkling_tokenizer.py /terminal/serve/nemochonk_dialect.py /terminal/serve/muse_dialect.py /terminal/serve/dsml.py /terminal/serve/server_parts/__init__.py /terminal/serve/server_parts/opencc_filter.py && \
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
	cp $$PYSRC/serve/__init__.py $$PYSRC/serve/frontend.py $$PYSRC/serve/hy4_dialect.py $$PYSRC/serve/inkling_dialect.py $$PYSRC/serve/qwen4_dialect.py $$PYSRC/serve/ling32_dialect.py $$PYSRC/serve/nemochonk_dialect.py $$PYSRC/serve/muse_dialect.py $$PYSRC/serve/dsml.py $$PYSRC/serve/toolformat.py strata-src/serve/; \
	mkdir -p strata-src/serve/server_parts; \
	cp $$PYSRC/serve/server_parts/__init__.py $$PYSRC/serve/server_parts/opencc_filter.py strata-src/serve/server_parts/; \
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
	rm -rf engines engines-hy4 engines-inkling engines-glimmer python strata-src sources downloads
