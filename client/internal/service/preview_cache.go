package service

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const defaultPreviewCacheTTL = 30 * time.Minute

// previewCache 管理「预览/本地打开」产生的明文临时文件：
//   - 根目录默认 os.TempDir()/CryHub/preview，按数据空间分子目录 <root>/<spaceID>/；
//   - 绝不放在聊天/附件目录，避免被备份或迁移复制明文；
//   - 目录 0o700、文件 0o600；到期/次日/锁定/退出/手动清理。
type previewCache struct {
	mu      sync.Mutex
	root    string
	ttl     time.Duration
	spaceID func() string
	now     func() time.Time

	stopCh   chan struct{}
	stopOnce sync.Once
	started  bool
	wg       sync.WaitGroup
}

func newPreviewCache(root string, ttl time.Duration, spaceID func() string, now func() time.Time) *previewCache {
	if root == "" {
		root = filepath.Join(os.TempDir(), "CryHub", "preview")
	}
	if ttl <= 0 {
		ttl = defaultPreviewCacheTTL
	}
	if now == nil {
		now = time.Now
	}
	return &previewCache{root: root, ttl: ttl, spaceID: spaceID, now: now}
}

func (p *previewCache) TTL() time.Duration { return p.ttl }

func (p *previewCache) spaceDir(spaceID string) string {
	if spaceID == "" || !validSpaceID(spaceID) {
		spaceID = defaultSpaceID
	}
	return filepath.Join(p.root, spaceID)
}

func (p *previewCache) ensureSpaceDir(spaceID string) (string, error) {
	dir := p.spaceDir(spaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func startOfLocalDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// createTemp 在空间缓存目录创建一个随机命名的临时文件（0o600）。
// 文件名格式：<transferID>-<rand8>.<ext>，ext 仅保留 [A-Za-z0-9]{1,16}。
func (p *previewCache) createTemp(spaceID, transferID, ext string) (*os.File, string, error) {
	dir, err := p.ensureSpaceDir(spaceID)
	if err != nil {
		return nil, "", err
	}
	safeID := sanitizeCacheToken(transferID)
	if safeID == "" {
		safeID = "file"
	}
	safeExt := sanitizeCacheExt(ext)
	for attempt := 0; attempt < 8; attempt++ {
		buf := make([]byte, 4)
		if _, err := rand.Read(buf); err != nil {
			return nil, "", err
		}
		name := safeID + "-" + hex.EncodeToString(buf) + "." + safeExt
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f, path, nil
		}
		if !os.IsExist(err) {
			return nil, "", err
		}
	}
	return nil, "", os.ErrExist
}

func sanitizeCacheToken(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out = append(out, r)
		}
		if len(out) >= 64 {
			break
		}
	}
	return string(out)
}

func sanitizeCacheExt(ext string) string {
	ext = trimDot(ext)
	out := make([]rune, 0, len(ext))
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			out = append(out, r)
		} else {
			return "bin"
		}
		if len(out) >= 16 {
			return string(out[:16])
		}
	}
	if len(out) == 0 {
		return "bin"
	}
	return string(out)
}

func trimDot(s string) string {
	for len(s) > 0 && s[0] == '.' {
		s = s[1:]
	}
	return s
}

// purgeBefore 删除空间缓存目录中修改时间早于 cutoff（或 removeAll）的普通文件。
func (p *previewCache) purgeBefore(spaceID string, cutoff time.Time, removeAll bool) (removed int, freed int64, remaining int, remainingBytes int64) {
	dir := p.spaceDir(spaceID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, 0, 0
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if removeAll || info.ModTime().Before(cutoff) {
			if err := os.Remove(path); err == nil {
				removed++
				freed += info.Size()
				continue
			}
		}
		remaining++
		remainingBytes += info.Size()
	}
	return removed, freed, remaining, remainingBytes
}

// purgePreviousDay 清理「前一日及更早」的缓存（次日自动清理语义）。
func (p *previewCache) purgePreviousDay(spaceID string, now time.Time) (int, int64) {
	removed, freed, _, _ := p.purgeBefore(spaceID, startOfLocalDay(now), false)
	return removed, freed
}

// purgeSpace 清空某空间全部预览缓存（锁定/退出/切换空间/迁移）。
func (p *previewCache) purgeSpace(spaceID string) {
	_ = os.RemoveAll(p.spaceDir(spaceID))
}

// start 启动日内跨天清理协程（幂等）。
// cleanupPreviewOnOpen 清理当前空间已过期（TTL）与前一日及更早的预览缓存。
func (c *Core) cleanupPreviewOnOpen() {
	sid := c.currentSpaceID()
	now := c.opts.Now()
	c.preview.purgeBefore(sid, now.Add(-c.preview.TTL()), false)
	c.preview.purgePreviousDay(sid, now)
}

func (p *previewCache) start() {
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return
	}
	p.started = true
	p.stopCh = make(chan struct{})
	ch := p.stopCh
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				sid := p.spaceID()
				p.purgePreviousDay(sid, p.now())
			case <-ch:
				return
			}
		}
	}()
}

// stop 停止清理协程（幂等）。
func (p *previewCache) stop() {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return
	}
	p.started = false
	ch := p.stopCh
	p.stopCh = nil
	p.mu.Unlock()
	if ch != nil {
		p.stopOnce.Do(func() {})
		close(ch)
	}
	p.wg.Wait()
}
