#!/bin/sh
# cpu-source-hash.sh [TREE]: print one hash of the ggml sources that the CPU backend is
# compiled from. The image build compiles the CPU variants in a stage of their own
# (.docker/llama-cpp-cpu-variants.sh). The Makefile compares the hash of that stage with
# the one of its own tree, so an image cannot ship variants without the patch series.
set -eu
cd "${1:-llama.cpp}/ggml"
find include src -type f ! -name '*.orig' \( -path 'include/*' -o -path 'src/ggml-cpu/*' -o -path 'src/localai-ext/*' -o ! -path 'src/*/*' \) \
  | LC_ALL=C sort | tr '\n' '\0' | xargs -0 sha256sum | sha256sum | cut -d' ' -f1
