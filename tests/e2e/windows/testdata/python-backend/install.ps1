# Windows installer for the smoke-test Python backend (uses libbackend.ps1).
$BackendDir = $PSScriptRoot

$common = Join-Path $BackendDir "common\libbackend.ps1"
if (-not (Test-Path -LiteralPath $common)) {
    $common = Join-Path (Split-Path -Parent $BackendDir) "common\libbackend.ps1"
}
. $common

Install-Requirements
