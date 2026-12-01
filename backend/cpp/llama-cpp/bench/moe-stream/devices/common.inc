# Shared arm definitions, sourced by the device profiles. Each ARM_<name> is a
# command line that starts an OpenAI-compatible server on $HOST:$PORT. Values
# are expanded when the arm starts, so the profile and the command line can set
# the variables after this file is sourced.
#
#   LLAMA_BIN_BASE  llama.cpp build without the streaming patches (the baseline)
#   LLAMA_BIN       llama.cpp build with the streaming patches
#   MODEL           first GGUF shard; the other shards sit next to it
#   CTX             context size
#   LLAMA_ARGS      extra arguments for every llama-server arm
#   DEV_CACHE_MIB   device tier of the MoE cache (upstream --moe-cache-mib)
#   HOST_CACHE_MIB  host tier read from the GGUF files (--moe-cache-host-mib, 0080)
#   STRATA_CMD      command that starts Strata's OpenAI server, or a LocalAI
#                   instance with the strata backend, on $HOST:$PORT
CTX=8192
LLAMA_ARGS=""
_LS='--host $HOST --port $PORT -c $CTX -np 1 --no-webui $LLAMA_ARGS'

# plain llama.cpp: experts on the CPU, read through mmap from the page cache
ARM_mmap='$LLAMA_BIN_BASE/llama-server -m $MODEL -ngl 99 --cpu-moe --no-repack --no-host '$_LS
# llama.cpp with all layers on the GPU and mmap (the GPU backend maps or copies what it can)
ARM_mmapgpu='$LLAMA_BIN_BASE/llama-server -m $MODEL -ngl 99 --no-repack '$_LS
# the same plain mmap arm on the patched build: must equal "mmap" (patches off)
ARM_mmapp0='$LLAMA_BIN/llama-server -m $MODEL -ngl 99 --cpu-moe --no-repack --no-host '$_LS
# upstream MoE cache (device tier only), experts on the CPU otherwise
ARM_devcache='$LLAMA_BIN/llama-server -m $MODEL -ngl 99 --moe-cache-mib $DEV_CACHE_MIB --no-repack --no-host '$_LS
# 0080: device tier plus a host tier read from the GGUF files
ARM_hostcache='$LLAMA_BIN/llama-server -m $MODEL -ngl 99 --moe-cache-mib $DEV_CACHE_MIB --moe-cache-host-mib $HOST_CACHE_MIB --no-repack '$_LS
# CPU-only llama.cpp
ARM_cpummap='$LLAMA_BIN_BASE/llama-server -m $MODEL -ngl 0 --no-repack '$_LS
ARM_cpummapp0='$LLAMA_BIN/llama-server -m $MODEL -ngl 0 --no-repack '$_LS
ARM_strata='$STRATA_CMD'
READY_strata=${READY_strata:-/v1/models}
