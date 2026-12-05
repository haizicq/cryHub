# 构建 shared / web / client 三模块（Go 部分）
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
  go build ./...
} finally {
  Pop-Location
}
