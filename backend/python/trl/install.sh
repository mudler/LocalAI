#!/bin/bash
set -e

backend_dir=$(dirname $0)
if [ -d $backend_dir/common ]; then
    source $backend_dir/common/libbackend.sh
else
    source $backend_dir/../common/libbackend.sh
fi

EXTRA_PIP_INSTALL_FLAGS+=" --upgrade"
# --index-strategy is a uv-only flag. The darwin/MPS build installs with pip
# (USE_PIP=true in scripts/build/python-darwin.sh), which rejects it. Only add
# it when uv is the installer, keeping the Linux/CUDA resolution unchanged.
if [ "x${USE_PIP:-}" != "xtrue" ]; then
    EXTRA_PIP_INSTALL_FLAGS+=" --index-strategy=unsafe-first-match"
fi

# ROCm: PyTorch's own index has no ROCm 10.1 wheels, but AMD publishes them on
# stable.repo.amd.com/rocm/whl-next (the index AMD's ROCm 10 containers carry as
# PIP_EXTRA_INDEX_URL), with one device package per GPU arch selected through
# the torch[device-gfx<arch>] extra. Install torch in its own step first: uv
# aborts on that index's 403-for-missing-package answers, so the PyPI-only
# packages (trl, peft, datasets, ...) must not be resolved there. PyPI stays as
# an extra index because the portable CPython 3.10 needs numpy from it.
# requirements-hipblas.txt pins the same +rocm10.1.0 version, so the --upgrade
# pass in installRequirements cannot swap it for a PyPI (CUDA) build.
if [ "x${BUILD_PROFILE}" == "xhipblas" ]; then
    # Arch from the build (AMDGPU_TARGETS); default gfx1151, the arch this was
    # validated on. The torch[device-...] extra takes one arch.
    _gpu_arch="${AMDGPU_TARGETS:-gfx1151}"; _gpu_arch="${_gpu_arch%%;*}"; _gpu_arch="${_gpu_arch%% *}"
    ensureVenv
    uv pip install --index-url https://stable.repo.amd.com/rocm/whl-next \
        --extra-index-url https://pypi.org/simple --index-strategy unsafe-best-match \
        "torch[device-${_gpu_arch}]==2.12.0+rocm10.1.0"
fi
installRequirements

# Fetch convert_hf_to_gguf.py and gguf package from the same llama.cpp version
LLAMA_CPP_CONVERT_VERSION="${LLAMA_CPP_CONVERT_VERSION:-master}"
CONVERT_SCRIPT="${EDIR}/convert_hf_to_gguf.py"
if [ ! -f "${CONVERT_SCRIPT}" ]; then
    echo "Downloading convert_hf_to_gguf.py from llama.cpp (${LLAMA_CPP_CONVERT_VERSION})..."
    curl -L --fail --retry 3 \
        "https://raw.githubusercontent.com/ggml-org/llama.cpp/${LLAMA_CPP_CONVERT_VERSION}/convert_hf_to_gguf.py" \
        -o "${CONVERT_SCRIPT}" || echo "Warning: Failed to download convert_hf_to_gguf.py. GGUF export will not be available."
fi

# Install gguf package from the same llama.cpp commit to keep them in sync
GGUF_PIP_SPEC="gguf @ git+https://github.com/ggml-org/llama.cpp@${LLAMA_CPP_CONVERT_VERSION}#subdirectory=gguf-py"
echo "Installing gguf package from llama.cpp (${LLAMA_CPP_CONVERT_VERSION})..."
if [ "x${USE_PIP:-}" == "xtrue" ]; then
    pip install "${GGUF_PIP_SPEC}" || {
        echo "Warning: Failed to install gguf from llama.cpp commit, falling back to PyPI..."
        pip install "gguf>=0.16.0"
    }
else
    uv pip install "${GGUF_PIP_SPEC}" || {
        echo "Warning: Failed to install gguf from llama.cpp commit, falling back to PyPI..."
        uv pip install "gguf>=0.16.0"
    }
fi

# The stubs generated at the end of installRequirements were built against the
# protobuf runtime as it stood before the installs above, which resolve their own
# dependencies and can move that runtime. Regenerate now that the dependency set
# is final, so the gencode stamped into backend_pb2.py cannot be newer than the
# runtime that ships. Same failure mode as mudler/LocalAI#10718; runProtogen
# clears the previous stubs first, so this is idempotent.
runProtogen
