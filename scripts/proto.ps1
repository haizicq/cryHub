# 生成 protobuf 代码到 shared/wire/gen
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$bin = Join-Path $env:LOCALAPPDATA "CryHub\tools\bin"
if (-not (Test-Path (Join-Path $bin "buf.exe"))) {
  throw "buf 未安装，先运行 scripts/tools.ps1"
}
$env:PATH = "$bin;$env:PATH"
Push-Location $root
try {
  & (Join-Path $bin "buf.exe") generate
  & (Join-Path $bin "buf.exe") lint
} finally {
  Pop-Location
}
