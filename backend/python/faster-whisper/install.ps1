# install.ps1 - Windows counterpart of install.sh for the faster-whisper
# backend: create the venv, install the requirements and generate the gRPC
# stubs.
$BackendDir = $PSScriptRoot

$common = Join-Path $BackendDir "common\libbackend.ps1"
if (-not (Test-Path -LiteralPath $common)) {
    $common = Join-Path (Split-Path -Parent $BackendDir) "common\libbackend.ps1"
}
. $common

Install-Requirements
