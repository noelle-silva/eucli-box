package catalog

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// workspaceSVGIcon 是工作区 SVG 图标样本：只包含静态图形，
// 满足存储层对 SVG 的安全约束（无脚本、无外部引用）。
const workspaceSVGIcon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="#2563eb"/><path d="M20 44V24l12-7 12 7v20l-12 7-12-7z" fill="#ffffff"/><path d="M32 18v33" stroke="#2563eb" stroke-width="2"/></svg>`

// avatarSet 汇总本批次现场编码的图片资源。
type avatarSet struct {
	architect     string
	docReviewer   string
	group         string
	workspaceIcon string
}

// buildAvatars 现场编码角色头像、群组头像与工作区图像图标。
// 三者都必须是可以被存储层真实校验的合法 PNG data URL。
func buildAvatars() (avatarSet, error) {
	architect, err := pngDataURL(color.RGBA{R: 0x25, G: 0x63, B: 0xeb, A: 0xff})
	if err != nil {
		return avatarSet{}, fmt.Errorf("编码架构师头像失败：%w", err)
	}
	docReviewer, err := pngDataURL(color.RGBA{R: 0x0f, G: 0x9d, B: 0x58, A: 0xff})
	if err != nil {
		return avatarSet{}, fmt.Errorf("编码文档审校头像失败：%w", err)
	}
	group, err := pngDataURL(color.RGBA{R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff})
	if err != nil {
		return avatarSet{}, fmt.Errorf("编码群组头像失败：%w", err)
	}
	workspaceIcon, err := pngDataURL(color.RGBA{R: 0x7c, G: 0x3a, B: 0xed, A: 0xff})
	if err != nil {
		return avatarSet{}, fmt.Errorf("编码工作区图像图标失败：%w", err)
	}
	return avatarSet{architect: architect, docReviewer: docReviewer, group: group, workspaceIcon: workspaceIcon}, nil
}

// pngDataURL 现场编码一张纯色最小 PNG，并封装成 data URL。
func pngDataURL(fill color.RGBA) (string, error) {
	canvas := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: fill}, image.Point{}, draw.Src)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()), nil
}
