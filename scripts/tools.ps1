# 一次性安装代码生成工具到用户本地目录（不污染系统 PATH，也不进入仓库）
$ErrorActionPreference = "Stop"
$bin = Join-Path $env:LOCALAPPDATA "CryHub\tools\bin"
New-Item -ItemType Directory -Force -Path $bin | Out-Null
$env:GOBIN = $bin

go install github.com/bufbuild/buf/cmd/buf@latest
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

& (Join-Path $bin "buf.exe") --version
Write-Host "tools installed to $bin"
