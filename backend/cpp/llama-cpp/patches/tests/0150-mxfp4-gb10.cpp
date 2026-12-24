// Compile with the patched ggml/src/ggml-cuda directory on the include path.
#include "localai-mxfp4-gb10.h"
#include <cassert>

int main(int argc, char **) {
    assert(localai_mxfp4_gb10_enabled() == (argc == 2));
    const auto accepts = localai_mxfp4_gb10_shape;
    assert( accepts(768, 4096, 1, 512,  1, 10,  24, 98304,  24, 4096));
    assert( accepts(4096, 768, 1, 512, 10, 10, 128, 98304, 128,  768));
    assert(!accepts(768, 4096, 2, 512,  1, 10,  24, 98304,  24, 4096));
    assert(!accepts(768, 4096, 1, 512,  1,  8,  24, 98304,  24, 4096));
    assert(!accepts(768, 4096, 1, 512,  1, 10,  24, 98305,  24, 4096));
    assert(!accepts(4096, 768, 1, 512,  1, 10, 128, 98304, 128,  768));
    assert(!accepts(4096, 768, 1, 512, 10, 10, 128, 98304, 127,  768));
    assert(!accepts(4096, 768, 1, 512, 10, 10, 128, 98304, 128,  769));
}
