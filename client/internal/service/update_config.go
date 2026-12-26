package service

import (
	"runtime"
	"strings"
)

// 版本更新检查（Gitee Releases）多环境配置。
//
// 支持按运行平台/芯片架构使用不同的 Gitee 仓库与私人令牌：
//   - Windows（amd64）：UpdateWindowsRepo / UpdateWindowsToken
//   - macOS Intel（darwin/amd64）：UpdateMacIntelRepo / UpdateMacIntelToken
//   - macOS Apple Silicon（darwin/arm64）：UpdateMacARMRepo / UpdateMacARMToken
//   - Android（移动端）：不在本文件配置，见 app/src/config/update.ts（移动端独立一套仓库与令牌）
//
// 运行时会根据 runtime.GOOS / runtime.GOARCH 自动选择对应配置；
// 也可以在构建各平台包时用 -ldflags 分别注入，例如：
//
//	go build -ldflags "-X cryhub/client/internal/service.UpdateWindowsRepo=owner/win-repo -X cryhub/client/internal/service.UpdateWindowsToken=xxx"
//	GOOS=darwin GOARCH=amd64 go build -ldflags "-X cryhub/client/internal/service.UpdateMacIntelRepo=owner/mac-intel-repo -X cryhub/client/internal/service.UpdateMacIntelToken=xxx"
//	GOOS=darwin GOARCH=arm64 go build -ldflags "-X cryhub/client/internal/service.UpdateMacARMRepo=owner/mac-arm-repo -X cryhub/client/internal/service.UpdateMacARMToken=xxx"
//
// 令牌从 Gitee「设置 → 私人令牌」生成，具备仓库只读权限即可；公开仓库可留空。
// 同一个仓库也可同时配置给多个平台，但推荐按平台/芯片拆分仓库与发行版附件。
var (
	// UpdateGiteeRepo / UpdateGiteeToken 是旧版单仓库配置，仅作为 Windows 未设置
	// UpdateWindows* 时的兼容回退，新配置请使用下方平台专属变量。
	UpdateGiteeRepo  = ""
	UpdateGiteeToken = ""

	// Windows（amd64）更新仓库与只读令牌。
	UpdateWindowsRepo  = ""
	UpdateWindowsToken = ""

	// macOS Intel（x86_64/amd64）更新仓库与只读令牌。
	UpdateMacIntelRepo  = ""
	UpdateMacIntelToken = ""

	// macOS Apple Silicon（arm64，M 系列芯片）更新仓库与只读令牌。
	UpdateMacARMRepo  = ""
	UpdateMacARMToken = ""
)

// UpdateTarget 表示版本更新所针对的终端环境。
type UpdateTarget string

const (
	UpdateTargetWindows  UpdateTarget = "windows"
	UpdateTargetMacIntel UpdateTarget = "macos-intel"
	UpdateTargetMacARM   UpdateTarget = "macos-arm64"
	UpdateTargetUnknown  UpdateTarget = ""
)

// updateTargetResolver 可被单元测试替换，生产环境按 runtime.GOOS/GOARCH 解析。
var updateTargetResolver = detectUpdateTarget

func detectUpdateTarget() UpdateTarget {
	switch runtime.GOOS {
	case "windows":
		return UpdateTargetWindows
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return UpdateTargetMacARM
		}
		return UpdateTargetMacIntel
	default:
		return UpdateTargetUnknown
	}
}

// updateConfigForTarget 返回指定环境的 Gitee 仓库与令牌。
func updateConfigForTarget(target UpdateTarget) (repo string, token string) {
	switch target {
	case UpdateTargetWindows:
		repo, token = strings.TrimSpace(UpdateWindowsRepo), strings.TrimSpace(UpdateWindowsToken)
		// 兼容旧版仅配置 UpdateGitee* 的 Windows 构建。
		if repo == "" {
			repo = strings.TrimSpace(UpdateGiteeRepo)
		}
		if token == "" {
			token = strings.TrimSpace(UpdateGiteeToken)
		}
	case UpdateTargetMacIntel:
		repo, token = strings.TrimSpace(UpdateMacIntelRepo), strings.TrimSpace(UpdateMacIntelToken)
	case UpdateTargetMacARM:
		repo, token = strings.TrimSpace(UpdateMacARMRepo), strings.TrimSpace(UpdateMacARMToken)
	}
	return repo, token
}

func updateTargetLabel(target UpdateTarget) string {
	switch target {
	case UpdateTargetWindows:
		return "Windows"
	case UpdateTargetMacIntel:
		return "macOS Intel (x64)"
	case UpdateTargetMacARM:
		return "macOS Apple Silicon (arm64)"
	default:
		return "当前平台"
	}
}
