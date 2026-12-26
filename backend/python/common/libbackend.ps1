# libbackend.ps1 - Windows counterpart of libbackend.sh.
#
# Dot-source it from a backend's run.ps1 / install.ps1 after setting
# $BackendDir to the backend directory, e.g.:
#
#   $BackendDir = $PSScriptRoot
#   . "$PSScriptRoot\..\common\libbackend.ps1"
#   Start-Backend @args
#
# Differences from the bash library, on purpose:
#   - pip + a plain venv, no uv: the Windows runtime image ships neither uv nor
#     a POSIX shell.
#   - the venv lives at <backend>\venv and is entered by prepending
#     venv\Scripts to PATH, the Windows layout, instead of venv/bin.
#   - a bundled Python at <backend>\python is used when present, and the
#     venv's pyvenv.cfg is rewritten at run time so the backend stays
#     relocatable (the Windows analogue of _makeVenvPortable).

if (-not $BackendDir) {
    throw "Set `$BackendDir before dot-sourcing libbackend.ps1"
}

$script:BackendDir = (Resolve-Path -LiteralPath $BackendDir).Path
$script:BackendName = Split-Path -Leaf $script:BackendDir
$script:VenvDir = Join-Path $script:BackendDir "venv"
$script:VenvPython = Join-Path $script:VenvDir "Scripts\python.exe"

function Get-BuildProfile {
    if ($env:BUILD_TYPE) { return $env:BUILD_TYPE }
    return "cpu"
}

# A Python bundled with the backend image: the Windows analogue of the
# portable CPython the Linux library downloads. The python-build-standalone
# install_only archive puts python.exe at the root; bin\ is accepted too.
function Find-PortablePython {
    foreach ($candidate in @(
            (Join-Path $script:BackendDir "python\python.exe"),
            (Join-Path $script:BackendDir "python\bin\python.exe"))) {
        if (Test-Path -LiteralPath $candidate) { return $candidate }
    }
    return $null
}

function Find-PythonInterpreter {
    if ($env:PYTHON_BIN) { return $env:PYTHON_BIN }
    $portable = Find-PortablePython
    if ($portable) { return $portable }
    $cmd = Get-Command python -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    throw "No Python interpreter found: install Python 3.10+ or set PYTHON_BIN"
}

function Enable-Venv {
    if (-not (Test-Path -LiteralPath $script:VenvPython)) {
        throw "venv not found at $script:VenvDir; run install.ps1 first"
    }

    # A venv made on a build machine stores the absolute path of its base
    # interpreter in pyvenv.cfg. When the image carries its own Python, point
    # it at that copy so the backend works after being unpacked elsewhere.
    $portable = Find-PortablePython
    $pyvenv = Join-Path $script:VenvDir "pyvenv.cfg"
    if ($portable -and (Test-Path -LiteralPath $pyvenv)) {
        $baseDir = Split-Path -Parent $portable
        $baseExe = Join-Path $baseDir "python.exe"
        $lines = Get-Content -LiteralPath $pyvenv | ForEach-Object {
            if ($_ -match '^\s*home\s*=') { "home = $baseDir" }
            elseif ($_ -match '^\s*executable\s*=') { "executable = $baseExe" }
            else { $_ }
        }
        Set-Content -LiteralPath $pyvenv -Value $lines
    }

    $env:VIRTUAL_ENV = $script:VenvDir
    $env:PATH = "$(Join-Path $script:VenvDir 'Scripts');$env:PATH"
    Remove-Item Env:PYTHONHOME -ErrorAction SilentlyContinue
}

function Install-Requirements {
    if (-not (Test-Path -LiteralPath $script:VenvPython)) {
        $interpreter = Find-PythonInterpreter
        Write-Host "Creating venv at $script:VenvDir with $interpreter"
        & $interpreter -m venv $script:VenvDir
        if ($LASTEXITCODE -ne 0) { throw "python -m venv failed" }
        & $script:VenvPython -m pip install --upgrade pip
    }
    Enable-Venv

    $buildType = if ($env:BUILD_TYPE) { $env:BUILD_TYPE } else { "" }
    $buildProfile = Get-BuildProfile
    $files = [System.Collections.Generic.List[string]]::new()
    foreach ($name in @("requirements-install.txt", "requirements.txt")) {
        $files.Add((Join-Path $script:BackendDir $name))
    }
    if ($buildType) { $files.Add((Join-Path $script:BackendDir "requirements-$buildType.txt")) }
    if ($buildProfile -ne $buildType) { $files.Add((Join-Path $script:BackendDir "requirements-$buildProfile.txt")) }
    if (-not $buildType) { $files.Add((Join-Path $script:BackendDir "requirements-cpu.txt")) }
    # Windows-specific additions/overrides go last among the platform files so
    # they can replace a Linux-only pin from the files above.
    $files.Add((Join-Path $script:BackendDir "requirements-windows.txt"))
    $files.Add((Join-Path $script:BackendDir "requirements-after.txt"))
    if ($buildProfile -ne $buildType) { $files.Add((Join-Path $script:BackendDir "requirements-$buildProfile-after.txt")) }

    foreach ($file in $files) {
        if (Test-Path -LiteralPath $file) {
            Write-Host "Installing requirements from $file"
            & $script:VenvPython -m pip install --requirement $file
            if ($LASTEXITCODE -ne 0) { throw "pip install failed for $file" }
        }
    }

    Invoke-Protogen
}

function Invoke-Protogen {
    $proto = $null
    foreach ($candidate in @(
            (Join-Path $script:BackendDir "backend.proto"),
            (Join-Path $script:BackendDir "..\..\backend.proto"),
            (Join-Path $script:BackendDir "..\backend.proto"))) {
        if (Test-Path -LiteralPath $candidate) { $proto = (Resolve-Path -LiteralPath $candidate).Path; break }
    }
    if (-not $proto) {
        Write-Host "backend.proto not found; skipping protogen"
        return
    }

    # Like runProtogen in libbackend.sh: generate with a throwaway toolchain so
    # the backend's own dependency set is never changed by the generator, and
    # bound grpcio-tools/protobuf by the versions the backend venv already has.
    # Otherwise the generated stubs can require a newer grpcio than the
    # backend's requirements pin and the backend dies on import.
    $python = $script:VenvPython
    $tempVenv = $null
    & $python -c "import grpc_tools" 2>$null
    if ($LASTEXITCODE -ne 0) {
        $grpcioVersion = (& $python -c "import importlib.metadata as m; print(m.version('grpcio'))" 2>$null)
        $protobufVersion = (& $python -c "import importlib.metadata as m; print(m.version('protobuf'))" 2>$null)
        $spec = @("grpcio-tools")
        if ($grpcioVersion) { $spec[0] = "grpcio-tools<=$grpcioVersion" }
        if ($protobufVersion) { $spec += "protobuf<=$protobufVersion" }

        $tempVenv = Join-Path ([System.IO.Path]::GetTempPath()) ("localai-protogen-" + [guid]::NewGuid().ToString("N"))
        Write-Host "grpc_tools missing; installing it in a throwaway venv ($($spec -join ', '))"
        & $python -m venv $tempVenv
        if ($LASTEXITCODE -ne 0) { throw "could not create the protogen venv" }
        $python = Join-Path $tempVenv "Scripts\python.exe"
        & $python -m pip install --quiet @spec
        if ($LASTEXITCODE -ne 0) { throw "could not install grpcio-tools" }
    }

    try {
        Write-Host "Generating gRPC stubs from $proto"
        & $python -m grpc_tools.protoc `
            "-I$(Split-Path -Parent $proto)" "-I$script:BackendDir" `
            "--python_out=$script:BackendDir" "--grpc_python_out=$script:BackendDir" `
            "backend.proto"
        if ($LASTEXITCODE -ne 0) { throw "protogen failed" }
    } finally {
        if ($tempVenv) { Remove-Item -LiteralPath $tempVenv -Recurse -Force -ErrorAction SilentlyContinue }
    }
}

function Start-Backend {
    Enable-Venv

    $entry = $null
    if ($env:BACKEND_FILE) { $entry = $env:BACKEND_FILE }
    elseif (Test-Path -LiteralPath (Join-Path $script:BackendDir "server.py")) { $entry = Join-Path $script:BackendDir "server.py" }
    elseif (Test-Path -LiteralPath (Join-Path $script:BackendDir "backend.py")) { $entry = Join-Path $script:BackendDir "backend.py" }
    elseif (Test-Path -LiteralPath (Join-Path $script:BackendDir "$($script:BackendName).py")) { $entry = Join-Path $script:BackendDir "$($script:BackendName).py" }
    if (-not $entry) { throw "No backend entry point (server.py, backend.py, $($script:BackendName).py) in $script:BackendDir" }

    & $script:VenvPython $entry @args
    exit $LASTEXITCODE
}
