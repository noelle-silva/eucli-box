package unrelatedblobs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
)

const (
	shardCount      = 10
	smallFileBytes  = 96
	blobChunkBytes  = 64 << 10
	blobSaltValue   = uint64(0x756e72656c617465)
	smallSaltValue  = uint64(0x626c6f62736d616c)
	prefixSeparator = "/"
)

// Summary 记录本次无关文件生成的统计事实。
type Summary struct {
	Files       int
	SmallFiles  int
	Blobs       int
	TotalBytes  int64
	Directories []string
}

// Populate 以确定性方式向 rootDir 下的无关目录写入可配置数量的小文件与多 MB 二进制大文件。
// 可同时供 unrelated-blobs 常规主题与 legacy-v130-heavy 原始落盘主题复用。
func Populate(ctx context.Context, rootDir string, seed int64, batchPrefix string, spec Spec) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, fmt.Errorf("生成已取消：%w", err)
	}
	root := strings.TrimSpace(rootDir)
	if root == "" {
		return Summary{}, errors.New("unrelated-blobs 目标目录不能为空")
	}
	validated, err := ValidateSpec(spec)
	if err != nil {
		return Summary{}, err
	}
	prefix := strings.TrimSpace(batchPrefix)
	if prefix == "" {
		prefix = "b001"
	}

	smallBytes, err := writeSmallFiles(ctx, root, seed, prefix, validated)
	if err != nil {
		return Summary{}, err
	}
	blobBytes, err := writeLargeBlobs(ctx, root, seed, prefix, validated)
	if err != nil {
		return Summary{}, err
	}
	return Summary{
		Files:       validated.SmallFiles + validated.BlobCount,
		SmallFiles:  validated.SmallFiles,
		Blobs:       validated.BlobCount,
		TotalBytes:  smallBytes + blobBytes,
		Directories: validated.Directories,
	}, nil
}

func writeSmallFiles(ctx context.Context, root string, seed int64, prefix string, spec Spec) (int64, error) {
	if spec.SmallFiles == 0 {
		return 0, nil
	}
	rng := rand.New(rand.NewPCG(uint64(seed)^smallSaltValue, uint64(len(prefix))+1))
	createdDirs := make(map[string]struct{}, len(spec.Directories)*shardCount)
	var totalBytes int64
	for index := 0; index < spec.SmallFiles; index++ {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		baseDir := spec.Directories[index%len(spec.Directories)]
		shard := fmt.Sprintf("shard-%02d", (index/len(spec.Directories))%shardCount)
		parent := filepath.Join(root, filepath.FromSlash(baseDir+prefixSeparator+prefix+prefixSeparator+shard))
		if _, ok := createdDirs[parent]; !ok {
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return 0, fmt.Errorf("创建无关目录 %s 失败：%w", parent, err)
			}
			createdDirs[parent] = struct{}{}
		}
		target := filepath.Join(parent, fmt.Sprintf("item-%05d.dat", index))
		payload := buildSmallPayload(rng, baseDir, prefix, index)
		if err := os.WriteFile(target, payload, 0o644); err != nil {
			return 0, fmt.Errorf("写入无关小文件 %s 失败：%w", target, err)
		}
		totalBytes += int64(len(payload))
	}
	return totalBytes, nil
}

func buildSmallPayload(rng *rand.Rand, dir string, prefix string, index int) []byte {
	token := rng.Uint64()
	line := fmt.Sprintf("eucli-unrelated|%s|%s|%05d|%016x\n", dir, prefix, index, token)
	if len(line) >= smallFileBytes {
		return []byte(line)
	}
	buf := make([]byte, smallFileBytes)
	copy(buf, line)
	for i := len(line); i < smallFileBytes-1; i++ {
		buf[i] = byte('a' + (uint64(i)+token)%26)
	}
	buf[smallFileBytes-1] = '\n'
	return buf
}

func writeLargeBlobs(ctx context.Context, root string, seed int64, prefix string, spec Spec) (int64, error) {
	if spec.BlobCount == 0 {
		return 0, nil
	}
	var totalBytes int64
	for index := 0; index < spec.BlobCount; index++ {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		baseDir := spec.Directories[index%len(spec.Directories)]
		parent := filepath.Join(root, filepath.FromSlash(baseDir+prefixSeparator+prefix+prefixSeparator+"blobs"))
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return 0, fmt.Errorf("创建大文件目录 %s 失败：%w", parent, err)
		}
		target := filepath.Join(parent, fmt.Sprintf("blob-%02d.bin", index))
		written, err := writeDeterministicBlob(ctx, target, seed, index, spec.BlobSizeBytes)
		if err != nil {
			return 0, fmt.Errorf("写入大文件 %s 失败：%w", target, err)
		}
		totalBytes += written
	}
	return totalBytes, nil
}

func writeDeterministicBlob(ctx context.Context, target string, seed int64, index int, sizeBytes int) (int64, error) {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	chunk := make([]byte, min(blobChunkBytes, sizeBytes))
	rng := rand.New(rand.NewPCG(uint64(seed)^blobSaltValue, uint64(index+1)))
	fillDeterministicBytes(rng, chunk)

	var written int64
	remaining := sizeBytes
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return 0, fmt.Errorf("生成已取消：%w", err)
		}
		step := min(len(chunk), remaining)
		n, writeErr := file.Write(chunk[:step])
		written += int64(n)
		if writeErr != nil {
			_ = file.Close()
			return 0, writeErr
		}
		remaining -= step
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	return written, nil
}

func fillDeterministicBytes(rng *rand.Rand, dst []byte) {
	offset := 0
	for offset+8 <= len(dst) {
		binary.LittleEndian.PutUint64(dst[offset:offset+8], rng.Uint64())
		offset += 8
	}
	if offset < len(dst) {
		var tail [8]byte
		binary.LittleEndian.PutUint64(tail[:], rng.Uint64())
		copy(dst[offset:], tail[:len(dst)-offset])
	}
}
