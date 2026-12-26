/**
 * 图片缩略图生成（纯浏览器 canvas，可失败退化返回 null）。
 * 最长边 320px，JPEG 质量 0.68；用于图片传输时随 OFFER 先发，让接收方快速展示图片消息。
 */
export async function createImageThumbnail(
  bytes: Uint8Array,
  mime?: string | null,
  name = '',
): Promise<Uint8Array | null> {
  try {
    const type = (mime ?? '').toLowerCase();
    const isImage =
      type.startsWith('image/') || /\.(png|jpe?g|gif|webp|bmp)$/i.test(name);
    if (!isImage) return null;
    if (typeof document === 'undefined' || typeof URL === 'undefined') return null;
    const copy = new Uint8Array(bytes.byteLength);
    copy.set(bytes);
    const blob = new Blob([copy], { type: mime || 'application/octet-stream' });
    const url = URL.createObjectURL(blob);
    try {
      const img = await new Promise<HTMLImageElement>((resolve, reject) => {
        const el = new Image();
        el.onload = () => resolve(el);
        el.onerror = () => reject(new Error('decode failed'));
        el.src = url;
      });
      const width = img.naturalWidth || img.width;
      const height = img.naturalHeight || img.height;
      if (width <= 0 || height <= 0) return null;
      const maxSide = 320;
      const scale = width > maxSide || height > maxSide ? Math.min(maxSide / width, maxSide / height) : 1;
      const tw = Math.max(1, Math.round(width * scale));
      const th = Math.max(1, Math.round(height * scale));
      const canvas = document.createElement('canvas');
      canvas.width = tw;
      canvas.height = th;
      const ctx = canvas.getContext('2d');
      if (!ctx) return null;
      ctx.drawImage(img, 0, 0, tw, th);
      const dataUrl = canvas.toDataURL('image/jpeg', 0.68);
      const base64 = dataUrl.split(',')[1] ?? '';
      if (!base64) return null;
      const binary = atob(base64);
      if (binary.length > 96 * 1024) return null;
      const out = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
      return out;
    } finally {
      try {
        URL.revokeObjectURL(url);
      } catch {
        // ignore
      }
    }
  } catch {
    return null;
  }
}
