GOCMD?=go

# The llama-cpp-omni backend is a Go program that runs llama-omni-server, the
# standalone server of the llama.cpp-omni fork
# (https://github.com/tc-mb/llama.cpp-omni, MIT), as a child process. The
# server is built here from the fork's source at the pin below, with the
# small patch series of patches/ (PATCHES.md). The normal
# llama-cpp backend and its patch series are not involved.
#
# Targets:
#   grpc-server    the Go binary only
#   engine-source  the fork's source at the pin, in $(OMNI_SRC), with the
#                  patch series of patches/ applied (see PATCHES.md)
#   check-patches  checks that the series applies to the pin
#   engine         llama-omni-server, built from that source and copied here
#                  with the fork's default reference voice, which the server
#                  opens relative to its working directory.
#                  Dockerfile.golang calls this in its own cacheable layer.
#   package        package/ for the image (package.sh)
#   build          engine + grpc-server + package
#   test           the Go suite, with the test binary as a fake
#                  llama-omni-server (no model, no GPU)

# Fork pin. .github/workflows/bump_deps.yaml rewrites the line that holds
# this variable's name followed by its assignment, so only the assignment
# below spells it that way.
LLAMA_OMNI_VERSION?=47bc1885be04786a5bc4f117a7dc3ad9961eeb0b
LLAMA_OMNI_REPO?=https://github.com/tc-mb/llama.cpp-omni
OMNI_SRC=sources/llama.cpp-omni
OMNI_BUILD=$(OMNI_SRC)/build

BUILD_TYPE?=
NATIVE?=false
JOBS?=$(shell nproc --ignore=1 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4)
UNAME_S:=$(shell uname -s)

# One static binary: ggml and llama link in, so the package carries only the
# server and the system libraries it needs.
CMAKE_ARGS?=
CMAKE_ARGS+=-DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
	-DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_CURL=OFF -DLLAMA_OPENSSL=OFF \
	-DLLAMA_BUILD_UI=OFF -DLLAMA_USE_PREBUILT_UI=OFF

ifeq ($(NATIVE),false)
	CMAKE_ARGS+=-DGGML_NATIVE=OFF
endif

ifeq ($(BUILD_TYPE),cublas)
	CMAKE_ARGS+=-DGGML_CUDA=ON
  # CUDA_DOCKER_ARCH comes from the image build (cuda-docker-arch in the backend
  # matrix). Empty keeps ggml's default list. The semicolons are escaped for
  # the shell that runs cmake.
  ifneq ($(CUDA_DOCKER_ARCH),)
	CMAKE_ARGS+=-DCMAKE_CUDA_ARCHITECTURES=$(subst ;,\;,$(CUDA_DOCKER_ARCH))
  endif
else ifeq ($(BUILD_TYPE),hipblas)
	ROCM_HOME ?= /opt/rocm
	export CXX=$(ROCM_HOME)/llvm/bin/clang++
	export CC=$(ROCM_HOME)/llvm/bin/clang
	AMDGPU_TARGETS ?= gfx908,gfx90a,gfx942,gfx950,gfx1030,gfx1100,gfx1101,gfx1102,gfx1200,gfx1201
	CMAKE_ARGS+=-DGGML_HIP=ON -DAMDGPU_TARGETS=$(AMDGPU_TARGETS)
else ifeq ($(BUILD_TYPE),vulkan)
	CMAKE_ARGS+=-DGGML_VULKAN=ON
else ifeq ($(UNAME_S),Darwin)
	ifeq ($(BUILD_TYPE),metal)
		CMAKE_ARGS+=-DGGML_METAL=ON -DGGML_METAL_EMBED_LIBRARY=ON
	else
		CMAKE_ARGS+=-DGGML_METAL=OFF
	endif
endif

.PHONY: grpc-server engine-source check-patches engine build package test clean purge

grpc-server:
	CGO_ENABLED=0 $(GOCMD) build -ldflags "$(LD_FLAGS)" -tags "$(GO_TAGS)" -o grpc-server ./

# The patch series of the fork (patches/*.patch, applied in name order).
# PATCHES.md lists them and says why each one exists.
OMNI_PATCHES=$(sort $(wildcard patches/*.patch))
# Records which series the checkout carries, so a changed series is applied
# again on a clean checkout of the pin.
OMNI_PATCH_STAMP=$(OMNI_SRC)/.localai-patches

# Clones the fork at the pin unless the clone is already there, fails when
# the checkout is any other commit, then applies the patch series. A patch
# that does not apply fails the target: the build must not ship the pin
# without a fix the series documents.
engine-source:
	@set -e; \
	if [ "$$(git -C $(OMNI_SRC) rev-parse HEAD 2>/dev/null)" != "$(LLAMA_OMNI_VERSION)" ]; then \
	  rm -rf $(OMNI_SRC); mkdir -p $(OMNI_SRC); \
	  git -C $(OMNI_SRC) init -q; \
	  git -C $(OMNI_SRC) remote add origin $(LLAMA_OMNI_REPO); \
	  git -C $(OMNI_SRC) fetch -q --depth 1 origin $(LLAMA_OMNI_VERSION); \
	  git -C $(OMNI_SRC) checkout -q FETCH_HEAD; \
	fi; \
	got=$$(git -C $(OMNI_SRC) rev-parse HEAD); \
	if [ "$$got" != "$(LLAMA_OMNI_VERSION)" ]; then echo "llama-cpp-omni: $(OMNI_SRC) is at $$got, expected $(LLAMA_OMNI_VERSION)" >&2; exit 1; fi; \
	want="$(LLAMA_OMNI_VERSION) $$(cat /dev/null $(OMNI_PATCHES) | git hash-object --stdin)"; \
	if [ "$$(cat $(OMNI_PATCH_STAMP) 2>/dev/null)" != "$$want" ]; then \
	  rm -f $(OMNI_PATCH_STAMP); git -C $(OMNI_SRC) reset -q --hard; \
	  for p in $(OMNI_PATCHES); do \
	    echo "llama-cpp-omni: applying $$p"; \
	    git -C $(OMNI_SRC) apply --whitespace=nowarn $(CURDIR)/$$p || { echo "llama-cpp-omni: $$p does not apply to $(LLAMA_OMNI_VERSION)" >&2; exit 1; }; \
	  done; \
	  echo "$$want" > $(OMNI_PATCH_STAMP); \
	fi

# Checks that the series applies, in order, to the pinned commit. It reads
# the commit from the index of the clone, so it works on a patched checkout
# too and changes no file.
check-patches: engine-source
	@set -e; \
	git -C $(OMNI_SRC) apply --check --cached $(addprefix $(CURDIR)/,$(OMNI_PATCHES)); \
	echo "llama-cpp-omni: $(words $(OMNI_PATCHES)) patches apply to $(LLAMA_OMNI_VERSION)"

# Plain `cmake` lines, no $(MAKE): Dockerfile.golang probes `make -n engine`.
engine: engine-source
	cmake -S $(OMNI_SRC) -B $(OMNI_BUILD) $(CMAKE_ARGS)
	cmake --build $(OMNI_BUILD) --target llama-omni-server -j $(JOBS)
	cp -f $(OMNI_BUILD)/bin/llama-omni-server ./
	cp -f $(OMNI_SRC)/tools/omni/assets/default_ref_audio/default_ref_audio.wav ./

package:
	bash package.sh

build: engine grpc-server package

test:
	CGO_ENABLED=1 $(GOCMD) test -race -count=1 ./...

clean:
	rm -rf grpc-server llama-omni-server default_ref_audio.wav package $(OMNI_BUILD)

# Also drops the fork's source.
purge: clean
	rm -rf sources
