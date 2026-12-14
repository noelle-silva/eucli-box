package filereader

import (
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"unicode/utf8"
)

type textBOMKind int

const (
	bomNone textBOMKind = iota
	bomUTF8
	bomUTF16LE
	bomUTF16BE
)

// scanGrepTarget 面向 grep 的快速扫描路径：
// 常规文件免除重复 EvalSymlinks 与无用 SHA-256，先嗅探前 8KB 头部排除二进制文件，
// 再对纯 UTF-8 文本做零分配按行匹配。
func scanGrepTarget(ctx context.Context, path string, entry os.DirEntry, config Config, policy PathPolicy, compiled *regexp.Regexp, probeBuf []byte, collector *grepCollector) {
	if ctx.Err() != nil || collector.IsTruncated() {
		return
	}
	targetPath, ok := resolveGrepPath(path, entry, policy)
	if !ok {
		collector.IncSkipped()
		return
	}
	data, bom, readable, empty := readSearchableFile(ctx, targetPath, config.MaxFileBytes, probeBuf, collector)
	if !readable {
		collector.IncSkipped()
		return
	}
	collector.IncScanned()
	if empty {
		return
	}
	matchSearchableContent(targetPath, data, bom, compiled, policy, collector)
}

func resolveGrepPath(path string, entry os.DirEntry, policy PathPolicy) (string, bool) {
	// WalkDir 已在规范化后的根目录下遍历，普通文件无需再走高开销的 EvalSymlinks。
	if entry != nil && entry.Type().IsRegular() {
		return path, true
	}
	resolved, err := policy.ResolveExisting(path)
	if err != nil {
		return "", false
	}
	return resolved.Absolute, true
}

func readSearchableFile(ctx context.Context, path string, maxFileBytes int64, probeBuf []byte, collector *grepCollector) ([]byte, textBOMKind, bool, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, bomNone, false, false
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return nil, bomNone, false, false
	}
	size := info.Size()
	if size == 0 {
		return nil, bomNone, true, true
	}

	probeLen, err := readProbeBytes(file, probeBuf, size)
	if err != nil {
		return nil, bomNone, false, false
	}
	probe := probeBuf[:probeLen]
	bom := detectBOM(probe)
	if !validateProbeContent(probe, bom, size) {
		return nil, bomNone, false, false
	}

	// 小于等于探针大小时已读完整个文件，零额外磁盘读。
	if int64(probeLen) >= size {
		return probe, bom, true, false
	}
	if ctx.Err() != nil || collector.IsTruncated() {
		return nil, bomNone, true, true
	}

	full, ok := readRemainingFile(file, probe, size)
	if !ok {
		return nil, bomNone, false, false
	}
	if bom != bomUTF16LE && bom != bomUTF16BE && bytes.IndexByte(full[probeLen:], 0) >= 0 {
		return nil, bomNone, false, false
	}
	return full, bom, true, false
}

func readProbeBytes(file *os.File, probeBuf []byte, size int64) (int, error) {
	want := len(probeBuf)
	if size < int64(want) {
		want = int(size)
	}
	n, err := io.ReadFull(file, probeBuf[:want])
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return n, nil
	}
	return n, err
}

func detectBOM(probe []byte) textBOMKind {
	switch {
	case len(probe) >= 3 && probe[0] == 0xEF && probe[1] == 0xBB && probe[2] == 0xBF:
		return bomUTF8
	case len(probe) >= 2 && probe[0] == 0xFF && probe[1] == 0xFE:
		return bomUTF16LE
	case len(probe) >= 2 && probe[0] == 0xFE && probe[1] == 0xFF:
		return bomUTF16BE
	default:
		return bomNone
	}
}

func validateProbeContent(probe []byte, bom textBOMKind, totalSize int64) bool {
	switch bom {
	case bomUTF16LE, bomUTF16BE:
		return (totalSize-2)%2 == 0
	case bomUTF8:
		return bytes.IndexByte(probe[3:], 0) < 0
	default:
		return bytes.IndexByte(probe, 0) < 0
	}
}

func readRemainingFile(file *os.File, probe []byte, totalSize int64) ([]byte, bool) {
	full := make([]byte, totalSize)
	copy(full, probe)
	remaining := full[len(probe):]
	n, err := io.ReadFull(file, remaining)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, false
	}
	return full[:len(probe)+n], true
}

func matchSearchableContent(targetPath string, data []byte, bom textBOMKind, compiled *regexp.Regexp, policy PathPolicy, collector *grepCollector) {
	switch bom {
	case bomUTF16LE:
		text, err := decodeUTF16(data[2:], true)
		if err != nil {
			collector.IncSkipped()
			return
		}
		matchBytesLines(targetPath, []byte(text), compiled, policy, collector)
	case bomUTF16BE:
		text, err := decodeUTF16(data[2:], false)
		if err != nil {
			collector.IncSkipped()
			return
		}
		matchBytesLines(targetPath, []byte(text), compiled, policy, collector)
	case bomUTF8:
		matchUTF8Bytes(targetPath, data[3:], compiled, policy, collector)
	default:
		matchUTF8Bytes(targetPath, data, compiled, policy, collector)
	}
}

func matchUTF8Bytes(targetPath string, content []byte, compiled *regexp.Regexp, policy PathPolicy, collector *grepCollector) {
	if utf8.Valid(content) {
		matchBytesLines(targetPath, content, compiled, policy, collector)
		return
	}
	decoded := decodeUTF8(content, "utf-8")
	matchBytesLines(targetPath, []byte(decoded.Text), compiled, policy, collector)
}

func matchBytesLines(targetPath string, content []byte, compiled *regexp.Regexp, policy PathPolicy, collector *grepCollector) {
	var cachedDisplay string
	forEachLineBytes(content, func(lineNum int, line []byte) bool {
		if collector.IsTruncated() {
			return false
		}
		if !compiled.Match(line) {
			return true
		}
		if cachedDisplay == "" {
			cachedDisplay = displayPath(policy.baseDir, targetPath)
		}
		return collector.Add(grepMatch{
			Path: cachedDisplay,
			Line: lineNum,
			Text: string(line),
		})
	})
}

// forEachLineBytes 按与 splitLines 完全一致的换行语义（CRLF / LF / CR）逐行遍历切片，不产生整文件拷贝。
func forEachLineBytes(data []byte, visit func(lineNum int, line []byte) bool) {
	if len(data) == 0 {
		return
	}
	lineNum := 0
	start := 0
	for start < len(data) {
		end := nextLineBreakIndex(data, start)
		lineNum++
		if end < 0 {
			visit(lineNum, data[start:])
			return
		}
		if !visit(lineNum, data[start:end]) {
			return
		}
		if data[end] == '\r' && end+1 < len(data) && data[end+1] == '\n' {
			start = end + 2
		} else {
			start = end + 1
		}
	}
}

func nextLineBreakIndex(data []byte, start int) int {
	slice := data[start:]
	lf := bytes.IndexByte(slice, '\n')
	crSearch := slice
	if lf >= 0 {
		crSearch = slice[:lf]
	}
	if cr := bytes.IndexByte(crSearch, '\r'); cr >= 0 {
		return start + cr
	}
	if lf >= 0 {
		return start + lf
	}
	return -1
}
