GOCMD=go

# The ds4 backend is a Go program that runs upstream's ds4-server
# (https://github.com/antirez/ds4, MIT) as a child process, and upstream's
# ds4 command line tool for tokenization. Both are built here from
# upstream's source at the pin below, with upstream's own Makefile targets:
# `cpu` on a CPU build, `ds4 ds4-server` on a CUDA build (BUILD_TYPE=cublas)
# and on Darwin, where upstream builds for Metal.
#
# Targets:
#   grpc-server    the Go binary only
#   engine-source  upstream's source at the pin, in $(DS4_SRC)
#   engine         ds4-server and ds4, built from that source and copied
#                  here. Dockerfile.golang calls this in its own cacheable
#                  layer.
#   package        package/ for the image (package.sh)
#   build          engine + grpc-server + package
#   test           the Go suite, with the test binary as a fake ds4-server
#                  and ds4, and upstream's source for the error texts it
#                  relies on

# Upstream pin. .github/workflows/bump_deps.yaml rewrites every line that
# holds this variable's name followed by its assignment, so only the
# assignment below spells it that way.
DS4_VERSION?=dd23541a2df726dae82fbba1cbb4fb233a6e5f02
DS4_REPO?=https://github.com/antirez/ds4
DS4_SRC=sources/ds4

BUILD_TYPE?=
UNAME_S:=$(shell uname -s)
UNAME_M:=$(shell uname -m)

# nvcc must be told the target architecture explicitly for a cublas build, and
# this is not a tuning knob. Upstream's Makefile leaves CUDA_ARCH empty, and
# nvcc with no -arch at all compiles the kernels as JIT'd PTX for its default
# architecture. On GB10 (sm_121) that silently produced corrupt inference
# output above a ~128-token prefill batch and ~77x slower prefill (4.21 t/s vs
# 325.70 t/s, measured on the same box with the same model). No CI runner has
# a GPU, so `native` has nothing to enumerate there.
#
# Upstream's CUDA_ARCH takes a SINGLE value (see its sm_120/sm_121 special cases
# and the `-arch=$(CUDA_ARCH)` fallback), so it cannot express the fat binary
# these images need. NVCC_ARCH_FLAGS is overridden instead: a command-line
# assignment wins over the `:=` in upstream's Makefile, and its NVCCFLAGS
# expands whatever we pass.
#
# The architecture lists are copied from backend/go/vllm-cpp/Makefile rather
# than invented, so the two CUDA images cover the same GPUs: amd64 datacenter +
# consumer, and l4t/arm64 covering Orin (87), Thor (110) and GB10 (121a).
#
# -DDS4_CUDA_HAVE_MXF4=1 is deliberately NOT set. Upstream only defines it for
# single-arch sm_120/sm_121 builds and guards the code with a plain #ifdef
# rather than __CUDA_ARCH__, so it cannot be combined with older archs in one
# fat binary. It gates an optional MXFP4 indexer fast path whose #ifndef branch
# returns 0 and falls back to the generic path, so omitting it costs some speed
# on GB10, not correctness. Revisit if upstream adds __CUDA_ARCH__ guards.
#
# An EMPTY CUDA_MAJOR_VERSION means a local developer build, not CI: fall back
# to upstream's own `native` handling, which needs a GPU present but is what a
# developer building on their own machine wants. Both variables are `?=` so an
# explicit value on the command line always wins.
CUDA_MAJOR_VERSION ?=
ifeq ($(BUILD_TYPE),cublas)
ifeq ($(CUDA_MAJOR_VERSION),13)
ifeq ($(UNAME_M),aarch64)
    DS4_NVCC_ARCH_FLAGS ?= -gencode arch=compute_87,code=sm_87 \
                           -gencode arch=compute_90a,code=sm_90a \
                           -gencode arch=compute_100a,code=sm_100a \
                           -gencode arch=compute_110,code=sm_110 \
                           -gencode arch=compute_121a,code=sm_121a
else
    DS4_NVCC_ARCH_FLAGS ?= -gencode arch=compute_80,code=sm_80 \
                           -gencode arch=compute_86,code=sm_86 \
                           -gencode arch=compute_89,code=sm_89 \
                           -gencode arch=compute_90a,code=sm_90a \
                           -gencode arch=compute_100a,code=sm_100a \
                           -gencode arch=compute_103a,code=sm_103a \
                           -gencode arch=compute_120a,code=sm_120a \
                           -gencode arch=compute_121a,code=sm_121a
endif
    DS4_ARCH_MAKEVARS := NVCC_ARCH_FLAGS="$(DS4_NVCC_ARCH_FLAGS)"
else ifeq ($(CUDA_MAJOR_VERSION),)
    # Local build: let upstream resolve the host GPU.
    DS4_ARCH_MAKEVARS := CUDA_ARCH=native
else
    $(error CUDA_MAJOR_VERSION=$(CUDA_MAJOR_VERSION) has no architecture list here (13 does). Leave it empty for a native build, or pass DS4_NVCC_ARCH_FLAGS explicitly.)
endif
endif

# Upstream's goals for this build. On Linux its `ds4 ds4-server` are the CUDA
# build and `cpu` the CPU one; on Darwin `ds4 ds4-server` are the Metal build.
ifeq ($(BUILD_TYPE),cublas)
    DS4_GOALS := ds4 ds4-server $(DS4_ARCH_MAKEVARS)
else ifeq ($(UNAME_S),Darwin)
    DS4_GOALS := ds4 ds4-server
else
    DS4_GOALS := cpu
endif

.PHONY: grpc-server engine-source engine build package test clean purge

grpc-server:
	CGO_ENABLED=0 $(GOCMD) build -ldflags "$(LD_FLAGS)" -tags "$(GO_TAGS)" -o grpc-server ./

# Clones upstream at the pin unless the clone is already there, and fails
# when the checkout is any other commit.
engine-source:
	@set -e; \
	if [ "$$(git -C $(DS4_SRC) rev-parse HEAD 2>/dev/null)" != "$(DS4_VERSION)" ]; then \
	  rm -rf $(DS4_SRC); mkdir -p $(DS4_SRC); \
	  git -C $(DS4_SRC) init -q; \
	  git -C $(DS4_SRC) remote add origin $(DS4_REPO); \
	  git -C $(DS4_SRC) fetch -q --depth 1 origin $(DS4_VERSION); \
	  git -C $(DS4_SRC) checkout -q FETCH_HEAD; \
	fi; \
	got=$$(git -C $(DS4_SRC) rev-parse HEAD); \
	if [ "$$got" != "$(DS4_VERSION)" ]; then echo "ds4: $(DS4_SRC) is at $$got, expected $(DS4_VERSION)" >&2; exit 1; fi

# Plain `make` below, not $(MAKE): Dockerfile.golang probes `make -n engine`,
# which would run a $(MAKE) line.
engine: engine-source
	make -C $(DS4_SRC) $(DS4_GOALS)
	cp -f $(DS4_SRC)/ds4-server $(DS4_SRC)/ds4 ./

package:
	bash package.sh

build: engine grpc-server package

test: engine-source
	DS4_SOURCE=$(CURDIR)/$(DS4_SRC) CGO_ENABLED=0 $(GOCMD) test ./...

clean:
	rm -rf grpc-server ds4-server ds4 package

# Also drops upstream's source.
purge: clean
	rm -rf sources
