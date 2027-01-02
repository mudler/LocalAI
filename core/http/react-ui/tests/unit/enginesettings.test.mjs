import test from 'node:test'
import assert from 'node:assert/strict'
import {
  normalizeSchema, groupItems, readItem, writeItem, validate, readOption, writeOption, writeEntry,
  readEntry, readCombined, writeCombined, placementRequest, placementModes, choiceFromPlacement, patternOf,
  validateOverride, ownedOptionNames, rawOptions, replaceRawOptions, validateRawOption,
  rawOptionFor, applyPreset, applyParsed, describeChanges, undoChanges, diffPaths, unflatten,
  optionNames, hasCapability, readProfile, withProfile, resolveProfile, CUSTOM_PROFILE, CONCURRENCY_SET, PLACEMENT_SET, PATCHES_GROUP,
  namedChoice,
} from '../../src/utils/engineSettings.js'
import { ALL_LAYERS, isAllLayers } from '../../src/utils/placement.js'
// The answers of the real handlers (pkg/enginesettings), saved for the specs.
import SCHEMA from '../../e2e/fixtures/engine-llamacpp-schema.json' with { type: 'json' }
import INKLING from '../../e2e/fixtures/engine-llamacpp-parse-inkling.json' with { type: 'json' }
import MIXED from '../../e2e/fixtures/engine-llamacpp-parse-mixed.json' with { type: 'json' }

const schema = normalizeSchema(SCHEMA)
const items = schema.items
const byId = Object.fromEntries(items.map(i => [i.id, i]))
const loadMode = schema.combined.find(c => c.id === 'load_mode')
const preset = (id) => schema.presets.find(p => p.id === id)
const OT = schema.placement.names

// A second engine with a table of its own and no capability.
const TOY = normalizeSchema({
  id: 'toy-engine', name: 'Toy', capabilities: [], groups: ['limits'],
  flags: [
    { key: 'max_model_len', target: 'config', path: 'context_size', type: 'int', min: 1, doc: 'x', group: 'limits' },
    { key: 'eager', target: 'option', path: 'options', option: 'enforce_eager', option_aliases: ['eager'], type: 'bool', doc: 'y', group: 'limits' },
  ],
})

test('engine settings: the schema becomes settings with ids, types and flags', () => {
  assert.equal(schema.id, 'llama-cpp')
  assert.equal(schema.binary, 'llama-server')
  assert.equal(byId.context_size.type, 'int')
  assert.equal(byId.context_size.flag, '--ctx-size')
  assert.equal(byId.context_size.name, 'context_size')
  assert.equal(byId['options.ubatch'].option, 'ubatch')
  assert.equal(byId['options.ubatch'].flag, '-ub')
  assert.deepEqual(byId['options.ubatch'].names, ['ubatch', 'n_ubatch'])
  assert.equal(byId.flash_attention.type, 'enum')
  assert.deepEqual(byId.flash_attention.enum, ['on', 'off', 'auto'])
  assert.equal(byId['parameters.temperature'].type, 'float')
  assert.equal(byId['parameters.temperature'].key, 'parameters.temperature')
  assert.equal(byId['options.use_jinja'].group, 'template')
  assert.equal(byId.threads.group, 'speed')
  assert.ok(byId.mmlock)
  assert.ok(byId['options.-ot'])
  assert.ok(hasCapability(schema, 'command-line'))
  assert.ok(hasCapability(schema, 'tensor-placement'))
})

test('engine settings: the list form and messy entries still read', () => {
  const got = normalizeSchema([{ key: 'threads', type: 'integer', group: 'Memory & speed', flag: '--threads' }, { option: 'x', type: 'bool' }, { type: 'int' }, null])
  assert.equal(got.items.length, 2)
  assert.equal(got.items[0].type, 'int')
  assert.equal(got.items[0].flag, '--threads')
  assert.equal(got.items[0].group, 'memory_speed')
  assert.equal(got.items[1].id, 'options.x')
  assert.equal(got.placement, null)
  assert.deepEqual(normalizeSchema(null).items, [])
})

test('engine settings: blocks follow the schema groups; composite settings are left out', () => {
  const blocks = groupItems(schema)
  assert.deepEqual(blocks.map(g => g.id), ['memory', 'speed', 'localai_patches', 'serving', 'placement', 'sampling', 'template', 'speculative', 'engine_advanced'])
  // The rarely used and risky settings are drawn closed.
  assert.deepEqual(blocks.filter(g => g.collapsed).map(g => g.id), ['engine_advanced'])
  // The speculative group is the Drafting section, drawn open.
  assert.equal(blocks.find(g => g.id === 'speculative').drafting, true)
  const advanced = blocks.find(g => g.id === 'engine_advanced').items.map(i => i.id)
  for (const id of ['options.context_shift', 'options.kv_unified', 'options.cont_batching', 'options.backend_sampling_min_slots', 'options.backend_sampling_greedy_max_slots']) assert.ok(advanced.includes(id), id)
  const block = (id) => blocks.find(g => g.id === id)
  assert.equal(block('placement').placement, true)
  assert.deepEqual(block('serving').items.map(i => i.id), [
    'options.parallel', 'options.paged_kv', 'options.paged_preempt', 'options.prefill_budget', 'options.prefill_long', 'options.kv_pool_tokens',
    'options.kv_output_reserve', 'options.slot_attach', 'options.admission_order', 'options.prefill_cap', 'options.lazy_idle_save', 'options.cache_idle_slots', 'options.n_cache_reuse', 'options.slot_prompt_similarity', 'options.kv_unified_per_slot',
  ])
  // An alias in a file reads into its field, and a write uses the canonical name.
  const unified = byId['options.kv_unified']
  assert.equal(readItem({ options: ['unified_kv:false'] }, unified), false)
  const aliased = { options: ['unified_kv:false', 'paged_serving:true', 'max_prefill_tokens:auto'] }
  writeItem(aliased, unified, true)
  assert.deepEqual(aliased.options, ['kv_unified:true', 'paged_serving:true', 'max_prefill_tokens:auto'])
  assert.equal(readItem(aliased, byId['options.prefill_budget']), 'auto')
  assert.equal(readItem(aliased, byId['options.paged_kv']), true)
  const memory = blocks[0].items.map(i => i.id)
  assert.ok(memory.includes('context_size'))
  assert.ok(!memory.includes('mmap'))
  assert.ok(!memory.includes('options.direct_io'))
  assert.deepEqual(blocks[0].combined.map(c => c.id), ['load_mode'])
  assert.ok(!blocks.flatMap(g => g.items).some(i => i.id === 'options.-ot'))
})

test('engine settings: the patch switches carry their variable and hardware, in a group of their own', () => {
  const patches = groupItems(schema).find(g => g.id === 'localai_patches')
  assert.deepEqual(patches.items.map(i => i.id), ['options.localai_mmq_stream_k_order', 'options.localai_fa_ncols2', 'options.localai_pdl_stage', 'options.localai_mmq_few_start', 'options.localai_moe_group_small', 'options.localai_drop_page_cache', 'options.localai_fast_sample', 'options.localai_graph_arenas', 'options.localai_split_gate', 'options.localai_small_k_inclusive', 'options.localai_mmvq_geom', 'options.localai_li_small_tile', 'options.localai_hc_norm', 'options.localai_rdna35_q6k_mmq', 'options.localai_rdna35_fa_wmma_nogqa', 'options.localai_moe_reduce_order', 'options.localai_metal_moe_fewrow', 'options.localai_metal_fa_gqa', 'options.localai_moe_stream', 'options.localai_moe_prefetch', 'options.localai_moe_cache_preload', 'options.localai_prompt_sweep', 'options.localai_mmq_fused_iq', 'options.localai_fa_q4_0_rows', 'options.localai_ngram_auto', 'options.localai_mtp_lookup', 'options.localai_mmq_group', 'options.localai_gdn_mma', 'options.localai_ssm_conv_prefill', 'options.localai_direct_pack', 'options.localai_expert_pf', 'options.localai_moe_groups', 'options.localai_int8_dense', 'options.localai_glue', 'options.localai_gdn_ninfer', 'options.localai_gdn_heads', 'options.localai_qkv_conv', 'options.localai_qkv_conv_replay', 'options.localai_gdn_close_split', 'options.localai_attn_glue', 'options.localai_prefill_fusion', 'options.localai_ext_hc_pre', 'options.localai_ext_hc_gate_mma', 'options.localai_ext_hc_gate_tile', 'options.localai_ext_moe_fp4', 'options.localai_ext_moe_mxfp4', 'options.localai_ext_hc_post', 'options.localai_ext_ffn_post', 'options.localai_int8_dense_wide', 'options.localai_int8_dense_band', 'options.localai_ext_rows16', 'options.localai_nvfp4_mmvq_geom', 'options.localai_ext_moe_few', 'options.localai_ext_hc_few', 'options.localai_ext_gdn', 'options.localai_ext_gdn_replay', 'options.localai_ext_gdp', 'options.localai_gdn_qkv_bf16', 'options.localai_gdn_z_bf16', 'options.localai_int8_dense_tma', 'options.localai_int8_dense_early', 'options.localai_top_k_chunk', 'options.localai_ext_hc_link', 'options.localai_q1_mmvq', 'options.localai_ext_hc_few_pair', 'options.localai_ext_qsa_pick', 'options.localai_ext_qsa_score', 'options.localai_ext_qsa_kv_max', 'options.localai_ext_q8_few', 'options.localai_ext_hc_few_tr', 'options.localai_ext_moe_down', 'options.localai_ext_moe_half', 'options.localai_ext_moe_tiles', 'options.localai_ext_head_screen', 'options.localai_ext_head_screen_rows', 'options.localai_ext_head_sketch', 'options.localai_verify_ids', 'options.localai_verify_ids_taps', 'options.localai_mxfp4_gb10', 'options.localai_result_batch', 'options.localai_yield_park', 'options.localai_kpool_reuse', 'options.localai_kv_pad', 'options.localai_mtp_prompt_lite', 'options.localai_fast_logprobs', 'options.localai_mtp_prompt_tail', 'options.localai_state_arena', 'options.localai_softcap_relu_sqr', 'options.localai_mmq_few_dense', 'options.localai_mmq_few_short', 'options.localai_mtp_wide', 'options.localai_mtp_one_stream', 'options.localai_mtp_vocab_paired', 'options.localai_mtp_len_tune', 'options.localai_draft_window_price', 'options.localai_draft_accept_gate', 'options.localai_dflash_one_stream', 'options.localai_draft_quant', 'options.localai_prompt_chunk', 'options.localai_prompt_chunk_slots', 'options.localai_gpu_sample_temp', 'options.localai_gpu_sample_penalty', 'options.localai_prompt_lane', 'options.localai_exact_verify'])
  // Every switch is a bool of the LocalAI backend with its variable and hardware.
  for (const i of patches.items) {
    assert.equal(i.type, 'bool', i.id)
    assert.equal(i.localAIOnly, true, i.id)
    assert.equal(typeof i.changesOutput, 'boolean', i.id)
    assert.equal(i.changesOutput, i.quality !== '', i.id)
    assert.match(i.env, /^LLAMA_LOCALAI_[A-Z0-9_]+$/, i.id)
    assert.ok(i.hardware, i.id)
    assert.ok(i.doc, i.id)
  }
  assert.deepEqual(Object.fromEntries(patches.items.map(i => [i.id, i.hardware])), {
    'options.localai_mmq_stream_k_order': 'NVIDIA CUDA',
    'options.localai_fa_ncols2': 'NVIDIA CUDA',
    'options.localai_pdl_stage': 'NVIDIA CUDA, Hopper and newer',
    'options.localai_mmq_few_start': 'NVIDIA GB10 and Thor',
    'options.localai_moe_group_small': 'NVIDIA CUDA',
    'options.localai_drop_page_cache': 'Linux, GPU that shares memory with the CPU',
    'options.localai_fast_sample': 'Every backend',
    'options.localai_graph_arenas': 'Every backend',
    'options.localai_split_gate': 'NVIDIA CUDA and AMD ROCm (not RDNA)',
    'options.localai_small_k_inclusive': 'NVIDIA CUDA and AMD ROCm (not RDNA); Automatic: Jetson Thor only',
    'options.localai_mmvq_geom': 'NVIDIA CUDA; Automatic: Jetson Thor only',
    'options.localai_li_small_tile': 'NVIDIA CUDA and AMD ROCm; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_hc_norm': 'NVIDIA CUDA and AMD ROCm, RDNA3.5; Automatic: NVIDIA with shared memory, 11.0 or newer, and RDNA3.5',
    'options.localai_rdna35_q6k_mmq': 'AMD ROCm, RDNA3.5',
    'options.localai_rdna35_fa_wmma_nogqa': 'AMD ROCm, RDNA3.5',
    'options.localai_moe_reduce_order': 'AMD ROCm and NVIDIA CUDA; Automatic: AMD RDNA3.5 with shared memory',
    'options.localai_metal_moe_fewrow': 'Apple Metal',
    'options.localai_metal_fa_gqa': 'Apple Metal',
    'options.localai_moe_stream': 'Any GPU, for mixture-of-experts models that run partly from disk',
    'options.localai_moe_prefetch': 'Any GPU, for mixture-of-experts models that run partly from disk',
    'options.localai_moe_cache_preload': 'Any GPU, for mixture-of-experts models with a MoE cache',
    'options.localai_prompt_sweep': 'Any GPU, for DeepSeek V4.1 models with a MoE cache',
    'options.localai_mmq_fused_iq': 'NVIDIA CUDA, Turing and newer',
    'options.localai_fa_q4_0_rows': 'NVIDIA CUDA',
    'options.localai_ngram_auto': 'Every backend, for models with no draft model and no MTP',
    'options.localai_mtp_lookup': 'Every backend with native MTP',
    'options.localai_mmq_group': 'NVIDIA CUDA',
    'options.localai_gdn_mma': 'NVIDIA CUDA',
    'options.localai_ssm_conv_prefill': 'NVIDIA CUDA, SM80, SM120, SM121 and integrated SM110, or AMD ROCm gfx1151',
    'options.localai_direct_pack': 'One visible CUDA device, GB10 or discrete SM120 with 170 or 188 SMs',
    'options.localai_expert_pf': 'NVIDIA CUDA',
    'options.localai_moe_groups': 'NVIDIA CUDA',
    'options.localai_int8_dense': 'NVIDIA CUDA',
    'options.localai_glue': 'NVIDIA CUDA',
    'options.localai_gdn_ninfer': 'NVIDIA CUDA',
    'options.localai_gdn_heads': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_qkv_conv': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_qkv_conv_replay': 'Where localai_qkv_conv runs',
    'options.localai_gdn_close_split': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_attn_glue': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_verify_ids': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_verify_ids_taps': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_prefill_fusion': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_ext_hc_pre': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_ext_hc_gate_mma': 'NVIDIA CUDA',
    'options.localai_ext_hc_gate_tile': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_ext_moe_fp4': 'NVIDIA CUDA',
    'options.localai_ext_moe_mxfp4': 'NVIDIA CUDA, FP4 tensor cores (compute capability 12.0 and 12.1); Automatic: NVIDIA with shared memory, 12.0 or newer, when the copy fits',
    'options.localai_ext_hc_post': 'NVIDIA CUDA',
    'options.localai_ext_ffn_post': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_int8_dense_wide': 'NVIDIA CUDA',
    'options.localai_int8_dense_band': 'NVIDIA CUDA',
    'options.localai_ext_rows16': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_prompt_chunk': 'GPU',
    'options.localai_prompt_chunk_slots': 'GPU',
    'options.localai_nvfp4_mmvq_geom': 'NVIDIA CUDA',
    'options.localai_ext_moe_few': 'NVIDIA CUDA',
    'options.localai_ext_hc_few': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_ext_gdn': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_gdn_replay': 'Where localai_ext_gdn runs',
    'options.localai_ext_gdp': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_gdn_qkv_bf16': 'NVIDIA CUDA',
    'options.localai_gdn_z_bf16': 'NVIDIA CUDA',
    'options.localai_int8_dense_tma': 'NVIDIA CUDA, compute capability 9.0 or newer; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_int8_dense_early': 'NVIDIA CUDA, compute capability 8.0 or newer',
    'options.localai_top_k_chunk': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer',
    'options.localai_ext_hc_link': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_q1_mmvq': 'NVIDIA CUDA',
    'options.localai_ext_hc_few_pair': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_qsa_pick': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_qsa_score': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_qsa_kv_max': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_q8_few': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_hc_few_tr': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_moe_down': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_moe_half': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_moe_tiles': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer',
    'options.localai_ext_head_screen': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_head_screen_rows': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_ext_head_sketch': 'NVIDIA CUDA and AMD ROCm (32-lane waves)',
    'options.localai_mxfp4_gb10': 'NVIDIA GB10',
    'options.localai_result_batch': 'Every backend',
    'options.localai_yield_park': 'GPU that shares memory with the CPU',
    'options.localai_gpu_sample_temp': 'GPU that shares memory with the CPU',
    'options.localai_gpu_sample_penalty': 'GPU that shares memory with the CPU',
    'options.localai_prompt_lane': 'Every backend',
    'options.localai_exact_verify': 'NVIDIA CUDA; off by default',
    'options.localai_kpool_reuse': 'Every backend',
    'options.localai_kv_pad': 'Every backend',
    'options.localai_mtp_prompt_lite': 'Every backend; Automatic: NVIDIA or AMD with shared memory, NVIDIA 11.0 or newer',
    'options.localai_fast_logprobs': 'Every backend; Automatic: GPU that shares memory with the CPU',
    'options.localai_mtp_prompt_tail': 'Every backend',
    'options.localai_state_arena': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_mtp_wide': 'Every backend with native MTP',
    'options.localai_mtp_one_stream': 'DGX Spark (GB10) and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file',
    'options.localai_mtp_vocab_paired': 'DGX Spark (GB10), Jetson Thor and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file (GB10 and Jetson Thor also with the head in a separate draft file)',
    'options.localai_mtp_len_tune': 'NVIDIA GPU with its own memory, a model with its MTP head inside the file',
    'options.localai_draft_window_price': 'Any GPU, a model with its MTP head inside the file',
    'options.localai_draft_accept_gate': 'Any GPU, a model with its MTP head inside the file',
    'options.localai_dflash_one_stream': 'Any GPU, a DFlash-family drafter; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_draft_quant': 'Any GPU, a drafter file with full-precision matrices; Automatic: NVIDIA with shared memory, 11.0 or newer',
    'options.localai_softcap_relu_sqr': 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
    'options.localai_mmq_few_dense': 'NVIDIA Thor',
    'options.localai_mmq_few_short': 'NVIDIA GB10 and Thor',
  })
  const fewrow = byId['options.localai_metal_moe_fewrow']
  assert.equal(fewrow.type, 'bool')
  assert.equal(fewrow.default, 'on')
  assert.equal(fewrow.env, 'LLAMA_LOCALAI_METAL_MOE_FEWROW')
  assert.equal(fewrow.hardware, 'Apple Metal')
  assert.equal(fewrow.localAIOnly, true)
  // Unset is the patch default; a choice writes the option.
  const values = { options: ['keep:1'] }
  writeItem(values, fewrow, false)
  assert.deepEqual(values.options, ['keep:1', 'localai_metal_moe_fewrow:false'])
  writeItem(values, fewrow, undefined)
  assert.deepEqual(values.options, ['keep:1'])
  // A setting without them has neither.
  assert.equal(byId.context_size.env, undefined)
  assert.equal(byId.context_size.hardware, undefined)
})

test('engine settings: the MoE group switch is Auto when unset, and On or Off write the option', () => {
  const item = byId['options.localai_moe_group_small']
  // The default is a state of its own, not on: the editor draws "Default (Auto)".
  assert.equal(item.default, 'auto')
  assert.equal(byId['options.localai_pdl_stage'].default, 'on')
  assert.equal(byId['options.localai_mmq_stream_k_order'].default, 'auto')
  assert.equal(byId['options.localai_fa_ncols2'].default, 'auto')
  assert.equal(byId['options.localai_split_gate'].default, 'auto')
  assert.equal(byId['options.localai_small_k_inclusive'].default, 'auto')
  assert.equal(byId['options.localai_mmvq_geom'].default, 'auto')
  assert.equal(byId['options.localai_li_small_tile'].default, 'auto')
  assert.equal(byId['options.localai_hc_norm'].default, 'auto')
  assert.equal(byId['options.localai_mtp_lookup'].default, 'on')
  assert.equal(byId['options.localai_mmq_group'].default, 'auto')
  assert.equal(byId['options.localai_gdn_mma'].default, 'auto')
  assert.equal(byId['options.localai_ssm_conv_prefill'].default, 'on')
  assert.equal(byId['options.localai_direct_pack'].default, 'on')
  assert.equal(byId['options.localai_expert_pf'].default, 'auto')
  assert.equal(byId['options.localai_moe_groups'].default, 'auto')
  assert.equal(byId['options.localai_int8_dense'].default, 'auto')
  assert.equal(byId['options.localai_glue'].default, 'auto')
  assert.equal(byId['options.localai_gdn_ninfer'].default, 'auto')
  assert.equal(byId['options.localai_gdn_heads'].default, 'auto')
  assert.equal(byId['options.localai_qkv_conv'].default, 'auto')
  assert.equal(byId['options.localai_gdn_close_split'].default, 'auto')
  assert.equal(byId['options.localai_attn_glue'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_pre'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_gate_mma'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_gate_tile'].default, 'auto')
  assert.equal(byId['options.localai_ext_moe_fp4'].default, 'off')
  assert.equal(byId['options.localai_ext_moe_mxfp4'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_post'].default, 'auto')
  assert.equal(byId['options.localai_ext_ffn_post'].default, 'auto')
  assert.equal(byId['options.localai_int8_dense_wide'].default, 'auto')
  assert.equal(byId['options.localai_int8_dense_band'].default, 'auto')
  assert.equal(byId['options.localai_ext_rows16'].default, 'auto')
  assert.equal(byId['options.localai_prompt_chunk'].default, 'auto')
  assert.equal(byId['options.localai_prompt_chunk_slots'].default, 'auto')
  assert.equal(byId['options.localai_gpu_sample_temp'].default, 'auto')
  assert.equal(byId['options.localai_gpu_sample_penalty'].default, 'auto')
  assert.equal(byId['options.localai_fast_logprobs'].default, 'auto')
  assert.equal(byId['options.localai_prompt_lane'].default, 'off')
  assert.equal(byId['options.localai_exact_verify'].default, 'off')
  assert.equal(byId['options.localai_mtp_one_stream'].default, 'auto')
  assert.equal(byId['options.localai_mtp_vocab_paired'].default, 'auto')
  assert.equal(byId['options.localai_mtp_len_tune'].default, 'auto')
  assert.equal(byId['options.localai_draft_window_price'].default, 'off')
  assert.equal(byId['options.localai_draft_accept_gate'].default, 'off')
  assert.equal(byId['options.localai_dflash_one_stream'].default, 'auto')
  assert.equal(byId['options.localai_draft_quant'].default, 'auto')
  assert.equal(byId['options.localai_nvfp4_mmvq_geom'].default, 'auto')
  assert.equal(byId['options.localai_ext_moe_few'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_few'].default, 'auto')
  assert.equal(byId['options.localai_ext_gdn'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_link'].default, 'auto')
  assert.equal(byId['options.localai_int8_dense_tma'].default, 'auto')
  assert.equal(byId['options.localai_top_k_chunk'].default, 'auto')
  assert.equal(byId['options.localai_q1_mmvq'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_few_pair'].default, 'auto')
  assert.equal(byId['options.localai_ext_qsa_pick'].default, 'auto')
  assert.equal(byId['options.localai_ext_qsa_score'].default, 'auto')
  assert.equal(byId['options.localai_ext_qsa_kv_max'].default, 'auto')
  assert.equal(byId['options.localai_ext_q8_few'].default, 'auto')
  assert.equal(byId['options.localai_ext_hc_few_tr'].default, 'auto')
  assert.equal(byId['options.localai_ext_moe_down'].default, 'auto')
  assert.equal(byId['options.localai_ext_moe_half'].default, 'auto')
  assert.equal(byId['options.localai_ext_moe_tiles'].default, 'auto')
  assert.equal(byId['options.localai_ext_head_screen'].default, 'auto')
  assert.equal(byId['options.localai_ext_head_screen_rows'].default, 'auto')
  assert.equal(byId['options.localai_verify_ids'].default, 'auto')
  assert.equal(byId['options.localai_verify_ids_taps'].default, 'auto')
  assert.equal(byId['options.localai_state_arena'].default, 'auto')
  assert.equal(byId['options.localai_softcap_relu_sqr'].default, 'auto')
  assert.equal(byId['options.localai_mmq_few_dense'].default, 'on')
  assert.equal(byId['options.localai_mmq_few_short'].default, 'auto')
  const values = { options: ['keep:1'] }
  assert.equal(readItem(values, item), undefined)
  writeItem(values, item, true)
  assert.deepEqual(values.options, ['keep:1', 'localai_moe_group_small:true'])
  assert.equal(readItem(values, item), true)
  writeItem(values, item, false)
  assert.deepEqual(values.options, ['keep:1', 'localai_moe_group_small:false'])
  writeItem(values, item, undefined)
  assert.deepEqual(values.options, ['keep:1'])
})

test('engine settings: disk streaming is an Auto, On or Off setting of the Memory group that writes fit_stream', () => {
  const item = byId['options.fit_stream']
  assert.equal(item.type, 'enum')
  assert.deepEqual(item.enum, ['auto', 'on', 'off'])
  assert.equal(item.default, 'auto')
  assert.equal(item.group, 'memory')
  assert.equal(item.localAIOnly, true)
  assert.equal(item.flag, undefined)
  assert.match(item.doc, /LOCALAI_FIT_STREAM/)
  assert.ok(groupItems(schema).some(b => b.id === 'memory' && b.items.some(i => i.id === 'options.fit_stream')),
    'the Memory section draws the setting')
  const values = { options: ['keep:1'] }
  assert.equal(readItem(values, item), undefined)
  for (const mode of ['off', 'on', 'auto']) {
    assert.deepEqual(validate(item, mode), { ok: true, value: mode })
    writeItem(values, item, mode)
    assert.deepEqual(values.options, ['keep:1', `fit_stream:${mode}`])
    assert.equal(readItem(values, item), mode)
  }
  assert.equal(validate(item, 'sometimes').ok, false)
  writeItem(values, item, undefined)
  assert.deepEqual(values.options, ['keep:1'])
})

test('engine settings: options are read and written by name, keeping other entries', () => {
  const ub = optionNames(schema, 'ubatch')
  const opts = ['a:1', 'n_ubatch:32', 'b']
  assert.equal(readOption(opts, ub), '32')
  assert.equal(readOption(opts, ['b']), null)
  assert.equal(readOption(opts, ['c']), undefined)
  assert.deepEqual(writeOption(opts, ub, '64'), ['a:1', 'ubatch:64', 'b'])
  assert.deepEqual(writeOption(opts, ub, undefined), ['a:1', 'b'])
  assert.deepEqual(writeOption(['n_ubatch:1', 'ubatch:2'], ub, '3'), ['ubatch:3'])
  assert.equal(writeOption(['ubatch:1'], ub, undefined), undefined)
  assert.deepEqual(writeEntry(['override_tensor:a=CPU', 'x'], OT, '-ot:b=CPU'), ['-ot:b=CPU', 'x'])
  assert.equal(readEntry(['x', '-ot:b=CPU'], optionNames(schema, 'override_tensor')), '-ot:b=CPU')
})

test('engine settings: a setting reads and writes its key or its option', () => {
  const values = { context_size: 4096, options: ['fit:off', 'use_jinja', 'no_op_offload'] }
  assert.equal(readItem(values, byId.context_size), 4096)
  assert.equal(readItem(values, byId['options.fit']), 'off')
  assert.equal(readItem(values, byId['options.use_jinja']), true)
  assert.equal(readItem(values, byId['options.no_op_offload']), true)
  assert.equal(readItem(values, byId.threads), undefined)
  const draft = structuredClone(values)
  writeItem(draft, byId.threads, 6)
  writeItem(draft, byId['options.fit'], undefined)
  writeItem(draft, byId['parameters.temperature'], 0.7)
  assert.deepEqual(draft, { context_size: 4096, threads: 6, options: ['use_jinja', 'no_op_offload'], 'parameters.temperature': 0.7 })
  writeItem(draft, byId['options.use_jinja'], undefined)
  writeItem(draft, byId['options.no_op_offload'], undefined)
  assert.equal('options' in draft, false)
})

test('engine settings: typed text is validated against type and bounds', () => {
  assert.deepEqual(validate(byId.context_size, ''), { ok: true, value: undefined })
  assert.deepEqual(validate(byId.context_size, '8192'), { ok: true, value: 8192 })
  assert.equal(validate(byId.context_size, '1.5').error, 'notInteger')
  assert.equal(validate(byId.context_size, 'abc').error, 'notInteger')
  assert.equal(validate(byId['parameters.temperature'], 'x').error, 'notNumber')
  assert.equal(validate(byId['parameters.top_p'], '1.5').error, 'range')
  assert.equal(validate(byId.context_size, '-1').error, 'min')
  assert.equal(validate(byId.flash_attention, 'maybe').error, 'enum')
  assert.equal(validate({ id: 'x', type: 'int', max: 4 }, '5').error, 'max')
})

test('engine settings: the load mode folds mmap, mlock and direct I/O', () => {
  assert.equal(readCombined(schema, {}, loadMode), 'default')
  for (const mode of ['none', 'mmap', 'mlock', 'mmap_mlock', 'direct_io', 'default']) {
    const draft = { options: ['x:1'] }
    writeCombined(schema, draft, loadMode, mode)
    assert.equal(readCombined(schema, draft, loadMode), mode, mode)
  }
  // As the server's parser writes --load-mode none.
  const none = { mmlock: true }
  writeCombined(schema, none, loadMode, 'none')
  assert.deepEqual(none, { mmap: false })
  const direct = { mmap: false }
  writeCombined(schema, direct, loadMode, 'direct_io')
  assert.deepEqual(direct, { options: ['direct_io:true'] })
})

// The rule of the combined control gives what the old fixed rule gave for
// every mix of mmap, mlock and direct I/O a file can hold.
test('engine settings: the load mode reads every mix of the three settings', () => {
  const old = (mmap, mlock, direct) => {
    if (direct === true) return 'direct_io'
    if (mmap === undefined && mlock === undefined && direct === undefined) return 'default'
    const m = mmap ?? true
    const l = mlock ?? false
    if (m && l) return 'mmap_mlock'
    if (l) return 'mlock'
    if (m) return 'mmap'
    return 'none'
  }
  const states = [undefined, true, false]
  for (const mmap of states) {
    for (const mlock of states) {
      for (const direct of states) {
        const values = {}
        if (mmap !== undefined) values.mmap = mmap
        if (mlock !== undefined) values.mmlock = mlock
        if (direct !== undefined) values.options = [`direct_io:${direct}`]
        assert.equal(readCombined(schema, values, loadMode), old(mmap, mlock, direct), JSON.stringify(values))
      }
    }
  }
})

test('engine settings: tensor placement choices become server requests', () => {
  assert.equal(placementRequest({ mode: 'off' }), null)
  assert.equal(placementRequest({ mode: 'raw', raw: 'x=CPU' }), null)
  assert.deepEqual(placementRequest({ mode: 'experts' }), { placement: { mode: 'experts_cpu_all' } })
  assert.deepEqual(placementRequest({ mode: 'ranges', ranges: [{ from: '0', to: '6' }, { from: 18, to: 23 }] }),
    { placement: { mode: 'experts_cpu_layers', layers: [{ from: 0, to: 6 }, { from: 18, to: 23 }] } })
  assert.equal(placementRequest({ mode: 'ranges', ranges: [{ from: 5, to: 2 }] }).error, 'layerRange')
  assert.equal(placementRequest({ mode: 'ranges', ranges: [{ from: '', to: 2 }] }).error, 'layerRange')
  assert.deepEqual(placementRequest({ mode: 'rest', gpuLayers: '8', totalLayers: '' }), { placement: { mode: 'first_layers_gpu', first_gpu_layers: 8 } })
  assert.deepEqual(placementRequest({ mode: 'rest', gpuLayers: 8, totalLayers: '24' }), { placement: { mode: 'first_layers_gpu', first_gpu_layers: 8, total_layers: 24 } })
  assert.equal(placementRequest({ mode: 'rest', gpuLayers: 'x' }).error, 'notInteger')
  assert.deepEqual(placementModes(schema.placement), ['off', 'experts', 'ranges', 'rest', 'raw'])
  assert.deepEqual(placementModes({ modes: ['experts_cpu_all'] }), ['off', 'experts', 'raw'])
})

test('engine settings: a placement the server read back becomes a choice', () => {
  const { placements } = INKLING
  assert.deepEqual(choiceFromPlacement(placements[0].placement), { mode: 'ranges', ranges: [{ from: 0, to: 6 }, { from: 18, to: 23 }] })
  assert.deepEqual(choiceFromPlacement({ mode: 'experts_cpu_all' }), { mode: 'experts' })
  assert.deepEqual(choiceFromPlacement({ mode: 'first_layers_gpu', first_gpu_layers: 4 }), { mode: 'rest', gpuLayers: 4, totalLayers: '' })
  assert.deepEqual(choiceFromPlacement(null, 'token_embd=CPU'), { mode: 'raw', raw: 'token_embd=CPU' })
  assert.deepEqual(choiceFromPlacement(null, undefined), { mode: 'off' })
  assert.equal(patternOf(schema.placement, '-ot:blk\\.1\\.x=CPU'), 'blk\\.1\\.x=CPU')
  assert.equal(patternOf(schema.placement, 'override_tensor:a=CPU'), 'a=CPU')
  // Only the spellings the server reads back are sent to it.
  assert.deepEqual(schema.placement.recognised, ['-ot', '--override-tensor'])
})

test('engine settings: a placement value typed by hand is checked', () => {
  assert.equal(validateOverride(''), null)
  assert.equal(validateOverride('blk\\.[0-9]+\\.ffn_.*_exps.*=CPU,token_embd=CUDA0'), null)
  assert.equal(validateOverride('no-target').error, 'overrideShape')
  assert.equal(validateOverride('blk\\.(=CPU').error, 'overrideRegex')
  assert.equal(validateOverride('x=C P U').error, 'overrideTarget')
})

test('engine settings: raw options leave out what the form owns', () => {
  const owned = ownedOptionNames(schema)
  const opts = ['parallel:1', 'cpu_moe:true', '-ot:x=CPU', 'override_tensor:y=CPU', 'my_option:true', '--foo:bar']
  assert.deepEqual(rawOptions(opts, owned), ['my_option:true', '--foo:bar'])
  assert.deepEqual(replaceRawOptions(opts, owned, ['my_option:false']),
    ['parallel:1', 'cpu_moe:true', '-ot:x=CPU', 'override_tensor:y=CPU', 'my_option:false'])
  assert.deepEqual(replaceRawOptions(['a:1'], owned, ['a:1', 'b:2']), ['a:1', 'b:2'])
  assert.equal(replaceRawOptions(['a:1'], owned, []), undefined)
  assert.equal(validateRawOption('  ', owned).error, 'empty')
  assert.equal(validateRawOption('n_parallel:2', owned).error, 'owned')
  assert.equal(validateRawOption('-ot:a=CPU', owned).error, 'owned')
  assert.equal(validateRawOption('my_option:true', owned), null)
  assert.equal(rawOptionFor({ flag: '--rope-scale', value: '2' }), '--rope-scale:2')
  assert.equal(rawOptionFor({ flag: 'no-warmup', value: '' }), '--no-warmup')
})

test('engine settings: a preset fills settings, lists them and undoes them', () => {
  const before = { context_size: 8192, options: ['my_option:true'] }
  const draft = structuredClone(before)
  const bigMoe = preset('bigMoe')
  assert.deepEqual(bigMoe.placement, { mode: 'experts_cpu_all' })
  applyPreset(schema, draft, bigMoe, '-ot:\\.ffn_.*_exps.*=CPU')
  assert.equal(draft.flash_attention, 'on')
  // "All layers" is stored as 999, not the 99999999 sentinel that the llama.cpp backend reads as Auto,
  // and a file that still holds the sentinel reads as all layers.
  assert.equal(draft.gpu_layers, 999)
  assert.equal(draft.gpu_layers, ALL_LAYERS)
  assert.equal(isAllLayers(draft.gpu_layers), true)
  assert.equal(isAllLayers(99999999), true)
  assert.equal(isAllLayers(998), false)
  assert.equal(readEntry(draft.options, OT), '-ot:\\.ffn_.*_exps.*=CPU')
  assert.ok(draft.options.includes('my_option:true'))
  assert.ok(draft.options.includes('parallel:1'))
  const changes = describeChanges(schema, before, draft)
  const ids = changes.map(c => c.id)
  assert.ok(ids.includes('flash_attention'))
  assert.ok(ids.includes('options.-ot'))
  assert.ok(!ids.includes('context_size'))
  // An edit after the preset survives its undo.
  draft.cache_type_k = 'f16'
  undoChanges(draft, changes)
  assert.equal(draft.cache_type_k, 'f16')
  assert.equal(draft.flash_attention, undefined)
  assert.deepEqual(draft.options, ['my_option:true'])
  // A preset with settings the schema lacks writes only what it has.
  const bare = {}
  applyPreset({ ...schema, items: [byId.context_size] }, bare, preset('lowVram'))
  assert.deepEqual(bare, { context_size: 4096 })
})

test('engine settings: the quick setup profiles are apart from the presets', () => {
  assert.deepEqual(schema.profiles.map(p => p.id), ['balanced', 'longPrompts'])
  assert.deepEqual(schema.concurrency.map(p => p.id), ['concurrencyDefault', 'streams2', 'streams4', 'streams8', 'streams16', 'streams32'])
  assert.deepEqual(schema.concurrency.map(p => p.streams), [0, 2, 4, 8, 16, 32])
  assert.ok(schema.concurrency.every(p => p.set === CONCURRENCY_SET && p.bestFor))
  assert.equal(schema.memory.fallback, 'discrete')
  assert.equal(schema.memory.fitFraction, 0.9)
  assert.deepEqual(schema.memory.kinds.map(k => k.kind), ['unified', 'discrete', 'system'])
  // The speed levels are profiles of the speed rows, not one-shot presets.
  assert.deepEqual(schema.presets.map(p => p.id), ['bigMoe', 'maxContext', 'lowVram'])
  assert.deepEqual(schema.draftProfiles.map(p => [p.id, p.draftMode]), [['draftOff', 'off'], ['draftAuto', 'auto'], ['draftChat', 'model'], ['draftCode', 'ngram'], ['draftMtp', 'mtp']])
  assert.ok(schema.profiles.every(p => p.profile && p.placement === undefined))
  assert.deepEqual(schema.estimate, {
    batch: 'parameters.batch', ubatch: 'options.ubatch', cache_type_k: 'cache_type_k', cache_type_v: 'cache_type_v',
    context_size: 'context_size', gpu_layers: 'gpu_layers',
  })
  // The paged serving options have no llama-server flag.
  for (const id of ['options.paged_kv', 'options.paged_preempt', 'options.prefill_budget']) {
    assert.equal(byId[id].localAIOnly, true, id)
    assert.equal(byId[id].flag, undefined, id)
    assert.equal(byId[id].group, 'serving', id)
  }
  assert.equal(byId['options.parallel'].group, 'serving')
  // GPU sampling: a four-way choice over one plain options entry, Default writing none.
  const gpu = byId['options.backend_sampling']
  assert.equal(gpu.localAIOnly, true)
  assert.equal(gpu.flag, undefined)
  assert.ok(!groupItems(schema).flatMap(g => g.items).includes(gpu))
  const sampling = schema.combined.find(c => c.id === 'backend_sampling')
  assert.equal(sampling.group, 'speed')
  assert.deepEqual(sampling.choices.map(c => c.value), ['default', 'off', 'auto', 'on'])
  assert.match(sampling.choices[2].doc, /^Use GPU sampling when the model runs on a GPU/)
  assert.match(sampling.choices[3].doc, /^Sample tokens on the GPU\. Faster with many parallel requests\./)
  // Default is the backend default, so a file without the option reads as Default and Default writes nothing.
  assert.equal(readCombined(schema, {}, sampling), 'default')
  assert.equal(readCombined(schema, { options: ['backend_sampling:off'] }, sampling), 'off')
  assert.equal(readCombined(schema, { options: ['backend_sampling:auto'] }, sampling), 'auto')
  const draft = { options: ['my_option:true'] }
  writeCombined(schema, draft, sampling, 'on')
  assert.deepEqual(draft.options, ['my_option:true', 'backend_sampling:on'])
  writeCombined(schema, draft, sampling, 'auto')
  assert.deepEqual(draft.options, ['my_option:true', 'backend_sampling:auto'])
  writeCombined(schema, draft, sampling, 'off')
  assert.deepEqual(draft.options, ['my_option:true', 'backend_sampling:off'])
  writeCombined(schema, draft, sampling, 'default')
  assert.deepEqual(draft.options, ['my_option:true'])
  // No batch profile touches it; the 16 and 32 stream setups do.
  assert.ok(schema.profiles.every(p => !('options.backend_sampling' in p.settings)))
  assert.equal(schema.concurrency.find(p => p.id === 'streams16').settings['options.backend_sampling'], 'on')
})

test('engine settings: a batch profile is read back from the values, per memory kind, else custom', () => {
  const prof = (id, kind = 'unified') => resolveProfile(schema.profiles.find(p => p.id === id), kind)
  assert.equal(readProfile(schema, {}), 'balanced')
  // Settings no profile lists do not matter.
  assert.equal(readProfile(schema, { context_size: 8192, options: ['use_jinja:true'] }), 'balanced')
  const long = withProfile(schema, { context_size: 8192, options: ['use_jinja:true'] }, prof('longPrompts'))
  assert.equal(long['parameters.batch'], 2048)
  assert.deepEqual(long.options, ['use_jinja:true', 'ubatch:2048'])
  assert.equal(readProfile(schema, long, { kind: 'unified' }), 'longPrompts')
  // A value written as text in the file still matches.
  assert.equal(readProfile(schema, { 'parameters.batch': '2048', options: ['ubatch:2048'] }, { kind: 'unified' }), 'longPrompts')
  // The micro-batch of Long prompts depends on the memory kind.
  assert.deepEqual(withProfile(schema, {}, prof('longPrompts', 'discrete')).options, ['ubatch:1024'])
  assert.deepEqual(withProfile(schema, {}, prof('longPrompts', 'system')).options, ['ubatch:512'])
  assert.equal(readProfile(schema, long, { kind: 'discrete' }), CUSTOM_PROFILE)
  // Back to Balanced unsets the batch sizes and keeps the rest.
  assert.deepEqual(withProfile(schema, long, prof('balanced')), { context_size: 8192, options: ['use_jinja:true'] })
  // Batch profiles leave the concurrency settings alone.
  const busy = { options: ['parallel:16', 'paged_kv:true'] }
  assert.deepEqual(withProfile(schema, busy, prof('longPrompts')).options, ['parallel:16', 'paged_kv:true', 'ubatch:2048'])
  // A setting off every profile is custom.
  assert.equal(readProfile(schema, { 'parameters.batch': 1024 }), CUSTOM_PROFILE)
  // withProfile leaves its input alone.
  assert.equal(long.cache_type_k, undefined)
})

test('engine settings: concurrency profiles are a set of their own, with values per memory kind', () => {
  const tier = (id, kind, tight = false) => resolveProfile(schema.concurrency.find(p => p.id === id), kind, tight)
  const set = { set: CONCURRENCY_SET }
  assert.equal(readProfile(schema, {}, { ...set, kind: 'discrete' }), 'concurrencyDefault')
  // 8 streams: the same on a discrete GPU and on unified memory; the prompt
  // cache is a set of its own.
  const d8 = withProfile(schema, { options: ['use_jinja:true'] }, tier('streams8', 'discrete'))
  assert.deepEqual([...d8.options].sort(), ['paged_kv:true', 'paged_preempt:true', 'parallel:8', 'use_jinja:true'])
  assert.equal(readProfile(schema, d8, { ...set, kind: 'discrete' }), 'streams8')
  const u8 = withProfile(schema, {}, tier('streams8', 'unified'))
  assert.deepEqual([...u8.options].sort(), ['paged_kv:true', 'paged_preempt:true', 'parallel:8'])
  assert.ok(!u8.options.some(o => o.startsWith('n_ctx_checkpoints')))
  assert.equal(readProfile(schema, u8, { ...set, kind: 'unified' }), 'streams8')
  // The batch choice does not see the concurrency settings.
  assert.equal(readProfile(schema, u8), 'balanced')
  // 16 streams: GPU sampling on and drafting off, the draft model removed.
  const d16 = withProfile(schema, { draft_model: 'small.gguf', options: ['spec_type:draft-mtp'] }, tier('streams16', 'discrete'))
  assert.equal(d16.draft_model, undefined)
  assert.ok(d16.options.includes('spec_type:none'))
  assert.ok(d16.options.includes('backend_sampling:on'))
  // No GPU: no GPU sampling.
  assert.ok(!withProfile(schema, {}, tier('streams16', 'system')).options.some(o => o.startsWith('backend_sampling')))
  // 32 streams: q8_0 on a discrete GPU; f16 on unified memory unless tight.
  const d32 = withProfile(schema, {}, tier('streams32', 'discrete'))
  assert.equal(d32.cache_type_k, 'q8_0')
  assert.equal(d32.flash_attention, 'on')
  assert.ok(d32.options.includes('backend_sampling:on'))
  assert.equal(withProfile(schema, {}, tier('streams32', 'unified')).cache_type_k, undefined)
  const tight = tier('streams32', 'unified', true)
  assert.equal(tight.tight, true)
  const u32 = withProfile(schema, {}, tight)
  assert.equal(u32.cache_type_v, 'q8_0')
  // The tight values still read back as 32+ streams.
  assert.equal(readProfile(schema, u32, { ...set, kind: 'unified' }), 'streams32')
  // Down from 32 to 16 removes what 32 wrote and 16 does not list.
  const down = withProfile(schema, d32, tier('streams16', 'discrete'))
  assert.equal(down.cache_type_k, undefined)
  assert.equal(down.flash_attention, undefined)
  assert.ok(down.options.includes('backend_sampling:on'))
  // Default removes every tier setting and keeps the person's own.
  const back = withProfile(schema, { ...d32, options: [...d32.options, 'use_jinja:true'] }, tier('concurrencyDefault', 'discrete'))
  assert.deepEqual(back, { options: ['use_jinja:true'] })
  // A flash attention value the person set is kept by Default.
  assert.equal(withProfile(schema, { flash_attention: 'off', options: ['parallel:8', 'paged_kv:true', 'paged_preempt:true'] }, tier('concurrencyDefault', 'discrete')).flash_attention, 'off')
  // A slot count off every tier is custom.
  assert.equal(readProfile(schema, { options: ['parallel:4', 'paged_kv:true'] }, { ...set, kind: 'discrete' }), CUSTOM_PROFILE)
})

test('engine settings: placement is Auto until a field, a tensor placement or an expert entry places the model', () => {
  assert.deepEqual(schema.placementProfiles.map(p => p.id), ['placementAuto'])
  const auto = schema.placementProfiles[0]
  assert.deepEqual(auto.clears, ['cpu_moe', 'n_cpu_moe', 'moe_cache_mib'])
  const held = (values) => readProfile(schema, values, { set: PLACEMENT_SET })
  assert.equal(held({}), 'placementAuto')
  assert.equal(held({ context_size: 8192, options: ['ubatch:64'] }), 'placementAuto')
  assert.equal(held({ gpu_layers: 99 }), CUSTOM_PROFILE)
  assert.equal(held({ options: ['-ot:exps=CPU'] }), CUSTOM_PROFILE)
  assert.equal(held({ options: ['n_cpu_moe:10'] }), CUSTOM_PROFILE)
  assert.equal(held({ options: ['fit:off'] }), CUSTOM_PROFILE)
  // Auto removes every one of them and keeps the rest.
  const placed = {
    gpu_layers: 999, context_size: 8192,
    options: ['keep:1', '-ot:exps=CPU', 'override_tensor:token_embd=CPU', 'cpu_moe:true', 'moe_cache_mib:2048', 'moe_cache_cpu_share:0.5', 'moe_cache_host_mib:4096', 'n_cpu_ffn:2', 'fit:off'],
  }
  const after = withProfile(schema, placed, resolveProfile(auto, 'discrete'))
  assert.equal(after.gpu_layers, undefined)
  assert.equal(after.context_size, 8192)
  assert.deepEqual(after.options, ['keep:1'])
  assert.equal(held(after), 'placementAuto')
  // The manual presets stay, and read back as Custom.
  const big = withProfile(schema, {}, schema.presets.find(p => p.id === 'bigMoe'))
  assert.equal(held(big), CUSTOM_PROFILE)
})

test('engine settings: the Inkling command fills every field', () => {
  const draft = { 'parameters.model': 'inkling.gguf', options: ['parallel:4', 'my_option:true'] }
  const { modelFile } = applyParsed(schema, draft, INKLING)
  assert.equal(modelFile, 'Inkling-2-Mini-UD-Q3_K_XL.gguf')
  assert.equal(draft['parameters.model'], 'inkling.gguf')
  const want = {
    context_size: 18000, threads: 6, gpu_layers: 99, flash_attention: 'on', cache_type_k: 'q8_0', cache_type_v: 'q8_0',
    'parameters.temperature': 1, 'parameters.top_p': 1, 'parameters.top_k': 0, 'parameters.min_p': 0,
    'options.use_jinja': true, 'options.parallel': 1, 'options.ubatch': 64, 'options.threads_batch': 12,
    'options.fit': 'off', 'options.no_op_offload': true,
  }
  for (const [id, v] of Object.entries(want)) assert.equal(readItem(draft, byId[id]), v, id)
  assert.equal(readCombined(schema, draft, loadMode), 'none')
  assert.equal(readEntry(draft.options, OT), INKLING.placements[0].option)
  assert.equal(draft.options.filter(e => e.startsWith('parallel')).length, 1)
  assert.ok(draft.options.includes('my_option:true'))
  assert.deepEqual(INKLING.unmapped, [])
  // Nothing the command set is left over as a raw option.
  assert.deepEqual(rawOptions(draft.options, ownedOptionNames(schema)), ['my_option:true'])
})

test('engine settings: flags with no field are kept as the server wrote them', () => {
  const draft = {}
  applyParsed(schema, draft, MIXED)
  assert.deepEqual(draft.options, ['--rope-freq-base:10000', '--no-perf'])
  assert.equal(draft.context_size, 4096)
})

test('engine settings: diffs and nesting for the editor and the preview', () => {
  assert.deepEqual(diffPaths({ a: 1, b: 2 }, { a: 1, c: 3 }), [['b', undefined], ['c', 3]])
  assert.deepEqual(unflatten({ 'parameters.top_k': 0, context_size: 1, gone: undefined }), { parameters: { top_k: 0 }, context_size: 1 })
})

test('engine settings: a second engine works from its schema alone', () => {
  assert.equal(TOY.placement, null)
  assert.equal(hasCapability(TOY, 'command-line'), false)
  assert.deepEqual(TOY.presets, [])
  assert.deepEqual(groupItems(TOY).map(g => [g.id, g.items.map(i => i.id)]), [['limits', ['context_size', 'options.enforce_eager']]])
  const values = { options: ['eager:true', 'seed:3'] }
  const eager = TOY.items[1]
  assert.equal(readItem(values, eager), true)
  const draft = structuredClone(values)
  writeItem(draft, eager, false)
  assert.deepEqual(draft.options, ['enforce_eager:false', 'seed:3'])
  assert.deepEqual(rawOptions(draft.options, ownedOptionNames(TOY)), ['seed:3'])
  const changes = describeChanges(TOY, values, draft)
  assert.deepEqual(changes.map(c => c.id), ['options.enforce_eager'])
})

test('a hint shows its first sentence and keeps the rest for More', async () => {
  const { firstSentence } = await import('../../src/components/models/engine/labels.js')
  assert.deepEqual(firstSentence('Fewest drafted tokens worth checking. 0 checks any draft.'), ['Fewest drafted tokens worth checking.', '0 checks any draft.'])
  // A decimal or an abbreviation does not end a sentence; a lowercase start does not stop one.
  assert.deepEqual(firstSentence('A 0.6B model, e.g. a small one. Next.'), ['A 0.6B model, e.g. a small one.', 'Next.'])
  assert.deepEqual(firstSentence('Vocabularies differ (1 and 2 tokens). llama.cpp refuses it.'), ['Vocabularies differ (1 and 2 tokens).', 'llama.cpp refuses it.'])
  assert.deepEqual(firstSentence('One sentence only.'), ['One sentence only.', ''])
  assert.deepEqual(firstSentence('负载下降后恢复。0 表示从不暂停。'), ['负载下降后恢复。', '0 表示从不暂停。'])
  assert.deepEqual(firstSentence(undefined), ['', ''])
})

test('the prefill budget takes Auto, Off (0) or a fixed number', () => {
  const budget = byId['options.prefill_budget']
  assert.deepEqual(budget.named.map(n => [n.value, n.word]), [['auto', 'auto'], ['0', 'off']])
  assert.deepEqual(budget.named[0].aliases, ['adaptive'])
  // A file value reads as its named value, by alias and without regard to case.
  assert.equal(namedChoice(budget, readItem({ options: ['prefill_budget:Adaptive'] }, budget)), 'auto')
  assert.equal(namedChoice(budget, readItem({ options: ['max_prefill_tokens:0'] }, budget)), '0')
  assert.equal(namedChoice(budget, readItem({ options: ['prefill_budget:512'] }, budget)), undefined)
  assert.equal(namedChoice(budget, undefined), undefined)
  assert.equal(namedChoice(byId['options.prefill_long'], '512'), undefined)
  // Typed text: a named value (canonical), a whole number, or nothing.
  assert.deepEqual(validate(budget, 'adaptive'), { ok: true, value: 'auto' })
  assert.deepEqual(validate(budget, ' 768 '), { ok: true, value: '768' })
  assert.deepEqual(validate(budget, ''), { ok: true, value: undefined })
  assert.equal(validate(budget, 'fast').error, 'notInteger')
  assert.equal(validate(budget, '-5').error, 'min')
  // Off writes 0, which the backend reads as no budget; a write round-trips.
  const draft = { options: ['prefill_budget:auto', 'keep:1'] }
  writeItem(draft, budget, '0')
  assert.deepEqual(draft.options, ['prefill_budget:0', 'keep:1'])
  writeItem(draft, budget, validate(budget, '').value)
  assert.deepEqual(draft.options, ['keep:1'])
})

test('the prefill budget reads as Default, On or Off, and Default says what it resolves to', async () => {
  const { prefillChoice, prefillDefault, prefillTokens, PREFILL_ON, PREFILL_OFF } = await import('../../src/utils/prefillBudget.js')
  const { readEngineDefaults } = await import('../../src/utils/engineDefaults.js')
  const budget = byId['options.prefill_budget']
  const read = (options) => readItem({ options }, budget)
  // Unset, the named values (by alias too), and a fixed number, which is On.
  assert.equal(prefillChoice(budget, read([])), '')
  assert.equal(prefillChoice(budget, read(['prefill_budget:auto'])), PREFILL_ON)
  assert.equal(prefillChoice(budget, read(['max_prefill_tokens:adaptive'])), PREFILL_ON)
  assert.equal(prefillChoice(budget, read(['prefill_budget:0'])), PREFILL_OFF)
  assert.equal(prefillChoice(budget, read(['prefill_budget:512'])), PREFILL_ON)
  // Only a fixed number shows in the box for experts.
  assert.equal(prefillTokens(budget, read(['prefill_budget:512'])), '512')
  assert.equal(prefillTokens(budget, read(['prefill_budget:auto'])), '')
  assert.equal(prefillTokens(budget, read([])), '')

  // Without a report, the default is the schema's default, a named value.
  const fromSchema = namedChoice(budget, budget.default) === PREFILL_ON ? 'on' : 'off'
  assert.equal(prefillDefault(schema, { options: [] }, budget, null), fromSchema)
  // With paged serving off in the draft it is off, whatever was loaded.
  const on = readEngineDefaults({ engine_defaults: { devices: [], switches: [{ option: 'prefill_budget', state: 'on', set_by: 'default', detail: 'auto' }] } })
  const off = readEngineDefaults({ engine_defaults: { devices: [], switches: [{ option: 'prefill_budget', state: 'off', set_by: 'default' }] } })
  assert.equal(prefillDefault(schema, { options: ['paged_kv:false'] }, budget, on), 'off')
  // The loaded model's report wins over the schema when the default was used.
  assert.equal(prefillDefault(schema, { options: [] }, budget, on), 'on')
  assert.equal(prefillDefault(schema, { options: [] }, budget, off), 'off')
  // A model that set the budget says nothing about the default.
  const set = readEngineDefaults({ engine_defaults: { devices: [], switches: [{ option: 'prefill_budget', state: 'on', set_by: 'model' }] } })
  assert.equal(prefillDefault(schema, { options: [] }, budget, set), fromSchema)
})
