package prompts

import (
	"context"
	"fmt"
	"image/color"

	"devtools/eucli-testdata/engine"
)

// stickerSpec 是一张贴纸的名称与纯色样本。
type stickerSpec struct {
	name  string
	color color.RGBA
}

// saveStickers 创建一个批次专属分类，并写入两张现场编码的 PNG 贴纸。
// 分类名携带批次前缀，--append 不会与既有分类冲突。
func saveStickers(ctx context.Context, bc *engine.BatchContext, prefix string) (int, int, error) {
	categoryName := prefix + "-sticker-category"
	if _, err := bc.Storage.CreateStickerCategory(ctx, categoryName); err != nil {
		return 0, 0, fmt.Errorf("创建贴纸分类 %s 失败：%w", categoryName, err)
	}
	specs := []stickerSpec{
		{name: prefix + "-sticker-happy", color: color.RGBA{R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff}},
		{name: prefix + "-sticker-thinking", color: color.RGBA{R: 0x0f, G: 0x9d, B: 0x58, A: 0xff}},
	}
	for _, spec := range specs {
		dataURL, err := pngDataURL(spec.color)
		if err != nil {
			return 0, 0, fmt.Errorf("编码贴纸 %s 图片失败：%w", spec.name, err)
		}
		if _, err := bc.Storage.AddSticker(ctx, categoryName, spec.name, dataURL); err != nil {
			return 0, 0, fmt.Errorf("写入贴纸 %s 失败：%w", spec.name, err)
		}
	}
	return 1, len(specs), nil
}
