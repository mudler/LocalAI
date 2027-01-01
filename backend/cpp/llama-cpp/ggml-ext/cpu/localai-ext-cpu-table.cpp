// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The entries of the table of internal ops of the CPU backend (id, function): one list per file of cpu/, joined here.
// prepare.sh puts the files of cpu/ together in name order, so this file, the last one, sees every list.

#define LOCALAI_EXT_CPU_OP_ENTRIES \
    LOCALAI_EXT_CPU_OP_ENTRIES_GDN \
    LOCALAI_EXT_CPU_OP_ENTRIES_GDP \
    LOCALAI_EXT_CPU_OP_ENTRIES_HC \
    LOCALAI_EXT_CPU_OP_ENTRIES_HEAD_SCREEN \
    LOCALAI_EXT_CPU_OP_ENTRIES_MOE \
    LOCALAI_EXT_CPU_OP_ENTRIES_MOE_DOWN \
    LOCALAI_EXT_CPU_OP_ENTRIES_MOE_FEW \
    LOCALAI_EXT_CPU_OP_ENTRIES_QSA \
    LOCALAI_EXT_CPU_OP_ENTRIES_ROWS16 \
    LOCALAI_EXT_CPU_OP_ENTRIES_SUM_POST
