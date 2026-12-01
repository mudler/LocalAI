#!/bin/bash
set -e

PYTHON_VERSION="3.12"
PYTHON_PATCH="12"
PY_STANDALONE_TAG="20251120"

backend_dir=$(dirname $0)
if [ -d $backend_dir/common ]; then
    source $backend_dir/common/libbackend.sh
else
    source $backend_dir/../common/libbackend.sh
fi

# Handle l4t build profiles (Python 3.12, pip fallback) if needed.
# Since PyTorch 2.11 (April 2026) PyPI ships aarch64 + cu130 manylinux wheels
# directly for torch/torchvision/torchaudio and an aarch64 vllm wheel pinned
# to that torch, so the jetson-ai-lab mirror is no longer needed.
# https://pytorch.org/blog/vllm-and-pytorch-work-together-to-improve-the-developer-experience-on-aarch64/
if [ "x${BUILD_PROFILE}" == "xl4t13" ]; then
  PYTHON_VERSION="3.12"
  PYTHON_PATCH="12"
  PY_STANDALONE_TAG="20251120"
fi

if [ "x${BUILD_PROFILE}" == "xl4t12" ]; then
    USE_PIP=true
fi

# backend.py targets the vllm-omni API of v0.14.0rc1: it imports
# vllm_omni.utils.platform_utils and passes stage_configs_path to Omni. Later
# releases removed both, so an unpinned clone of main breaks the backend at
# import or load time (mudler/LocalAI#11972). v0.14.0rc1 is built against
# vllm 0.14.0, so vllm is pinned to that release on every build path. Bump
# both together, and only after backend.py has been ported to the new API.
VLLM_OMNI_VERSION="v0.14.0rc1"
VLLM_VERSION="0.14.0"

# Install base requirements first
installRequirements

# Install vllm based on build type, at the release vllm-omni is built against.
if [ "x${BUILD_TYPE}" == "xhipblas" ]; then
    # ROCm
    if [ "x${USE_PIP}" == "xtrue" ]; then
        pip install vllm==${VLLM_VERSION} --extra-index-url https://wheels.vllm.ai/rocm/${VLLM_VERSION}/rocm700
    else
        uv pip install vllm==${VLLM_VERSION} --extra-index-url https://wheels.vllm.ai/rocm/${VLLM_VERSION}/rocm700
    fi
elif [ "x${BUILD_PROFILE}" == "xcublas13" ] || [ "x${BUILD_PROFILE}" == "xl4t13" ]; then
    # cublas13 (x86_64) and l4t13 (aarch64). The PyPI vllm 0.14.0 wheel is
    # built against CUDA 12, so take the cu130 wheel from vLLM's per-release
    # index (it carries x86_64 and aarch64 builds) and its torch 2.9.1 from the
    # cu130 PyTorch index. unsafe-best-match lets uv weigh these indexes with
    # PyPI, so the +cu130 builds win over the CUDA 12 ones.
    if [ "x${USE_PIP}" == "xtrue" ]; then
        pip install vllm==${VLLM_VERSION} \
            --extra-index-url https://wheels.vllm.ai/${VLLM_VERSION}/cu130 \
            --extra-index-url https://download.pytorch.org/whl/cu130
    else
        uv pip install vllm==${VLLM_VERSION} \
            --extra-index-url https://wheels.vllm.ai/${VLLM_VERSION}/cu130 \
            --extra-index-url https://download.pytorch.org/whl/cu130 \
            --index-strategy unsafe-best-match
    fi
elif [ "x${BUILD_TYPE}" == "xcublas" ] || [ "x${BUILD_TYPE}" == "x" ]; then
    # cuda12 / CPU
    if [ "x${USE_PIP}" == "xtrue" ]; then
        pip install vllm==${VLLM_VERSION} --torch-backend=auto
    else
        uv pip install vllm==${VLLM_VERSION} --torch-backend=auto
    fi
else
    echo "Unsupported build type: ${BUILD_TYPE}" >&2
    exit 1
fi

# Clone and install vllm-omni from source, at the pinned release.
if [ ! -d vllm-omni ]; then
    git clone --depth 1 --branch "${VLLM_OMNI_VERSION}" https://github.com/vllm-project/vllm-omni.git
fi

cd vllm-omni/

# fa3-fwd ships no aarch64 wheels and there is no source distribution, so on
# aarch64 (e.g. l4t13 / SBSA cu130) it is unsatisfiable. Drop it before
# resolving: vllm-omni does not hard-require the fused FA3 kernel at import
# time on Jetson/SBSA targets. v0.14.0rc1 lists it in pyproject.toml; later
# releases moved it to requirements/cuda.txt.
if [ "$(uname -m)" = "aarch64" ]; then
    if [ -f requirements/cuda.txt ]; then
        sed -i '/^fa3-fwd[[:space:]]*==/d' requirements/cuda.txt
    fi
    if [ -f pyproject.toml ]; then
        sed -i '/^[[:space:]]*"fa3-fwd[^"]*",/d' pyproject.toml
    fi
fi
# Regular (non-editable) install so the package lives in the venv site-packages.
# An editable finder records this builder source path, which breaks after the
# backend is copied out of the image (mudler/LocalAI#9162).
if [ "x${USE_PIP}" == "xtrue" ]; then
    pip install ${EXTRA_PIP_INSTALL_FLAGS:-} .
else
    uv pip install ${EXTRA_PIP_INSTALL_FLAGS:-} .
fi

cd ..

# vllm-omni lands after installRequirements has already generated the protobuf
# stubs, and it re-resolves the protobuf runtime as it installs. Regenerate now
# that the dependency set is final, so the stubs cannot be newer than the runtime
# that ships. Same failure mode as mudler/LocalAI#10718.
runProtogen
