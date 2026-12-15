// Pure matrix-filtering logic for scripts/changed-backends.js.
//
// Split out of that script so it can be unit-tested: changed-backends.js reads
// GITHUB_EVENT_PATH and talks to the GitHub API at import time, and pulls in
// js-yaml + @octokit/core, none of which a test of "which backends does this
// diff invalidate?" should need. Everything here is dependency-free and
// side-effect-free.

import fs from "node:fs";

// The backend index (.github/backend-index.json) lists every backend the CI
// builds, with the source tree that retriggers it and the OS matrices it is
// built for. It replaces the per-backend path branches that used to live here:
// adding a backend is one index entry, not a code change.
export const BACKEND_INDEX_FILE = ".github/backend-index.json";
const DEFAULT_BACKEND_INDEX_URL = new URL("../../" + BACKEND_INDEX_FILE, import.meta.url);

// Parse and validate an index document. Throws on a malformed entry so a typo
// fails the matrix job loudly instead of silently dropping a backend.
export function parseBackendIndex(text) {
  const doc = JSON.parse(text);
  const backends = doc && doc.backends;
  if (!backends || typeof backends !== "object" || Array.isArray(backends)) {
    throw new Error(`${BACKEND_INDEX_FILE}: missing "backends" object`);
  }
  for (const [name, entry] of Object.entries(backends)) {
    if (!entry || typeof entry.path !== "string" || !entry.path.endsWith("/")) {
      throw new Error(`${BACKEND_INDEX_FILE}: backend "${name}" needs a "path" ending in "/"`);
    }
    if (!Array.isArray(entry.os) || entry.os.length === 0 ||
        entry.os.some(os => !["linux", "darwin", "windows"].includes(os))) {
      throw new Error(`${BACKEND_INDEX_FILE}: backend "${name}" needs "os" from linux, darwin, windows`);
    }
  }
  return backends;
}

export function loadBackendIndex(file = DEFAULT_BACKEND_INDEX_URL) {
  return parseBackendIndex(fs.readFileSync(file, "utf8"));
}

let defaultIndex = null;
function resolveIndex(index) {
  if (index) return index;
  if (!defaultIndex) defaultIndex = loadBackendIndex();
  return defaultIndex;
}

function pathFromIndex(item, os, index) {
  const entry = resolveIndex(index)[item.backend];
  if (!entry || !entry.os.includes(os)) {
    throw new Error(
      `backend "${item.backend}" is built for ${os} in .github/backend-matrix.yml but ` +
      `${BACKEND_INDEX_FILE} does not list it for ${os}; add it there`
    );
  }
  return entry.path;
}

// Source path prefix of a matrix entry's backend, per matrix.
export const inferBackendPath = (item, index) => pathFromIndex(item, "linux", index);
export const inferBackendPathDarwin = (item, index) => pathFromIndex(item, "darwin", index);
export const inferBackendPathWindows = (item, index) => pathFromIndex(item, "windows", index);

// Map of backend name -> path prefix for every backend in the index.
export function getAllBackendPaths(index) {
  const paths = new Map();
  for (const [name, entry] of Object.entries(resolveIndex(index))) {
    paths.set(name, entry.path);
  }
  return paths;
}


export function backendChanged(backend, pathPrefix, changedFiles) {
  if (changedFiles.some(file => file.startsWith(pathPrefix))) return true;

  // Fork backends reuse backend/cpp/llama-cpp sources via thin wrappers;
  // changes to either directory must retrigger their pipelines.
  return backend === "bonsai" &&
    changedFiles.some(file => file.startsWith("backend/cpp/llama-cpp/"));
}

// Darwin entries carry `lang` only for runner/toolchain selection; an entry
// without it is a Python backend (see .github/backend-matrix.yml).
const isDarwinPython = item => !item.lang;

// backend_build_darwin.yml routes llama-cpp, ds4, privacy-filter and audio-cpp
// to their own bespoke make targets; every other lang=go entry goes through
// `make build-darwin-go-backend` -> scripts/build/golang-darwin.sh. Keep this
// set in sync with the `if:` conditions in that workflow.
const DARWIN_BESPOKE_BUILDERS = new Set([
  "llama-cpp",
  "ds4",
  "privacy-filter",
  "audio-cpp",
]);
const isDarwinGenericGo = item =>
  !!item.lang && !DARWIN_BESPOKE_BUILDERS.has(item.backend);

// Of the bespoke Darwin builders, those whose script builds a Go backend:
// scripts/build/ds4-darwin.sh builds backend/go/ds4 next to upstream's
// programs.
const DARWIN_BESPOKE_GO = new Set(["ds4"]);
const isDarwinGo = item =>
  isDarwinGenericGo(item) || DARWIN_BESPOKE_GO.has(item.backend);

// backend_build_windows.yml builds llama-cpp through
// `make backends/llama-cpp-windows` -> scripts/build/llama-cpp-windows.sh,
// Python backends through scripts/build/python-windows.ps1 (libbackend.ps1),
// and every other Windows entry is a pure-Go backend built by
// scripts/build/golang-windows.sh (the backend's own run.ps1 is its launcher).
// Keep this set, and the backends that workflow accepts, in sync.
const WINDOWS_BESPOKE_BUILDERS = new Set(["llama-cpp"]);
const isWindowsPython = item =>
  item.lang === "python" && !WINDOWS_BESPOKE_BUILDERS.has(item.backend);
const isWindowsGenericGo = item =>
  !!item.lang && item.lang !== "python" && !WINDOWS_BESPOKE_BUILDERS.has(item.backend);

const isLinuxPython = item => item.dockerfile.endsWith("python");

// Dockerfile.golang is the only Linux dockerfile that compiles Go (it runs
// `make protogen-go && make -C backend/go/<backend> build`); every other one
// builds C++, Rust or a Python venv and links no Go code at all.
const isLinuxGo = item => item.dockerfile.endsWith("golang");

const never = () => false;
const always = () => true;

// The pkg/ subtrees that end up inside a Go backend binary. Not a guess:
//
//   go list -deps ./backend/go/... | grep LocalAI/pkg
//
// returns exactly pkg/audio, pkg/grpc (+ base, grpcerrors, proto), pkg/httpclient,
// pkg/openaicompat, pkg/sidecar, pkg/sound, pkg/store and pkg/utils — identical
// for GOOS/GOARCH in {linux,darwin} x {amd64,arm64}, so one list covers both
// matrices. Notably
// absent: pkg/model, pkg/downloader, pkg/functions and the other ~21 pkg
// subtrees, which are core-server-only.
//
// Enumerating rather than taking all of pkg/ is the whole point. All of pkg/
// changes in ~8.6% of commits and would fire a 199-entry Go matrix that often;
// these subtrees change in about 2%, which is the same order as the already
// accepted scripts/build/ rule (1.9%). If the enumeration ever drifts from the
// `go list` output the tests pin both directions — a listed subtree must
// trigger, an unlisted one must not.
const GO_BACKEND_PKG_PREFIXES = [
  "pkg/audio/",
  "pkg/grpc/", // covers base/, grpcerrors/ and the generated proto/
  "pkg/httpclient/",
  "pkg/openaicompat/",
  "pkg/sidecar/",
  "pkg/sound/",
  "pkg/store/",
  "pkg/utils/",
];

export const BACKEND_PROTO_FILE = "backend/backend.proto";
const PROTO_RULE_ID = "backend-proto";

// Split a .proto into a map of symbol -> fingerprint so two revisions can be
// compared structurally instead of textually. A comment reflow, a reindent or a
// reordered field must not read as a change, and a renumbered or retyped field
// must.
//
// The scanner is deliberately syntax-light: it tracks brace depth to build a
// container path and records one entry per declaration (`message`, `enum`,
// `service`, `oneof`, `rpc`) and one per statement (fields, enum values,
// `option`, `reserved`). It never needs to understand types, only to notice
// when the text describing one stops being identical.
function protoSymbols(text) {
  const symbols = new Map();
  const stack = [];
  const norm = s => s.trim().replace(/\s+/g, " ");

  // A declaration is identified by its kind and name, so that changing its body
  // shows up as changed members rather than as a wholesale replacement.
  const declKey = header => {
    const rpc = header.match(/^rpc\s+([A-Za-z_]\w*)/);
    if (rpc) return `rpc ${rpc[1]}`;
    const decl = header.match(/^(message|enum|service|oneof|extend)\s+([A-Za-z_]\w*)/);
    if (decl) return `${decl[1]} ${decl[2]}`;
    return header;
  };

  // `bool cache_prompt = 8` is identified by `cache_prompt`, so renumbering or
  // retyping it changes the fingerprint under a stable key, while renaming it
  // reads as a removal plus an addition. Statements with no `=` (`reserved 4;`)
  // are their own identity.
  const stmtKey = stmt => {
    const eq = stmt.indexOf("=");
    if (eq === -1) return stmt;
    const lhs = norm(stmt.slice(0, eq)).split(" ");
    return lhs[lhs.length - 1] || stmt;
  };

  let buf = "";
  let i = 0;
  while (i < text.length) {
    const c = text[i];

    // String literals first: `option go_package = "github.com/..."` contains a
    // `//` that is not a comment.
    if (c === '"' || c === "'") {
      buf += c;
      i++;
      while (i < text.length) {
        if (text[i] === "\\") {
          buf += text.slice(i, i + 2);
          i += 2;
          continue;
        }
        buf += text[i];
        i++;
        if (text[i - 1] === c) break;
      }
      continue;
    }
    if (c === "/" && text[i + 1] === "/") {
      while (i < text.length && text[i] !== "\n") i++;
      continue;
    }
    if (c === "/" && text[i + 1] === "*") {
      i += 2;
      while (i < text.length && !(text[i] === "*" && text[i + 1] === "/")) i++;
      i += 2;
      continue;
    }
    if (c === "{") {
      const header = norm(buf);
      buf = "";
      i++;
      const key = header ? declKey(header) : "";
      if (header) symbols.set(`${stack.join("/")}|${key}`, header);
      stack.push(key);
      continue;
    }
    if (c === "}") {
      stack.pop();
      buf = "";
      i++;
      continue;
    }
    if (c === ";") {
      const stmt = norm(buf);
      buf = "";
      i++;
      if (stmt) symbols.set(`${stack.join("/")}|${stmtKey(stmt)}`, stmt);
      continue;
    }
    buf += c;
    i++;
  }
  return symbols;
}

// True when every symbol the previous revision declared survives unchanged into
// the current one. New symbols are free: a backend that never references a new
// field, message or RPC produces the same behavior with or without it, so its
// image does not need rebuilding.
//
// Anything else (a removed, renumbered, retyped or renamed field, a dropped
// RPC, a changed option) is treated as breaking and rebuilds the full matrix.
// Either text being unresolvable is breaking too, matching the run-all posture
// changed-backends.js takes for a diff it cannot compute.
export function protoChangeIsAdditive(previousText, currentText) {
  if (typeof previousText !== "string" || typeof currentText !== "string") {
    return false;
  }
  const before = protoSymbols(previousText);
  const after = protoSymbols(currentText);
  for (const [key, fingerprint] of before) {
    if (after.get(key) !== fingerprint) return false;
  }
  return true;
}

// Shared build inputs: files that end up in, or decide the contents of, images
// belonging to backends whose own directory they do not live under. The
// per-backend prefix match in filterMatrix() structurally cannot see these, so
// before this table a change to any of them rebuilt *nothing at all*.
//
// That is not hypothetical. PR #10946 fixed scripts/build/package-gpu-libs.sh
// shipping a partial 4-of-8 cuDNN library set (which mixed versions with the
// venv's pip cuDNN and produced CUDNN_STATUS_SUBLIBRARY_VERSION_MISMATCH at
// inference time). It merged 1h48m after the weekly full-matrix cron had
// already run, so no backend image ever received the fix and nothing signalled
// that it had been un-shipped.
//
// Each rule names the narrowest set of matrix entries it can honestly
// invalidate, because a full backend matrix is a large CI spend. Rules are
// first-match-wins per changed file, so specific entries must precede the
// scripts/build/ catch-all at the bottom.
export const SHARED_BUILD_INPUTS = [
  {
    // GEM-X links the public motion protocol and shared frame validation.
    matches: file => file.startsWith("pkg/motion/") && !file.endsWith("_test.go"),
    linux: item => item.backend === "gemxcpp",
    darwin: item => item.backend === "gemxcpp",
  },
  {
    // Every language consumes backend.proto: Dockerfile.python COPYs it, Go
    // backends regenerate their stubs from it via `make protogen-go`, the C++
    // CMakeLists compile backend.pb.cc from it, and the Rust crate Makefile
    // copies it in before build.rs runs.
    //
    // Which is why this rule is always/always, and why it is the single most
    // expensive entry in the table: 417 Linux plus 56 Darwin builds. It fires
    // on 1.3% of commits (10 of 767 over six months), and every one of those
    // ten was purely additive. filterMatrix() suppresses this rule for an
    // additive-only diff, so `id` exists to identify it there.
    id: PROTO_RULE_ID,
    matches: file => file === BACKEND_PROTO_FILE,
    linux: always,
    darwin: always,
    windows: always,
  },
  {
    // COPY'd into every Python image (Dockerfile.python), into every Darwin
    // Python build (scripts/build/python-darwin.sh) and into every Windows
    // Python backend (libbackend.ps1 next to the backend's run.ps1).
    matches: file => file.startsWith("backend/python/common/"),
    linux: isLinuxPython,
    darwin: isDarwinPython,
    windows: isWindowsPython,
  },
  {
    // Compiled into every Go backend binary (see GO_BACKEND_PKG_PREFIXES).
    // `_test.go` files never reach a binary, same carve-out as the
    // `*_test.sh` one on the scripts/build/ catch-all below.
    //
    // Darwin's bespoke builders (llama-cpp, privacy-filter, audio-cpp) carry
    // lang=go for runner selection only — their sources are C++ and link no
    // Go. ds4's bespoke script builds the Go backend, so isDarwinGo counts it.
    //
    // Windows: llama-cpp's launcher is the run.ps1 script (no Go, no compile)
    // so a pkg/ change never invalidates its image. The pure-Go entries
    // (localai-proxy, cloud-proxy) compile pkg/ into their .exe, hence isWindowsGenericGo.
    matches: file =>
      GO_BACKEND_PKG_PREFIXES.some(prefix => file.startsWith(prefix)) &&
      !file.endsWith("_test.go"),
    linux: isLinuxGo,
    darwin: isDarwinGo,
    windows: isWindowsGenericGo,
  },
  {
    // The reusable build workflows own build-args, packaging and push for
    // their whole OS family, so a change there can alter what lands in every
    // image that family builds.
    matches: file => file === ".github/workflows/backend_build.yml",
    linux: always,
    darwin: never,
    windows: never,
  },
  {
    matches: file => file === ".github/workflows/backend_build_darwin.yml",
    linux: never,
    darwin: always,
    windows: never,
  },
  {
    matches: file => file === ".github/workflows/backend_build_windows.yml",
    linux: never,
    darwin: never,
    windows: always,
  },
  {
    // Decides which GPU libraries end up inside an image. Every Linux image
    // runs it: Dockerfile.python calls it directly, and the Go and C++ backends
    // call it from their own package.sh. Naming only the Python images here is
    // how a packaging fix for the Intel llama.cpp backend could merge and reach
    // no image, which is the #10946 case all over again. The Darwin builds have
    // their own packaging scripts and never call this one.
    matches: file => file === "scripts/build/package-gpu-libs.sh",
    linux: always,
    darwin: never,
    windows: never,
  },
  {
    // Bind-mounted into every hipblas build: the main, python, golang and
    // audio-cpp Dockerfiles run it directly, and .docker/install-base-deps.sh
    // runs it for the llama.cpp-family builders. It decides whether
    // /opt/rocm/llvm/bin/clang++ exists on a ROCm 10.x base, so a change to it
    // can break or fix the compile of every ROCm image, and of no other image.
    matches: file => file === ".docker/rocm-compat-links.sh",
    linux: item => item["build-type"] === "hipblas",
    darwin: never,
  },
  {
    // NCCL for llama.cpp's tensor split. backend/Dockerfile.llama-cpp
    // bind-mounts the installer and backend/cpp/llama-cpp/package.sh runs the
    // check; no other image uses either. Without this rule the check script
    // would fall to the scripts/build/ catch-all and rebuild every backend.
    matches: file =>
      file === ".docker/install-nccl.sh" ||
      file === "scripts/build/check-nccl-bundle.sh",
    linux: item => dockerfilePath(item) === "backend/Dockerfile.llama-cpp",
    darwin: never,
    windows: never,
  },
  {
    matches: file => file === "scripts/build/python-darwin.sh",
    linux: never,
    darwin: isDarwinPython,
    windows: never,
  },
  {
    matches: file => file === "scripts/build/golang-darwin.sh",
    linux: never,
    darwin: isDarwinGenericGo,
    windows: never,
  },
  {
    matches: file => file === "scripts/build/llama-cpp-darwin.sh",
    linux: never,
    darwin: item => item.backend === "llama-cpp",
    windows: never,
  },
  {
    matches: file => file === "scripts/build/ds4-darwin.sh",
    linux: never,
    darwin: item => item.backend === "ds4",
    windows: never,
  },
  {
    matches: file => file === "scripts/build/privacy-filter-darwin.sh",
    linux: never,
    darwin: item => item.backend === "privacy-filter",
    windows: never,
  },
  {
    // The .ps1 is the PowerShell dispatcher of the .sh engine for a native
    // Windows host (make backends/llama-cpp-windows); it feeds the same image.
    matches: file =>
      file === "scripts/build/llama-cpp-windows.sh" ||
      file === "scripts/build/llama-cpp-windows.ps1",
    linux: never,
    darwin: never,
    windows: item => item.backend === "llama-cpp",
  },
  {
    matches: file => file === "scripts/build/golang-windows.sh",
    linux: never,
    darwin: never,
    windows: isWindowsGenericGo,
  },
  {
    // Native Windows Python backend image: libbackend.ps1, the bundled
    // portable CPython and the venv go into one windows/amd64 OCI tar.
    matches: file => file === "scripts/build/python-windows.ps1",
    linux: never,
    darwin: never,
    windows: isWindowsPython,
  },
  {
    // Catch-all, deliberately last and deliberately broad: anything else under
    // scripts/build/ is an unclassified image-packaging input. Rebuild
    // everything until someone narrows it with a rule above. Erring toward an
    // expensive full matrix beats the failure mode that hid #10946 — a new
    // shared script silently shipping to nothing. `*_test.sh` are the tests
    // for those scripts and never reach an image.
    matches: file =>
      file.startsWith("scripts/build/") && !file.endsWith("_test.sh"),
    linux: always,
    darwin: always,
    windows: always,
  },
];

// The matrix stores dockerfiles as "./backend/Dockerfile.python"; changed-file
// lists are repo-relative.
function dockerfilePath(item) {
  return (item.dockerfile || "").replace(/^\.\//, "");
}

// A backend/Dockerfile.<x> edit invalidates exactly the Linux entries built
// from it. These files sit outside every backend directory, so the prefix match
// never sees them — same blind spot as SHARED_BUILD_INPUTS, but expressible
// precisely because each entry already names its dockerfile.
function dockerfileChanged(item, changedFiles) {
  const df = dockerfilePath(item);
  return df !== "" && changedFiles.includes(df);
}

// .github/backend-matrix.yml is a shared build input like the ones above, but
// it cannot be handled by a path rule: every entry lives in it, so matching the
// path would rebuild all 417 Linux entries on every PR that adds a backend —
// and new backends already trigger via their own directory. Excluding it
// wholesale is what the rest of this file does, and that leaves a real hole:
// editing an existing entry's base-image / build-type / cuda version changes
// the image that entry produces while touching no file the prefix match can
// see, so it rebuilt nothing.
//
// The fix needs the file's *previous* contents, which a changed-path list
// cannot carry. changed-backends.js fetches the base revision via the GitHub
// contents API and hands it in as `previousMatrix`; everything below stays
// pure. When the file did not change, `previousMatrix` is never consulted.
export const BACKEND_MATRIX_FILE = ".github/backend-matrix.yml";

// Identity of a matrix entry across revisions. tag-suffix names the image;
// per-arch legs of the same image are distinguished by platform-tag. Verified
// unique across all 432 Linux, 57 Darwin and 3 Windows entries.
export function matrixEntryKey(item) {
  return JSON.stringify([item["tag-suffix"] || "", item["platform-tag"] || ""]);
}

// Full field set, order-independent, so a reordered or reindented YAML entry
// compares equal and only a real value change counts.
function entryFingerprint(item) {
  return JSON.stringify(
    Object.keys(item).sort().map(key => [key, item[key]])
  );
}

// Keys of entries that are new or whose fields differ from the previous
// revision. Removed entries produce nothing to build.
function changedEntryKeys(current, previous) {
  const before = new Map();
  for (const item of previous) {
    before.set(matrixEntryKey(item), entryFingerprint(item));
  }
  const keys = new Set();
  for (const item of current) {
    const key = matrixEntryKey(item);
    if (before.get(key) !== entryFingerprint(item)) keys.add(key);
  }
  return keys;
}

function matchedSharedRules(changedFiles) {
  const rules = [];
  for (const file of changedFiles) {
    const rule = SHARED_BUILD_INPUTS.find(r => r.matches(file));
    if (rule && !rules.includes(rule)) rules.push(rule);
  }
  return rules;
}

// Filter the Linux, Darwin and Windows matrices against a changed-file list.
// Returns the surviving entries plus the set of backend names considered
// changed, which drives the per-backend boolean outputs consumed by
// test-extra.yml.
export function filterMatrix({
  includes,
  includesDarwin,
  includesWindows,
  changedFiles,
  previousMatrix,
  protoRevisions,
  index,
}) {
  // An additive-only backend.proto edit invalidates no existing image, so drop
  // its always/always rule. Every other matched rule still applies: a PR that
  // touches the proto and scripts/build/ is still a full rebuild.
  const protoAdditiveOnly =
    changedFiles.includes(BACKEND_PROTO_FILE) &&
    !!protoRevisions &&
    protoChangeIsAdditive(protoRevisions.previous, protoRevisions.current);

  const sharedRules = matchedSharedRules(changedFiles).filter(
    rule => !(rule.id === PROTO_RULE_ID && protoAdditiveOnly)
  );

  const matrixFileChanged = changedFiles.includes(BACKEND_MATRIX_FILE);
  // The matrix file changed but we could not resolve what it used to say (API
  // failure, shallow history, first push). Claiming "no entry changed" would
  // reintroduce exactly the silent-empty-matrix failure this file exists to
  // prevent, so fall back to rebuilding everything — the same posture
  // changed-backends.js takes for a truncated or unavailable diff.
  const matrixDiffUnavailable = matrixFileChanged && !previousMatrix;

  const changedLinuxKeys =
    matrixFileChanged && previousMatrix
      ? changedEntryKeys(includes, previousMatrix.include || [])
      : null;
  const changedDarwinKeys =
    matrixFileChanged && previousMatrix
      ? changedEntryKeys(includesDarwin, previousMatrix.includeDarwin || [])
      : null;
  const changedWindowsKeys =
    matrixFileChanged && previousMatrix
      ? changedEntryKeys(includesWindows || [], previousMatrix.includeWindows || [])
      : null;

  const filtered = includes.filter(item => {
    const backendPath = inferBackendPath(item, index);
    if (backendChanged(item.backend, backendPath, changedFiles)) return true;
    if (dockerfileChanged(item, changedFiles)) return true;
    if (matrixDiffUnavailable) return true;
    if (changedLinuxKeys && changedLinuxKeys.has(matrixEntryKey(item))) return true;
    return sharedRules.some(rule => rule.linux(item));
  });

  const filteredDarwin = includesDarwin.filter(item => {
    const backendPath = inferBackendPathDarwin(item, index);
    if (changedFiles.some(file => file.startsWith(backendPath))) return true;
    if (matrixDiffUnavailable) return true;
    if (changedDarwinKeys && changedDarwinKeys.has(matrixEntryKey(item))) return true;
    return sharedRules.some(rule => rule.darwin(item));
  });

  const filteredWindows = (includesWindows || []).filter(item => {
    const backendPath = inferBackendPathWindows(item, index);
    if (changedFiles.some(file => file.startsWith(backendPath))) return true;
    if (matrixDiffUnavailable) return true;
    if (changedWindowsKeys && changedWindowsKeys.has(matrixEntryKey(item))) return true;
    return sharedRules.some(rule => rule.windows(item));
  });

  const changedBackends = new Set();
  for (const item of filtered) changedBackends.add(item.backend);
  for (const item of filteredDarwin) changedBackends.add(item.backend);
  for (const item of filteredWindows) changedBackends.add(item.backend);
  for (const [backend, pathPrefix] of getAllBackendPaths(index)) {
    if (backendChanged(backend, pathPrefix, changedFiles)) changedBackends.add(backend);
  }

  // The CPU gRPC recipes are test inputs, not backend image inputs.
  const testLlamaCppGrpc = changedBackends.has("llama-cpp") ||
    changedFiles.includes("tests/e2e-backends/llama-cpp-grpc.mk");
  return { filtered, filteredDarwin, filteredWindows, changedBackends, testLlamaCppGrpc };
}
