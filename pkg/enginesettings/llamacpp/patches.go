package llamacpp

import es "github.com/mudler/LocalAI/pkg/enginesettings"

// PatchSwitch is a runtime switch of one of LocalAI's llama.cpp patches. The
// patched llama.cpp reads the environment variable once per process; the
// backend (grpc-server.cpp, patch_switches.h) sets it from the model option
// before it loads the model, unless the variable is already set. So a model
// can turn a patch off to compare it with upstream llama.cpp.
//
// Adding a switch: one entry here, with its speed row, whether it changes the
// output and the measured line, one in patch_switches.h, the option and the
// variable in the row of the patch in PATCHES.md, the hint translations of the
// model editor, and one row in the switches table of
// docs/content/models/engine-settings.md.
type PatchSwitch struct {
	// Option is the model option, for example "localai_metal_moe_fewrow".
	Option string
	// Env is the variable the patch reads.
	Env string
	// OffValue is what the option "false" writes to Env, when it is not "0".
	// The option "true" always writes "1".
	OffValue string
	// Patch is the file name in backend/cpp/llama-cpp/patches.
	Patch string
	// Default is what the patch does when the variable is unset.
	Default PatchDefault
	// Hardware is the hardware the patch changes, as the vendor and the
	// software stack, then the generations when it is not all of them. Elsewhere
	// the switch does nothing.
	Hardware string
	// Doc says in one line what the patch does and what it measured.
	Doc string
	// Row is the speed row of the quick setup the switch belongs to, or
	// empty for a switch that is only in the list of single switches (the
	// ones for one kind of hardware, which Automatic handles).
	Row string
	// ChangesOutput is true unless a measurement in PATCHES.md shows the
	// same output. Where that evidence is missing it stays true.
	ChangesOutput bool
	// Quality is one measured line about the change of the output. It is set
	// exactly when ChangesOutput is true, and only with numbers the patch
	// notes record.
	Quality string
	// Maximum is true when the Maximum level of the row can turn the switch
	// on, where Automatic leaves it to the hardware. The backend turns it on
	// only on the device class where its Maximum effect was measured
	// (device_rules.h). Only for a switch that ChangesOutput.
	Maximum bool
}

// The speed rows of the quick setup, by what a person feels. A row with no
// switch is not offered, so there is no row for the time to first word until a
// switch is measured to serve it.
const (
	// RowPrompts is reading the prompt faster.
	RowPrompts = "prompts"
	// RowReplies is writing the reply faster.
	RowReplies = "replies"
	// RowLargerThanMemory is running a model that does not fit in memory.
	RowLargerThanMemory = "larger_than_memory"
)

// PatchDefault is what a patch does when its model option and its variable
// are unset.
type PatchDefault string

const (
	// PatchOn runs the patch. The option "false" turns it off.
	PatchOn PatchDefault = "on"
	// PatchOff runs the upstream code. The option "true" turns the patch on.
	PatchOff PatchDefault = "off"
	// PatchAuto runs the patch only where it measured faster, and the
	// upstream code elsewhere. The option "true" runs it everywhere it
	// supports, and "false" runs the upstream code everywhere.
	PatchAuto PatchDefault = "auto"
)

// PatchSwitches lists the runtime switches of LocalAI's llama.cpp patches.
var PatchSwitches = []PatchSwitch{
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "Tiles are summed in another order, so the last digits differ; in one Qwen4 test on an RTX 5090 only 2 of 18 greedy replies matched.",
		Option:  "localai_mmq_stream_k_order", Env: "LLAMA_LOCALAI_MMQ_STREAM_K_ORDER",
		Patch: "0010-cuda-mmq-stream-k-column-order.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt processing: when a quantized matmul has more tiles than GPU blocks, the column tiles are walked outermost, so blocks that read the same weight rows share them in L2. Backport of an open llama.cpp pull request. Auto runs it only on GB10, where prompt processing was 2% to 13% faster at micro-batch 256 and 512. On runs it on every NVIDIA GPU, where published runs on discrete cards show losses. Off runs the upstream code. Results differ slightly between the two orders.",
	},
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "A different tile width; in one test on an RTX 5090 a 63-token prompt gave the same reply, and longer prompts matched for the first 20 and 61 tokens.",
		Option:  "localai_fa_ncols2", Env: "LLAMA_LOCALAI_FA_NCOLS2",
		Patch: "0012-cuda-fa-mma-ncols2-head-padding.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt processing from 32 tokens up for models whose attention head groups pad badly (5 or 6 query heads per KV head, for example): flash attention picks the tile width with the least padding. Backport of an open llama.cpp pull request. Auto runs it only on GB10, where Qwen3-14B prompt processing was 11% to 13% faster. On runs it on every NVIDIA GPU, where its author reports some batch sizes and masks at about half speed on a discrete card. Off runs the upstream code.",
	},
	{
		Row:    RowReplies,
		Option: "localai_pdl_stage", Env: "LLAMA_LOCALAI_PDL_STAGE",
		Patch: "0014-cuda-mmvq-pdl-weight-staging.patch", Default: PatchOn, Hardware: "NVIDIA CUDA, Hopper and newer",
		Doc: "The quantized mat-vec kernel prefetches its weights into L2 before it waits for the previous kernel. " +
			"Decode 3% to 14% faster on GB10 and about 6% on Thor, with identical results.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "Mean KL 0.012 against the old path and the same top token at about 96% of positions, the size of a batch-shape change (Qwen4-35B-A3B).",
		Option:  "localai_mmq_few_start", Env: "LLAMA_LOCALAI_MMQ_FEW_START",
		Patch: "0015-cuda-mmq-few-start.patch", Default: PatchOn, Hardware: "NVIDIA GB10 and Thor",
		Doc: "With 2 to 8 tokens in a step (decoding sequences or a verify window), quantized matmuls move from the mat-vec kernel to the few-row MMQ kernel at the column count that measured fastest on each GPU. " +
			"GB10: Qwen3-8B and Llama-3.1-8B Q4_K_M decoded 4% faster with 2 streams. Thor: 12% faster with 2 streams and 28% with 3.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "No comparison of its output with the upstream kernel is recorded.",
		Option:  "localai_moe_group_small", Env: "LLAMA_LOCALAI_MOE_GROUP_SMALL",
		Patch: "0016-cuda-mmvq-moe-group-small.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "MoE models with 2 to 8 tokens in a step: each expert is read once for all the tokens routed to it. " +
			"Auto runs it only for MXFP4 and Q5_0 experts on GB10, where gpt-oss-20b decoded 6.5% to 12.3% faster with 4 to 8 streams. " +
			"On runs it for every supported type on every GPU, which was slower on Thor. Off runs the upstream code.",
	},
	{
		Option: "localai_drop_page_cache", Env: "LLAMA_LOCALAI_DROP_PAGE_CACHE",
		Patch: "0020-drop-page-cache-after-load.patch", Default: PatchOn, Hardware: "Linux, GPU that shares memory with the CPU",
		Doc: "On a GPU that shares memory with the CPU, a model that is read from its file leaves a second copy of the weights in the page cache. " +
			"This drops that copy while the model loads, so the weights take their memory once and a bigger model or context fits. " +
			"Speed does not change. Loading the same model again reads the file from disk.",
	},
	{
		Row:    RowReplies,
		Option: "localai_fast_sample", Env: "LLAMA_LOCALAI_FAST_SAMPLE",
		Patch: "0021-fast-sample-top-k.patch", Default: PatchOn, Hardware: "Every backend",
		Doc: "Sampling takes the largest logits straight from the output row instead of building and sorting a candidate list over the whole vocabulary. " +
			"The sampled tokens are the same. Decode 2.7% to 3.8% faster on GB10 with Qwen3-8B at 1 and 8 streams; on Thor the change is within noise.",
	},
	{
		Row:    RowReplies,
		Option: "localai_graph_arenas", Env: "LLAMA_LOCALAI_GRAPH_ARENAS",
		Patch: "0022-graph-arenas-per-topology.patch", Default: PatchOn, Hardware: "Every backend",
		Doc: "Decode and speculative verify steps keep the graph of each batch shape instead of rebuilding it whenever the number of streams or drafted tokens changes. " +
			"Backport of an open llama.cpp pull request. With a draft model, decode 5% to 8% faster on GB10 with Qwen3-8B; plain and MTP decode unchanged or faster.",
	},
	{
		Row:    RowReplies,
		Option: "localai_split_gate", Env: "LLAMA_LOCALAI_SPLIT_GATE",
		Patch: "0024-cuda-mmvq-split-gate-weights.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA and AMD ROCm (not RDNA)",
		Doc: "No effect: llama.cpp now always reads the gate weights of short rows in a separate loop, on every GPU that takes the short-row mat-vec kernel. The option stays so that model files that set it keep loading; Automatic, On and Off do the same.",
	},
	{
		Row:    RowReplies,
		Option: "localai_small_k_inclusive", Env: "LLAMA_LOCALAI_SMALL_K_INCLUSIVE",
		Patch: "0025-cuda-mmvq-small-k-inclusive.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA and AMD ROCm (not RDNA); Automatic: Jetson Thor only",
		Doc: "Decode of models whose rows are exactly at the short-row limit (2048 values for Q4_K, for example): they also take the short-row mat-vec kernel. From an earlier revision of an open llama.cpp pull request, with identical results. Upstream llama.cpp does this on every GPU. Auto runs it only on Jetson Thor, where Qwen2.5-3B Q4_K_M decoded 18% faster and OLMoE 7% faster, or 22% and 18% together with the gate weight loop; other GPUs use the shorter limit. On runs it on every GPU that has this kernel, as upstream does: on GB10 it was 1% to 3% slower, on an RTX 5090 up to 2.5% faster. Off uses the shorter limit on every GPU.",
	},
	{
		Row: RowReplies, ChangesOutput: true, Maximum: true,
		Quality: "The sum of a row is added in another order, so plain decode can differ in the last bits; MTP output was identical.",
		Option:  "localai_mmvq_geom", Env: "LLAMA_LOCALAI_MMVQ_GEOM",
		Patch: "0026-cuda-mmvq-thor-geometry.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: Jetson Thor only",
		Doc: "Launch geometry of the mat-vec kernel for single-token decode matmuls of mixture-of-experts models with Q5_K, Q6_K and Q8_0 weights: a block of 1 or 2 warps on 4 rows instead of 4 warps on one row, for one token of an expert matmul and for 1 to 3 columns of the other matmuls. Auto runs it only on Jetson Thor, where decode of a 35B-A3B model with 3B active parameters was 5% to 8% faster, a window of 2 or 3 tokens 7% to 9% faster in llama-bench, and decode with MTP up to 1% faster. On GB10 it was measured and is not on by default: forced on, plain decode is slower. On runs it on every NVIDIA GPU. Off (0) runs the upstream geometry. The sum of a row is added in another order, so plain decode can differ from the upstream result in the last bits; MTP output was identical.",
	},
	{
		Row: RowReplies, ChangesOutput: true, Maximum: true,
		Quality: "Keys are rounded to half precision for 2 to 7 tokens, so greedy results can differ; seen on GB10 with MTP at 8K and 100K.",
		Option:  "localai_li_small_tile", Env: "LLAMA_LOCALAI_LI_SMALL_TILE",
		Patch: "0096-cuda-lightning-indexer-small-tile.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA and AMD ROCm; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Decode of several sequences and speculative verify of models with a 4-head block selection indexer (Qwen4): for 2 to 7 tokens the indexer reads the keys once for several tokens instead of once per token. From an open llama.cpp pull request. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; it was measured on DGX Spark (GB10) and Jetson Thor. On Thor, a 35B-A3B model with 3B active parameters decoding 4 or 6 sequences was 3% to 5% faster at a 32K context and 11% faster with 4 sequences at 100K; one stream with MTP gained up to 2%. On GB10, 6 sequences were 5% faster at 32K and 34% faster at 100K, and 4 sequences 18% faster at 100K. On runs it on every GPU. Off runs the upstream code. Prompt processing does not change.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_hc_norm", Env: "LLAMA_LOCALAI_HC_NORM",
		Patch: "0097-cuda-hc-norm-fusion.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA and AMD ROCm, RDNA3.5; Automatic: NVIDIA with shared memory, 11.0 or newer, and RDNA3.5",
		Doc: "Prompt reading of models with hyper-connection residual streams (Qwen4): the norm in front of each mix does not write its normalised stream. The matmul quantises its input straight from the raw stream and the mix computes the norm again, so each mix moves less memory. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, and on AMD RDNA3.5; it was measured on DGX Spark (GB10), Jetson Thor and AMD Strix Halo. With a 35B-A3B model, GB10 read prompts of 4K, 16K and 100K tokens 4% to 5% faster, Thor prompts of 4K and 16K tokens about 2% faster, and Strix Halo prompts of 16K tokens 5% faster and 8 streams of 512 and 4K tokens 4% to 6% faster (with the residual-update fusion that follows it). On runs it on every NVIDIA GPU and on RDNA3.5. Off runs the upstream code. Decode and prompts below 32 tokens do not change.",
	},
	{
		ChangesOutput: true,
		Quality:       "The last bits can differ, so a greedy text can diverge after some tens of tokens.",
		Option:        "localai_rdna35_q6k_mmq", Env: "LLAMA_LOCALAI_RDNA35_Q6K_MMQ",
		Patch: "0040-hip-rdna35-q6k-mmq.patch", Default: PatchOn, Hardware: "AMD ROCm, RDNA3.5",
		Doc: "Q6_K weights with 257 to 512 prompt tokens use the quantized matmul kernel instead of a dequantize and a hipBLAS matmul, for the weight shapes where it measured faster (rows of a multiple of 2048 values, 3072 or more rows). " +
			"Prompt processing 8.7% to 10.1% faster for a Q6_K 8B model on Strix Halo." +
			" The output can differ slightly, in the last bits, so a greedy text can diverge after some tens of tokens. Off runs the upstream code.",
	},
	{
		ChangesOutput: true,
		Quality:       "No comparison of its output with the upstream kernel is recorded.",
		Option:        "localai_rdna35_fa_wmma_nogqa", Env: "LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA",
		Patch: "0041-hip-rdna35-fa-wmma-nogqa.patch", Default: PatchOn, Hardware: "AMD ROCm, RDNA3.5",
		Doc: "Models without grouped-query attention, such as OLMoE, run prompt attention on the WMMA flash attention kernel. " +
			"Prompt processing 2% to 6% faster for OLMoE on Strix Halo.",
	},
	{
		Option: "localai_moe_reduce_order", Env: "LLAMA_LOCALAI_MOE_REDUCE_ORDER",
		Patch: "0377-hip-moe-reduce-order.patch", Default: PatchAuto, Hardware: "AMD ROCm and NVIDIA CUDA; Automatic: AMD RDNA3.5 with shared memory",
		Doc: "Prompt processing of mixture-of-experts models on AMD RDNA3.5 GPUs that share memory with the CPU. The kernel that adds the outputs of the routed experts of a token, each scaled by its router weight, runs the blocks of one token next to each other, so the blocks that run at the same time read whole expert rows. In the upstream order they read 1 KiB of many rows at power-of-two strides, and with Qwen4 the kernel used only a quarter of the memory bandwidth. Each output value has the same terms in the same order: the output is bit-identical. On Strix Halo (Radeon 8060S, Qwen4-35B-A3B UD-Q4_K_XL) the kernel took 0.7 ms per batch of 2048 tokens, not 2.7 ms; prompts of 4K tokens ran 5.2% faster and prompts of 512 tokens 3.7% faster, faster in every round. Replies did not change, and NemoChonk Nano (narrower rows) did not change. Auto runs it on AMD RDNA3.5 GPUs that share memory with the CPU. Discrete GPUs and NVIDIA GPUs keep the upstream order unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream order.",
	},
	{
		ChangesOutput: true,
		Quality:       "No comparison of its output with the upstream kernel is recorded.",
		Option:        "localai_metal_moe_fewrow", Env: "LLAMA_LOCALAI_METAL_MOE_FEWROW",
		Patch: "0070-metal-moe-fewrow.patch", Default: PatchOn, Hardware: "Apple Metal",
		Doc: "MoE models with Q8_0 experts: 8 to 31 tokens routed to the same expert share one read of its weights. " +
			"OLMoE decoded 1.5 to 1.7x faster at 8 to 16 sequences.",
	},
	{
		ChangesOutput: true,
		Quality:       "No comparison of its output with the upstream kernel is recorded.",
		Option:        "localai_metal_fa_gqa", Env: "LLAMA_LOCALAI_METAL_FA_GQA",
		Patch: "0071-metal-fa-gqa-rows.patch", Default: PatchOn, Hardware: "Apple Metal",
		Doc: "Decode attention reads each K/V element once for all query heads of a GQA group, from a KV of 4096 tokens. " +
			"Up to 1.10x faster at a 32K context.",
	},
	{
		Row:    RowLargerThanMemory,
		Option: "localai_moe_stream", Env: "LLAMA_LOCALAI_MOE_STREAM",
		Patch: "0082-moe-stream-prefill.patch", Default: PatchOn, Hardware: "Any GPU, for mixture-of-experts models that run partly from disk",
		Doc: "When a MoE model does not fit in memory, its experts stay in the model file and the MoE cache holds the ones in use; " +
			"prompts read each expert once per 4096 tokens with several threads instead of one page fault at a time. " +
			"On GB10 prompts ran 1.6x to 1.7x faster than experts on the CPU from the mapping and 2.5x to 5x faster than off, with the same output and half the peak RAM. Off streams the whole mapping as before.",
	},
	{
		Row:    RowLargerThanMemory,
		Option: "localai_moe_prefetch", Env: "LLAMA_LOCALAI_MOE_PREFETCH",
		Patch: "0084-moe-stream-prompt-prefetch.patch", Default: PatchAuto, Hardware: "Any GPU, for mixture-of-experts models that run partly from disk",
		Doc: "While a layer of a streamed MoE model reads a prompt, the experts of the next layer that it used most are read from the disk, " +
			"as many as the disk reads in that time, into 384 MiB of host memory taken from the device tier. " +
			"On GB10, Jetson Thor and a 16 GB Apple M4, prompts read from the disk or under the memory fit ran 1.09x to 1.20x faster, " +
			"and 0.99x to 1.06x with the model in the page cache, with the same output and decode within 2%. " +
			"Auto reads ahead when the timing pays; true reads ahead always; false reads on demand.",
	},
	{
		Row:    RowLargerThanMemory,
		Option: "localai_moe_cache_preload", Env: "LLAMA_LOCALAI_MOE_CACHE_PRELOAD",
		Patch: "0091-moe-cache-preload.patch", Default: PatchOn, Hardware: "Any GPU, for mixture-of-experts models with a MoE cache",
		Doc: "When a model uses a MoE cache, one prompt-size batch at load counts the experts each layer uses and copies the most used ones into the cache on the " +
			"device, so the first prompts do not read them from the model file. On GB10, with a 47 GB MoE model streamed under a 31 GiB budget, the first short prompt answered in 0.72 s instead of 2.15 s and the first 6K-token prompt in 6.6 s instead of 7.8 s, for 3 s more load time, with the same output; later prompts and decode did not change. Off leaves the cache empty at load.",
	},
	{
		Row:    RowLargerThanMemory,
		Option: "localai_prompt_sweep", Env: "LLAMA_LOCALAI_PROMPT_SWEEP",
		Patch: "0344-prompt-sweep.patch", Default: PatchOn, Hardware: "Any GPU, for DeepSeek V4.1 models with a MoE cache",
		Doc: "DeepSeek V4.1 needs its last layers only near the end of each call that reads a prompt. A call now takes 16384 prompt tokens in the same micro-batches, so these layers run once per call and read fewer experts from the disk. On GB10 with a 64 GiB MoE cache, a 123,000-token prompt went from 253 to 350 tokens per second and a 5,000-token prompt ran 1.12x faster, with the same output. A request that arrives while another one reads its prompt waits for the call to end. Off reads one micro-batch per call.",
	},
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "The last digits can differ from the unfused path, the size of a ubatch change; no KL figure is recorded.",
		Option:  "localai_mmq_fused_iq", Env: "LLAMA_LOCALAI_MMQ_FUSED_IQ",
		Patch: "0092-cuda-mmq-fused-gate-up-iq.patch", Default: PatchOn, Hardware: "NVIDIA CUDA, Turing and newer",
		Doc: "Prompt processing of mixture-of-experts models with IQ2_XXS, IQ2_XS, IQ2_S, IQ3_XXS or IQ3_S experts: the gate and up matmuls and the GLU of a layer run as one kernel, " +
			"which upstream llama.cpp does for Q4_K, Q5_K, Q6_K, Q8_0, IQ4_XS and NVFP4 only. The activations are quantized and the experts sorted once instead of twice, and the GLU kernel is gone. " +
			"On GB10, Qwen3.8 Flash-Next IQ3_XXS read prompts of 3.9K and 5.8K tokens 2.5% to 2.8% faster at a ubatch of 2048 and 4.0% to 4.8% faster at 4096; decode and prompts of a model streamed from disk did not change. " +
			"Each value is summed in one block, as in the upstream fused kernel, so the last digits can differ from the unfused path (the same size as changing the ubatch). Off runs the upstream path.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "A different kernel from the dense one, so a long greedy answer can diverge after a few dozen tokens.",
		Option:  "localai_fa_q4_0_rows", Env: "LLAMA_LOCALAI_FA_Q4_0_ROWS",
		Patch: "0094-cuda-fa-q4-0-sparse-rows.patch", Default: PatchOn, Hardware: "NVIDIA CUDA",
		Doc: "Decode of models that read only some cells of a long context (the sparse attention layers of Qwen4) with a q4_0 K/V cache: only the cells they need are converted to f16 and the sparse MMA kernel runs, where the dense kernel read every cell. Backport of an open llama.cpp pull request. On GB10, Qwen3.8 Flash-Next IQ3_XXS decoded 10% faster at a 32K context and 21% faster at 64K; short contexts did not change. It is a different kernel from the dense one, so a long greedy answer can diverge after a few dozen words. Off runs the upstream path.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ngram_auto", Env: "LLAMA_LOCALAI_NGRAM_AUTO",
		Patch: "0093-spec-ngram-auto.patch", Default: PatchOn, Hardware: "Every backend, for models with no draft model and no MTP",
		Doc: "With no draft model and no MTP, the server drafts from the text itself: it copies what followed the last time the current words appeared, and the model checks every drafted token, so the text is the same as without drafting, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. It times what drafting costs and stops it where it does not pay, so models that run partly from disk lose nothing. On GB10 with Qwen3-8B at 1 stream, answers that repeat their input (code edits, quotes) ran 2.7x to 5.4x faster; other text ran within 1% of the speed without it. A mixture-of-experts model drafts only while one request generates (spec_max_streams changes that); one that streams its experts from disk gets this drafter only with a single slot. A model with spec_type: none never gets this drafter, also with this switch on. Off keeps upstream behaviour: no drafting without a draft model.",
	},
	{
		Row:    RowReplies,
		Option: "localai_mtp_lookup", Env: "LLAMA_LOCALAI_MTP_LOOKUP",
		Patch: "0102-mtp-lookup.patch", Default: PatchOn, Hardware: "Every backend with native MTP",
		Doc: "With one slot and automatic MTP, try copying a continuation after 64 generated tokens match the prompt. The model verifies every proposal. Resume MTP if copying saves no time. A fixed draft length or confidence threshold disables lookup.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_mmq_group", Env: "LLAMA_LOCALAI_MMQ_GROUP",
		Patch: "0106-mmq-group.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Process the last rows of a prompt with smaller tiles for eligible experts. Auto selects supported shapes on SM80 or integrated NVIDIA GPUs with compute capability 11.0 or later. On also tries other compatible NVIDIA GPUs and shapes.",
	},
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "Greedy replies to 4K code prompts differed in all three paired runs; perplexity +0.080% on one test.",
		Option:  "localai_gdn_mma", Env: "LLAMA_LOCALAI_GDN_MMA",
		Patch: "0107-gdn-mma.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Auto also permits the tensor core kernel on SM80, Jetson AGX Orin and Thor. Off keeps the upstream choice: the kernel runs only where upstream runs it. Results can differ even with greedy decoding.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ssm_conv_prefill", Env: "LLAMA_LOCALAI_SSM_CONV_PREFILL",
		Patch: "0109-cuda-ssm-conv-prefill.patch", Default: PatchOn, Hardware: "NVIDIA CUDA, SM80, SM120, SM121 and integrated SM110, or AMD ROCm gfx1151",
		Doc: "Read the prompt and convolution state in one pass for eligible state space models. This applies to batches of 512 to 2,048 tokens per sequence on SM80, SM120, SM121 and integrated SM110 GPUs. On AMD gfx1151, batches must contain 128 to 2,048 tokens per sequence. Off keeps the upstream implementation.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_direct_pack", Env: "LLAMA_LOCALAI_DIRECT_PACK",
		Patch: "0114-direct-pack.patch", Default: PatchOn, Hardware: "One visible CUDA device, GB10 or discrete SM120 with 170 or 188 SMs",
		Doc: "Pack SwiGLU output directly into Q8_1 for the Q5_K down projection. Use one visible GB10 or a discrete SM120 GPU with 170 or 188 streaming multiprocessors, such as the RTX 5090 or RTX PRO 6000 Blackwell Server Edition. On SM120, leave GGML_CUDA_ENABLE_UNIFIED_MEMORY unset. This requires native NVFP4 gate and up projections, 8 of 256 experts and a microbatch of 2,044 or 2,048 tokens. Off runs the packing step separately.",
	},
	{
		Row:    RowReplies,
		Option: "localai_expert_pf", Env: "LLAMA_LOCALAI_EXPERT_PF",
		Patch: "0120-cuda-mmvq-expert-prefetch.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Decode of mixture-of-experts models: once a mat-vec block knows its expert, it asks for all the weight rows of that expert into the L2 cache before it reads them, so the loop does not wait for each step. The output is bit-identical. Auto runs it only on DGX Spark (GB10), where a 35B-A3B model with 3B active parameters decoded one stream 2.3% faster and four and eight streams were unchanged; on Jetson Thor it was 0.8% to 2.5% slower. On runs it on every NVIDIA GPU. Off runs the upstream code.",
	},
	{
		Row: RowReplies, ChangesOutput: true, Maximum: true,
		Quality: "Not bit-identical for batches of 25 to 64 tokens: the last bits differ.",
		Option:  "localai_moe_groups", Env: "LLAMA_LOCALAI_MOE_GROUPS",
		Patch: "0121-cuda-moe-group-range.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Mixture-of-experts models with 25 to 128 tokens in one batch (many streams decoding or drafting at once, verify rounds of a draft model, short prompt chunks): the few-row quantized matmul takes up to 64 tokens instead of 24, and the full one uses a 16 column tile instead of 8. This changes the numerical output slightly, in the last bits, for batches of 25 to 64 tokens. Auto runs it only on Jetson Thor, where decode and drafting with 8 and 16 streams were 2% to 22% faster and prompts and one-stream decode were unchanged; on DGX Spark (GB10) it was within noise. On runs it on every NVIDIA GPU. Off runs the upstream choice and keeps the old output.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.012 to 0.013 against the exact path and the same top token at about 96% of positions (Qwen4-35B-A3B); 4 of 5 greedy replies differed on Thor.",
		Option:  "localai_int8_dense", Env: "LLAMA_LOCALAI_INT8_DENSE",
		Patch: "0122-cuda-int8-dense.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt batches of 128 tokens or more: the attention, state space and output projections from layer 8 on run as an int8 matrix multiplication instead of the quantized one. The int8 rows are built from the weights when first used and take about 1 GiB of GPU memory. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the old output is 0.012, about the size of the change that the few-row MMQ start of patch 0015 makes, and the top token stays the same at 96 of 100 positions. Auto runs it on Jetson Thor and DGX Spark (GB10), where a prompt of 16,384 tokens was read 12% and 6% faster. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep MMQ unless it is on: on an RTX 5090 the output moved by a mean KL divergence of 0.062 (4K) and 0.058 (16K) against stock llama.cpp, past the accepted floor, and with localai_gdn_ninfer on it added no speed. On runs it on every NVIDIA GPU from Ampere on, which was not measured on other cards. Off keeps the quantized matmul and the old output.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_glue", Env: "LLAMA_LOCALAI_GLUE",
		Patch: "0125-cuda-glue-fusions.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt processing of Qwen4 (qwen4exp) models: the closing norm of a gated delta net layer, the output gate of a full attention layer and the q8_1 quantiser of the matmul after each of them run in one kernel, and the q8_1 image of a matmul input is kept for the next matmul that reads the same tensor. The result does not change: the output is bit-identical. Auto runs it on DGX Spark (GB10), Jetson Thor and discrete GPUs of compute capability 12.0 (measured on the RTX 5090; the RTX PRO 6000 has the same compute capability), where prompt processing was about 3% to 6% faster (a 16K prompt: GB10 +6.1%, Thor +3.6%, RTX 5090 +3.6%) and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.0064 at a 4K and 0.0138 at a 16K context, the same top token at 98.3% and 96.3% (Qwen4-35B-A3B).",
		Option:  "localai_gdn_ninfer", Env: "LLAMA_LOCALAI_GDN_NINFER",
		Patch: "0128-cuda-gdn-ninfer.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt processing of models with gated delta net layers (16 query/key heads and 32 value heads, as in Qwen3.5 and Qwen4 35B-A3B): a chunked kernel adapted from NInfer keeps the state in registers and streams the chunks through a producer warp. It rounds q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. Auto runs it on DGX Spark (GB10) and Jetson Thor, where prompts of 4K and 16K tokens were 1.7% to 1.9% faster on GB10 and about 5% faster on Thor, and decode was unchanged. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep the upstream kernels unless it is on: on an RTX 5090 the first token came 15% (4K) and 7% (16K) sooner, but the output moved by a mean KL divergence of 0.068 and 0.060 against stock llama.cpp, past the accepted floor. On runs it on every NVIDIA GPU with compute capability 8.0 or higher. Off runs the upstream kernels and keeps the old output.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.0040 at a 4K and 0.0028 at a 16K context against the output without the switch, the same top token at 98.39% and 98.30% (NemoChonk Nano).",
		Option:  "localai_gdn_heads", Env: "LLAMA_LOCALAI_GDN_HEADS",
		Patch: "0320-cuda-gdn-ninfer-heads.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt processing of models with gated delta net layers that do not have 16 query/key heads and 32 value heads, for example 24 and 24 (NemoChonk Nano): these ran the kernel that goes one token at a time, and the chunked kernels adapted from NInfer now run these layouts too. The padded value heads of NemoChonk Nano (64 live columns of 128) run through it too. The chunked kernels round q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. It acts only where the chunked kernels of the switch for Qwen3.5 and Qwen4 models run. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices prompts of 512, 4K and 16K tokens ran 9.2%, 12.7% and 12.4% faster on Jetson Thor and 7.7%, 8.4% and 7.5% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every GPU where those kernels run. Off keeps the kernel that goes one token at a time for these layouts.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_qkv_conv", Env: "LLAMA_LOCALAI_QKV_CONV",
		Patch: "0322-cuda-qkv-conv-in-place.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt processing, batches of 64 tokens or more, of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano): the convolution reads each projection where it is instead of a concatenated copy, and one kernel also writes the convolution state. The arithmetic is the same: the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; on the measured devices, on top of the switch for other head layouts, prompts of 512, 4K and 16K tokens ran 3.4%, 6.0% and 5.9% faster on Jetson Thor and 2.5%, 4.8% and 5.1% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off copies the projections into one tensor first, as before. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_qkv_conv_replay", Env: "LLAMA_LOCALAI_QKV_CONV_REPLAY",
		Patch: "0353-cuda-qkv-conv-replay.patch", Default: PatchOn, Hardware: "Where localai_qkv_conv runs",
		Doc: "Prompt speed, with a drafter loaded (MTP, a draft model or n-gram drafting), of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano). A context that can take back drafted tokens keeps the state of the convolution as a history, and localai_qkv_conv did not run on that graph, so every prompt copied the projections into one tensor first. Now a prompt batch of 64 tokens or more reads each projection where it is, takes the window of the convolution from the history and writes its new columns back there, in one kernel. The arithmetic is the same: the output is bit-identical. It acts only where localai_qkv_conv runs. Off copies the projections first in such a context, as before.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_gdn_close_split", Env: "LLAMA_LOCALAI_GDN_CLOSE_SPLIT",
		Patch: "0327-cuda-gdn-close-split.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt processing of Qwen4 (qwen4exp) models whose file keeps the gate projection of the gated delta net layers as a tensor of its own (attn_gate, as the public NVFP4 file of Qwen4-35B-A3B does): the closing norm and the output gate of each such layer run in one kernel with the quantizer of the next matrix multiplication, as localai_glue does for a file with one merged projection, also when that multiplication takes the int8 path of localai_int8_dense. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file) prompts of 512, 4K and 16K tokens ran 1.1%, 1.3% and 1.1% faster, and 0.3%, 1.2% and 1.0% faster with localai_int8_dense_wide on; on DGX Spark (GB10) prompts of 4K and 16K tokens ran 2.2% and 3.2% faster. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU where localai_glue runs. Off keeps the separate nodes. No effect when localai_glue is off.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_attn_glue", Env: "LLAMA_LOCALAI_ATTN_GLUE",
		Patch: "0366-cuda-attn-glue.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt processing of models with a sigmoid output gate on the attention (Qwen4, qwen4exp). In each full attention layer the gate runs in the kernel that quantizes the input of the output projection (attn_output), also when that projection takes the int8 path of localai_int8_dense. With the selected attention of localai_ext_qsa_pick, the query norm and the rotary embedding also write the query straight into the padded buffer that the attention reads, so the copy of the query is gone. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, prompt chunk at 4096) prompts of 4K and 16K tokens ran 1.2% and 0.9% faster, faster in every round; prompts of 512 tokens did not change. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off keeps the separate nodes. The variable also takes 2 (the gate only) and 3 (the query buffer only).",
	},
	{
		Row:    RowPrompts,
		Option: "localai_prefill_fusion", Env: "LLAMA_LOCALAI_PREFILL_FUSION",
		Patch: "0134-cuda-prefill-framework.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt processing on NVIDIA GPUs: a framework in the CUDA backend lets one kernel do the work of several graph nodes and write the quantized input of the next matrix multiplication directly, so the separate quantize pass is skipped. This option covers only the fusions whose output is bit-identical to the unfused path; a fusion that changes the numbers gets its own option. Auto runs the exact fusions that are marked for it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; they were measured on DGX Spark (GB10) and Jetson Thor. These are the shared-expert tail of mixture-of-experts models (sigmoid gate, multiply and add in one kernel), which was 0.2% to 0.8% faster on prompts of 4K and 16K tokens in every round on GB10 and Thor, and two fusions for models with 1-bit and ternary weights (the Bonsai models): the Hadamard rotation of Bonsai 2 and the SwiGLU of the models without a rotation. Prompts of 512 tokens ran 23% faster with Bonsai 2 27B on GB10 and 10% faster with Bonsai 2 9B on Thor. A self-test fusion (RMS norm and multiply writing the quantized input of the next matrix multiplication) runs only when the option is on. Off runs the upstream code. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_hc_pre", Env: "LLAMA_LOCALAI_EXT_HC_PRE",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt reading of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file): the norm, both matmuls, the gate and the stream mix run as one operation that the model graph builder emits, so the mix reads the stream once. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 4K and 16K tokens were 19% and 5% faster and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes. Files that keep the down and inject weights in one tensor are not changed by this switch: they keep the fusion of the hc_norm switch. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_hc_gate_mma", Env: "LLAMA_LOCALAI_EXT_HC_GATE_MMA",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the integer dot products of the gate (a Q8_0 weight of 256 columns) run on the int8 tensor cores instead of dp4a instructions, and the kernel reads each group of weight rows once for up to 256 tokens. Both kernels add the same integer block sums in the same order, so the output is bit-identical. Auto runs it on Jetson Thor for prompt batches of 1024 tokens or more, where prompts of 4K and 16K tokens were read 2.7% faster; smaller batches keep the dp4a kernel. DGX Spark (GB10) keeps the dp4a kernel, which measured 1.7% to 1.9% faster there. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) where the mix operation runs. Off keeps the dp4a kernel. No effect when localai_ext_hc_pre is off.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_hc_gate_tile", Env: "LLAMA_LOCALAI_EXT_HC_GATE_TILE",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the gate product and the stream mix run in one tensor-core kernel that keeps its weight rows in shared memory and copies the next 32 tokens (their low-rank input, the streams and their row scales) into shared memory while the tensor cores work on the current ones. It computes the same int32 block sums and the same float expressions in the same order as the kernel of localai_ext_hc_gate_mma, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer (measured on Jetson Thor and NVIDIA GB10) for prompt batches of 256 tokens or more, where it takes the place of the kernel that localai_ext_hc_gate_mma chooses. On Qwen4-35B-A3B prompts of 512, 4K and 16K tokens were read 3.1%, 1.1% and 1.1% faster on Jetson Thor and 1.2%, 2.3% and 2.4% faster on GB10. The other GPUs keep the kernel that localai_ext_hc_gate_mma chooses. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) and enough shared memory, where the mix operation runs. Off keeps the kernel of localai_ext_hc_gate_mma. No effect when localai_ext_hc_pre is off. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.072 at a 4K and 0.061 at a 16K context against the default output, the same top token at 89.4% and 90.4%; against a reference with 8-bit activations it is as close as the default path (0.05 for both at both contexts) (Qwen4-35B-A3B).",
		Option:  "localai_ext_moe_fp4", Env: "LLAMA_LOCALAI_EXT_MOE_FP4",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchOff, Hardware: "NVIDIA CUDA",
		Doc: "Prompt reading of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for prompt batches of 256 tokens or more: one operation runs the gate, up and down products of the routed experts of a layer on the FP4 tensor cores, with a kernel that streams the weights into shared memory while the tensor cores work (adapted from NInfer, Apache-2.0), where three expert matrix multiplications ran before, each with its own sort and quantization. The activations are quantized by the same rule as before, but the sums are made in another order, so the output changes: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.072 at a 4K and 0.061 at a 16K context, the same top token at 89.4% and 90.4% of positions. Against a reference with 8-bit activations it is as close as the default path: 0.05 at 4K and 0.05 at 16K for both. It keeps a second copy of the expert weights on the GPU, in the layout the kernel reads: 432 MiB per layer, 16.9 GiB for Qwen4-35B-A3B. A prompt of 4096 tokens was read in 14.3% less time and one of 16,384 tokens in 14.5% less time on DGX Spark (GB10), in every round. Off by default; On runs it on DGX Spark when that copy needs at most half of the free memory, and other GPUs keep the default path.",
	},
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "The activations of the expert products are quantized to NVFP4, so the logits change: on NemoChonk Nano the KLD against an exact reference was 1.7% (4K tokens) and 4.0% (16K) higher than the default on prose and 4.6% lower (4K) and 0.8% higher (16K) on code; the top-1 agreement moved by 0.32 points at most.",
		Option:  "localai_ext_moe_mxfp4", Env: "LLAMA_LOCALAI_EXT_MOE_MXFP4",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA, FP4 tensor cores (compute capability 12.0 and 12.1); Automatic: NVIDIA with shared memory, 12.0 or newer, when the copy fits",
		Doc: "Prompt reading of mixture-of-experts models whose routed experts are stored as MXFP4 and have no gate, with a squared ReLU (soft-capped or not), for example NemoChonk Nano, for prompt batches of 256 tokens or more: the routed experts of the batch run in the localai.moe.fp4 node on the FP4 tensor cores, in place of the upstream MUL_MAT_ID path. The node keeps a second copy of the expert weights in its own layout, about as large as the expert weights (about 50 GB for NemoChonk Nano). The weights are read exactly: each MXFP4 block becomes a power-of-two E4M3 scale and one factor per matrix. The activations are quantized to NVFP4 (blocks of 16 values), so the logits change slightly. Auto runs it on NVIDIA GPUs that share the memory of the CPU, compute capability 12.0 or newer with the FP4 tensor-core instruction (DGX Spark), when, after the load, the free memory holds the copy of all the expert layers and 12 GiB more; otherwise it stays off, with a log line and the report row off (memory). Discrete cards are outside the Automatic rule. On applies the same memory rule on every GPU that has the FP4 tensor-core instruction. Off runs the upstream path. With the copy the automatic RAM prompt cache is smaller (NemoChonk Nano on GB10: 1.4 GB in place of 5.5 GB). Measured on NemoChonk Nano on GB10 (two loads per setting): prompts of 512, 4K and 16K tokens were read 9%, 14% and 14% faster and decode speed did not change. Against an exact reference the KLD was 1.7% (4K) and 4.0% (16K) higher than the default on prose, and 4.6% lower (4K) and 0.8% higher (16K) on code.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_hc_post", Env: "LLAMA_LOCALAI_EXT_HC_POST",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt reading of Qwen4 models whose mix runs as the operation of localai_ext_hc_pre (the public NVFP4 file): the update of the residual streams after each block runs as one operation that the model graph builder emits, and its kernel handles four values per thread where the upstream kernel handles one. It computes the expression of the upstream kernel, so the output is bit-identical. Auto runs it on Jetson Thor, where prompts of 4K and 16K tokens were read 3.6% and 3.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_pre runs. Off runs the upstream nodes.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_ffn_post", Env: "LLAMA_LOCALAI_EXT_FFN_POST",
		Patch: "ggml-ext/core/localai-ext-ffn-post.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt reading of Qwen4 models where localai_ext_hc_post runs (the public NVFP4 file), batches of 32 tokens or more: the weighted sum of the routed experts, the gate of the shared expert and the update of the residual streams after the feed-forward block run as one operation, so the sum and the output of the block are no longer written to memory and read again. With localai_ext_moe_fp4 the expert operation makes the sum and this operation does the rest. It computes the expressions of the upstream kernels in the same order, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On Jetson Thor prompts of 4K and 16K tokens were read 0.9% and 1.0% faster, and on NVIDIA GB10 1.8% and 2.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_post runs. Off runs the upstream nodes. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.039 at a 4K and 0.053 at a 16K context against the default output, the same top token at 93.4% and 93.4%; a change of the batch size alone gives 0.040 and 0.053 on the same text (Qwen4-35B-A3B).",
		Option:  "localai_int8_dense_wide", Env: "LLAMA_LOCALAI_INT8_DENSE_WIDE",
		Patch: "0146-cuda-int8-dense-wide.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt batches of 128 tokens or more: the attention input projections (attn_qkv, attn_gate, attn_k, attn_v and the indexer projections) and the shared expert from layer 8 on run as the int8 matrix multiplication of localai_int8_dense, where the quantized one ran before. A model whose file keeps attn_qkv and attn_gate as separate tensors, such as the public NVFP4 file of Qwen4-35B-A3B, gains the most. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.039 at a 4K and 0.053 at a 16K context, the same top token at 93.4% and 93.4% of positions, which is as much as a change of the batch size alone gives on the same text (0.040 and 0.053). A prompt of 4096 tokens was read 4.5% faster and one of 16,384 tokens 4.0% faster on DGX Spark (GB10). Auto runs it on Jetson Thor and DGX Spark (GB10), both with unified memory, where it was measured. Every other GPU, the RTX 5090 included, keeps the quantized matrix multiplication unless it is on, because none was measured. On runs it on every NVIDIA GPU from Ampere on. Off keeps the quantized matrix multiplication. Needs localai_int8_dense to be on or Auto for the GPU.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_int8_dense_band", Env: "LLAMA_LOCALAI_INT8_DENSE_BAND",
		Patch: "0342-cuda-int8-dense-band.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Prompt batches wider than the default where the int8 matrix multiplication of localai_int8_dense runs: the tokens are taken in bands whose int8 image fits in a third of the L2 cache of the GPU, read from the device, so that each weight tile reads the activation from L2 and not from memory. Wider prompt batches (for example -ub 8192) no longer lose speed: on DGX Spark (GB10, Qwen4-35B-A3B, public NVFP4 file, one slot) a 16K-token prompt read with -ub 8192 took 3344.5 ms instead of 3559.5 ms (6.0% faster) and with -ub 16384 3507.7 ms instead of 4045.5 ms (13.3% faster). At the default batch of 2048 tokens the image fits in L2 and nothing changes. Every tile is computed with the same sums, so the output is bit-identical. Auto runs it on every NVIDIA GPU where the int8 path runs; Off keeps the upstream order of the tiles.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.020 at a 4K and 0.017 at a 16K context against the output with 32-bit streams, the same top token at 94.0% and 94.8% (Qwen4-35B-A3B); 0.0022 and 0.0020, 98.0% and 98.1% on NemoChonk Nano. On NVIDIA GB10: 0.071 and 0.060, 89.2% and 90.5% (Qwen4-35B-A3B); 0.036 and 0.032, 92.4% and 93.3% (NemoChonk Nano).",
		Option:  "localai_ext_rows16", Env: "LLAMA_LOCALAI_EXT_ROWS16",
		Patch: "ggml-ext/core/localai-ext-switches.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt reading of Qwen4 models (the public NVFP4 file, where localai_ext_hc_pre and localai_ext_hc_post run) and of NemoChonk models, batches of 32 tokens or more: the residual streams between the layers are stored in half precision (16 bits) and no longer in 32 bits, so the operations that read and write them move half the bytes. Each value is rounded to the nearest half-precision number. This changes the numerical output: the mean KL divergence to the output with 32-bit streams is 0.020 at a 4K and 0.017 at a 16K context on Qwen4-35B-A3B, the same top token at 94.0% and 94.8% of positions, and 0.0022 and 0.0020, 98.0% and 98.1% on NemoChonk Nano. On Jetson Thor prompts of 4K and 16K tokens were read 2.8% and 2.9% faster on Qwen4 and 4.4% and 4.4% faster on NemoChonk Nano. On NVIDIA GB10 the same figures are 0.071 and 0.060, 89.2% and 90.5% on Qwen4-35B-A3B and 0.036 and 0.032, 92.4% and 93.3% on NemoChonk Nano, and prompts of 4K and 16K tokens were read 6.3% and 6.4% faster on Qwen4 and 9.0% and 9.3% faster on NemoChonk Nano. Auto and On run it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices, Jetson Thor and NVIDIA GB10, this change is at the level of the output changes already accepted. Other GPUs keep the 32-bit streams. Off keeps the 32-bit streams and the exact output.",
	},
	{
		Row:    RowReplies,
		Option: "localai_nvfp4_mmvq_geom", Env: "LLAMA_LOCALAI_NVFP4_MMVQ_GEOM",
		Patch: "0149-cuda-nvfp4-mmvq-warp-per-row.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), one token at a time: one warp reads one row of an expert matrix, where the upstream kernel lets two or four warps share a block of rows, so the weight reads come closer to the memory bandwidth. The sum of every row is added in the same order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on DGX Spark (GB10) and Jetson Thor, where decode with one stream was 3% to 4% faster on GB10 and 19% faster on Thor without a draft model, in every round, and 3% to 5% (GB10) and 2% to 8% (Thor) faster with MTP drafting. Rows longer than 2048 columns keep the upstream kernel. On runs it on every NVIDIA GPU. Off runs the upstream kernel. The RTX 5090 keeps the upstream kernel unless the option is on.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_moe_few", Env: "LLAMA_LOCALAI_EXT_MOE_FEW",
		Patch: "ggml-ext/core/localai-ext-moe-few.h", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for steps of 1 to 8 tokens (one token of a reply, or the check of up to 7 drafted tokens): the routed experts of a layer run as one operation of three kernels where the upstream graph runs five, and the weights of an expert are read and decoded once for all the tokens of the step that use it. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on Jetson Thor and DGX Spark). Auto runs it on Jetson Thor, where a step was 7% faster with 1 token, 2% with 2, 5% with 4 and 15% with 8 tokens. Steps of 9 tokens or more keep the upstream kernels. On runs it on every NVIDIA GPU. Off runs the upstream kernels. DGX Spark and the RTX 5090 keep the upstream kernels unless the option is on.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_hc_few", Env: "LLAMA_LOCALAI_EXT_HC_FEW",
		Patch: "ggml-ext/core/localai-ext-hc-few.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Reply speed of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file), for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the norm, the down and inject matmuls, the gate and the stream mix run as one operation of four to six kernels where the upstream graph runs eleven, the normalised stream is quantised once for both matmuls, and up to 8 tokens the gate and the mix run in one kernel. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices a step was 3% faster with 1 token, 4% with 2, 3% with 4 and 2% with 8 tokens on DGX Spark, and 2% to 11% faster on Thor; steps of 9 to 16 tokens were as fast as before. On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs, the RTX 5090 included, keep the upstream kernels unless the option is on. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_gdn", Env: "LLAMA_LOCALAI_EXT_GDN",
		Patch: "ggml-ext/core/localai-ext-gdn.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of Qwen4 models in their linear attention layers, for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v channels, the SiLU, the norm of q and k and the preparation of the chunks of the delta rule run as one kernel, and the recurrence reads the values as BF16, the precision it already used, instead of F32. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (same logits and same greedy text on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the prefill convolution and the NInfer delta rule are on: on Jetson Thor the chain takes 343 ms instead of 482 ms of a 16K prompt at a microbatch of 4,096, and a prompt of 4K or 16K tokens is 1.8% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels. Discrete GPUs keep the separate kernels unless the option is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_gdn_replay", Env: "LLAMA_LOCALAI_EXT_GDN_REPLAY",
		Patch: "ggml-ext/core/localai-ext-gdn.h", Default: PatchOn, Hardware: "Where localai_ext_gdn runs",
		Doc: "Prompt speed of Qwen4 models with a drafter loaded (MTP, a draft model or n-gram drafting). A context that can take back drafted tokens keeps the inputs of short batches so that it can replay them, and localai_ext_gdn did not run in such a context, so every prompt took the separate kernels. Now a prompt batch that replays no kept token, and is too long to be kept itself, runs localai.gdn as it does without a drafter: the window of the convolution is read from the history of the context and its new columns are written back there. The values are the same, so the output does not change. It acts only where localai_ext_gdn runs. Off runs the separate kernels in such a context, as before.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_gdp", Env: "LLAMA_LOCALAI_EXT_GDP",
		Patch: "ggml-ext/core/localai-ext-gdp.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of NemoChonk models (Mistral 5 Nano) in their GDP layers (24 heads, three steps per token, 64 value columns), for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v projections with its window, the SiLU, the norm of q and k, the padding of q, of the gate and of the values to the square state, and the preparation of the chunks of the delta rule run as one kernel; the recurrence reads the 64 live value columns as BF16, the precision it already used, and writes only the live columns of the last step. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (the op test on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the in-place convolution, the NInfer delta rule and its head layouts are on: on Jetson Thor the chain of one layer takes 6.9 ms instead of 15.9 ms at a microbatch of 4,096, and a prompt of 4K tokens is 6.9% faster, one of 16K tokens 6.2% faster; on DGX Spark (GB10) a prompt of 4K tokens is 13.1% faster, one of 16K tokens 12.9% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.0685 at a 4K and 0.0610 at a 16K context against the exact path, where the F32 rows give 0.0685 and 0.0628, the same top token at 89.7% and 90.2% (89.5% and 90.1% with F32 rows); on code 0.0238 and 0.0206 (0.0242 and 0.0204) (Qwen4-35B-A3B on GB10).",
		Option:  "localai_gdn_qkv_bf16", Env: "LLAMA_LOCALAI_GDN_QKV_BF16",
		Patch: "0376-cuda-int8-dense-bf16-rows.patch", Default: PatchOff, Hardware: "NVIDIA CUDA",
		Doc: "Prompt reading of Qwen4 models (qwen4exp) where localai_ext_gdn runs: the int8 matrix multiplication of localai_int8_dense_wide writes the q, k and v rows of each gated delta net layer as BF16 (16 bits) instead of F32, and the chain of localai_ext_gdn reads them, so these rows move half the bytes. Each value is rounded to the nearest BF16 number before the convolution. This changes the numerical output. Only layers whose qkv projection takes the int8 path use it (from block 8 on); the other layers keep F32 rows. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU, where it was measured. Discrete GPUs keep the F32 rows unless it is on, because none was measured. On runs it wherever localai_ext_gdn and the int8 path run. Off keeps the F32 rows.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.0684 at a 4K and 0.0615 at a 16K context against the exact path, where F32 gates give 0.0685 and 0.0628, the same top token at 89.2% and 90.0% (89.5% and 90.1% with F32 gates); on code 0.0237 and 0.0212 (0.0242 and 0.0204) (Qwen4-35B-A3B on GB10).",
		Option:  "localai_gdn_z_bf16", Env: "LLAMA_LOCALAI_GDN_Z_BF16",
		Patch: "0391-cuda-gdn-close-bf16-gate.patch", Default: PatchOff, Hardware: "NVIDIA CUDA",
		Doc: "Prompt reading of Qwen4 models (qwen4exp) where localai_gdn_close_split runs the closing norm of a gated delta net layer into the int8 matrix multiplication of localai_int8_dense: the int8 matrix multiplication of the gate z writes it as BF16 (16 bits) instead of F32, and the closing norm reads those values, so the gate moves half the bytes. Each gate value is rounded to the nearest BF16 number before the sigmoid. This changes the numerical output. Only gates whose closing norm and matrix multiplications take the int8 path use it; the other layers keep F32 gates. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU at compute capability 12.0 or newer (GB10), where it was measured. Jetson Thor keeps it off, because MTP speculative decoding was slower there with it. Discrete GPUs keep the F32 gates unless it is on, because none was measured. On runs it wherever localai_gdn_close_split and the int8 path run. Off keeps the F32 gates.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_int8_dense_tma", Env: "LLAMA_LOCALAI_INT8_DENSE_TMA",
		Patch: "0392-cuda-int8-dense-tma.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA, compute capability 9.0 or newer; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt reading on NVIDIA GPUs of compute capability 9.0 or newer: the int8 matrix multiplication of localai_int8_dense and localai_int8_dense_wide loads its tiles with the Tensor Memory Accelerator (TMA) instead of 16-byte copies from each thread. One producer warp asks for a whole tile of 128 tokens and 128 or 256 weight rows into a ring of stages, 8 consumer warps run the int8 sums, and one block per SM walks the output tiles, so each byte copied feeds more sums. The int32 sums and the output expression are those of the kernel it replaces, so the output is bit-identical: an F32 result has the same bits and a BF16 result is the same round to nearest. It runs where the int8 path runs, when K and N are multiples of 128; the other matrix multiplications keep the old kernel. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (Jetson Thor, DGX Spark), where it was measured: on Jetson Thor a prompt of 4K tokens is 2.4% faster and one of 16K tokens 2.1% faster. Discrete GPUs, the RTX 5090 included, keep the cp.async kernel unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 9.0 or newer. Off keeps the cp.async kernel.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "Mean KL 0.0704 at a 4K context (wiki text) and 0.0210 at a 16K context (code) against the exact path, where the Maximum level without this switch gives 0.0694 and 0.0203, the same top token at 89.4% and 96.0% (89.7% and 95.8% without it) (Qwen4-35B-A3B on GB10); on Jetson Thor 0.0224 and 0.0084 (0.0195 and 0.0069 without it), the same top token at 94.1% and 97.4% (94.3% and 97.7% without it).",
		Option:  "localai_int8_dense_early", Env: "LLAMA_LOCALAI_INT8_DENSE_EARLY",
		Patch: "0396-cuda-int8-dense-early-blocks.patch", Default: PatchOff, Hardware: "NVIDIA CUDA, compute capability 8.0 or newer",
		Doc: "Prompt reading on NVIDIA GPUs where localai_int8_dense or localai_int8_dense_wide runs: the int8 matrix multiplication also takes the dense projections of the first 8 blocks, which otherwise stay on MMQ. On Qwen4-35B-A3B this makes the first token of a 4K and of a 16K prompt about 3% sooner on GB10 and on Jetson Thor. This changes the numerical output: see the quality note. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU at compute capability 12.0 or newer (GB10), where it was measured. Jetson Thor keeps it off, because MTP speculative decoding was slower there with it. Discrete GPUs keep the first 8 blocks on MMQ unless it is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_top_k_chunk", Env: "LLAMA_LOCALAI_TOP_K_CHUNK",
		Patch: "0397-cuda-top-k-chunk-l2.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer",
		Doc: "Prompt reading of models with a sparse-attention indexer that keeps the top 2,048 keys per token (NemoChonk Nano, DeepSeek V4.1): the radix Top-K of the indexer scores runs on groups of rows whose scores fit in two thirds of the L2 cache, at most 512 rows, so its four passes and the gather read the scores from the L2 instead of memory. Tables of fewer than 4,096 columns keep the upstream groups. Each row keeps the same selection and tie rule, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (DGX Spark, GB10): with the prompt chunk of 4,096 tokens, a NemoChonk prompt of 16K tokens is 1.4% faster there. Jetson Thor keeps the upstream groups, because the grouped op was slower there at most shapes. Discrete GPUs keep the upstream groups unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream groups.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_hc_link", Env: "LLAMA_LOCALAI_EXT_HC_LINK",
		Patch: "ggml-ext/core/localai-ext-hc-link.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of Qwen4 models where localai_ext_hc_pre runs, for batches of 32 tokens or more: the step that writes the hyper-connection streams after a block (localai_ext_hc_post or localai_ext_ffn_post) also computes the norm and the 8-bit copy of the streams that the next mix reads, so the next mix does not read the streams again. The output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer: on Jetson Thor a prompt of 4K tokens is 2.6% faster and one of 16K tokens 1.8% faster. On runs it on every NVIDIA GPU. Off keeps the norm in the next mix. Discrete GPUs keep it off unless the option is on, because none was measured.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "Mean KL 0.0002 against the kernels of the PrismML llama.cpp fork, the same top token at 99.2% (Bonsai 8B 1-bit, Jetson Thor).",
		Option:  "localai_q1_mmvq", Env: "LLAMA_LOCALAI_Q1_MMVQ",
		Patch: "0333-cuda-q1_0-mmvq.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA",
		Doc: "Reply speed of models whose weights are stored as Q1_0, one bit per weight (the 1-bit Bonsai models), with up to 8 tokens in one step: the matrix-vector products run on the kernel of the packed ternary type PTQ1_0, which reads each block of activations once for several rows. The integer sums are the same, but the partial sums of a row are added in another order, so the last bits of the output differ. Auto runs it on NVIDIA GPUs with unified memory (Jetson, DGX Spark). On runs it on every NVIDIA GPU from Turing on. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_hc_few_pair", Env: "LLAMA_LOCALAI_EXT_HC_FEW_PAIR",
		Patch: "ggml-ext/core/localai-ext-hc-few-pair.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 3 tokens or more (the check of drafted tokens, or several replies in one step): the down and inject matmuls of the hyper-connection mix run as one launch on the same quantised input, where they ran as two, so the small inject matmul runs on SMs the down matmul leaves idle. Each row keeps the sums of its own matmul kernel, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). On DGX Spark a step of 4, 8 and 16 tokens was 1.6%, 1.7% and 1.5% faster, in every prompt. On Jetson Thor, with localai_ext_hc_few_tr on, a step of 4 tokens was 2.3% to 2.8% faster and a step of 16 tokens 0.9% to 1.3% faster, and steps of 4 and 8 replies were 1.6% to 2.4% and 1.1% faster, in every prompt and every run. Steps of 1 and 2 tokens do not change. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off keeps two launches. Discrete GPUs keep two launches unless the option is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_qsa_pick", Env: "LLAMA_LOCALAI_EXT_QSA_PICK",
		Patch: "ggml-ext/core/localai-ext-qsa.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of Qwen4 models (the sparse attention over blocks of the cache): for each group of 8 prompt tokens one kernel finds the 512 best blocks of every token, lists them in block order and marks the tokens that see each block, where the upstream graph runs a top-k of six kernels over the whole score matrix and two list kernels. The selected blocks are the same, ties included, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.7% less time on DGX Spark and 0.8% less on Jetson Thor (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs keep the upstream kernels unless the option is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_qsa_score", Env: "LLAMA_LOCALAI_EXT_QSA_SCORE",
		Patch: "ggml-ext/core/localai-ext-qsa-score.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of Qwen4 models: the scores of the blocks of the cache for a prompt batch (the lightning indexer, 4 heads) run on a kernel that computes 128 blocks against 32 tokens per CUDA block and skips the tiles that the causal mask hides, where the upstream kernel computes 64 blocks against 8 tokens and every tile. Each score keeps the float operations of the upstream kernel in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.0% less time on DGX Spark and 0.5% less on Jetson Thor than with localai_ext_qsa_pick alone (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_qsa_kv_max", Env: "LLAMA_LOCALAI_EXT_QSA_KV_MAX",
		Patch: "ggml-ext/core/localai-ext-qsa-kv-max.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of Qwen4 models with localai_ext_qsa_pick: the attention over the selected blocks takes the end of each list from the selection, where it scanned the whole mask, most of which is padding, to find it, and the mask past that end is filled without reading the selection. The mask has the same values and the attention reads the same blocks, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 0.4% less time at a microbatch of 4,096 and 1.0% less at 8,192 on DGX Spark, and 0.2% less on Jetson Thor, than with localai_ext_qsa_pick and localai_ext_qsa_score. On runs it on every NVIDIA GPU that runs localai_ext_qsa_pick. Off scans the whole mask. Discrete GPUs scan the whole mask unless the option is on, because none was measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_q8_few", Env: "LLAMA_LOCALAI_EXT_Q8_FEW",
		Patch: "ggml-ext/core/localai-ext-q8-few.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the matrix-vector and few-row matrix kernels quantise their input to 8 bits before each matmul, so an input that several matmuls read (the layer input of Qwen4 feeds up to eight projections) was quantised once per matmul. Now the first matmul keeps its quantised copy and the next matmuls of the same step read it. They read the bits that their own quantiser would write, so the output is bit-identical (same logits and same greedy text). On Jetson Thor, with localai_ext_hc_few_tr on, a step of 1 to 8 tokens was up to 0.8% faster and no step was slower in two rounds. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off quantises the input for each matmul. Discrete GPUs keep the upstream path unless the option is on, because none was measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_hc_few_tr", Env: "LLAMA_LOCALAI_EXT_HC_FEW_TR",
		Patch: "ggml-ext/core/localai-ext-hc-few-tr.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 1 to 8 tokens: the gate kernel of the hyper-connection mix adds 4 dot products per token over the 32 lanes of a warp, and it added them one after the other with 5 shuffles each (80 shuffles for 4 tokens). Now it adds them together, each lane passing half of its values on at each step (16 shuffles for 4 tokens). Each sum is still made of the same additions in the same order, so the output is bit-identical (same logits and same greedy text). On Jetson Thor a step of 8 tokens was 4.4% to 4.9% faster and a step of 4 tokens 1.7% to 3.6% faster. With localai_ext_q8_few, 8 served streams on DGX Spark went from 182.4 to 185.4 tok/s in all (1.7% faster) and one stream from 61.8 to 62.0 tok/s. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU that runs localai_ext_hc_few. Off adds the sums one after the other. Discrete GPUs keep the older kernel unless the option is on, because none was measured.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_ext_moe_down", Env: "LLAMA_LOCALAI_EXT_MOE_DOWN",
		Patch: "ggml-ext/core/localai-ext-moe-down.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed of mixture-of-experts models whose experts have no gate and a squared ReLU, soft-capped or not (NemoChonk Nano): the activation of the experts ran as its own pass over the hidden rows, and the down product then read them again to quantise them. Now the quantiser of the down product applies the activation as it reads the up product, so the hidden rows are read once and never written. The product is the upstream code with the same tiles, and the activation and the quantiser keep the float operations of the upstream kernels, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 7.0% less time on DGX Spark at a microbatch of 2,048 and 7.7% less at 4,096, and 4.0% less on Jetson Thor at 2,048. On runs it on every NVIDIA GPU. Off runs the activation as its own kernel. Discrete GPUs keep the upstream path unless the option is on, because none was measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_moe_half", Env: "LLAMA_LOCALAI_EXT_MOE_HALF",
		Patch: "ggml-ext/core/localai-ext-moe-half.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of mixture-of-experts models for steps of 2 to 8 tokens (the check of drafted tokens, or a few replies at once): the expert matrix-vector kernel gives each row a warp of 32 lanes, and for a matrix with short rows (the down projection of the Qwen4 experts, 512 values a row) half of the lanes only added zeros. Now each half of a warp takes its own rows, 4 rows a block. Each result is the sum of the same products in the same order, so the output is bit-identical (same logits and same greedy text). On DGX Spark (SM clock 2,190 MHz), in two rounds, a step of 2 tokens was 1.0% to 1.6% faster, 4 tokens 1.8% to 2.2% faster, 8 tokens 4.1% to 4.6% faster, and 2 sequences of 4 tokens 2.1% to 2.5% faster; a step of 1 token or of more than 8 tokens runs other kernels and is unchanged. On Jetson Thor with localai_ext_moe_few off (the expert path of DGX Spark), a step of 2 tokens was 6.2% faster, 4 tokens 8.6% faster and 8 tokens 13% faster in two rounds, and 4 replies of one token each 9% faster. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; where localai_ext_moe_few takes the experts (Jetson Thor) it has nothing to do. On runs it on every NVIDIA GPU. Off gives each row a whole warp. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_moe_tiles", Env: "LLAMA_LOCALAI_EXT_MOE_TILES",
		Patch: "ggml-ext/core/localai-ext-moe-tiles.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer",
		Doc: "Reply speed of mixture-of-experts models with NVFP4 experts for steps of 9 to 32 tokens (the check of drafted tokens for several replies at once): the expert matmul started one block for each possible tile of each token and expert pair, and with few tokens most of these blocks found no expert and stopped. Now a fixed number of blocks stays on the GPU for the whole product and takes only the tiles of the experts in use; a block copies the weights of a tile without waiting for each load, and asks the cache for the weights it reads next. Each tile runs the same operations on the same values in the same order, so the output is bit-identical (same logits on DGX Spark and on an RTX 5090). On DGX Spark (SM clock 2,197 MHz), a step of 12 to 32 tokens was 4.6% to 8.3% faster in two rounds; with drafted tokens, in three rounds, 4 streams were 3.5% to 8.8% faster and 8 streams 4.1% to 7.5% faster, and one stream, which runs other kernels, was unchanged. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (measured on DGX Spark). On runs it on every NVIDIA GPU. Off keeps the upstream launch. Discrete GPUs keep the upstream launch unless the option is on: on an RTX 5090 it measured 0.5% to 2.4% slower.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_head_screen", Env: "LLAMA_LOCALAI_EXT_HEAD_SCREEN",
		Patch: "ggml-ext/core/localai-ext-head-screen.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of greedy replies on models whose output head is stored as Q8_0 (Qwen4), for steps of 1 to 3 tokens whose logits only feed the token pick of the GPU (no sampler reads them, no drafter loaded): the head reads a 5-bit copy of its weights made from the Q8_0 values at load, keeps only the rows that can hold the largest value, and computes those rows exactly; the other rows are minus infinity. The picked token does not change. The copy takes 350 MB of GPU memory for the head of Qwen4-35B-A3B. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head. The full head also runs when memory is short and in every step that needs the logits.",
	},
	{
		Row:    RowReplies,
		Option: "localai_ext_head_screen_rows", Env: "LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS",
		Patch: "ggml-ext/core/localai-ext-head-screen.h", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "The output head screen also for steps of 2 to 8 rows: several greedy requests decoding together and the verify rows of speculative decoding (MTP). A tensor-core screen bounds every logit and only the rows that can be the largest are computed in full, with the sums of the upstream kernel, so the greedy tokens are the same (bit-identical). Greedy requests then keep the device greedy pick instead of backend sampling. At load each step width is timed on the GPU: a width whose screen is not clearly faster than the full head keeps the full head. Needs localai_ext_head_screen. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (the same rule as localai_ext_head_screen). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head for these steps. Discrete cards keep the upstream path unless the option is on.",
	},
	{
		Row: RowReplies, ChangesOutput: true, Maximum: true,
		Quality: "Probabilistic bound: the picked token is the one of the full head unless the bound fails, about once in 2^45 tokens; the rows it keeps are computed exactly.",
		Option:  "localai_ext_head_sketch", Env: "LLAMA_LOCALAI_EXT_HEAD_SKETCH",
		Patch: "ggml-ext/core/localai-ext-head-screen.h", Default: PatchOff, Hardware: "NVIDIA CUDA and AMD ROCm (32-lane waves)",
		Doc: "Reply speed of greedy replies at steps of 1 token with the output head screen (localai_ext_head_screen): the screen reads a 2-bit sketch of the head in place of its 5-bit copy (each row rotated by a fixed random rotation, two bits per value: 129 MB for the head of Qwen4-35B-A3B, 203 MB for NemoChonk Nano), and only the rows that can hold the largest value are computed exactly. The bound of the sketch is a probabilistic bound, not a proof: it holds except with a probability of about 2^-45 per token, so in very rare steps the picked token can differ from the full head. On Jetson Thor the screen of one token took 0.65 ms in place of 1.55 ms for Qwen4-35B-A3B and 0.98 ms in place of 2.33 ms for NemoChonk Nano. Off by default. The Maximum level of the replies row turns it on for NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Needs localai_ext_head_screen. On an AMD GPU with 32-lane waves that shares memory with the CPU (Strix Halo) there is no 5-bit copy: the sketch takes the place of the mat-vec of the full head for a reply that runs alone, and localai_ext_head_screen only has to stay not off. On Strix Halo the head of one token took 0.87 ms in place of 2.32 ms for Qwen4-35B-A3B and 1.42 ms in place of 3.68 ms for NemoChonk Nano. The Maximum level of the replies row turns it on there too. The idea is from the head sketch of gufo (MIT); no code of it is used.",
	},
	{
		Row:    RowReplies,
		Option: "localai_verify_ids", Env: "LLAMA_LOCALAI_VERIFY_IDS",
		Patch: "0367-greedy-verify-rows.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of greedy replies with speculative decoding (a drafter such as MTP, or n-gram drafting) on models with a vocabulary of 248,320 tokens (Qwen4). A verify step decodes the last token and the draft tokens of each reply (3 rows for a draft of 2), and the host then looks for the largest of the 248,320 logits of each row, one row after the other, while the GPU waits. With this switch on, the GPU picks the token of each row (up to 64 rows per step) and only the token numbers go back to the host. A row whose largest logit is tied, not a number or infinite goes back to the host sampler, so the accepted tokens are the same: the output is bit-identical. A reply with a grammar, token probabilities, a temperature, a penalty or a logit bias keeps the host pick, and so does a step that holds such a reply. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, MTP, two boots per arm) 8 replies at once decoded 5.5% and 5.7% faster on two kinds of prompts (28.8 and 26.3 tok/s per reply, from 27.3 and 24.8), faster in every group; one reply decoded 1.5% faster on one kind and within the spread between boots on the other. Auto runs it on Jetson Thor only; on GB10 it was not measured with this switch, so it stays off there. Discrete GPUs keep the host pick unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the host pick.",
	},
	{
		Row:    RowReplies,
		Option: "localai_verify_ids_taps", Env: "LLAMA_LOCALAI_VERIFY_IDS_TAPS",
		Patch: "0390-greedy-verify-rows-taps.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Reply speed of greedy replies with a block drafter of the DFlash family (DFlash, DFlash2, DSpark) on models with a vocabulary of 248,320 tokens (Qwen4). Such a drafter reads the inputs of some target layers, and the token pick on the GPU of localai_verify_ids skipped those verify steps: the logits of every row went to the host (7.9 MB for 8 rows) and the host looked for the largest logit of each row while the GPU waited. With this switch the GPU picks the token of each verify row in those steps too. The output does not change: a row with a tie, a NaN or an infinity goes to the host sampler, as before. It needs localai_verify_ids on. Automatic: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere; true turns it on wherever localai_verify_ids is on, false keeps the host pick in those steps.",
	},

	{
		Option: "localai_mxfp4_gb10", Env: "LLAMA_LOCALAI_MXFP4_GB10",
		Patch: "0150-cuda-mxfp4-gb10.patch", Default: PatchOff, Hardware: "NVIDIA GB10",
		ChangesOutput: true,
		Quality:       "The standalone test matched compact and indexed results across 28 layers with synthetic activations. Output differences against the standard kernel are unmeasured.",
		Doc:           "Experimental single-token MXFP4 expert projections on DGX Spark for NemoChonk Nano 95B-A7B. Off by default. A different summation order can change the generated text.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_softcap_relu_sqr", Env: "LLAMA_LOCALAI_SOFTCAP_RELU_SQR",
		Patch: "0154-cuda-softcap-relu-sqr-fusion.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer",
		Doc: "Prompt processing of Nemotron and NemoChonk models, whose expert layers use a clamped squared ReLU: the five graph nodes (scale, tanh, scale, relu, square) run as one kernel, so the activation is read and written once instead of twice. The same float operations run in the same order, so the output is bit-identical (the same greedy text and the same logits on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 512, 4,096 and 16,384 tokens of NemoChonk Nano 95B-A7B were 5.4% to 6.3% faster on GB10 and 2.5% to 3.4% faster on Thor, in every round, and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the two older fusions. On Jetson Orin the output was checked with op tests; its speed was not measured.",
	},
	{
		Row:    RowReplies,
		Option: "localai_mmq_few_dense", Env: "LLAMA_LOCALAI_MMQ_FEW_DENSE",
		Patch: "0155-cuda-mmq-few-dense.patch", Default: PatchOn, Hardware: "NVIDIA Thor",
		Doc: "Reply speed on Jetson Thor with 4 to 16 sequences or verify tokens in one step, for dense (not expert) weights stored as Q8_0 or Q6_K: the few-row matrix multiplication first prefetches the weight rows of its block into the cache in address order, which the upstream kernel does on DGX Spark (GB10) only. The sums and their order do not change, so the output is bit-identical. On Jetson Thor these matrix products ran 1% to 16% faster with 4 to 8 sequences. It runs for weights of 6 MiB or more: Q8_0 with up to 16 sequences, Q6_K with up to 8 sequences and rows of up to 4096 values; the other shapes measured slower or the same and keep the upstream code. Off runs the upstream kernel. Other GPUs, DGX Spark and the RTX 5090 included, are not changed.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "Not bit-identical: against the default kernels the largest relative difference of a matrix product was 2.9e-04 with 4 to 8 columns and 3.1e-07 with 9 to 24 columns; a greedy reply can differ.",
		Option:  "localai_mmq_few_short", Env: "LLAMA_LOCALAI_MMQ_FEW_SHORT",
		Patch: "0156-cuda-mmq-few-short.patch", Default: PatchAuto, Hardware: "NVIDIA GB10 and Thor",
		Doc: "Reply and prompt speed with several tokens in one step (decoding sequences, the verify batch of a draft, a small prompt chunk), for dense (not expert) weights stored as Q8_0 or Q6_K whose rows are shorter than 2048 values, such as the output projection of an attention block with a narrow inner width or the down projection of a shared expert: these rows run on the few-row matrix multiplication, where the mat-vec kernel (up to 8 tokens) and the batch kernel (9 to 24 tokens) ran before. Jetson Thor: from 4 tokens, where these matrix products ran 17% to 560% faster and models decoded up to 1.9% faster with 4 to 16 sequences; Automatic runs it there. DGX Spark (GB10): from 9 tokens, where these matrix products ran 39% to 135% faster but models ran the same within the noise, so it runs there only when the option is on. The kernels round differently, so the last bits of the output can differ. Off runs the upstream kernels. Other GPUs, the RTX 5090 included, are not changed.",
	},
	{
		Row:    RowReplies,
		Option: "localai_result_batch", Env: "LLAMA_LOCALAI_RESULT_BATCH",
		Patch: "0250-server-result-batch.patch", Default: PatchOn, Hardware: "Every backend",
		Doc: "The tokens that one decode step makes for the running requests reach the response streams together: one lock and one wake-up per step, where upstream takes the lock and wakes every waiting stream once for each request. The tokens and their order are the same. Off sends each token at once, as upstream does.",
	},
	{
		Row:    RowReplies,
		Option: "localai_yield_park", Env: "LLAMA_LOCALAI_YIELD_PARK",
		Patch: "0251-server-yield-park.patch", Default: PatchAuto, Hardware: "GPU that shares memory with the CPU",
		Doc: "A decode step runs while a helper thread answers metrics and slot queries. When the step ends and the helper holds no task, the server starts the next step without waking the helper and waiting for its answer. The queries are answered as before and the output is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere, which keeps the upstream hand-over.",
	},
	{
		Row:    RowReplies,
		Option: "localai_kpool_reuse", Env: "LLAMA_LOCALAI_KPOOL_REUSE",
		Patch: "0253-memory-kpool-state-reuse.patch", Default: PatchOn, Hardware: "Every backend",
		Doc: "Models with a pooled indexer (Qwen4): each decode step built its list of the pools to compute again in new vectors with one entry for every cell of the context, and cleared them. The server now keeps these vectors from one step to the next. The pools that a step computes are the same, so the output is the same. Off allocates and clears the vectors in every step, as before.",
	},
	{
		Row:    RowReplies,
		Option: "localai_kv_pad", Env: "LLAMA_LOCALAI_KV_PAD",
		Patch: "0310-kv-pad-per-sequence.patch", Default: PatchOn, Hardware: "Every backend",
		Doc: "With several parallel requests, the window that each step attends over is rounded up to a multiple of 256 cells, and the pool list of a Qwen4 indexer to 64 pools. Eight requests cross one of these roundings every 32 steps, and the server then builds the step again and runs it once without its captured graph: a step of +40 ms on a 55 ms step. The roundings now grow with the number of parallel requests (up to 2048 cells), so this happens about every 128 steps. The padded cells are masked, so the output is the same. One request keeps the upstream rounding. On by default on a GPU that shares its memory with the CPU (DGX Spark, Jetson Thor), where it was measured; every other load keeps the upstream rounding until it is measured there. Off uses the upstream rounding.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_mtp_prompt_lite", Env: "LLAMA_LOCALAI_MTP_PROMPT_LITE",
		Patch: "0350-mtp-prompt-lite.patch", Default: PatchAuto, Hardware: "Every backend; Automatic: NVIDIA or AMD with shared memory, NVIDIA 11.0 or newer",
		Doc: "Models with a multi-token prediction (MTP) drafter: while the model reads a prompt, and after each check of drafted tokens, the drafter runs its block over the same tokens only to fill its own key, value and indexer cache, which its next drafts read. It ran the whole block, with the attention, the feed-forward network and its experts, and nothing read the result. Now it computes only what the cache needs, and it prepares this step while the model still reads the prompt. The cache holds the same values, so the drafts and the output are the same. Automatic turns it on when every GPU of the load is an NVIDIA GPU that shares its memory with the CPU, compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor), or an AMD GPU that shares its memory with the CPU (a Strix Halo: the first token 1% to 2% sooner, the same decode speed, 2 rounds). On a GPU with its own memory the block costs little and a short prompt was a little slower, so Automatic keeps it off there. Off runs the whole block, as before.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "The tokens and their order are the same; a log-probability differs from the exact path's by the rounding of a float sum over the vocabulary, up to about 0.002 lower in the replies measured. Off restores the exact path. Qwen4-35B-A3B on Jetson Thor.",
		Option:  "localai_fast_logprobs", Env: "LLAMA_LOCALAI_FAST_LOGPROBS",
		Patch: "0356-logprobs-top-only.patch", Default: PatchAuto, Hardware: "Every backend; Automatic: GPU that shares memory with the CPU",
		Doc: "Replies that return log-probabilities (logprobs, top_logprobs): for every token the server built a candidate list of the whole vocabulary, took the exponential of every logit and divided every entry, about 3.8 ms per request and step on the CPU of a Jetson Thor with a 248,000-token vocabulary while the GPU waited. Now it selects the requested top tokens in one scan of the row and adds the exponentials with a vector exponential. On a Jetson Thor with Qwen4-35B-A3B, greedy replies with log-probabilities were 18% faster with one request and 48% faster with eight at once. The tokens and their order are the same; the probabilities differ in the last digits (about 2e-3 of their value at most with Qwen4) because the sum is taken in another order. In the measured replies they were lower than the exact path's by up to about 0.002. A request without log-probabilities does not change. Without the switch the server uses the exact path, which computes the same values as upstream with less work. On by default when every GPU of the load shares its memory with the CPU, where it was measured; a GPU with its own memory and a CPU load keep the exact path until they are measured. Off uses the exact path.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_mtp_prompt_tail", Env: "LLAMA_LOCALAI_MTP_PROMPT_TAIL",
		Patch: "0359-mtp-prompt-tail.patch", Default: PatchOff, Hardware: "Every backend",
		Doc: "Models with a multi-token prediction (MTP) drafter. While the model reads a long prompt, the drafter reads only the last 4096 tokens of it instead of every token, so a long prompt starts the reply sooner. The model still reads every token and checks every drafted token, so the text is the same as without this switch, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. Only the drafts can change: after a long prompt, drafted decoding can accept fewer tokens. A prompt with images is read whole. Off makes the drafter read every token, as before.",
	},
	{
		Row:    RowPrompts,
		Option: "localai_state_arena", Env: "LLAMA_LOCALAI_STATE_ARENA",
		Patch: "0365-state-arena.patch", Default: PatchAuto, Hardware: "NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "Prompt speed on NVIDIA GPUs: the state copies of a prompt (the context checkpoints inside a long prompt, the save of a finished prompt to the RAM prompt cache and the restore of a cached prompt) use one block of host memory that is registered with the GPU once, at load, instead of registering the buffer of every copy again while the GPU waits. On a Jetson Thor with Qwen4-35B-A3B and 8 slots, the wait of a request that comes right after a finished 16K-token prompt went from 58 ms to 20 ms (the save of that prompt from 58 ms to 11 ms), and each checkpoint takes about 6 ms less. On that Thor, requests that find the server idle do not change. On a DGX Spark (GB10) the same wait went from 159 ms to 18 ms, that 16K request answered 6% sooner, and requests of 512 and 4096 tokens answered 3% to 11% sooner. The copies move the same bytes, so the output does not change. The block is the size of the RAM prompt cache plus a quarter (at least 512 MiB), at most an eighth of the host memory and half of the memory that is free after the load, and the system cannot page it out (about 9 GB on that Thor, pinned at load in about half a second). A copy that does not fit uses the previous path. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor and DGX Spark). On runs it on every NVIDIA GPU, also on a card with its own memory, where it was not measured. Off registers every copy, as upstream.",
	},
	{
		Row:    RowReplies,
		Option: "localai_mtp_wide", Env: "LLAMA_LOCALAI_MTP_WIDE",
		Patch: "0311-mtp-wide.patch", Default: PatchAuto, Hardware: "Every backend with native MTP",
		Doc: "Models with a multi-token prediction (MTP) head in Automatic drafting, one request at a time: a draft has up to 16 tokens instead of 6, and text that accepts few draft tokens gets drafts of two tokens instead of a rest of the drafter. The model verifies every draft token. Qwen4-35B-A3B on Jetson Thor replied 12.8% faster over ten prompts (lists 18.5%, code 17.7%, series 16.5%, JSON 13.8%, tables 2.2%, prose equal). On a DGX Spark a draft limit of 16 was not faster, and a model with a separate MTP draft file (NemoChonk) was slower with wide drafts, so Automatic turns this on only on Jetson Thor for an MTP head inside the model file. A draft length the model sets wins.",
	},
	{
		Row:    RowReplies,
		Option: "localai_mtp_one_stream", Env: "LLAMA_LOCALAI_SPEC_MULTI_STREAMS", OffValue: "2",
		Patch: "draft_policy.h", Default: PatchAuto, Hardware: "DGX Spark (GB10) and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file",
		Doc: "A model with a multi-token prediction (MTP) head inside its file, one request at a time: the drafter drafts a fixed 3 tokens at every step and does not rest, as it already does for several requests, where before it timed three drafting arms and rested between them. The model verifies every draft token. Qwen4-35B-A3B NVFP4 on a DGX Spark, one request: documents 22%, conversation 42%, structured text 11% and prose 8% faster, and the speed varies 0.5% from round to round instead of up to 25%. With 4 and 8 requests the speed is between 3% lower and 7% higher. Automatic turns it on on a GB10 and on an AMD GPU that shares memory with the CPU (a Strix Halo), for a model with its MTP head inside the file and no draft length set; discrete GPUs, Jetson Thor and block drafters keep their defaults. On a Strix Halo (AMD, shared memory) with Qwen4-35B-A3B IQ2_XS, one request, three 512-token prompts, 2 rounds: documents 92.1 tokens per second against 76.5 for the earlier Automatic mode (20% faster; stock llama.cpp MTP with 2 drafted tokens 84.9 and with 3 tokens 91.0, measured in another run), structured text 100.3 against 98.9 (1% faster; stock 87.3 and 87.5), 4 requests 8% faster in total. false goes back to the earlier behaviour (the variable is then 2).",
	},
	{
		Row:    RowReplies,
		Option: "localai_mtp_vocab_paired", Env: "LLAMA_LOCALAI_SPEC_VOCAB_PAIRED",
		Patch: "draft_vocab_policy.h", Default: PatchAuto, Hardware: "DGX Spark (GB10), Jetson Thor and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file (GB10 and Jetson Thor also with the head in a separate draft file)",
		Doc: "The guard of the draft vocabulary of an MTP head decides between the short list of tokens (1.0 ms per drafted token) and the full head (2.7 ms). With paired probes it tries both heads on the same replies, in turns of 4 steps, so the choice no longer depends on which text came first; the full head must be 10% faster to win. The model verifies every draft token. With the one-stream drafts on a DGX Spark, one request, it is part of the gain of localai_mtp_one_stream (paired probes alone: +9% to +18% on three kinds of text). On a Strix Halo it is part of the gain of the same switch. Automatic turns it on on a GB10, on an AMD GPU that shares memory with the CPU and, with localai_mtp_wide, on Jetson Thor for a model with its MTP head inside the file, and for a model whose MTP head is a separate draft file (NemoChonk) on NVIDIA GPUs that share the memory of the CPU (compute capability 11.0 or newer). On Jetson Thor, NemoChonk with a separate MTP file, the earlier windows already held the short list for most of a run, so the change is small there (one stream, documents 4% faster, structured text level; four streams within the spread of the runs). A GPU with its own memory keeps the windows for a separate draft file. false keeps the windows that compare the heads one after the other.",
	},
	{
		Row:    RowReplies,
		Option: "localai_mtp_len_tune", Env: "LLAMA_LOCALAI_SPEC_LEN_TUNE",
		Patch: "draft_policy.h", Default: PatchAuto, Hardware: "NVIDIA GPU with its own memory, a model with its MTP head inside the file",
		Doc: "A model with a multi-token prediction (MTP) head inside its file: the number of tokens the drafter proposes in a step is measured on your machine instead of fixed. The server times its steps at the current length and, now and then, at one token longer and one shorter, follows how many draft tokens the model accepts at each position, and moves to the length with the most predicted tokens per second. A single request also drafts the way several requests do, without resting the drafter, and the guard of the draft vocabulary compares its two heads on the same replies. The model verifies every draft token, so the output does not change. Qwen4-35B-A3B NVFP4 on an RTX 5090, one request, 3 rounds: decoding 18% faster than stock llama.cpp MTP with a 512-token prompt and 13% faster with a 4K prompt, where the earlier Automatic mode was 8% and 3% slower. With 4 and 8 requests it is equal to stock llama.cpp MTP or faster. Automatic turns it on when every GPU of the load is an NVIDIA card with its own memory, for a model with its MTP head inside the file and no draft length set; Jetson Thor and DGX Spark keep their fixed lengths and other GPUs keep automatic mode. false goes back to automatic mode.",
	},
	{
		Row:    RowReplies,
		Option: "localai_draft_window_price", Env: "LLAMA_LOCALAI_SPEC_WINDOW_PRICE",
		Patch: "draft_policy.h", Default: PatchOff, Hardware: "Any GPU, a model with its MTP head inside the file",
		Doc: "A model with a multi-token prediction (MTP) head inside its file: the server picks the number of draft tokens of each decoding round instead of one fixed length. It times rounds of each length on your machine, follows how often the model accepts the draft token at each position, and drafts the length with the most expected tokens per second, the same length for every request of the round. The length the server drafts without this setting stays as a floor: now and then a few rounds draft it, and when they are faster the server goes back to it for a while. The model verifies every draft token. It acts from 2 requests at a time; one request keeps its length. It is off by default: on an RTX 5090 it decoded 3% to 13% slower than the measured length. true turns it on, and a draft length you set turns it off.",
	},
	{
		Row:    RowReplies,
		Option: "localai_draft_accept_gate", Env: "LLAMA_LOCALAI_SPEC_ACCEPT_GATE",
		Patch: "draft_policy.h", Default: PatchOff, Hardware: "Any GPU, a model with its MTP head inside the file",
		Doc: "A model with a multi-token prediction (MTP) head inside its file drafts a fixed number of tokens per round on some devices. With this switch the drafter drafts a longer window (5 tokens) while the measured acceptance of the first two draft positions is high (about 0.84 or more, for example on structured output) and returns to the fixed length when it falls (about 0.79 or less). The model verifies every draft token, so each emitted token is the model's own choice. Off by default. A draft length that you set turns it off. The window price (localai_draft_window_price) replaces it when both are on.",
	},
	{
		Row:    RowReplies,
		Option: "localai_dflash_one_stream", Env: "LLAMA_LOCALAI_DFLASH_ONE_STREAM",
		Patch: "draft_policy.h", Default: PatchAuto, Hardware: "Any GPU, a DFlash-family drafter; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "A DFlash-family drafter (spec_type draft-dflash2 and the like), one request at a time: the drafter drafts 3 tokens at every step, 7 while the first two draft positions are accepted at about 0.84 or more (for example on structured text), and does not rest, where before automatic mode timed its drafting arms and rested the drafter between them (on structured text 40% of the steps were plain steps). The model verifies every draft token. Several requests keep their own rule. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer) when no draft length is set; discrete cards keep the arms until they are measured. false keeps the arms.",
	},
	{
		Row:    RowReplies,
		Option: "localai_draft_quant", Env: "LLAMA_LOCALAI_DRAFT_QUANT",
		Patch: "draft_quant.h", Default: PatchAuto, Hardware: "Any GPU, a drafter file with full-precision matrices; Automatic: NVIDIA with shared memory, 11.0 or newer",
		Doc: "A drafter file with full-precision matrices (BF16 or F16, at least a quarter of its weight bytes), for example a DFlash-family drafter or an MTP draft model that you give as the draft model: the server quantizes those matrices once to Q8_0, keeps the tensors that are already quantized or F32 as they are, and loads that copy. The drafter reads its weights at every drafted round, so the smaller copy is faster: a DFlash2 drafter of Qwen4-35B-A3B goes from 754 MiB (BF16) to 401 MiB, and one request decoded 3.5% to 4.8% faster on Jetson Thor, with the same greedy reply in 24 of 24 prompts. A NemoChonk Nano MTP draft file, with BF16 attention, head and embedding and MXFP4 experts, gets Q8_0 copies of its BF16 matrices and keeps its experts. The model verifies every draft token, so each emitted token is the model's own choice. The copy is written to a folder named .localai-draft-cache next to the drafter file, with a hash of the source file and the type in its name. A second file next to it holds the hash of the copy, which the server checks at every load. It costs the disk of the copy, which is smaller than the drafter file, and some seconds at the first load. Any error loads the original file. A drafter that is mostly quantized is loaded as it is. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer); other GPUs load the file as it is until they are measured. false loads the file as it is.",
	},
	{
		Row: RowPrompts, ChangesOutput: true, Maximum: true,
		Quality: "A change of the micro-batch alone (2048 to 1024) gives mean KL 0.040 at a 4K and 0.053 at a 16K context against the default output, the same top token at 93.0% and 93.3% (Qwen4-35B-A3B on GB10); the 4096 chunk gives 0.042 and 0.060, the same top token at 93.2% and 93.1%; with localai_ext_moe_fp4 on, the 4096 chunk against the 2048 chunk gives 0.071 and 0.062, the same top token at 89.3% and 89.9%; on Jetson Thor the 4096 chunk alone gives 0.021 and 0.018 against the 2048 chunk on Qwen4-35B-A3B, where a change of 2048 to 1024 gives 0.020 and 0.018, and 0.0022 and 0.0023 on NemoChonk Nano (0.0023 and 0.0021).",
		Option:  "localai_prompt_chunk", Env: "LLAMA_LOCALAI_PROMPT_CHUNK",
		Patch: "prompt_chunk.h", Default: PatchAuto, Hardware: "GPU",
		Doc: "Prompt reading of a model on a GPU, when the batch size is the one LocalAI picked (not one you set): the batch and the micro-batch grow from 2048 to 4096 tokens, so a prompt is read in fewer chunks and a mixture-of-experts model reads its expert weights fewer times. This changes the numerical output: the kernels sum in another order for another batch size, so the last bits differ, as for any change of the batch size. The compute buffer grows with the chunk, and the memory fit counts it. A model with a batch or micro-batch of your own, an embedding model and a model on the CPU keep their sizes. Automatic turns it on on DGX Spark (GB10) for a model with one parallel slot (parallel 1) when localai_ext_moe_fp4 is on, the experts are NVFP4 and the free memory holds the second copy of the experts that this operation keeps: it reads every expert weight once per micro-batch, and with it prompts of 4K and 16K tokens of Qwen4-35B-A3B were read 6.9% and 6.0% faster. Automatic also turns it on for a model with the batch of 2048 that LocalAI picks, on NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer, when the architecture of the model is one where it was measured (Qwen4 and NemoChonk): on DGX Spark (GB10) prompts of 4K and 16K tokens were read 6.5% and 5.1% faster on Qwen4-35B-A3B and 7.6% and 8.6% faster on NemoChonk Nano, and on Jetson Thor 11.7% and 11.3% faster on Qwen4-35B-A3B and 10.6% and 11.1% faster on NemoChonk Nano. T On sets the longer chunk on every GPU and for any number of slots, and with several slots it runs only in steps where no slot decodes while localai_prompt_chunk_slots is on.",
	},
	{
		Row: RowPrompts, ChangesOutput: true,
		Quality: "Only where localai_prompt_chunk gives a longer chunk: prompts read in a step next to decoding slots use the batch of the load before the chunk, so their output is that of a load without the chunk; prompts read alone use the chunk (see localai_prompt_chunk).",
		Option:  "localai_prompt_chunk_slots", Env: "LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS",
		Patch: "prompt_chunk.h", Default: PatchAuto, Hardware: "GPU",
		Doc: "Prompt chunk of a load with several parallel slots (paged serving gives 8 to a model that does not set parallel). The longer prompt chunk of localai_prompt_chunk runs only in steps where no slot decodes. While one or more slots decode, a step holds at most the batch the load had before the chunk (2048 tokens), so the gap between the tokens of the decoding slots stays as it is without the chunk. Automatic is on: the Automatic rule of localai_prompt_chunk (localai_ext_moe_fp4 on DGX Spark, NVFP4 experts, enough free memory) then also applies to loads with several slots, and an explicit chunk (localai_prompt_chunk on, or the Maximum level) is held back in steps with decoding slots. Off keeps the earlier behaviour: Automatic needs one slot, and an explicit chunk runs in every step. No effect when localai_prompt_chunk gives no longer chunk.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "With the same seed, the GPU gives the CPU token in 100 percent of 1000 draws with top-k 40 and top-p 0.95, and in 93 percent of 200 draws without top-k. With min-p alone the token for a seed differs, because the candidates are in another order, but the token histograms agree with the CPU (chi-square 2.0 on 2 degrees of freedom). Qwen4-35B-A3B on Jetson Thor.",
		Option:  "localai_gpu_sample_temp", Env: "LLAMA_LOCALAI_GPU_SAMPLE_TEMP",
		Patch: "backend_sampling.h", Default: PatchAuto, Hardware: "GPU that shares memory with the CPU",
		Doc: "Replies with a temperature above 0 and the usual filters (top-k, top-p, min-p): the GPU picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. On Jetson Thor that CPU work cost 0.7 ms per step for one request and 2.9 ms for four; the GPU does it in under 0.1 ms. Reply speed at temperature 1.0 was 3 percent faster with one request and 7 percent faster with four, the same as at temperature 0. A request with a penalty, a grammar, a logit bias, XTC, typical-p, Mirostat, DRY, top-n-sigma or token probabilities keeps the CPU path, as do more than 8 requests at once and a model that drafts (MTP or a draft model). The seeded token can differ from the CPU token in a few draws, because the GPU adds in another order; the distribution is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere.",
	},
	{
		Row: RowReplies, ChangesOutput: true,
		Quality: "A presence or frequency penalty gives the CPU token. A repeat penalty is applied as a multiplication by the inverse where the CPU divides, so in a rare near tie the other token can win. Qwen4-35B-A3B on NVIDIA GB10, Jetson Thor.",
		Option:  "localai_gpu_sample_penalty", Env: "LLAMA_LOCALAI_GPU_SAMPLE_PENALTY",
		Patch: "backend_sampling.h", Default: PatchAuto, Hardware: "GPU that shares memory with the CPU",
		Doc: "Replies with a repeat, frequency or presence penalty and a penalty window of 1 to 1024 tokens (several model families set a presence penalty by default): the GPU applies the penalty and picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. A request with DRY, XTC, typical-p, Mirostat, top-n-sigma, a logit bias, a grammar or token probabilities keeps the CPU path, as do a larger window, more than 8 requests at once and a model that drafts (MTP or a draft model). A presence or frequency penalty gives the same token as the CPU; with a repeat penalty the GPU multiplies by the inverse where the CPU divides, so in a rare near tie the other token can win. On by default when every GPU of the load shares its memory with the CPU. It was measured on NVIDIA GB10, Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere.",
	},
	{
		ChangesOutput: true,
		Quality:       "The lane reads a prompt in the steps of a prompt read alone, so the output is that of the prompt read with no other request decoding. On the normal path a prompt read beside decoding requests can be cut into other steps, so the last bits, and a greedy reply, can differ from the reply with the lane off. On the CPU, with the steps aligned, the reply was the same and the moved state byte-identical.",
		Option:        "localai_prompt_lane", Env: "LLAMA_LOCALAI_PROMPT_LANE",
		Patch: "0361-server-prompt-lane.patch", Default: PatchOff, Hardware: "Every backend",
		Doc: "Reply speed while a long prompt is read: a prompt of 4096 tokens or more, with nothing to reuse, that arrives while other requests write their replies is read in a second context on the same model, on a thread of its own, beside the decode steps of the other requests, and then moved into its slot. The replies slow down less during the read. On a GPU that shares memory with the CPU, with three replies and a 16K-token prompt (Qwen4-35B-A3B), they kept 44 percent of their speed instead of 12 percent at the default share of 0.45, and the prompt took about 3 percent longer. It costs a second context: memory for the context of one slot and its compute buffer, and a host buffer for the move (at most 1 GiB). The normal path stays for a prompt read alone, a shorter prompt, a prompt that reuses a cached prefix, a prompt with images or audio, a model with one slot, a draft model or an MTP head, LoRA adapters and the MoE cache. Context checkpoints are made at the same places as on the normal path. A prototype, off by default on every device; true turns it on.",
	},
	{
		ChangesOutput: true,
		Quality:       "Each row of 2 to 64 gets the bits that the same token gets when it is decoded alone, so with one reply at a time a greedy reply with a drafter (MTP, DFlash2) is the same as without one (24 of 24 on Jetson Thor, Qwen4-35B-A3B). The last bits, and so a greedy reply, can differ from the reply with the switch off.",
		Option:        "localai_exact_verify", Env: "LLAMA_LOCALAI_EXACT_VERIFY",
		Patch: "0368-exact-verify.patch", Default: PatchOff, Hardware: "NVIDIA CUDA; off by default",
		Doc: "Exact verify: each row of a small batch (2 to 64 rows, such as the verify rows of speculative decoding) gets the same bits as the same token decoded alone, so with one reply at a time a greedy reply with a drafter (MTP, DFlash2) is the same as without one: 24 of 24 replies on Jetson Thor with Qwen4-35B-A3B. Several replies decoded at once can still differ. Off by default on every device, and Maximum does not turn it on. It costs decode speed: with MTP, one reply was 38% to 43% slower on Jetson Thor and 23% to 24% slower on NVIDIA GB10, eight replies at once 52% to 61% slower; without a drafter, 20% (Thor) and 11% (GB10) slower.",
	},
}

// GroupPatches is the editor section of the patch switches.
const GroupPatches es.Group = "localai_patches"

// patchFlags are the table entries of the patch switches: plain options
// LocalAI's backend reads, with no llama-server flag.
func patchFlags() []es.Flag {
	out := make([]es.Flag, 0, len(PatchSwitches))
	for _, s := range PatchSwitches {
		out = append(out, es.Flag{
			Key: s.Option, Target: es.TargetOption, Path: "options", Option: s.Option,
			Type: es.TypeBool, Default: string(s.Default), Group: GroupPatches, LocalAIOnly: true,
			Env: s.Env, Hardware: s.Hardware, Doc: s.Doc, ChangesOutput: s.ChangesOutput, Quality: s.Quality,
		})
	}
	return out
}

// maximumQuality is the measured line each row shows for its Maximum level:
// where Maximum applies, then the figures of its Maximum switches, as the
// patch notes record them.
var maximumQuality = map[string]string{
	RowPrompts: "Maximum turns its steps on only on the devices where they were measured: Jetson Thor and GB10 today. Output differs slightly: mean KL 0.006 to 0.014 against the exact path, same top token at 96% to 98% of positions; the wider int8 matrix multiplication adds a change about the size of a change of the batch size; the 16-bit residual streams add a change of that size or less; the NVFP4 expert kernel on DGX Spark adds a larger one, mean KL 0.061 to 0.072 against the default output (Qwen4-35B-A3B).",
	RowReplies: "Maximum turns its steps on only on the devices where they were measured: Jetson Thor and GB10 today. Output can differ in the last bits, and a greedy reply can differ.",
}

// maximumOptions are the options of the Maximum level of each row. The
// backend (grpc-server.cpp) reads one and turns on the Maximum switches of
// the row that the model and the environment leave unset, on the devices
// that device_rules.h admits for each of them.
var maximumOptions = map[string]string{
	RowPrompts: "localai_maximum_prompts",
	RowReplies: "localai_maximum_replies",
}

// maximumFlags are the table entries of the Maximum levels. The editor draws
// each one only as the Maximum level of its row (es.SpeedRow.MaxKey).
func maximumFlags() []es.Flag {
	rows := []struct{ id, name string }{{RowPrompts, "faster prompts"}, {RowReplies, "faster replies"}}
	out := make([]es.Flag, 0, len(rows))
	for _, r := range rows {
		out = append(out, es.Flag{
			Key: maximumOptions[r.id], Target: es.TargetOption, Path: "options", Option: maximumOptions[r.id],
			Type: es.TypeBool, Default: "off", Group: GroupPatches, LocalAIOnly: true,
			Doc: "The Maximum level of the " + r.name + " row: turns its Maximum steps on, only on devices where they were measured (Jetson Thor and GB10 today). A step that the model or the environment sets keeps that value.",
		})
	}
	return out
}

// speedRows builds the speed rows from the switch table, in the order of the
// quick setup.
func speedRows() []es.SpeedRow {
	var out []es.SpeedRow
	for _, id := range []string{RowPrompts, RowReplies, RowLargerThanMemory} {
		row := es.SpeedRow{ID: id, Levels: []string{es.LevelOff, es.LevelAuto}}
		for _, s := range PatchSwitches {
			if s.Row != id {
				continue
			}
			row.Switches = append(row.Switches, es.SpeedSwitch{Key: s.Option, ChangesOutput: s.ChangesOutput, Quality: s.Quality, Maximum: s.Maximum})
			if s.Maximum {
				row.Quality = maximumQuality[id]
			}
		}
		if row.Quality != "" {
			row.Levels = append(row.Levels, es.LevelMax)
			row.MaxKey = maximumOptions[id]
		}
		if id == RowLargerThanMemory {
			row.Needs = es.NeedsDisk
		}
		if len(row.Switches) > 0 {
			out = append(out, row)
		}
	}
	return out
}
