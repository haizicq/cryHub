/**
 * 图片缩略图/放大预览纯函数工具（移动端 FileCard / ImageViewer 复用；不依赖 DOM）。
 */

/** 图片查看器缩放范围：50%–400%。 */
export const IMAGE_ZOOM_MIN = 0.5;
export const IMAGE_ZOOM_MAX = 4;
export const IMAGE_ZOOM_STEP = 0.25;
export const IMAGE_ZOOM_PRESETS: readonly number[] = [0.5, 0.75, 1, 1.5, 2, 3, 4];

export interface Size {
  width: number;
  height: number;
}

export interface Point {
  x: number;
  y: number;
}

export interface Rect extends Size {
  /** 相对原始尺寸的缩放比例。 */
  scale: number;
  offsetX: number;
  offsetY: number;
}

/** 限制缩放比例在 [50%, 400%]，非法值回退 1。 */
export function clampImageZoom(scale: number): number {
  if (!Number.isFinite(scale) || scale <= 0) return 1;
  const clamped = Math.min(IMAGE_ZOOM_MAX, Math.max(IMAGE_ZOOM_MIN, scale));
  // 消除浮点尾差（如 1.2000000000000002）
  return Math.round(clamped * 1000) / 1000;
}

/** 按步长增减缩放（步长默认 0.25），并夹取到 50%–400%。 */
export function stepImageZoom(scale: number, delta: number = IMAGE_ZOOM_STEP): number {
  const base = clampImageZoom(scale);
  return clampImageZoom(base + delta);
}

/** 切换到下一个预设缩放档位（dir=1 放大，dir=-1 缩小）。 */
export function nextPresetZoom(scale: number, dir: 1 | -1): number {
  const cur = clampImageZoom(scale);
  if (dir > 0) {
    for (const p of IMAGE_ZOOM_PRESETS) if (p > cur + 1e-6) return p;
    return IMAGE_ZOOM_MAX;
  }
  for (let i = IMAGE_ZOOM_PRESETS.length - 1; i >= 0; i -= 1) {
    const p = IMAGE_ZOOM_PRESETS[i]!;
    if (p < cur - 1e-6) return p;
  }
  return IMAGE_ZOOM_MIN;
}

/** 缩放百分比文本（如 1 → "100%"）。 */
export function formatZoomPercent(scale: number): string {
  return `${Math.round(clampImageZoom(scale) * 100)}%`;
}

function touchPoint(t: { x?: number; y?: number; clientX?: number; clientY?: number }): Point {
  return { x: t.x ?? t.clientX ?? 0, y: t.y ?? t.clientY ?? 0 };
}

/** 双指距离（用于捏合缩放）；少于 2 指返回 0。 */
export function pinchDistance(
  touches: ReadonlyArray<{ x?: number; y?: number; clientX?: number; clientY?: number }>,
): number {
  if (!touches || touches.length < 2) return 0;
  const a = touchPoint(touches[0]!);
  const b = touchPoint(touches[1]!);
  return Math.hypot(a.x - b.x, a.y - b.y);
}

/** 依据双指初始距离与当前距离计算新缩放比例。 */
export function pinchScale(initialScale: number, initialDistance: number, currentDistance: number): number {
  if (!Number.isFinite(initialDistance) || initialDistance <= 0 || !Number.isFinite(currentDistance)) {
    return clampImageZoom(initialScale);
  }
  return clampImageZoom(initialScale * (currentDistance / initialDistance));
}

/** 计算缩略图尺寸：按最大边等比缩放，不小于 1px。 */
export function computeImageThumbSize(width: number, height: number, maxEdge = 160): Size {
  const w = Number.isFinite(width) ? Math.max(0, width) : 0;
  const h = Number.isFinite(height) ? Math.max(0, height) : 0;
  const max = Number.isFinite(maxEdge) && maxEdge > 0 ? maxEdge : 160;
  if (w <= 0 || h <= 0) return { width: 0, height: 0 };
  const ratio = Math.min(1, max / Math.max(w, h));
  return {
    width: Math.max(1, Math.round(w * ratio)),
    height: Math.max(1, Math.round(h * ratio)),
  };
}

/** 计算图片在容器内 contain 适配后的显示尺寸与缩放比例。 */
export function computeContainRect(
  naturalWidth: number,
  naturalHeight: number,
  boxWidth: number,
  boxHeight: number,
): { width: number; height: number; scale: number } {
  if (naturalWidth <= 0 || naturalHeight <= 0 || boxWidth <= 0 || boxHeight <= 0) {
    return { width: 0, height: 0, scale: 1 };
  }
  const scale = Math.min(boxWidth / naturalWidth, boxHeight / naturalHeight);
  return {
    width: Math.max(1, naturalWidth * scale),
    height: Math.max(1, naturalHeight * scale),
    scale,
  };
}

/** 放大后拖拽平移边界夹取：内容小于视口时居中（偏移 0），否则不允许露出空白。 */
export function clampImagePan(
  offsetX: number,
  offsetY: number,
  contentWidth: number,
  contentHeight: number,
  viewportWidth: number,
  viewportHeight: number,
): Point {
  const maxX = Math.max(0, (contentWidth - viewportWidth) / 2);
  const maxY = Math.max(0, (contentHeight - viewportHeight) / 2);
  const rawX = Math.min(maxX, Math.max(-maxX, Number.isFinite(offsetX) ? offsetX : 0));
  const rawY = Math.min(maxY, Math.max(-maxY, Number.isFinite(offsetY) ? offsetY : 0));
  return { x: rawX === 0 ? 0 : rawX, y: rawY === 0 ? 0 : rawY };
}

/** 根据当前容器尺寸与原始尺寸计算图片在 scale 下的显示矩形（含平移夹取）。 */
export function layoutImage(
  naturalWidth: number,
  naturalHeight: number,
  viewportWidth: number,
  viewportHeight: number,
  scale: number,
  offsetX = 0,
  offsetY = 0,
): Rect {
  const contain = computeContainRect(naturalWidth, naturalHeight, viewportWidth, viewportHeight);
  const s = clampImageZoom(scale);
  const width = contain.width * s;
  const height = contain.height * s;
  const pan = clampImagePan(offsetX, offsetY, width, height, viewportWidth, viewportHeight);
  return { width, height, scale: s, offsetX: pan.x, offsetY: pan.y };
}

/** 双击切换：当前约 100% 则放大到 200%，否则复位 100%。 */
export function toggleDoubleTapZoom(scale: number): number {
  return Math.abs(clampImageZoom(scale) - 1) < 0.05 ? 2 : 1;
}
