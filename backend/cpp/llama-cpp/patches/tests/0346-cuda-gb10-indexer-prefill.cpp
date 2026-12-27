// SPDX-License-Identifier: MIT
#include "localai-li-prefill.h"

static_assert(localai_li_wide_prefill(true, 128, 4, 512, 16384, true));
static_assert(localai_li_wide_prefill(true, 128, 4, 512, 1048576, true));
static_assert(!localai_li_wide_prefill(false, 128, 4, 512, 16384, true));
static_assert(!localai_li_wide_prefill(true, 64, 4, 512, 16384, true));
static_assert(!localai_li_wide_prefill(true, 128, 16, 512, 16384, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 1, 1048576, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 2, 1048576, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 511, 16384, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 513, 16384, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 512, 16383, true));
static_assert(!localai_li_wide_prefill(true, 128, 4, 512, 16384, false));
