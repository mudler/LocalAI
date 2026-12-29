// SPDX-License-Identifier: MIT

#include "mtp_prompt_tail.h"

#include <cstdio>

using namespace mtp_prompt_tail;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

static void test_parse() {
    EXPECT(parse_window(nullptr, 0) == 0, "unset keeps the auto value 0");
    EXPECT(parse_window(nullptr, 2048) == 2048, "unset keeps the auto value");
    EXPECT(parse_window("", 2048) == 2048, "empty is auto");
    EXPECT(parse_window("AUTO", 2048) == 2048, "auto, any case");
    EXPECT(parse_window("0", 2048) == 0, "0 is off");
    EXPECT(parse_window("off", 2048) == 0, "off");
    EXPECT(parse_window("false", 2048) == 0, "false is off");
    EXPECT(parse_window("1", 0) == kAutoWindow, "1 is the default window");
    EXPECT(parse_window("on", 0) == kAutoWindow, "on is the default window");
    EXPECT(parse_window("true", 0) == kAutoWindow, "true is the default window");
    EXPECT(parse_window("8192", 0) == 8192, "a window");
    EXPECT(parse_window("100", 0) == kMinWindow, "a short window is raised");
    EXPECT(parse_window("-5", 2048) == 0, "a negative number is off");
    EXPECT(parse_window("12abc", 2048) == 0, "trailing text is off");
    EXPECT(parse_window("abc", 2048) == 0, "other text is off");
}

static void test_first_read() {
    EXPECT(first_read(16384, 0) == 0, "no window reads all");
    EXPECT(first_read(16384, 4096) == 12288, "the last 4096 tokens");
    EXPECT(first_read(4096, 4096) == 0, "a prompt of the window reads all");
    EXPECT(first_read(3000, 4096) == 0, "a short prompt reads all");
    EXPECT(first_read(-1, 4096) == 0, "positions that are not counts read all");
}

static void test_skip() {
    EXPECT(skip(0, 12288), "the first token is skipped");
    EXPECT(skip(12287, 12288), "the token before the window is skipped");
    EXPECT(!skip(12288, 12288), "the first token of the window is read");
    EXPECT(!skip(20000, 12288), "a generated token is read");
    EXPECT(!skip(5, 0), "no skip without a window");
    EXPECT(!skip(-1, 12288), "a negative position is read");
}

static void test_keep_last_row() {
    // batches of 2048, window start 12288 = 6 * 2048: the batch [10240, 12288) hands its last row on
    EXPECT(keep_last_row(12287, 12288), "the row before the window is kept");
    EXPECT(!keep_last_row(10239, 12288), "an earlier batch keeps nothing");
    EXPECT(keep_last_row(13000, 12288), "a batch inside the window keeps its row");
    EXPECT(keep_last_row(10, 0), "no window keeps every row");
}

int main() {
    test_parse();
    test_first_read();
    test_skip();
    test_keep_last_row();
    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("mtp_prompt_tail_test: OK\n");
    return 0;
}
