package prompts

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// pngDataURL 现场编码一张纯色最小 PNG，并封装成 data URL。
// 贴纸图片必须是可以被存储层真实校验的合法 PNG。
func pngDataURL(fill color.RGBA) (string, error) {
	canvas := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: fill}, image.Point{}, draw.Src)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()), nil
}
