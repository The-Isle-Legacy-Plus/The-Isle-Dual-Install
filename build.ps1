# Reproducible build of "The Isle Dual Install.exe" (Windows, 64-bit).
#   powershell -File build.ps1 [-Go <path to go.exe>] [-Out <folder>]
# Needs exactly the Go version named in go.mod. The same source and the same Go version give the same bytes on any PC:
# -trimpath (no file paths in the exe), no VCS stamping, no build ID, no cgo, the local toolchain only (no downloads).
param(
    [string]$Go = "go",
    [string]$Out = (Join-Path $PSScriptRoot "dist")
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

$want = "go" + ((Select-String -Path go.mod -Pattern '^go\s+(\S+)').Matches[0].Groups[1].Value)
$have = (& $Go env GOVERSION).Trim()
if ($have -ne $want) { throw "This build needs $want (go.mod); found $have. Install that Go version." }

# The resource file (icon, manifest, version) is committed; check it still matches its sources before building with it.
$py = Get-Command py -ErrorAction SilentlyContinue
if ($py) { & py -3 make_syso.py --check } else { & python make_syso.py --check }
if ($LASTEXITCODE -ne 0) { throw "rsrc_windows_amd64.syso is out of date: run make_syso.py" }

$env:GOTOOLCHAIN = "local"
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:GOFLAGS = "-mod=readonly"
$env:GOWORK = "off"

New-Item -ItemType Directory -Force $Out | Out-Null
$exe = Join-Path $Out "The Isle Dual Install.exe"
& $Go build -trimpath -buildvcs=false '-ldflags=-s -w -buildid= -H=windowsgui' -o $exe .
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

$hash = (Get-FileHash -Algorithm SHA256 $exe).Hash.ToLower()
"$hash  The Isle Dual Install.exe" | Set-Content -Encoding ascii (Join-Path $Out "SHA256SUMS")
"$have  $hash  $exe"
