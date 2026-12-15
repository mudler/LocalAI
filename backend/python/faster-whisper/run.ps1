# run.ps1 - Windows launcher for the faster-whisper backend.
# pkg/model/process.go starts it via
# `powershell.exe -NoProfile -ExecutionPolicy Bypass -File run.ps1`.
$BackendDir = $PSScriptRoot

$common = Join-Path $BackendDir "common\libbackend.ps1"
if (-not (Test-Path -LiteralPath $common)) {
    $common = Join-Path (Split-Path -Parent $BackendDir) "common\libbackend.ps1"
}
. $common

Start-Backend @args
