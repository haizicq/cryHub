package transfer

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

// makeImageThumbnail 为图片文件生成小尺寸 JPEG 缩略图（最长边 320px，≤MaxThumbnailBytes）。
// 仅处理标准库可解码的 png/jpeg/gif；其他类型或失败返回 nil（退化为普通文件传输）。
func makeImageThumbnail(path string) []byte {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif":
	default:
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	const maxSide = 320
	scale := 1.0
	if w > maxSide || h > maxSide {
		if w >= h {
			scale = float64(maxSide) / float64(w)
		} else {
			scale = float64(maxSide) / float64(h)
		}
	}
	tw := int(float64(w)*scale + 0.5)
	th := int(float64(h)*scale + 0.5)
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := b.Min.Y + y*h/th
		for x := 0; x < tw; x++ {
			sx := b.Min.X + x*w/tw
			c := color.RGBAModel.Convert(img.At(sx, sy)).(color.RGBA)
			dst.SetRGBA(x, y, c)
		}
	}
	for _, quality := range []int{68, 55, 42} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
			return nil
		}
		if buf.Len() > 0 && buf.Len() <= MaxThumbnailBytes {
			return buf.Bytes()
		}
	}
	return nil
}
