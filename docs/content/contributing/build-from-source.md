+++
disableToc = false
title = "Build LocalAI"
icon = "model_training"
weight = 20
aliases = ["/basics/build/"]
+++


## Build

LocalAI can be built as a container image or as a single, portable binary. Note that some model architectures might require Python libraries, which are not included in the binary.

LocalAI's extensible architecture allows you to add your own backends, which can be written in any language, and as such the container images contains also the Python dependencies to run all the available backends (for example, in order to run backends like __Diffusers__ that allows to generate images and videos from text).

This section contains instructions on how to build LocalAI from source.

### Build LocalAI locally

#### Requirements

In order to build LocalAI locally, you need the following requirements:

- Golang >= 1.21
- GCC
- GRPC

To install the dependencies follow the instructions below:

{{< tabs >}}
{{% tab title="Apple" %}}

To build pure-Go backend hosts that load Metal libraries, use Go 1.27 or later on macOS 13 or later.
Go 1.27 records macOS SDK 26.2 in internally linked executables, which enables modern Metal APIs in these hosts.
Rebuild the affected backend after upgrading Go. Rebuilding only `local-ai` does not update installed backend executables.

Install `xcode` from the App Store

```bash
brew install go protobuf protoc-gen-go protoc-gen-go-grpc wget
```

{{% /tab %}}
{{% tab title="Debian" %}}

```bash
apt install golang make protobuf-compiler-grpc
```

After you have golang installed and working, you can install the required binaries for compiling the golang protobuf components via the following commands

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@1958fcbe2ca8bd93af633f11e97d44e567e945af

```

{{% /tab %}}
{{% tab title="openSUSE" %}}

```bash
zypper install go make protobuf-devel protoc-gen-go-grpc
```

After you have golang installed and working, you can install the required binaries for compiling the golang protobuf components via the following commands

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@1958fcbe2ca8bd93af633f11e97d44e567e945af

```

{{% /tab %}}
{{% tab title="From source" %}}

```bash
make build
```

{{% /tab %}}
{{< /tabs >}}

#### Build
To build LocalAI with `make`:

```
git clone https://github.com/mudler/LocalAI
cd LocalAI
make build
```

This should produce the binary `local-ai`

### Container image

Requirements:

- Docker or podman, or a container engine

In order to build the `LocalAI` container image locally you can use `docker`, for example:

```
docker build -t localai .
docker run localai
```

#### Faster local rebuilds

Use the same BuildKit builder for successive `docker build` or
`docker compose build` runs. The root Dockerfile caches Go module downloads,
compiled Go packages and npm downloads on that builder. A source edit can
rerun `make build` while Go reuses unchanged packages. The compiled package
cache is separate for each target architecture and `BUILD_TYPE`.

The first build fills the caches. Switching builders or pruning the build
cache can make the next build slower. These caches stay out of the runtime
image and need no Compose volumes. Docker builds the React UI from source,
so you can edit the UI and rebuild the image without running npm on the host.

To compare builds, run `docker build --progress=plain -t localai .`, edit a
source file, then run the same command again. Check the time for `make build`
and the number of `go: downloading` lines. An unchanged build can skip the
whole step through Docker's layer cache.

#### Choosing the ROCm release for `hipblas` builds

For `BUILD_TYPE=hipblas` the ROCm release comes from the base image, and the
build installs the ROCm BLAS development packages from the base image's apt
repository. Both are build arguments of the main `Dockerfile`,
`backend/Dockerfile.python`, `backend/Dockerfile.golang` and the builders that
run `.docker/install-base-deps.sh` (`backend/Dockerfile.base-grpc-builder`,
`backend/Dockerfile.llama-cpp` and its siblings):

| Build argument | Default | Meaning |
|---|---|---|
| `BASE_IMAGE` | `rocm/dev-ubuntu-24.04:10.1.0-full` in CI | Image that provides ROCm and its apt repository |
| `ROCM_PACKAGES` | `amdrocm-blas-dev10.1` | Packages installed when `BUILD_TYPE=hipblas` and `SKIP_DRIVERS=false` |

The defaults are for ROCm 10.1, which ships from AMD's repository
`stable.repo.amd.com/rocm/core`. There, the hipBLAS, rocBLAS and hipBLASLt
headers are in one package, `amdrocm-blas-dev<version>`. The `10.1.0-full`
image already contains them, so the install step changes nothing there; it
matters for a slimmer base that only has AMD's apt source configured.

Two Dockerfiles use a different default:

- `backend/Dockerfile.audio-cpp` also needs the hipCUB headers and installs
  `amdrocm-blas-dev10.1 amdrocm-ccl-dev10.1`.
- `backend/Dockerfile.python` stays on ROCm 7.2.1 (`rocm/dev-ubuntu-24.04:7.2.1`
  with `hipblas-dev hipblaslt-dev rocblas-dev`). The Python backends get their
  GPU code from the ROCm PyTorch wheels in `requirements-hipblas.txt`, and
  PyTorch does not publish ROCm 10.1 wheels yet.

To build against ROCm 7.x, set both arguments together. ROCm 7.x uses the
older package names:

```
docker build \
  --build-arg BUILD_TYPE=hipblas \
  --build-arg BASE_IMAGE=rocm/dev-ubuntu-24.04:7.2.1 \
  --build-arg ROCM_PACKAGES="hipblas-dev hipblaslt-dev rocblas-dev" \
  -t localai:hipblas-rocm7 .
```

The `make docker` and `make docker-build-<backend>` targets forward
`BASE_IMAGE` and, when set, `ROCM_PACKAGES`:

```
make BUILD_TYPE=hipblas BASE_IMAGE=rocm/dev-ubuntu-24.04:7.2.1 \
  ROCM_PACKAGES="hipblas-dev hipblaslt-dev rocblas-dev" docker-build-whisper
```

ROCm 7.x and 10.x lay out `/opt/rocm` differently: 10.x installs into
`/opt/rocm/core-<version>/` and has no `/opt/rocm/llvm`. The builds run
`.docker/rocm-compat-links.sh`, which adds `/opt/rocm/llvm` (the backend
Makefiles compile with `/opt/rocm/llvm/bin/clang++`) and links
`/usr/lib/libomp.so` on both layouts.

An empty `ROCM_PACKAGES` installs nothing, for a base image that already ships
the ROCm development packages. Unlike `SKIP_DRIVERS=true`, the image is still
marked as an AMD image, so meta backends resolve to their ROCm variants.

CI builds the ROCm 10.1 defaults, and ROCm 7.2.1 for the Python backends.

## Example: Build on mac

Building on Mac (M1, M2 or M3) works, but you may need to install some prerequisites using `brew`. 

The below has been tested by one mac user and found to work. Note that this doesn't use Docker to run the server:

Install `xcode` from the Apps Store (needed for metalkit)

```
brew install abseil cmake go grpc protobuf wget protoc-gen-go protoc-gen-go-grpc

git clone https://github.com/mudler/LocalAI.git

cd LocalAI

make build

wget https://huggingface.co/TheBloke/phi-2-GGUF/resolve/main/phi-2.Q2_K.gguf -O models/phi-2.Q2_K

cp -rf prompt-templates/ggml-gpt4all-j.tmpl models/phi-2.Q2_K.tmpl

./local-ai backends install llama-cpp

./local-ai --models-path=./models/ --debug=true

curl http://localhost:8080/v1/models

curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
     "model": "phi-2.Q2_K",
     "messages": [{"role": "user", "content": "How are you?"}],
     "temperature": 0.9 
   }'
```

### Troubleshooting mac

- If you encounter errors regarding a missing utility metal, install `Xcode` from the App Store.

- After the installation of Xcode, if you receive a xcrun error `'xcrun: error: unable to find utility "metal", not a developer tool or in PATH'`. You might have installed the Xcode command line tools before installing Xcode, the former one is pointing to an incomplete SDK.

```
xcode-select --print-path

sudo xcode-select --switch /Applications/Xcode.app/Contents/Developer
```

- If completions are slow, ensure that `gpu-layers` in your model yaml matches the number of layers from the model in use (or simply use a high number such as 256).

- If you get a compile error: `error: only virtual member functions can be marked 'final'`, reinstall all the necessary brew packages, clean the build, and try again.

```
brew reinstall go grpc protobuf wget

make clean

make build
```

## Build backends

LocalAI have several backends available for installation in the backend gallery. The backends can be also built by source. As backends might vary from language and dependencies that they require, the documentation will provide generic guidance for few of the backends, which can be applied with some slight modifications also to the others.

### Manually

Typically each backend include a Makefile which allow to package the backend.

In the LocalAI repository, for instance you can build a backend by doing:

```
git clone https://github.com/mudler/LocalAI.git

make -C LocalAI/backend/python/vllm
```

### With Docker

Building with docker is simpler as abstracts away all the requirement, and focuses on building the final OCI images that are available in the gallery. This allows for instance also to build locally a backend and install it with LocalAI. You can refer to [Backends](https://localai.io/backends/) for general guidance on how to install and develop backends.

In the LocalAI repository, you can build a backend by doing:

```
git clone https://github.com/mudler/LocalAI.git

make docker-build-<backend-name>
```

Note that `make` is only by convenience, in reality it just runs a simple `docker` command as:

```bash
docker build --build-arg BUILD_TYPE=$(BUILD_TYPE) --build-arg BASE_IMAGE=$(BASE_IMAGE) -t local-ai-backend:<backend-name> -f LocalAI/backend/Dockerfile.golang --build-arg BACKEND=<backend-name> .               
```

Note:

- BUILD_TYPE can be either: `cublas`, `hipblas`, `sycl_f16`, `sycl_f32`, `metal`.
- BASE_IMAGE is tested on `ubuntu:24.04` (and defaults to it) and `intel/oneapi-basekit:2025.3.2-0-devel-ubuntu24.04` for intel/sycl

#### vLLM on CUDA 13 with a vLLM build newer than the pinned release

The CUDA 13 `vllm` backend installs the vLLM release pinned in
`backend/python/vllm/requirements-cublas13-after.txt`. When a model needs vLLM code that is not
in a release yet, pass `VLLM_CUBLAS13_SPEC` with a pip requirement (a version pin or a wheel URL,
for example a commit wheel from `https://wheels.vllm.ai/<commit>/`); it is installed instead of the
pinned release, with torch from the cu130 index. Empty (the default) keeps the pinned release.

```bash
docker build -f backend/Dockerfile.python \
  --build-arg BACKEND=vllm --build-arg BUILD_TYPE=cublas \
  --build-arg CUDA_MAJOR_VERSION=13 --build-arg CUDA_MINOR_VERSION=0 \
  --build-arg VLLM_CUBLAS13_SPEC="https://wheels.vllm.ai/<commit>/<wheel>.whl" \
  -t local-ai-backend:cuda13-vllm-custom .
```

Install the image with `POST /api/backends/install-external` (for a local image, save it with
`docker save` and pass `ocifile:///path/to/image.tar` as `uri`, plus a `name`), then reference
that name as `backend:` in the model config.
