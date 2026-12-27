// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: one quantised image of a layer input, shared by every projection that reads it, comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// One q8_1 image of an activation for all the matmuls of a short step (1 to 16 columns) that read it, see
// core/localai-ext-q8-few.h. Two hook lines call it where the mat-vec (mmvq.cu) and the few-row MMQ (mmq-few.cu)
// quantise their src1. The first call for a tensor quantises into a slot of the context, with the quantiser and the
// arguments of the matmul itself, and the next calls for the same tensor in the same graph return that slot. A third
// hook line forgets every slot at the start of a graph, a fourth frees the slots with the context.
//
// When is an image the image of this src1:
//  - the same graph tensor (or the same root of a view or reshape of all of it), the same data pointer, the same
//    shape and row stride, the same layout. A tensor of the extension's own fake arguments has no buffer and is never
//    kept (a stack address can repeat with other data).
//  - the stream of the context is the main one (the matmul runs in order after the one that wrote the slot).
// The slots have a fixed size and are allocated once, so a captured CUDA graph never holds a pointer that a later
// allocation frees. A src1 that does not fit takes the upstream path. In a captured graph the matmul that wrote a slot
// is captured before the ones that read it, so every replay writes the slot before it reads it.
//
// Exactness class: EXACT (the matmuls read the bits the quantiser they would run writes).

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <mutex>
#include <unordered_map>

#ifdef LOCALAI_EXT_CUDA

namespace {

constexpr int    EXT_Q8F_SLOTS      = 4;
constexpr size_t EXT_Q8F_SLOT_BYTES = (size_t) 1 << 20;
constexpr int    EXT_Q8F_MAX_COLS   = 16;

enum class q8f_kind : int { mmvq = 1, mmq_few = 2 };

struct q8f_slot {
    const ggml_tensor * root  = nullptr;
    const void *        data  = nullptr;
    int64_t             ne10  = 0;
    int64_t             ne11  = 0;
    size_t              nb1   = 0;
    int                 kind  = 0;
    int                 layout = -1;
    uint64_t            used  = 0; // last use, for the choice of the slot to overwrite
    bool                valid = false;
};

struct q8f_state {
    int      device = -1;
    char *   buf    = nullptr; // EXT_Q8F_SLOTS * EXT_Q8F_SLOT_BYTES
    uint64_t tick   = 0;
    q8f_slot slots[EXT_Q8F_SLOTS];
};

std::mutex                                                          q8f_mutex;
std::unordered_map<const ggml_backend_cuda_context *, q8f_state *> q8f_states;
std::atomic<int64_t>                                                q8f_hits{0};

q8f_state * q8f_get(const ggml_backend_cuda_context * ctx) {
    std::lock_guard<std::mutex> lock(q8f_mutex);
    auto it = q8f_states.find(ctx);
    if (it != q8f_states.end()) {
        return it->second;
    }
    q8f_state * s = new q8f_state();
    s->device = ctx->device;
    q8f_states[ctx] = s;
    return s;
}

bool q8f_device_on(const int device) {
    static const int mode = localai_ext::q8_few_mode();
    if (mode == 0 || device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    return mode == 1 || localai_dev::auto_ext_q8_few(localai_dev_props(device));
}

// the tensor whose data src1 is: itself, or the source of a view or reshape of all of it at offset 0
const ggml_tensor * q8f_root(const ggml_tensor * src1) {
    const ggml_tensor * t = src1;
    while ((t->op == GGML_OP_VIEW || t->op == GGML_OP_RESHAPE) && t->view_src != nullptr && t->view_offs == 0 &&
            ggml_nelements(t->view_src) == ggml_nelements(src1) && t->view_src->data == src1->data) {
        t = t->view_src;
    }
    return t;
}

// the slot that holds the image of src1 in this layout, or the slot to write it to (*hit false); nullptr: not kept
char * q8f_lookup(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const q8f_kind kind, const int layout, const size_t nbytes,
        bool * hit) {
    *hit = false;
    if (!q8f_device_on(ctx.device) || ctx.curr_stream_no != 0 || src1->type != GGML_TYPE_F32 || src1->buffer == nullptr ||
            src1->ne[1] < 1 || src1->ne[1] > EXT_Q8F_MAX_COLS || src1->ne[2] != 1 || src1->ne[3] != 1 ||
            src1->nb[0] != sizeof(float) || nbytes > EXT_Q8F_SLOT_BYTES) {
        return nullptr;
    }
    q8f_state * s = q8f_get(&ctx);
    if (s->buf == nullptr) {
        // once per context, never freed before the context: captured graphs keep the pointers
        ggml_cuda_set_device(ctx.device);
        CUDA_CHECK(cudaMalloc((void **) &s->buf, EXT_Q8F_SLOTS*EXT_Q8F_SLOT_BYTES));
    }
    const ggml_tensor * root = q8f_root(src1);
    s->tick++;
    int victim = 0;
    for (int i = 0; i < EXT_Q8F_SLOTS; i++) {
        q8f_slot & k = s->slots[i];
        if (k.valid && k.root == root && k.data == src1->data && k.ne10 == src1->ne[0] && k.ne11 == src1->ne[1] &&
                k.nb1 == src1->nb[1] && k.kind == (int) kind && k.layout == layout) {
            k.used = s->tick;
            *hit = true;
            return s->buf + i*EXT_Q8F_SLOT_BYTES;
        }
        if (!k.valid || (s->slots[victim].valid && k.used < s->slots[victim].used)) {
            victim = i;
        }
    }
    q8f_slot & k = s->slots[victim];
    k.valid  = true;
    k.root   = root;
    k.data   = src1->data;
    k.ne10   = src1->ne[0];
    k.ne11   = src1->ne[1];
    k.nb1    = src1->nb[1];
    k.kind   = (int) kind;
    k.layout = layout;
    k.used   = s->tick;
    return s->buf + victim*EXT_Q8F_SLOT_BYTES;
}

} // namespace

const void * localai_ext_q8_few_mmvq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int64_t ne10_padded) {
    const int64_t ne11   = src1->ne[1];
    const size_t  nbytes = (size_t) ne11*ne10_padded/QK8_1*sizeof(block_q8_1);
    bool hit = false;
    char * slot = q8f_lookup(ctx, src1, q8f_kind::mmvq, 0, nbytes, &hit);
    if (slot == nullptr) {
        return nullptr;
    }
    if (hit) {
        q8f_hits.fetch_add(1, std::memory_order_relaxed);
        return slot;
    }
    // the call of ggml_cuda_mul_mat_vec_q (mmvq.cu) for a 2D src1
    const int64_t s11 = src1->nb[1]/sizeof(float);
    quantize_row_q8_1_cuda(src1->data, src1->type, slot, src1->ne[0], s11, s11*ne11, s11*ne11, ne10_padded, ne11, 1, 1, ctx.stream());
    CUDA_CHECK(cudaGetLastError());
    return slot;
}

const void * localai_ext_q8_few_mmq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int layout, const size_t nbytes) {
    bool hit = false;
    char * slot = q8f_lookup(ctx, src1, q8f_kind::mmq_few, layout, nbytes, &hit);
    if (slot == nullptr) {
        return nullptr;
    }
    if (hit) {
        q8f_hits.fetch_add(1, std::memory_order_relaxed);
        return slot;
    }
    // the call of ggml_cuda_mul_mat_q_few (mmq-few.cu) for a 2D src1 and a weight that is not NVFP4
    const int64_t ne11 = src1->ne[1];
    const int64_t s11  = src1->nb[1]/sizeof(float);
    quantize_mmq_few_q8_1_cuda(src1->data, src1->type, slot, (mmq_q8_1_ds_layout) layout, false, src1->ne[0], s11, s11*ne11, s11*ne11,
        ne11, 1, 1, ctx.stream());
    CUDA_CHECK(cudaGetLastError());
    return slot;
}

void localai_ext_q8_few_graph_begin(ggml_backend_cuda_context * ctx) {
    q8f_state * s = nullptr;
    {
        std::lock_guard<std::mutex> lock(q8f_mutex);
        auto it = q8f_states.find(ctx);
        if (it == q8f_states.end()) {
            return;
        }
        s = it->second;
    }
    for (q8f_slot & k : s->slots) {
        k.valid = false;
    }
    if (localai_ext::trace()) {
        static std::atomic<int> n{0};
        if (n.fetch_add(1) < 4) {
            fprintf(stderr, "localai-ext: q8.few images reused so far: %lld\n", (long long) q8f_hits.load());
        }
    }
}

void localai_ext_q8_few_free(ggml_backend_cuda_context * ctx) {
    q8f_state * s = nullptr;
    {
        std::lock_guard<std::mutex> lock(q8f_mutex);
        auto it = q8f_states.find(ctx);
        if (it == q8f_states.end()) {
            return;
        }
        s = it->second;
        q8f_states.erase(it);
    }
    if (s->buf != nullptr) {
        ggml_cuda_set_device(s->device);
        CUDA_CHECK(cudaFree(s->buf));
    }
    delete s;
}

const char * localai_ext_cuda_q8_few_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return q8f_device_on(device) ? "on" : "off";
}

#else // HIP and MUSA: every matmul quantises its own input

const void * localai_ext_q8_few_mmvq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int64_t ne10_padded) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(src1);
    GGML_UNUSED(ne10_padded);
    return nullptr;
}

const void * localai_ext_q8_few_mmq(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int layout, const size_t nbytes) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(src1);
    GGML_UNUSED(layout);
    GGML_UNUSED(nbytes);
    return nullptr;
}

void localai_ext_q8_few_graph_begin(ggml_backend_cuda_context * ctx) {
    GGML_UNUSED(ctx);
}

void localai_ext_q8_few_free(ggml_backend_cuda_context * ctx) {
    GGML_UNUSED(ctx);
}

const char * localai_ext_cuda_q8_few_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
