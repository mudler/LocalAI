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
# STRATA_GLIMMER_VERSION_<pkg> and STRATA_GLIMMER_SHA256_<pkg>.
# Mistral 5 NemoChonk-Nano-95B-A7B likewise runs on its own engine program,
# strata-nemochonk (file strata-nemochonk-...), with the pins STRATA_NEMOCHONK_TAG_<pkg>,
# STRATA_NEMOCHONK_VERSION_<pkg> and STRATA_NEMOCHONK_SHA256_<pkg>.
# ---------------------------------------------------------------------------
STRATA_VERSION?=v0.2.49
STRATA_COMMIT?=3a78c82f1db91b6caccec3d5a8b0a4a284372aa0

# Qwen engine
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda12?=v0.2.45
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda12?=0.1.97
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda12?=db2293bc8f3d3b54836bd363c68785a51d570a369d0455f85843b19967772c65
STRATA_ENGINE_TAG_linux_x86_64_cuda_cuda13?=v0.2.45
STRATA_ENGINE_VERSION_linux_x86_64_cuda_cuda13?=0.1.97
STRATA_ENGINE_SHA256_linux_x86_64_cuda_cuda13?=691f44f108405abf2a4bfeec713cb62475ba2f7abbc8d8a4c4ddabcacb98bdc7
STRATA_ENGINE_TAG_linux_aarch64_cuda_cuda13?=v0.2.45
STRATA_ENGINE_VERSION_linux_aarch64_cuda_cuda13?=0.1.97
STRATA_ENGINE_SHA256_linux_aarch64_cuda_cuda13?=395cf255099aba66175e49ea75599b5ded6ab8b8d1164a94ad804e4fa64a61d1
STRATA_ENGINE_TAG_linux_x86_64_hip_rx9070?=v0.2.46
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx9070?=0.1.98
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx9070?=88cc43938bb835012b5d6531d4ee55b95f6d15a08d4cc892c24e7721b5af2ae3
STRATA_ENGINE_TAG_linux_x86_64_hip_rx7900?=v0.2.46
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx7900?=0.1.98
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx7900?=e5c650ee29155d2522339ed3259ae110b0be9857644aaac344593f6b7925b969
STRATA_ENGINE_TAG_linux_x86_64_hip_rx6000?=v0.2.46
STRATA_ENGINE_VERSION_linux_x86_64_hip_rx6000?=0.1.98
STRATA_ENGINE_SHA256_linux_x86_64_hip_rx6000?=adfc9a5a92ea715f115e31b8b6cd521c4c355d2b6ace5e51ed02f906b8e4d2ae
STRATA_ENGINE_TAG_linux_x86_64_hip_halo?=v0.2.46
STRATA_ENGINE_VERSION_linux_x86_64_hip_halo?=0.1.98
STRATA_ENGINE_SHA256_linux_x86_64_hip_halo?=0d609344c424aa6f3ee4f499bb625ff8e3a3a8beb03b56f021bd43fad4da0df0
STRATA_ENGINE_TAG_linux_x86_64_sycl?=v0.2.45
STRATA_ENGINE_VERSION_linux_x86_64_sycl?=0.1.97
STRATA_ENGINE_SHA256_linux_x86_64_sycl?=d871025e3ba52e080a94dda20ebba36e36923a9f1c29869e10e6714c218669f2
STRATA_ENGINE_TAG_macos_arm64_metal?=v0.2.46
STRATA_ENGINE_VERSION_macos_arm64_metal?=0.1.98
STRATA_ENGINE_SHA256_macos_arm64_metal?=01005e460b0d6bb971aaeae424ac06608fbada2f92d95fe1816559b788a9b958

# Hy4-Flash engine (strata-hy4, a separate program; same packages per target)
STRATA_HY4_TAG_linux_x86_64_cuda_cuda12?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda12?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda12?=d718a4898b9de8ba0f8315e2b5e378c3049eac7c1c1b6242dc76810c9c21cc51
STRATA_HY4_TAG_linux_x86_64_cuda_cuda13?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_cuda_cuda13?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_cuda_cuda13?=039a7ea355716a3e3f9ce9c2bbc43f29e397fadd824cf678553dd6fd2165f25c
STRATA_HY4_TAG_linux_aarch64_cuda_cuda13?=v0.2.48
STRATA_HY4_VERSION_linux_aarch64_cuda_cuda13?=0.1.100
STRATA_HY4_SHA256_linux_aarch64_cuda_cuda13?=0a5e0e00cf88e26045d8d887bef3183dc1202a77c5c7b9e79a20496c2c1b5bef
STRATA_HY4_TAG_linux_x86_64_hip_rx9070?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_hip_rx9070?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_hip_rx9070?=3466bc433b1132530a9b8aec270c1d7a725e88ca6aba7d3377c00f68ef26c8b3
STRATA_HY4_TAG_linux_x86_64_hip_rx7900?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_hip_rx7900?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_hip_rx7900?=f5625b07249f6a2a7224806a60eb68de6e3c8147d95a9670db8e2bdfb7fa72ab
STRATA_HY4_TAG_linux_x86_64_hip_rx6000?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_hip_rx6000?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_hip_rx6000?=333f5f70f08151e0e05495e5685fbc59e66fb78d50db0aa221bd7f00f47bcd5b
STRATA_HY4_TAG_linux_x86_64_hip_halo?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_hip_halo?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_hip_halo?=29ecfb007075dca6c8cdb3364ff9f2b5674f7f5e6b804ea09fad3c49c29a8cf1
STRATA_HY4_TAG_linux_x86_64_sycl?=v0.2.48
STRATA_HY4_VERSION_linux_x86_64_sycl?=0.1.100
STRATA_HY4_SHA256_linux_x86_64_sycl?=356d1da433a9f4b0f4eff63358cd0dd51c23a738e0732439c889f57de05ef05f
STRATA_HY4_TAG_macos_arm64_metal?=v0.2.48
STRATA_HY4_VERSION_macos_arm64_metal?=0.1.100
STRATA_HY4_SHA256_macos_arm64_metal?=8bfad68e896d053fe9d4aef14766489d935412ed4b7e2001d1e80ba51a93ed6d

# Inkling 2 Mini engine (strata-inkling, a separate program; same packages per target)
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda12?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda12?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda12?=15d64814a6f0f38525c0c448c86da67c10e55eca96b98910ef70623e78324d7d
STRATA_INKLING_TAG_linux_x86_64_cuda_cuda13?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_cuda_cuda13?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_cuda_cuda13?=30d17c734b3d816fa325fe24c3b9d0e0ab30418f7e1283dae69029252dfb0877
STRATA_INKLING_TAG_linux_aarch64_cuda_cuda13?=v0.2.49
STRATA_INKLING_VERSION_linux_aarch64_cuda_cuda13?=0.1.101
STRATA_INKLING_SHA256_linux_aarch64_cuda_cuda13?=88c028daeb88204767c9fd5b96066930092807f6842aa9f502617e8a04c200f5
STRATA_INKLING_TAG_linux_x86_64_hip_rx9070?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_hip_rx9070?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_hip_rx9070?=2da1925e7678640b98dada4b5aa6dbce6c5483dbfa9175510ced0d33272dd452
STRATA_INKLING_TAG_linux_x86_64_hip_rx7900?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_hip_rx7900?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_hip_rx7900?=d14fab4e604bad5fae97dcd1083ac321f1f4396ff61a7203c0957b451ff75de3
STRATA_INKLING_TAG_linux_x86_64_hip_rx6000?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_hip_rx6000?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_hip_rx6000?=48e269ae39f01a96e1ff7436734e34307d9179aa58000639ce44e83bd742c9f7
STRATA_INKLING_TAG_linux_x86_64_hip_halo?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_hip_halo?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_hip_halo?=43df1430ddd1c2413db04126c11d6f98824f5c60466912691e09561ffafc213c
STRATA_INKLING_TAG_linux_x86_64_sycl?=v0.2.49
STRATA_INKLING_VERSION_linux_x86_64_sycl?=0.1.101
STRATA_INKLING_SHA256_linux_x86_64_sycl?=aa7ba0a493a6ab0c50bc0b4a985abf57ad50b9e11731e9efe9806a851a2278b1
STRATA_INKLING_TAG_macos_arm64_metal?=v0.2.49
STRATA_INKLING_VERSION_macos_arm64_metal?=0.1.101
STRATA_INKLING_SHA256_macos_arm64_metal?=a0f1fada3ec394fe1f8713bec6b60e8c23f218fa709e69d55bdaa0eb6afb37fd

# Muse-Glimmer engine (strata-glimmer, a separate program; same packages per target)
STRATA_GLIMMER_TAG_linux_x86_64_cuda_cuda12?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_cuda_cuda12?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_cuda_cuda12?=d6e47c47588494709a41b99213b773cc242e06546ef4f04bb084cc15390d05d9
STRATA_GLIMMER_TAG_linux_x86_64_cuda_cuda13?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_cuda_cuda13?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_cuda_cuda13?=c0adc73a61fcff44122205486459819dc7151f10af0e4d66a8f89b093689b3aa
STRATA_GLIMMER_TAG_linux_aarch64_cuda_cuda13?=v0.2.49
STRATA_GLIMMER_VERSION_linux_aarch64_cuda_cuda13?=0.1.101
STRATA_GLIMMER_SHA256_linux_aarch64_cuda_cuda13?=ab7c41385103d91f34de479cca911a9e43173da5e4e0e769789ae7e3879a3aeb
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx9070?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx9070?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx9070?=97af9cc2f42a0c65cfca61c9ba9679bbb1ba49634c80d7d19fefacae87b39b41
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx7900?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx7900?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx7900?=0158939e28d04698816b0aadcb954ec1f1ed6762a84e4b679293968f1237a195
STRATA_GLIMMER_TAG_linux_x86_64_hip_rx6000?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_hip_rx6000?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_hip_rx6000?=0daa367695e6a4e16e237f183e2793495b987748194b3e834b886beee9b5b85f
STRATA_GLIMMER_TAG_linux_x86_64_hip_halo?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_hip_halo?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_hip_halo?=5aae72428d9300dc14b898ace56ea7b27be653acf146f3a1a1d77616825c5daf
STRATA_GLIMMER_TAG_macos_arm64_metal?=v0.2.49
STRATA_GLIMMER_VERSION_macos_arm64_metal?=0.1.101
STRATA_GLIMMER_SHA256_macos_arm64_metal?=f9eb3fe0f9b0bd2be4f96363357e91136f7bb5976032830adfe9e100b7dd5257
STRATA_GLIMMER_TAG_linux_x86_64_sycl?=v0.2.49
STRATA_GLIMMER_VERSION_linux_x86_64_sycl?=0.1.101
STRATA_GLIMMER_SHA256_linux_x86_64_sycl?=7a21d8680f546543aafa961d8c96b3aef8fcc52aea2dd820b7149f2eb1192c84

# NemoChonk-Nano-95B-A7B engine (strata-nemochonk, a separate program; same packages per target)
# Taken from Strata v0.2.44, the release STRATA_COMMIT belongs to, so the Python side matches the engine.
# The SHA-256 values are the digests GitHub computed for the uploaded assets (release API).
STRATA_NEMOCHONK_TAG_linux_x86_64_cuda_cuda12?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_cuda_cuda12?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_cuda_cuda12?=82b99556d82cb7cd8ac514367f9d896d607924b180457a7097149e253f7a845a
STRATA_NEMOCHONK_TAG_linux_x86_64_cuda_cuda13?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_cuda_cuda13?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_cuda_cuda13?=3b8aacde0d0278dd8b143c4613b1e0dd4d616d1c608fe0ff43a861606b0e1b6d
STRATA_NEMOCHONK_TAG_linux_aarch64_cuda_cuda13?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_aarch64_cuda_cuda13?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_aarch64_cuda_cuda13?=0cb5c9670434469db82799080c51c1adbcd169401aeeebd20d6bffafd8a619a7
STRATA_NEMOCHONK_TAG_linux_x86_64_hip_rx9070?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_hip_rx9070?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_hip_rx9070?=072a1f19e72c65c8d832aa3ff7ea439684b0391bd78aa24612aeb2057d804f03
STRATA_NEMOCHONK_TAG_linux_x86_64_hip_rx7900?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_hip_rx7900?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_hip_rx7900?=34d462b85570498fcdb0e976c39bab166fc21c1e465868eb1cff7d0eefaa4ae9
STRATA_NEMOCHONK_TAG_linux_x86_64_hip_rx6000?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_hip_rx6000?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_hip_rx6000?=ede8076b419e5ff5bdc1cc449ce175af78cf1458103c634fe3690bd4e81c386a
STRATA_NEMOCHONK_TAG_linux_x86_64_hip_halo?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_hip_halo?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_hip_halo?=1e0c660c4f8b53f327790054b12a4b0fda0a7388649849975c1a75128cfe36f5
STRATA_NEMOCHONK_TAG_linux_x86_64_sycl?=v0.2.49
STRATA_NEMOCHONK_VERSION_linux_x86_64_sycl?=0.1.101
STRATA_NEMOCHONK_SHA256_linux_x86_64_sycl?=e247c07bbdea5ca115b85aedb0fb4f0bca84f883768c989e9e55f2b31193ab7f
STRATA_NEMOCHONK_TAG_macos_arm64_metal?=v0.2.49
STRATA_NEMOCHONK_VERSION_macos_arm64_metal?=0.1.101
STRATA_NEMOCHONK_SHA256_macos_arm64_metal?=7097c57ec0ca4ac0655668d3217854156fc818b78dc2c19af85da3c3bd6cc701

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

# ---------------------------------------------------------------------------
# Engine families besides the Qwen engine. Each one is a separate program
# shipped as its own packages (file strata-<name>-...), fetched into
# engines-<name>/ and selected by the launcher with STRATA_ENGINE_FAMILY=<name>
# (strata-engine). The rules for them come from one template (family_rules,
# below), so adding a family means: its pins (STRATA_<NAME>_TAG|VERSION|SHA256_<pkg>),
# its entry in STRATA_FAMILIES, a case in strata-engine, and a prefix in
# .github/bump_strata.sh. package.sh reads engines-*/ by itself.
# A family in STRATA_OPTIONAL_FAMILIES may lack a pin for some target: that
# build gets an empty engines-<name>/ and the launcher refuses the model.
# ---------------------------------------------------------------------------
# UPPER:lower:program of each family (pin prefix, directory suffix, engine program).
STRATA_FAMILIES:=HY4:hy4:strata-hy4 INKLING:inkling:strata-inkling GLIMMER:glimmer:strata-glimmer NEMOCHONK:nemochonk:strata-nemochonk
STRATA_OPTIONAL_FAMILIES:=GLIMMER

PBS_TRIPLE_linux_x86_64=x86_64-unknown-linux-gnu
PBS_TRIPLE_linux_aarch64=aarch64-unknown-linux-gnu
PBS_TRIPLE_macos_arm64=aarch64-apple-darwin
PBS_FILE=cpython-$(PBS_PYTHON)+$(PBS_RELEASE)-$(PBS_TRIPLE_$(PBS_PLATFORM))-install_only_stripped.tar.gz

SRC_DIR=sources/strata
LLAMA_DIR=sources/llama.cpp
STAMP=.stamp

.PHONY: strata package-stub engine engine-packages $(foreach f,$(STRATA_FAMILIES),engine-packages-$(word 2,$(subst :, ,$(f))) print-asset-$(word 2,$(subst :, ,$(f)))) engine-python engine-source build package test clean purge print-packages print-asset check-pins check-serve-modules

strata:
	CGO_ENABLED=0 $(GOCMD) build -ldflags "$(LD_FLAGS)" -tags "$(GO_TAGS)" -o strata ./

print-packages:
	@echo "$(STRATA_PACKAGES)"

print-asset:
	@echo "$(call asset_name,$(PKG))"

# Fails with one clear line when a pin is malformed (used by
# scripts/build/strata-pins_test.sh and handy before a bump PR).
# No recipe below uses $(MAKE): Dockerfile.golang probes `make -n engine`, and
# make still runs recipe lines that mention $(MAKE) under -n.
check-pins:
	@fail=0; \
	$(foreach fam,ENGINE $(foreach f,$(STRATA_FAMILIES),$(word 1,$(subst :, ,$(f)))),$(foreach v,$(filter STRATA_$(fam)_SHA256_%,$(.VARIABLES)),echo '$($(subst _SHA256_,_TAG_,$(v)))' | grep -Eq '^v[0-9][0-9.]*$$' || { echo 'bad or missing tag for $(v)' >&2; fail=1; }; echo '$($(subst _SHA256_,_VERSION_,$(v)))' | grep -Eq '^[0-9][0-9.]*$$' || { echo 'bad or missing version for $(v)' >&2; fail=1; }; )) \
	$(foreach v,$(filter $(foreach fam,ENGINE $(foreach f,$(STRATA_FAMILIES),$(word 1,$(subst :, ,$(f)))),STRATA_$(fam)_SHA256_%) PBS_SHA256_%,$(.VARIABLES)),echo '$($(v))' | grep -Eq '^[0-9a-f]{64}$$' || { echo 'bad pin $(v)' >&2; fail=1; }; ) \
	echo "$(STRATA_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad STRATA_COMMIT" >&2; fail=1; }; \
	echo "$(LLAMA_CPP_COMMIT)" | grep -Eq '^[0-9a-f]{40}$$' || { echo "bad LLAMA_CPP_COMMIT" >&2; fail=1; }; \
	exit $$fail

engine: engine-packages $(foreach f,$(STRATA_FAMILIES),engine-packages-$(word 2,$(subst :, ,$(f)))) engine-python engine-source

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

# The engine package(s) of a family for the same target, into engines-<name>/.
# Same package set as above, so the check there already refused an unsupported
# target. Arguments: NAME (pin prefix), name (directory), program. The template
# is expanded by $(call), so everything make should read later (when a rule runs,
# or when asset_name_<name> is called) is escaped with a doubled dollar sign.
define family_rules
asset_name_$(2)=$(3)-$$(STRATA_$(1)_VERSION_$$(1))-$$(subst x86-64,x86_64,$$(subst _,-,$$(1))).tar.gz

print-asset-$(2):
	@echo "$$(call asset_name_$(2),$$(PKG))"

engine-packages-$(2):
	@if [ -z "$$(STRATA_PACKAGES)" ]; then exit 1; fi
	@set -e; mkdir -p engines-$(2); \
	$$(foreach pkg,$$(STRATA_PACKAGES),$$(if $$(if $$(filter $(1),$$(STRATA_OPTIONAL_FAMILIES)),$$(STRATA_$(1)_SHA256_$$(pkg)),yes),sh ./fetch-engine.sh '$$(call engine_dir,$$(pkg))' '$$(call asset_name_$(2),$$(pkg))' '$$(STRATA_$(1)_SHA256_$$(pkg))' '$$(STRATA_REPO)/releases/download/$$(STRATA_$(1)_TAG_$$(pkg))' '$$(STRATA_$(1)_VERSION_$$(pkg))' engines-$(2) $(3); ,echo 'strata: Strata has no $(3) package for $$(pkg); the image will not run that model'; ))
endef
$(foreach f,$(STRATA_FAMILIES),$(eval $(call family_rules,$(word 1,$(subst :, ,$(f))),$(word 2,$(subst :, ,$(f))),$(word 3,$(subst :, ,$(f))))))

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
# so it ships. NemoChonk also needs upstream's strata_control package; only
# strata_control/nemochonk_family.py ships (see below).
# Since v0.2.38 serve/frontend.py also imports serve/muse_dialect.py (Muse tool
# calls), serve/dsml.py (the dsml output parser) and serve/server_parts/opencc_filter.py
# (the display-field filter); the last is the only file of that package that ships,
# with its __init__.py.
# Shared files for the families that are not all wired yet (NemoChonk is, Qwen4 and
# Ling 3.2 are not) are fetched so that each family can be added without a
# change to this list and so that the module check covers them: the tokenizer
# tools (tools/nemochonk_tokenizer.py, tools/qwen4_tok_intake.py,
# tools/ling32_tokenizer.py), the NemoChonk picture helper
# (serve/nemochonk_images.py) and strata_control/nemochonk_family.py, which
# nemochonk_dialect.py and nemochonk_tokenizer.py import lazily. Of the
# strata_control package only that module ships, with an empty __init__.py
# written here (upstream's imports most of the package). The NemoChonk family uses
# tools/nemochonk_tokenizer.py, serve/nemochonk_images.py and nemochonk_family.py;
# the files of the other two are not used yet. serve/ds_pictures.py (DeepSeek V4.1) is not fetched: it imports
# strata_control.dsv41_family and serve.server, which the DeepSeek family will
# have to settle.
# Since v0.2.15 iq_pack.py uses strata_gguf by default. llama.cpp's gguf-py,
# fetched at the commit Strata pins into third_party/llama.cpp/gguf-py under
# the Strata tree, stays available as the STRATA_GGUF_PY alternative.
engine-source:
	@set -e; \
	if [ -f strata-src/$(STAMP)-$(STRATA_COMMIT) ]; then echo "==> strata-src is up to date"; exit 0; fi; \
	rm -rf $(SRC_DIR) strata-src; mkdir -p $(SRC_DIR) strata-src; \
	cd $(SRC_DIR) && git init -q && git remote add origin $(STRATA_REPO) && \
	git sparse-checkout init --no-cone && \
	git sparse-checkout set /LICENSE /tools/strata_tokenizer.py /tools/iq_pack.py /tools/exit_with_parent.py /tools/gguf_reader.py /tools/_paths.py /tools/strata_gguf.py /tools/strata_gguf_core.py /tools/strata_quants.py /tools/strata_quant_tables.py /serve/__init__.py /serve/frontend.py /serve/hy4_dialect.py /serve/toolformat.py /serve/qwen4_dialect.py /serve/ling32_dialect.py /tools/hy4_tokenizer.py /serve/inkling_dialect.py /tools/inkling_tokenizer.py /serve/nemochonk_dialect.py /serve/muse_dialect.py /serve/dsml.py /serve/server_parts/__init__.py /serve/server_parts/opencc_filter.py /terminal/tools/strata_tokenizer.py /terminal/tools/iq_pack.py /terminal/tools/exit_with_parent.py /terminal/tools/gguf_reader.py /terminal/tools/_paths.py /terminal/tools/strata_gguf.py /terminal/tools/strata_gguf_core.py /terminal/tools/strata_quants.py /terminal/tools/strata_quant_tables.py /terminal/serve/__init__.py /terminal/serve/frontend.py /terminal/serve/hy4_dialect.py /terminal/serve/toolformat.py /terminal/serve/qwen4_dialect.py /terminal/serve/ling32_dialect.py /terminal/tools/hy4_tokenizer.py /terminal/serve/inkling_dialect.py /terminal/tools/inkling_tokenizer.py /terminal/serve/nemochonk_dialect.py /terminal/serve/muse_dialect.py /terminal/serve/dsml.py /terminal/serve/server_parts/__init__.py /terminal/serve/server_parts/opencc_filter.py /tools/nemochonk_tokenizer.py /tools/qwen4_tok_intake.py /tools/ling32_tokenizer.py /serve/nemochonk_images.py /terminal/tools/nemochonk_tokenizer.py /terminal/tools/qwen4_tok_intake.py /terminal/tools/ling32_tokenizer.py /terminal/serve/nemochonk_images.py /terminal/strata_control/nemochonk_family.py && \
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
	cp $$PYSRC/tools/nemochonk_tokenizer.py $$PYSRC/tools/qwen4_tok_intake.py $$PYSRC/tools/ling32_tokenizer.py $$PYSRC/tools/hy4_tokenizer.py $$PYSRC/tools/inkling_tokenizer.py $$PYSRC/tools/strata_tokenizer.py $$PYSRC/tools/iq_pack.py $$PYSRC/tools/exit_with_parent.py $$PYSRC/tools/gguf_reader.py $$PYSRC/tools/_paths.py $$PYSRC/tools/strata_gguf.py $$PYSRC/tools/strata_gguf_core.py $$PYSRC/tools/strata_quants.py $$PYSRC/tools/strata_quant_tables.py strata-src/tools/; \
	cp -r $(LLAMA_DIR)/gguf-py strata-src/third_party/llama.cpp/gguf-py; \
	cp $(LLAMA_DIR)/LICENSE strata-src/third_party/llama.cpp/LICENSE; \
	cp $$PYSRC/serve/__init__.py $$PYSRC/serve/frontend.py $$PYSRC/serve/hy4_dialect.py $$PYSRC/serve/inkling_dialect.py $$PYSRC/serve/qwen4_dialect.py $$PYSRC/serve/ling32_dialect.py $$PYSRC/serve/nemochonk_dialect.py $$PYSRC/serve/muse_dialect.py $$PYSRC/serve/dsml.py $$PYSRC/serve/toolformat.py $$PYSRC/serve/nemochonk_images.py strata-src/serve/; \
	mkdir -p strata-src/strata_control; : > strata-src/strata_control/__init__.py; \
	cp $$PYSRC/strata_control/nemochonk_family.py strata-src/strata_control/; \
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
	rm -rf engines engines-hy4 engines-inkling engines-glimmer engines-nemochonk python strata-src sources downloads
