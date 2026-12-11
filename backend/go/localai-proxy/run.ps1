# run.ps1 - backend launcher for the native windows/amd64 localai-proxy image.
# The mirror of run.sh for a host with no POSIX shell. The backend is a single
# pure-Go executable (CGO_ENABLED=0), so there is no library path to set up.
# pkg/model/process.go starts it via
# `powershell.exe -NoProfile -ExecutionPolicy Bypass -File run.ps1`.

$ErrorActionPreference = "Stop"

$curDir = Split-Path -Parent $MyInvocation.MyCommand.Path

& (Join-Path $curDir "localai-proxy.exe") @args
exit $LASTEXITCODE
