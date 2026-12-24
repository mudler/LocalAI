// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the graph helpers a model builder calls. Each one returns false before it creates any node of
// the graph when one precondition fails, so the caller then builds the upstream nodes and the graph is the upstream
// graph node for node.

#pragma once

#include "ggml.h"

struct llm_graph_context;

// localai.hc.pre for the mix of a hyper-connection layer (qwen4exp build_hc_mix). w_down_inject is the merged weight,
// or null with w_down and w_inject for the split layout. On true, *mixed is the [n_embd, T] stream and *inject the
// [hc, T] scatter weights.
bool localai_ext_build_hc_pre(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject,
        float eps, int il, ggml_tensor ** mixed, ggml_tensor ** inject);
