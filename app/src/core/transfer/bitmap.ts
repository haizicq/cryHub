/** 分块位图（对齐 client/internal/transfer/bitmap.go）：位序 LSB first。 */

export interface Range {
  start: number;
  end: number;
}

export class Bitmap {
  readonly chunks: number;
  private readonly bits: Uint8Array;

  constructor(chunks: number, bytes?: Uint8Array) {
    this.chunks = Math.max(0, chunks | 0);
    const len = Math.ceil(this.chunks / 8);
    this.bits = new Uint8Array(len);
    if (bytes) this.bits.set(bytes.subarray(0, len));
  }

  static fromBase64(chunks: number, b64: string, decode: (s: string) => Uint8Array): Bitmap {
    return new Bitmap(chunks, b64 ? decode(b64) : undefined);
  }

  toBytes(): Uint8Array {
    return this.bits.slice();
  }

  set(index: number): void {
    if (index < 0 || index >= this.chunks) return;
    this.bits[index >> 3]! |= 1 << (index & 7);
  }

  clear(index: number): void {
    if (index < 0 || index >= this.chunks) return;
    this.bits[index >> 3]! &= ~(1 << (index & 7));
  }

  has(index: number): boolean {
    if (index < 0 || index >= this.chunks) return false;
    return (this.bits[index >> 3]! & (1 << (index & 7))) !== 0;
  }

  count(): number {
    let n = 0;
    for (let i = 0; i < this.chunks; i += 1) if (this.has(i)) n += 1;
    return n;
  }

  complete(): boolean {
    return this.count() === this.chunks;
  }

  clone(): Bitmap {
    return new Bitmap(this.chunks, this.bits);
  }

  private rangesFor(want: boolean): Range[] {
    const out: Range[] = [];
    let start = -1;
    for (let i = 0; i < this.chunks; i += 1) {
      const match = this.has(i) === want;
      if (match && start < 0) start = i;
      if (!match && start >= 0) {
        out.push({ start, end: i });
        start = -1;
      }
    }
    if (start >= 0) out.push({ start, end: this.chunks });
    return out;
  }

  /** 缺失块区间（[start,end) 开区间）。 */
  missing(): Range[] {
    return this.rangesFor(false);
  }

  received(): Range[] {
    return this.rangesFor(true);
  }

  applyRanges(ranges: Range[]): void {
    for (const r of ranges) {
      const end = Math.min(r.end, this.chunks);
      for (let i = Math.max(0, r.start); i < end; i += 1) this.set(i);
    }
  }
}
