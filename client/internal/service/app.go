package service

import (
	"runtime"
	"runtime/debug"
)

// App 实现 docs/09 §2 的 AppApi。
type App struct {
	core *Core
}

// NewApp 构造应用服务。
func NewApp(core *Core) *App { return &App{core: core} }

// Info 返回版本 / 契约版本 / 平台 / Wails 版本（不含任何本机路径）。
func (a *App) Info() (AppInfo, error) {
	a.core.Touch()
	return AppInfo{
		Version:         a.core.opts.Version,
		ContractVersion: ContractVersion,
		Platform:        runtime.GOOS,
		WailsVersion:    wailsVersion(),
	}, nil
}

// Bootstrap 首屏一次返回 vault + channels + relay（docs/09 §2）。
func (a *App) Bootstrap() (Bootstrap, error) {
	c := a.core
	c.Touch()
	out := Bootstrap{
		Vault:    c.State(),
		Channels: []Channel{},
		Relay:    c.RelayStatus(),
	}
	c.mu.Lock()
	st := c.st
	unlocked := c.state == StateUnlocked
	c.mu.Unlock()
	if !unlocked || st == nil {
		return out, nil
	}
	list, err := st.ListChannels()
	if err != nil {
		return out, WrapError(err)
	}
	for _, ch := range list {
		out.Channels = append(out.Channels, c.channelDTO(st, ch))
	}
	return out, nil
}

// Vault 实现 docs/09 §2 的 VaultApi。
type Vault struct {
	core *Core
}

// NewVault 构造保险库服务。
func NewVault(core *Core) *Vault { return &Vault{core: core} }

// Status 返回当前状态。
func (v *Vault) Status() (VaultState, error) {
	v.core.Touch()
	return v.core.State(), nil
}

// Create 首次建库并解锁。
func (v *Vault) Create(password string) (VaultState, error) {
	return v.core.Create(password)
}

// Unlock 解锁。
func (v *Vault) Unlock(password string) (VaultState, error) {
	return v.core.Unlock(password)
}

// Lock 立即锁定并清空内存明文密钥。
func (v *Vault) Lock() error {
	v.core.Lock()
	return nil
}

// ChangePassword 校验旧密码后重新包裹 MasterKey。
func (v *Vault) ChangePassword(oldPassword, newPassword string) error {
	v.core.Touch()
	return v.core.ChangePassword(oldPassword, newPassword)
}

// SetAutoLock 设置空闲锁定分钟数。
func (v *Vault) SetAutoLock(minutes int) (VaultState, error) {
	v.core.Touch()
	return v.core.SetAutoLock(minutes)
}

// Relay 实现 docs/09 §2 的 RelayApi。
type Relay struct {
	core *Core
}

// NewRelay 构造中继服务。
func NewRelay(core *Core) *Relay { return &Relay{core: core} }

// Status 返回中继连接状态。
func (r *Relay) Status() (RelayState, error) {
	r.core.Touch()
	return r.core.RelayStatus(), nil
}

// Reconnect 主动重连。
func (r *Relay) Reconnect() error {
	return r.core.Reconnect()
}

// wailsVersion 从构建信息读取 Wails v3 版本，读不到时回退到 go.mod 中的已知版本。
func wailsVersion() string {
	const fallback = "v3.0.0"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/wailsapp/wails/v3" {
				if dep.Replace != nil {
					return dep.Replace.Version
				}
				return dep.Version
			}
		}
	}
	return fallback
}
