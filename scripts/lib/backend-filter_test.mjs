// Unit tests for the backend matrix path filter (scripts/lib/backend-filter.mjs).
//
// Run with `make test-ci-scripts` (plain `node --test`, no dependencies), which
// is what .github/workflows/lint.yml runs. The production entrypoint
// scripts/changed-backends.js needs bun + js-yaml + @octokit/core; the logic
// under test here needs none of that.

import test from "node:test";
import assert from "node:assert/strict";

import {
  filterMatrix,
  SHARED_BUILD_INPUTS,
  inferBackendPath,
  inferBackendPathDarwin,
  inferBackendPathWindows,
} from "./backend-filter.mjs";

test("kimodocpp maps to its native Go wrapper on Linux and Darwin", () => {
  assert.equal(inferBackendPath({ backend: "kimodocpp", dockerfile: "./backend/Dockerfile.golang" }), "backend/go/kimodocpp/");
  assert.equal(inferBackendPathDarwin({ backend: "kimodocpp", lang: "go" }), "backend/go/kimodocpp/");
});

test("gemxcpp maps to its native Go wrapper on Linux and Darwin", () => {
  assert.equal(inferBackendPath({ backend: "gemxcpp", dockerfile: "./backend/Dockerfile.golang" }), "backend/go/gemxcpp/");
  assert.equal(inferBackendPathDarwin({ backend: "gemxcpp", lang: "go" }), "backend/go/gemxcpp/");
});

test("ds4 maps to its Go backend on Linux and Darwin", () => {
  assert.equal(inferBackendPath({ backend: "ds4", dockerfile: "./backend/Dockerfile.golang" }), "backend/go/ds4/");
  assert.equal(inferBackendPathDarwin({ backend: "ds4", lang: "go" }), "backend/go/ds4/");
});

test("trellis2cpp maps to its Go backend source directory", () => {
  assert.equal(
    inferBackendPath({
      backend: "trellis2cpp",
      dockerfile: "./backend/Dockerfile.golang",
    }),
    "backend/go/trellis2cpp/"
  );
});

// A representative slice of .github/backend-matrix.yml: one entry per build
// path that the filter treats differently. Kept inline rather than parsed from
// the real YAML so these tests stay dependency-free and stable when backends
// are added or removed.
const includes = [
  {
    backend: "diffusers",
    dockerfile: "./backend/Dockerfile.python",
    "tag-suffix": "-nvidia-cuda-13-diffusers",
    "base-image": "nvidia/cuda:13.0.0-devel-ubuntu24.04",
  },
  {
    backend: "vllm",
    dockerfile: "./backend/Dockerfile.python",
    "tag-suffix": "-nvidia-cuda-13-vllm",
    "base-image": "nvidia/cuda:13.0.0-devel-ubuntu24.04",
  },
  {
    backend: "ced",
    dockerfile: "./backend/Dockerfile.golang",
    "tag-suffix": "-ced",
    "base-image": "ubuntu:24.04",
  },
  {
    backend: "ds4",
    dockerfile: "./backend/Dockerfile.golang",
    "tag-suffix": "-cpu-ds4",
    "base-image": "nvidia/cuda:13.0.0-devel-ubuntu24.04",
  },
  {
    backend: "kokoros",
    dockerfile: "./backend/Dockerfile.rust",
    "tag-suffix": "-kokoros",
    "base-image": "ubuntu:24.04",
  },
  {
    backend: "llama-cpp",
    dockerfile: "./backend/Dockerfile.llama-cpp",
    "tag-suffix": "-llama-cpp",
    "base-image": "ubuntu:24.04",
  },
  {
    backend: "audio-cpp",
    dockerfile: "./backend/Dockerfile.audio-cpp",
    "tag-suffix": "-cpu-audio-cpp",
    "base-image": "ubuntu:24.04",
  },
];

const includesDarwin = [
  { backend: "diffusers", "tag-suffix": "-metal-darwin-arm64-diffusers", "build-type": "mps" },
  { backend: "mlx", "tag-suffix": "-metal-darwin-arm64-mlx", "build-type": "mps" },
  { backend: "whisper", lang: "go", "tag-suffix": "-metal-darwin-arm64-whisper", "build-type": "metal" },
  { backend: "llama-cpp", lang: "go", "tag-suffix": "-metal-darwin-arm64-llama-cpp", "build-type": "metal" },
  { backend: "ds4", lang: "go", "tag-suffix": "-metal-darwin-arm64-ds4", "build-type": "metal" },
];

const includesWindows = [
  { backend: "llama-cpp", lang: "go", "tag-suffix": "-windows-amd64-llama-cpp" },
  { backend: "localai-proxy", lang: "go", "tag-suffix": "-windows-amd64-localai-proxy" },
  { backend: "cloud-proxy", lang: "go", "tag-suffix": "-windows-amd64-cloud-proxy" },
  { backend: "faster-whisper", lang: "python", "tag-suffix": "-windows-amd64-faster-whisper" },
  { backend: "transformers", lang: "python", "tag-suffix": "-windows-amd64-transformers" },
];

const run = (changedFiles, previousMatrix) =>
  filterMatrix({ includes, includesDarwin, includesWindows, changedFiles, previousMatrix });

const names = entries => entries.map(e => e.backend).sort();

test("llama.cpp gRPC test recipes select the E2E job without selecting images", () => {
  const result = run(["tests/e2e-backends/llama-cpp-grpc.mk"]);
  assert.equal(result.testLlamaCppGrpc, true);
  assert.deepEqual(result.filtered, []);
  assert.deepEqual(result.filteredDarwin, []);
  assert.deepEqual(result.filteredWindows, []);
  assert.equal(result.changedBackends.size, 0);
  assert.equal(run(["Makefile"]).testLlamaCppGrpc, false);
  assert.equal(run(["backend/python/vllm/backend.py"]).testLlamaCppGrpc, false);
  assert.equal(run(["backend/cpp/llama-cpp/grpc-server.cpp"]).testLlamaCppGrpc, true);
});

test("a change to only package-gpu-libs.sh rebuilds every Linux image", () => {
  // The PR #10946 regression: this script decides which GPU libraries end up
  // inside an image, but lives under scripts/, so the per-backend prefix match
  // produced an empty matrix and the packaging fix shipped to nothing.
  //
  // Every Linux image runs it, not only the Python ones: Dockerfile.python
  // calls it directly, and the Go and C++ backends call it from their own
  // package.sh (see backend/cpp/llama-cpp/package.sh and backend/go/*/
  // package.sh). Leaving those out is how a fix aimed at the Intel llama.cpp
  // backend could merge and reach no image.
  const { filtered, filteredDarwin, changedBackends } = run([
    "scripts/build/package-gpu-libs.sh",
  ]);

  assert.equal(filtered.length, includes.length);
  assert.ok(changedBackends.has("vllm"));
  assert.ok(changedBackends.has("llama-cpp"));

  // The Darwin builds have their own packaging scripts and never call this one.
  assert.deepEqual(filteredDarwin, []);
});

test("a change to only rocm-compat-links.sh rebuilds the hipblas images and nothing else", () => {
  // The helper is bind-mounted into the Dockerfiles, so it sits outside every
  // backend directory and the prefix match alone would rebuild nothing.
  const withRocm = [
    ...includes,
    {
      backend: "llama-cpp",
      dockerfile: "./backend/Dockerfile.llama-cpp",
      "tag-suffix": "-gpu-rocm-hipblas-llama-cpp",
      "build-type": "hipblas",
      "base-image": "rocm/dev-ubuntu-24.04:10.1.0-full",
    },
    {
      backend: "whisper",
      dockerfile: "./backend/Dockerfile.golang",
      "tag-suffix": "-gpu-rocm-hipblas-whisper",
      "build-type": "hipblas",
      "base-image": "rocm/dev-ubuntu-24.04:10.1.0-full",
    },
  ];
  const { filtered, filteredDarwin } = filterMatrix({
    includes: withRocm,
    includesDarwin,
    changedFiles: [".docker/rocm-compat-links.sh"],
  });

  assert.deepEqual(
    filtered.map(e => e["tag-suffix"]).sort(),
    ["-gpu-rocm-hipblas-llama-cpp", "-gpu-rocm-hipblas-whisper"]
  );
  assert.deepEqual(filteredDarwin, []);
});

test("a change to the NCCL scripts rebuilds the llama-cpp images and nothing else", () => {
  // Both scripts sit outside backend/cpp/llama-cpp/. check-nccl-bundle.sh is
  // under scripts/build/, so without its own rule it would hit the catch-all.
  const withLlama = [
    ...includes,
    {
      backend: "llama-cpp",
      dockerfile: "./backend/Dockerfile.llama-cpp",
      "tag-suffix": "-gpu-nvidia-cuda-12-llama-cpp",
      "build-type": "cublas",
    },
    {
      backend: "ik-llama-cpp",
      dockerfile: "./backend/Dockerfile.ik-llama-cpp",
      "tag-suffix": "-gpu-nvidia-cuda-12-ik-llama-cpp",
      "build-type": "cublas",
    },
  ];
  for (const file of [".docker/install-nccl.sh", "scripts/build/check-nccl-bundle.sh"]) {
    const { filtered, filteredDarwin } = filterMatrix({
      includes: withLlama,
      includesDarwin,
      changedFiles: [file],
    });
    assert.ok(filtered.length > 0, file);
    assert.ok(filtered.every(e => e.dockerfile === "./backend/Dockerfile.llama-cpp"), file);
    assert.ok(filtered.some(e => e["tag-suffix"] === "-gpu-nvidia-cuda-12-llama-cpp"), file);
    assert.deepEqual(filteredDarwin, [], file);
  }
});

test("docs- and README-only changes never produce a matrix", () => {
  const { filtered, filteredDarwin, changedBackends } = run([
    "README.md",
    "docs/content/docs/overview.md",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.equal(changedBackends.size, 0);
});

test("a backend's own directory still triggers only that backend", () => {
  const { filtered, changedBackends } = run(["backend/python/vllm/backend.py"]);

  assert.deepEqual(names(filtered), ["vllm"]);
  assert.deepEqual([...changedBackends], ["vllm"]);
});

test("Dockerfile.python rebuilds Python images and nothing else", () => {
  const { filtered, filteredDarwin } = run(["backend/Dockerfile.python"]);

  assert.deepEqual(names(filtered), ["diffusers", "vllm"]);
  // Darwin doesn't build from any Dockerfile.
  assert.deepEqual(filteredDarwin, []);
});

test("Dockerfile.golang rebuilds Go images and nothing else", () => {
  const { filtered } = run(["backend/Dockerfile.golang"]);

  assert.deepEqual(names(filtered), ["ced", "ds4"]);
});

test("a per-family Dockerfile rebuilds only its own family", () => {
  const { filtered } = run(["backend/Dockerfile.llama-cpp"]);

  assert.deepEqual(names(filtered), ["llama-cpp"]);
});

test("backend.proto rebuilds every backend on every OS", () => {
  const { filtered, filteredDarwin } = run(["backend/backend.proto"]);

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("backend/python/common rebuilds Python images on Linux and Darwin", () => {
  const { filtered, filteredDarwin } = run([
    "backend/python/common/libbackend.sh",
  ]);

  assert.deepEqual(names(filtered), ["diffusers", "vllm"]);
  assert.deepEqual(names(filteredDarwin), ["diffusers", "mlx"]);
});

test("the reusable Linux build workflow rebuilds Linux only", () => {
  const { filtered, filteredDarwin } = run([
    ".github/workflows/backend_build.yml",
  ]);

  assert.equal(filtered.length, includes.length);
  assert.deepEqual(filteredDarwin, []);
});

test("the reusable Darwin build workflow rebuilds Darwin only", () => {
  const { filtered, filteredDarwin } = run([
    ".github/workflows/backend_build_darwin.yml",
  ]);

  assert.deepEqual(filtered, []);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("golang-darwin.sh skips backends with bespoke Darwin build scripts", () => {
  const { filtered, filteredDarwin } = run([
    "scripts/build/golang-darwin.sh",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(names(filteredDarwin), ["whisper"]);
});

test("a bespoke Darwin build script rebuilds only its own backend", () => {
  const { filteredDarwin } = run(["scripts/build/ds4-darwin.sh"]);

  assert.deepEqual(names(filteredDarwin), ["ds4"]);
});

test("an unclassified scripts/build/ file conservatively rebuilds everything", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    "scripts/build/package-something-new.sh",
  ]);

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
  assert.equal(filteredWindows.length, includesWindows.length);
});

test("tests for the packaging scripts do not rebuild anything", () => {
  const { filtered, filteredDarwin } = run([
    "scripts/build/package-gpu-libs_test.sh",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
});

// ---------------------------------------------------------------------------
// audio-cpp: a C++ backend whose Dockerfile suffix is its only Linux marker
// ---------------------------------------------------------------------------

test("audio-cpp source changes rebuild audio-cpp and nothing else", () => {
  // Without an inferBackendPath case, Dockerfile.audio-cpp resolves to null and
  // filterMatrix drops every audio-cpp entry, so a PR touching only this
  // backend would get zero CI jobs and look green for the wrong reason.
  const { filtered, filteredDarwin, changedBackends } = run([
    "backend/cpp/audio-cpp/grpc-server.cpp",
  ]);

  assert.deepEqual(names(filtered), ["audio-cpp"]);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual([...changedBackends], ["audio-cpp"]);
});

test("Dockerfile.audio-cpp rebuilds only audio-cpp", () => {
  const { filtered } = run(["backend/Dockerfile.audio-cpp"]);

  assert.deepEqual(names(filtered), ["audio-cpp"]);
});

test("audio-cpp resolves to its C++ sources on Darwin, not backend/go", () => {
  // There is no Darwin matrix entry yet (the Metal build script does not
  // exist), so this pins the function directly. lang=go on a Darwin entry only
  // selects the runner and toolchain; routing audio-cpp by that field would
  // point at backend/go/audio-cpp/, which does not exist.
  assert.equal(
    inferBackendPathDarwin({
      backend: "audio-cpp",
      lang: "go",
      "tag-suffix": "-metal-darwin-arm64-audio-cpp",
    }),
    "backend/cpp/audio-cpp/",
  );
});

// ---------------------------------------------------------------------------
// Windows: native windows/amd64 backend images built under MSYS2
// ---------------------------------------------------------------------------

test("llama-cpp resolves to its C++ sources on Windows, not backend/go", () => {
  // lang=go on a Windows entry only selects the runner and toolchain (the
  // MSYS2 build compiles C++); routing it by that field would point at
  // backend/go/llama-cpp/, which does not exist.
  assert.equal(
    inferBackendPathWindows({
      backend: "llama-cpp",
      lang: "go",
      "tag-suffix": "-windows-amd64-llama-cpp",
    }),
    "backend/cpp/llama-cpp/",
  );
});

test("llama-cpp source changes trigger the Windows build", () => {
  const { filtered, filteredDarwin, filteredWindows, changedBackends } = run([
    "backend/cpp/llama-cpp/grpc-server.cpp",
  ]);

  assert.deepEqual(names(filtered), ["llama-cpp"]);
  assert.deepEqual(names(filteredDarwin), ["llama-cpp"]);
  assert.deepEqual(names(filteredWindows), ["llama-cpp"]);
  assert.ok(changedBackends.has("llama-cpp"));
});

test("backend.proto rebuilds the Windows entry too", () => {
  const { filteredWindows } = run(["backend/backend.proto"]);

  assert.equal(filteredWindows.length, includesWindows.length);
});

test("the reusable Windows build workflow rebuilds Windows only", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    ".github/workflows/backend_build_windows.yml",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.equal(filteredWindows.length, includesWindows.length);
});

test("the Windows llama-cpp build script rebuilds only its backend", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    "scripts/build/llama-cpp-windows.sh",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(names(filteredWindows), ["llama-cpp"]);
});

test("the Windows llama-cpp PowerShell dispatcher rebuilds only its backend", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    "scripts/build/llama-cpp-windows.ps1",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(names(filteredWindows), ["llama-cpp"]);
});

test("a pkg/ subtree change rebuilds only the pure-Go Windows entries", () => {
  // llama-cpp's launcher is the run.ps1 script (no Go, no compile), so its
  // image does not depend on LocalAI pkg/ code. localai-proxy and
  // cloud-proxy compile pkg/ into their .exe.
  const { filteredWindows } = run(["pkg/grpc/server.go"]);

  assert.deepEqual(names(filteredWindows), ["cloud-proxy", "localai-proxy"]);
});

test("localai-proxy resolves to backend/go on Windows", () => {
  assert.equal(
    inferBackendPathWindows({
      backend: "localai-proxy",
      lang: "go",
      "tag-suffix": "-windows-amd64-localai-proxy",
    }),
    "backend/go/localai-proxy/"
  );
});

test("localai-proxy source changes trigger only its Windows build", () => {
  const { filteredWindows, changedBackends } = run([
    "backend/go/localai-proxy/run.ps1",
  ]);

  assert.deepEqual(names(filteredWindows), ["localai-proxy"]);
  assert.ok(changedBackends.has("localai-proxy"));
});

test("cloud-proxy resolves to backend/go on Windows", () => {
  assert.equal(
    inferBackendPathWindows({
      backend: "cloud-proxy",
      lang: "go",
      "tag-suffix": "-windows-amd64-cloud-proxy",
    }),
    "backend/go/cloud-proxy/"
  );
});

test("cloud-proxy source changes trigger only its Windows build", () => {
  const { filteredWindows, changedBackends } = run([
    "backend/go/cloud-proxy/run.ps1",
  ]);

  assert.deepEqual(names(filteredWindows), ["cloud-proxy"]);
  assert.ok(changedBackends.has("cloud-proxy"));
});

test("the Windows Go build script rebuilds only the Go Windows entries", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    "scripts/build/golang-windows.sh",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(names(filteredWindows), ["cloud-proxy", "localai-proxy"]);
});

test("faster-whisper resolves to backend/python on Windows", () => {
  assert.equal(
    inferBackendPathWindows({
      backend: "faster-whisper",
      lang: "python",
      "tag-suffix": "-windows-amd64-faster-whisper",
    }),
    "backend/python/faster-whisper/"
  );
});

test("transformers resolves to backend/python on Windows", () => {
  assert.equal(
    inferBackendPathWindows({
      backend: "transformers",
      lang: "python",
      "tag-suffix": "-windows-amd64-transformers",
    }),
    "backend/python/transformers/"
  );
});

test("a Python backend source change triggers only its Windows build", () => {
  const { filteredWindows, changedBackends } = run([
    "backend/python/faster-whisper/backend.py",
  ]);

  assert.deepEqual(names(filteredWindows), ["faster-whisper"]);
  assert.ok(changedBackends.has("faster-whisper"));
});

test("the shared Python runtime rebuilds the Python Windows entries", () => {
  const { filteredWindows } = run(["backend/python/common/libbackend.ps1"]);

  assert.deepEqual(names(filteredWindows), ["faster-whisper", "transformers"]);
});

test("the Windows Python build script rebuilds the Python Windows entries", () => {
  const { filtered, filteredDarwin, filteredWindows } = run([
    "scripts/build/python-windows.ps1",
  ]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(names(filteredWindows), ["faster-whisper", "transformers"]);
});

test("editing the Windows matrix entry rebuilds it", () => {
  const previousMatrix = previousOf(
    e => e,
    e => e,
    e =>
      e.backend === "llama-cpp"
        ? { ...e, "tag-suffix": "-windows-amd64-llama-cpp-old" }
        : e
  );

  const { filtered, filteredDarwin, filteredWindows } = run(
    [".github/backend-matrix.yml"],
    previousMatrix
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(names(filteredWindows), ["llama-cpp"]);
});

// ---------------------------------------------------------------------------
// pkg/ subtrees linked into every Go backend binary
// ---------------------------------------------------------------------------

test("a pkg/ subtree Go backends link rebuilds Go images on both OSes", () => {
  // `go list -deps ./backend/go/...` puts pkg/grpc in every Go backend binary;
  // editing it changes the shipped binary but lives outside every backend
  // directory, so the prefix match never saw it.
  const { filtered, filteredDarwin, changedBackends } = run([
    "pkg/grpc/server.go",
  ]);

  assert.notEqual(filtered.length, 0, "expected a non-empty Linux matrix");
  assert.deepEqual(names(filtered), ["ced", "ds4"]);
  // llama-cpp's bespoke Darwin builder is C++ and links no Go; ds4's builds
  // the Go backend.
  assert.deepEqual(names(filteredDarwin), ["ds4", "whisper"]);
  assert.ok(changedBackends.has("ced"));
  assert.ok(changedBackends.has("ds4"));
});

test("pkg/grpc subpackages rebuild Go images too", () => {
  const { filtered, filteredDarwin } = run(["pkg/grpc/base/base.go"]);

  assert.deepEqual(names(filtered), ["ced", "ds4"]);
  assert.deepEqual(names(filteredDarwin), ["ds4", "whisper"]);
});

test("every enumerated Go-backend pkg subtree triggers a Go rebuild", () => {
  // Pins the enumeration itself: if a subtree is dropped from the rule but the
  // Go backends still import it, this fails rather than silently shipping to
  // nothing (the #10946 failure mode).
  for (const file of [
    "pkg/audio/convert.go",
    "pkg/grpc/client.go",
    "pkg/httpclient/client.go",
    "pkg/openaicompat/openaicompat.go",
    "pkg/sidecar/sidecar.go",
    "pkg/sound/sound.go",
    "pkg/store/client.go",
    "pkg/utils/path.go",
  ]) {
    const { filtered, filteredDarwin } = run([file]);
    assert.deepEqual(names(filtered), ["ced", "ds4"], `expected ${file} to rebuild Go images`);
    assert.deepEqual(names(filteredDarwin), ["ds4", "whisper"], `expected ${file} to rebuild Go Darwin builds`);
  }
});

test("a pkg/ subtree no Go backend imports rebuilds nothing", () => {
  // The negative pin that keeps this rule honest: including all of pkg/ would
  // fire a 199-entry Go matrix on ~9% of commits. pkg/model and friends are
  // core-server-only — no backend/go/ binary links them.
  for (const file of [
    "pkg/model/loader.go",
    "pkg/xio/reader.go",
    "pkg/downloader/download.go",
    "pkg/functions/parse.go",
    "pkg/vram/vram.go",
  ]) {
    const { filtered, filteredDarwin, changedBackends } = run([file]);
    assert.deepEqual(filtered, [], `${file} must not rebuild Linux images`);
    assert.deepEqual(filteredDarwin, [], `${file} must not rebuild Darwin images`);
    assert.equal(changedBackends.size, 0, `${file} must not mark any backend changed`);
  }
});

test("tests for the linked pkg subtrees do not rebuild anything", () => {
  // _test.go files never reach a backend binary, same reasoning as the
  // scripts/build/*_test.sh exclusion above.
  const { filtered, filteredDarwin } = run(["pkg/grpc/client_busy_test.go"]);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
});

// ---------------------------------------------------------------------------
// Diff-aware .github/backend-matrix.yml handling
// ---------------------------------------------------------------------------

// A matrix file is only ever compared against a previous revision of itself,
// so build the "before" side by mutating a copy of the fixtures.
const previousOf = (linuxPatch = e => e, darwinPatch = e => e, windowsPatch = e => e) => ({
  include: includes.map(e => linuxPatch({ ...e })),
  includeDarwin: includesDarwin.map(e => darwinPatch({ ...e })),
  includeWindows: includesWindows.map(e => windowsPatch({ ...e })),
});

test("editing an existing entry's base-image rebuilds exactly that entry", () => {
  // Before this, backend-matrix.yml was excluded wholesale: retagging vllm onto
  // a different CUDA base image produced an empty matrix and shipped nothing.
  const previousMatrix = previousOf(e =>
    e.backend === "vllm" ? { ...e, "base-image": "nvidia/cuda:12.8.0-devel-ubuntu24.04" } : e
  );

  const { filtered, filteredDarwin, changedBackends } = run(
    [".github/backend-matrix.yml"],
    previousMatrix
  );

  assert.notEqual(filtered.length, 0, "expected a non-empty Linux matrix");
  assert.deepEqual(names(filtered), ["vllm"]);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual([...changedBackends], ["vllm"]);
});

test("editing a non-base-image field of an entry rebuilds it too", () => {
  const previousMatrix = previousOf(e =>
    e.backend === "ced" ? { ...e, "build-type": "cublas" } : e
  );

  const { filtered } = run([".github/backend-matrix.yml"], previousMatrix);

  assert.deepEqual(names(filtered), ["ced"]);
});

test("a brand-new matrix entry for an existing backend rebuilds only itself", () => {
  // Adding a CUDA variant of an already-present backend touches no file under
  // that backend's directory, so its own-directory trigger never fires either.
  const previousMatrix = {
    include: includes.filter(e => e.backend !== "kokoros"),
    includeDarwin: includesDarwin,
    includeWindows: includesWindows,
  };

  const { filtered, filteredDarwin, filteredWindows } = run(
    [".github/backend-matrix.yml"],
    previousMatrix
  );

  assert.deepEqual(names(filtered), ["kokoros"]);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(filteredWindows, []);
});

test("editing a Darwin entry rebuilds only that Darwin entry", () => {
  const previousMatrix = previousOf(
    e => e,
    e => (e.backend === "mlx" ? { ...e, "build-type": "cpu" } : e)
  );

  const { filtered, filteredDarwin } = run(
    [".github/backend-matrix.yml"],
    previousMatrix
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(names(filteredDarwin), ["mlx"]);
});

test("a backend-matrix.yml edit that changes no entry rebuilds nothing", () => {
  // The negative pin that makes the diff-aware rule worth having: comment and
  // whitespace edits (and the reordering a formatter does) must stay free. A
  // wholesale include of this file would rebuild all 417 entries here.
  const { filtered, filteredDarwin, changedBackends } = run(
    [".github/backend-matrix.yml"],
    previousOf()
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.equal(changedBackends.size, 0);
});

test("removing an entry rebuilds nothing", () => {
  const previousMatrix = {
    include: [...includes, {
      backend: "vllm",
      dockerfile: "./backend/Dockerfile.python",
      "tag-suffix": "-nvidia-cuda-11-vllm",
      "base-image": "nvidia/cuda:11.8.0-devel-ubuntu22.04",
    }],
    includeDarwin: includesDarwin,
    includeWindows: includesWindows,
  };

  const { filtered, filteredDarwin, filteredWindows } = run(
    [".github/backend-matrix.yml"],
    previousMatrix
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.deepEqual(filteredWindows, []);
});

test("a previous matrix is ignored when backend-matrix.yml did not change", () => {
  // Guards against the diff leaking into unrelated runs: the previous revision
  // is only ever consulted for a changed-file list that names the matrix file.
  const { filtered, filteredDarwin } = run(
    ["README.md"],
    { include: [], includeDarwin: [] }
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
});

test("an unavailable previous matrix conservatively rebuilds everything", () => {
  // Same posture as changed-backends.js's run-all fallbacks: if we cannot
  // resolve what the entries used to be, we must not claim nothing changed.
  const { filtered, filteredDarwin, filteredWindows } = run([".github/backend-matrix.yml"], null);

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
  assert.equal(filteredWindows.length, includesWindows.length);
});

// --- backend.proto: additive changes must not rebuild the world -------------
//
// backend/backend.proto is consumed by every language, so the SHARED_BUILD_INPUTS
// rule for it is always/always: a full 417-entry Linux matrix plus all 56 Darwin
// entries. It fires on 1.3% of commits, and in practice every one of those has
// been purely additive (a new field with an unused number, a new message, a new
// RPC). Adding `bool cache_prompt = 8;` (PR #11158) cannot change the behavior of
// a backend that never reads it, yet it rebuilt all 473 images.
//
// So the rule becomes content-aware rather than path-aware, using the same shape
// as previousMatrix above: changed-backends.js resolves the base revision and
// hands the two texts in, and everything here stays pure.

const protoWith = body => `
syntax = "proto3";

package backend;

service Backend {
  rpc Health(HealthMessage) returns (Reply) {}
  rpc Predict(PredictOptions) returns (Reply) {}
}

message HealthMessage {}

message PredictOptions {
${body}
}
`;

const BASE_FIELDS = `  string Prompt = 1;
  int32 Tokens = 2;
  bool UseTokenizerTemplate = 3;`;

const runProto = (previous, current) =>
  filterMatrix({
    includes,
    includesDarwin,
    changedFiles: ["backend/backend.proto"],
    protoRevisions: { previous, current },
  });

test("an added proto field rebuilds nothing", () => {
  // The real PR #11158 diff: six added lines, one new field, unused number.
  const { filtered, filteredDarwin, changedBackends } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`${BASE_FIELDS}\n  bool cache_prompt = 8;`)
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
  assert.equal(changedBackends.size, 0);
});

test("an added proto message and RPC rebuild nothing", () => {
  const current = protoWith(BASE_FIELDS).replace(
    "message HealthMessage {}",
    "message HealthMessage {}\n\nmessage ScoreRequest {\n  string Text = 1;\n}"
  ).replace(
    "  rpc Predict(PredictOptions) returns (Reply) {}",
    "  rpc Predict(PredictOptions) returns (Reply) {}\n  rpc Score(ScoreRequest) returns (Reply) {}"
  );

  const { filtered, filteredDarwin } = runProto(protoWith(BASE_FIELDS), current);

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
});

test("a removed proto field rebuilds every backend on every OS", () => {
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`  string Prompt = 1;\n  bool UseTokenizerTemplate = 3;`)
  );

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("a renumbered proto field rebuilds every backend on every OS", () => {
  // Wire-incompatible: an old backend reading field 2 gets nothing.
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`  string Prompt = 1;\n  int32 Tokens = 9;\n  bool UseTokenizerTemplate = 3;`)
  );

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("a retyped proto field rebuilds every backend on every OS", () => {
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`  string Prompt = 1;\n  int64 Tokens = 2;\n  bool UseTokenizerTemplate = 3;`)
  );

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("a renamed proto field rebuilds every backend on every OS", () => {
  // Same number and type, but every generated accessor changes name.
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`  string Prompt = 1;\n  int32 MaxTokens = 2;\n  bool UseTokenizerTemplate = 3;`)
  );

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("a removed proto RPC rebuilds every backend on every OS", () => {
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(BASE_FIELDS).replace(
      "  rpc Predict(PredictOptions) returns (Reply) {}\n",
      ""
    )
  );

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});

test("a comment-only proto change rebuilds nothing", () => {
  const { filtered, filteredDarwin } = runProto(
    protoWith(BASE_FIELDS),
    protoWith(`  string Prompt = 1;\n  // how many tokens to emit\n  int32 Tokens = 2;\n  bool UseTokenizerTemplate = 3;`)
  );

  assert.deepEqual(filtered, []);
  assert.deepEqual(filteredDarwin, []);
});

test("unresolvable proto revisions conservatively rebuild everything", () => {
  // Same posture as the previousMatrix fallback: if we cannot resolve what the
  // proto used to say, we must not claim the change was additive.
  const { filtered, filteredDarwin } = runProto(null, protoWith(BASE_FIELDS));

  assert.equal(filtered.length, includes.length);
  assert.equal(filteredDarwin.length, includesDarwin.length);
});


test("public motion schema and validation changes rebuild GEM-X on both OSes", () => {
  for (const file of ["pkg/motion/proto/motion.proto", "pkg/motion/validation.go"]) {
    const rules = SHARED_BUILD_INPUTS.filter(rule => rule.matches(file));
    assert.ok(rules.some(rule => rule.linux({ backend: "gemxcpp", dockerfile: "./backend/Dockerfile.golang" })));
    assert.ok(rules.some(rule => rule.darwin({ backend: "gemxcpp", lang: "go" })));
    assert.ok(!rules.some(rule => rule.linux({ backend: "kimodocpp", dockerfile: "./backend/Dockerfile.golang" })));
  }
});
