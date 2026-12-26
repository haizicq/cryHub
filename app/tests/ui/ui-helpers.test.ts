import { afterEach, describe, expect, it } from 'vitest';
import { setLocale } from '@/i18n';
import {
  avatarGradient,
  formatBytes,
  formatDateTime,
  formatDivider,
  highlightSegments,
  initialOf,
  memberStatusText,
  msgStateKey,
  normalizePreviewError,
  percentOf,
  previewBlockedReason,
  previewUnsupportedText,
  sanitizeFileNamePart,
  shortId,
  transferStateKey,
  uiLabel,
} from '@/components/ui/labels';
import { eventChecked, eventValue } from '@/components/ui/events';

afterEach(() => {
  setLocale('zh-CN');
});

describe('UI 辅助函数（移动端组件共用）', () => {
  it('中英文切换与基础文案', () => {
    setLocale('zh-CN');
    expect(uiLabel('你好', 'Hello')).toBe('你好');
    expect(previewUnsupportedText()).toBe('该格式暂不支持在线查看');
    setLocale('en');
    expect(uiLabel('你好', 'Hello')).toBe('Hello');
    expect(previewUnsupportedText()).toContain('not supported');
  });

  it('大小、时间、ID 与头像格式化', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(20 * 1024 * 1024)).toBe('20 MB');
    expect(formatBytes(3 * 1024 * 1024 * 1024)).toBe('3.00 GB');

    const now = new Date(2026, 11, 19, 15, 30, 0).getTime();
    const today = new Date(2026, 11, 19, 9, 5, 0).getTime();
    const yesterday = new Date(2026, 11, 18, 22, 10, 0).getTime();
    const earlier = new Date(2026, 10, 2, 8, 0, 0).getTime();
    expect(formatDivider(today, now)).toBe('今天 09:05');
    expect(formatDivider(yesterday, now)).toBe('昨天 22:10');
    expect(formatDivider(earlier, now)).toBe('11-02 08:00');
    expect(formatDateTime(today)).toBe('2026-12-19 09:05');

    expect(shortId('ABCDEF0123456789', 4)).toBe('ABCD…6789');
    expect(shortId('', 4)).toBe('—');
    expect(initialOf('归墟')).toBe('归');
    expect(initialOf('alice')).toBe('A');
    expect(initialOf('')).toBe('?');
    expect(avatarGradient('abc')).toBe(avatarGradient('abc'));
    expect(avatarGradient('abc')).not.toBe('');
    expect(percentOf(25, 100)).toBe(25);
    expect(percentOf(0, 0)).toBe(0);
    expect(percentOf(120, 100)).toBe(100);
    expect(sanitizeFileNamePart('a/b:c*d?.txt')).toBe('a_b_c_d_.txt');
    expect(sanitizeFileNamePart('   ')).toBe('file');
  });

  it('预览阻断原因与错误归一化（不支持格式统一提示）', () => {
    expect(previewBlockedReason(true, 'image', 1024)).toBeNull();
    expect(previewBlockedReason(false, 'unsupported', 100)).toBe('该格式暂不支持在线查看');
    expect(previewBlockedReason(false, 'image', 21 * 1024 * 1024)).toContain('20 MiB');
    expect(previewBlockedReason(false, 'text', 1024)).toBe('该格式暂不支持在线查看');

    expect(normalizePreviewError('该格式暂不支持在线预览')).toBe('该格式暂不支持在线查看');
    expect(normalizePreviewError('文件超过 20 MiB，暂不支持在线预览')).toContain('20 MiB');
    expect(normalizePreviewError('传输尚未完成，无法预览')).toBe('传输尚未完成，无法预览');
    expect(normalizePreviewError('')).toBe('该格式暂不支持在线查看');
    expect(normalizePreviewError('其他错误')).toBe('其他错误');

    setLocale('en');
    expect(normalizePreviewError('unsupported online preview')).toContain('not supported');
  });

  it('搜索高亮分段与状态映射', () => {
    expect(highlightSegments('Hello CRYHUB world', 'cryhub')).toEqual([
      { text: 'Hello ', match: false },
      { text: 'CRYHUB', match: true },
      { text: ' world', match: false },
    ]);
    expect(highlightSegments('alpha beta alpha', 'alpha beta')).toEqual([
      { text: 'alpha', match: true },
      { text: ' ', match: false },
      { text: 'beta', match: true },
      { text: ' ', match: false },
      { text: 'alpha', match: true },
    ]);
    expect(highlightSegments('无关键词', '')).toEqual([{ text: '无关键词', match: false }]);
    expect(highlightSegments('', 'x')).toEqual([{ text: '', match: false }]);

    expect(msgStateKey('sending')).toBe('chat.msgState.sending');
    expect(msgStateKey('delivered')).toBe('chat.msgState.delivered');
    expect(msgStateKey('weird')).toBe('chat.msgState.received');
    expect(transferStateKey('transferring')).toBe('attachments.state.transferring');
    expect(transferStateKey('weird')).toBe('attachments.state.queued');
    expect(memberStatusText('online')).toBe('在线');
    expect(memberStatusText('away')).toBe('离开');
    expect(memberStatusText('offline')).toBe('离线');
  });

  it('uni/H5 事件兼容取值', () => {
    expect(eventValue({ detail: { value: 'hello' } })).toBe('hello');
    expect(eventValue({ target: { value: 'target-value' } })).toBe('target-value');
    expect(eventValue({ detail: { value: 123 } })).toBe('123');
    expect(eventValue(null)).toBe('');
    expect(eventChecked({ detail: { value: true } })).toBe(true);
    expect(eventChecked({ detail: { value: false } })).toBe(false);
    expect(eventChecked({ target: { checked: true } })).toBe(true);
    expect(eventChecked(undefined)).toBe(false);
  });
});
