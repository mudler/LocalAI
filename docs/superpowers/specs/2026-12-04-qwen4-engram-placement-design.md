# Place the bundled Qwen4 engram under memory pressure

## Scope

The llama.cpp backend should run a Qwen4 GGUF without a custom YAML recipe when the engram alone prevents the requested configuration from fitting. Do not select a different quantization, create a sidecar, change context length, or modify speculative decoding.

**Scope expansion (owner decision).** Apply this fallback to every bundled per-layer table the pinned loader marks for lazy reading, not only Qwen4. The GGUF directory identifies candidates; the no-allocation loader decision is authoritative. Do not infer eligibility from architecture or tensor name alone. Cover a non-Qwen eligible model and an unrelated negative; Qwen4 remains the real-model acceptance fixture.

## Decision before loading weights

Read the GGUF architecture and tensor metadata across its shards. Identify the bundled `per_layer_token_embd.weight` tensor and use its stored byte size, not the size of the shard. Do not read the tensor payload to measure it.

Compare two placements using the existing fit estimates for the requested context, KV cache, runtime buffers, and memory reserve. Keep discrete GPU and host budgets separate. Count shared memory only once. Respect container memory limits where available.

- If normal placement fits, keep it.
- If normal placement does not fit, evaluate a CPU file mapping for the engram. Choose it only if the rest fits with working headroom and the backend supports lazy mmap. Apply the tensor override before loading weights. The operating system controls which pages stay resident; this is not a hard RAM cap.
- If neither placement fits, or metadata or budgets are unavailable, leave the existing fit path in control. Do not advertise a successful fit.
- Preserve explicit settings, including a replacement PLE, a matching placement override, and loading or locking options that conflict with lazy mmap. Do not enable lazy loading for unrelated models.

Report the table size, selected policy, and reason at load time. Say “file-backed,” not “SSD”: LocalAI does not choose the storage device.

## Verification

Use synthetic split-GGUF metadata to test detection and quantized size without distributing weights. Test both sides of the fit boundary, insufficient memory even without the table, unknown budgets, shared memory, unsupported builds, overrides, and unrelated architectures.

Exercise a real split Qwen4 model under a constrained memory budget. Compare automatic placement with the explicit lazy-mmap recipe at the same context and prompt. Verify inference, tensor placement, peak memory, and cold versus warm prompt latency. Repeat with ample memory and verify the backend does not force the file-backed path. A startup log alone does not establish that the loader avoided eagerly touching the table.
