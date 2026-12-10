package fileeditor

import (
	"fmt"
	"os"
	"strings"

	"eucli-box/tools/file_editor/internal/types"
)

func runWrite(input types.ToolExecutionInput, config Config, policy PathPolicy) types.ToolExecutionOutput {
	pathArg, err := stringArgument(input, "path", true)
	if err != nil {
		return failure("parse write request", err, nil)
	}
	content, err := rawStringArgument(input, "content", true)
	if err != nil {
		return failure("parse write request", err, nil)
	}
	resolved, err := policy.Resolve(pathArg)
	if err != nil {
		return failure("resolve write path", err, nil)
	}
	if err := ensureParentCreatable(resolved.Absolute); err != nil {
		return failure("resolve write parent", err, baseMetadata("write", resolved))
	}
	metadata := baseMetadata("write", resolved)
	contentBytes := []byte(content)
	metadata["bytes"] = len(contentBytes)
	if err := validateWritableText(contentBytes, config.MaxFileBytes); err != nil {
		return failure("write file", err, metadata)
	}
	providedHash, err := expectedHashArgument(input)
	if err != nil {
		return failure("parse write request", err, metadata)
	}
	existed := false
	currentHash := ""
	info, statErr := os.Stat(resolved.Absolute)
	if statErr != nil {
		if !os.IsNotExist(statErr) {
			return failure("write file", statErr, metadata)
		}
	} else {
		if info.IsDir() {
			return failure("write file", fmt.Errorf("path is a directory"), metadata)
		}
		existed = true
		resolvedExisting, resolveErr := policy.ResolveExisting(pathArg)
		if resolveErr != nil {
			return failure("resolve write path", resolveErr, metadata)
		}
		resolved = resolvedExisting
		metadata = baseMetadata("write", resolved)
		metadata["bytes"] = len(contentBytes)
		hash, hashErr := currentContentHash(resolved.Absolute, providedHash, config.MaxFileBytes)
		if hashErr != nil {
			return failure("write file", hashErr, metadata)
		}
		currentHash = hash
	}
	if _, err := verifyExpectedHash(providedHash, existed, currentHash); err != nil {
		if currentHash != "" {
			metadata["currentHash"] = currentHash
		}
		return failure("write file", err, metadata)
	}
	if err := writeTextFile(resolved.Absolute, contentBytes); err != nil {
		return failure("write file", err, metadata)
	}
	newHash := hashBytes(contentBytes)
	metadata["created"] = !existed
	metadata["hash"] = newHash
	verb := "Updated"
	if !existed {
		verb = "Created"
	}
	facts := []resultFact{
		boolFact("created", !existed),
		intFact("bytes", len(contentBytes)),
		textFact("hash", newHash),
	}
	return success(appendEnvelope(fmt.Sprintf("%s %s (%d bytes).", verb, resolved.Display, len(contentBytes)), "write", facts), metadata)
}

// currentContentHash 读取目标文件当前内容哈希；未请求 expectedHash 时返回空串。
func currentContentHash(target string, providedHash string, maxFileBytes int64) (string, error) {
	if strings.TrimSpace(providedHash) == "" {
		return "", nil
	}
	_, hash, err := readTextFile(target, maxFileBytes)
	if err != nil {
		return "", err
	}
	return hash, nil
}

func expectedHashArgument(input types.ToolExecutionInput) (string, error) {
	value, ok := argumentValue(input, "expectedHash")
	if !ok {
		return "", nil
	}
	return stringValue(value, "expectedHash")
}
