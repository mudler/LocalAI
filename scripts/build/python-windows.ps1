# python-windows.ps1 - Builds a Python backend as a native windows/amd64
# OCI image tar. The Windows counterpart of scripts/build/golang-windows.sh
# for backends that run a Python gRPC server (see libbackend.ps1).
#
#   .\scripts\build\python-windows.ps1 -Backend faster-whisper
#
# The image carries the backend sources, run.ps1/run.sh, a bundled portable
# CPython ($Stage\python) and the backend venv. At run time libbackend.ps1
# rewrites the venv's pyvenv.cfg to the bundled interpreter, so the image is
# relocatable like the Linux ones.
param(
    [Parameter(Mandatory = $true)]
    [string]$Backend,

    # Directory of the backend sources. Defaults to backend/python/<Backend>.
    [string]$BackendDir,

    # Use an existing Python instead of downloading the portable build.
    [string]$PythonDir,

    [string]$PythonVersion = "3.12",
    [string]$PythonPatch = "16",
    [string]$PythonTag = "20261211",

    # SHA-256 of the portable Python archive. The default is pinned for the
    # default version above; pass your own when you change the version.
    [string]$PythonSha256,

    [string]$OutputTar,
    [string]$ImageName,

    # local-ai.exe used only to assemble the OCI tar.
    [string]$LocalAIExe,

    # protoc release used when the build has to compile local-ai.exe itself.
    [string]$ProtocVersion = "37.0",

    [switch]$KeepStage
)

$ErrorActionPreference = "Stop"

# cpython-3.12.16+20261211-x86_64-pc-windows-msvc-install_only.tar.gz
$DefaultPythonSha256 = "f9dad5bbd14035202bf9598e2032ac15d3036b6ab3e1acaaa13d3f9986168b82"
if (-not $PythonSha256 -and $PythonVersion -eq "3.12" -and $PythonPatch -eq "16" -and $PythonTag -eq "20261211") {
    $PythonSha256 = $DefaultPythonSha256
}

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
if (-not $BackendDir) { $BackendDir = Join-Path $RepoRoot "backend\python\$Backend" }
$BackendDir = (Resolve-Path -LiteralPath $BackendDir).Path

$Stage = Join-Path $RepoRoot "build\windows-$Backend"
if (-not $OutputTar) { $OutputTar = Join-Path $RepoRoot "backend-images\$Backend.tar" }
if (-not $ImageName) { $ImageName = "localai/$Backend-windows" }

foreach ($f in @("run.ps1", "run.sh")) {
    if (-not (Test-Path -LiteralPath (Join-Path $BackendDir $f))) {
        throw "$BackendDir\$f is missing; a Windows image needs it."
    }
}

Write-Host "==> staging $Backend from $BackendDir"
Remove-Item -LiteralPath $Stage -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $Stage, (Split-Path -Parent $OutputTar) | Out-Null

Get-ChildItem -LiteralPath $BackendDir -Force |
    Where-Object { $_.Name -notin @("venv", "__pycache__") } |
    ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination $Stage -Recurse -Force }

# The runtime library and helpers (libbackend.ps1, grpc_auth.py, ...) are
# loaded from <backend>\common when it is inside the backend dir, mirroring the
# Linux run.sh lookup. Copy the whole common tree, not just the PowerShell
# library: backend.py imports grpc_auth from it.
Copy-Item -LiteralPath (Join-Path $RepoRoot "backend\python\common") -Destination (Join-Path $Stage "common") -Recurse -Force
Remove-Item -LiteralPath (Join-Path $Stage "common\__pycache__") -Recurse -Force -ErrorAction SilentlyContinue

# backend.proto for protogen; it is not part of the runtime image.
$proto = Join-Path $RepoRoot "backend\backend.proto"
if (Test-Path -LiteralPath $proto) { Copy-Item -LiteralPath $proto -Destination (Join-Path $Stage "backend.proto") }

$python = if ($PythonDir) { Join-Path $PythonDir "python.exe" } else { Join-Path $Stage "python\python.exe" }
if ($PythonDir) {
    Copy-Item -LiteralPath (Resolve-Path $PythonDir).Path -Destination (Join-Path $Stage "python") -Recurse -Force
    $python = Join-Path $Stage "python\python.exe"
} elseif (-not (Test-Path -LiteralPath $python)) {
    $filename = "cpython-$PythonVersion.$PythonPatch+$PythonTag-x86_64-pc-windows-msvc-install_only.tar.gz"
    $url = "https://github.com/astral-sh/python-build-standalone/releases/download/$PythonTag/$filename"
    $archive = Join-Path $Stage $filename
    Write-Host "==> downloading portable Python: $filename"
    Invoke-WebRequest -Uri $url -OutFile $archive
    if ($PythonSha256) {
        $actual = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($actual -ne $PythonSha256.ToLowerInvariant()) {
            Remove-Item -LiteralPath $archive -Force
            throw "portable Python SHA256 mismatch: expected $PythonSha256, got $actual"
        }
    }
    Write-Host "==> extracting portable Python"
    tar -xzf $archive -C $Stage
    Remove-Item -LiteralPath $archive -Force
}
if (-not (Test-Path -LiteralPath $python)) { throw "portable Python not found at $python" }
Write-Host "==> portable Python: $python"

Write-Host "==> creating venv"
& $python -m venv (Join-Path $Stage "venv")
if ($LASTEXITCODE -ne 0) { throw "python -m venv failed" }

Write-Host "==> installing requirements"
$BackendDir = $Stage
. (Join-Path $RepoRoot "backend\python\common\libbackend.ps1")
Install-Requirements

foreach ($stub in @("backend_pb2.py", "backend_pb2_grpc.py")) {
    if (-not (Test-Path -LiteralPath (Join-Path $Stage $stub))) { throw "protogen did not produce $stub" }
}
Remove-Item -LiteralPath (Join-Path $Stage "backend.proto") -Force -ErrorAction SilentlyContinue

if (-not $LocalAIExe) {
    $LocalAIExe = Join-Path $RepoRoot "local-ai.exe"
    if (-not (Test-Path -LiteralPath $LocalAIExe)) {
        $go = Get-Command go -ErrorAction SilentlyContinue
        if (-not $go) { throw "local-ai.exe not found and Go is not installed; pass -LocalAIExe" }

        # cmd/local-ai imports pkg/motion and pkg/grpc, whose .pb.go files are
        # gitignored. Generate them first, as scripts/build/golang-windows.sh
        # does, or the build fails on undefined motionpb types.
        $protoc = Get-Command protoc -ErrorAction SilentlyContinue
        if (-not $protoc) {
            $protocDir = Join-Path $RepoRoot "build\tools\protoc"
            $protocExe = Join-Path $protocDir "bin\protoc.exe"
            if (-not (Test-Path -LiteralPath $protocExe)) {
                $zip = Join-Path $env:TEMP "protoc-$ProtocVersion-win64.zip"
                Write-Host "==> downloading protoc $ProtocVersion"
                Invoke-WebRequest -Uri "https://github.com/protocolbuffers/protobuf/releases/download/v$ProtocVersion/protoc-$ProtocVersion-win64.zip" -OutFile $zip
                New-Item -ItemType Directory -Force -Path $protocDir | Out-Null
                Expand-Archive -Path $zip -DestinationPath $protocDir -Force
            }
            $env:PATH = "$(Split-Path -Parent $protocExe);$env:PATH"
        }

        $goBin = Join-Path (& go env GOPATH) "bin"
        if (-not (Test-Path -LiteralPath (Join-Path $goBin "protoc-gen-go.exe"))) {
            & go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
            if ($LASTEXITCODE -ne 0) { throw "go install protoc-gen-go failed" }
        }
        if (-not (Test-Path -LiteralPath (Join-Path $goBin "protoc-gen-go-grpc.exe"))) {
            & go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@1958fcbe2ca8bd93af633f11e97d44e567e945af
            if ($LASTEXITCODE -ne 0) { throw "go install protoc-gen-go-grpc failed" }
        }
        $env:PATH = "$goBin;$env:PATH"

        Push-Location $RepoRoot
        try {
            New-Item -ItemType Directory -Force -Path "pkg\grpc\proto", "pkg\motion\proto" | Out-Null
            protoc --experimental_allow_proto3_optional -Ibackend/ `
                --go_out=pkg/grpc/proto/ --go_opt=paths=source_relative `
                --go-grpc_out=pkg/grpc/proto/ --go-grpc_opt=paths=source_relative `
                backend/backend.proto
            if ($LASTEXITCODE -ne 0) { throw "protoc backend.proto failed" }
            protoc -Ipkg/motion/proto --go_out=pkg/motion/proto --go_opt=paths=source_relative pkg/motion/proto/motion.proto
            if ($LASTEXITCODE -ne 0) { throw "protoc motion.proto failed" }

            New-Item -ItemType Directory -Force -Path "core\http\react-ui\dist" | Out-Null
            $stub = "core\http\react-ui\dist\index.html"
            if (-not (Test-Path -LiteralPath $stub)) { New-Item -ItemType File -Path $stub | Out-Null }

            $env:CGO_ENABLED = "0"
            & go build -o local-ai.exe ./cmd/local-ai
            if ($LASTEXITCODE -ne 0) { throw "go build local-ai.exe failed" }
        } finally { Pop-Location }
    }
}

Write-Host "==> creating OCI image $ImageName -> $OutputTar"
# The trailing "/." makes the stage contents the image root, as in
# scripts/build/golang-windows.sh; without it the layer nests everything under
# the stage directory name and the installer cannot find run.sh.
& $LocalAIExe util create-oci-image "$Stage/." --output $OutputTar --image-name $ImageName --platform windows/amd64
if ($LASTEXITCODE -ne 0) { throw "create-oci-image failed" }

if (-not $KeepStage) { Remove-Item -LiteralPath $Stage -Recurse -Force }
Write-Host "==> done: $OutputTar"
