# 运行全部 Go 测试（含 -race）
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
  go test -race ./...
} finally {
  Pop-Location
}
