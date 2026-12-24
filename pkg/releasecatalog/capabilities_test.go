package releasecatalog

import (
	"testing"

	"eucli-box/pkg/types"
)

func TestDecodeIndexSupportsToolCapabilitiesAndLegacyOmission(t *testing.T) {
	payload := []byte(`{
		"schemaVersion": 2,
		"updatedAt": "2026-12-24T08:00:00Z",
		"artifacts": [
			{
				"kind": "tool",
				"id": "ai-image",
				"versions": [{
					"version": "0.2.0",
					"publishedAt": "2026-12-24T08:00:00Z",
					"sourceRevision": "0123456789abcdef0123456789abcdef01234567",
					"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
					"capabilities": [
						{"id": "session-attachments", "access": "read", "name": "读取会话图片", "description": "读取参考图"},
						{"id": "session-attachments", "access": "write", "name": "写入会话图片", "description": "写入生成图"}
					],
					"packages": [{
						"platform": "windows-x64",
						"fileName": "tool-ai-image_0.2.0_windows-x64.zip",
						"sizeBytes": 1024,
						"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"url": "https://github.com/eucli-projects/eucli-box-ai-tools/releases/download/ai-image/v0.2.0/tool-ai-image_0.2.0_windows-x64.zip"
					}]
				}]
			},
			{
				"kind": "tool",
				"id": "context7",
				"versions": [{
					"version": "0.2.0",
					"publishedAt": "2026-12-24T08:00:00Z",
					"sourceRevision": "0123456789abcdef0123456789abcdef01234567",
					"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
					"capabilities": [],
					"packages": [{
						"platform": "windows-x64",
						"fileName": "tool-context7_0.2.0_windows-x64.zip",
						"sizeBytes": 1024,
						"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"url": "https://github.com/eucli-projects/eucli-box-ai-tools/releases/download/context7/v0.2.0/tool-context7_0.2.0_windows-x64.zip"
					}]
				}]
			},
			{
				"kind": "tool",
				"id": "legacy-tool",
				"versions": [{
					"version": "0.1.0",
					"publishedAt": "2026-12-24T08:00:00Z",
					"sourceRevision": "0123456789abcdef0123456789abcdef01234567",
					"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
					"packages": [{
						"platform": "windows-x64",
						"fileName": "tool-legacy-tool_0.1.0_windows-x64.zip",
						"sizeBytes": 1024,
						"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
						"url": "https://github.com/eucli-projects/eucli-box-ai-tools/releases/download/legacy-tool/v0.1.0/tool-legacy-tool_0.1.0_windows-x64.zip"
					}]
				}]
			}
		]
	}`)

	index, err := DecodeIndex(payload)
	if err != nil {
		t.Fatalf("DecodeIndex() error = %v", err)
	}

	aiImage, ok := index.LatestVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "ai-image"})
	if !ok || aiImage.Capabilities == nil || len(*aiImage.Capabilities) != 2 {
		t.Fatalf("ai-image capabilities = %#v", aiImage.Capabilities)
	}

	ctx7, ok := index.LatestVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "context7"})
	if !ok || ctx7.Capabilities == nil || len(*ctx7.Capabilities) != 0 {
		t.Fatalf("context7 must explicitly declare empty capabilities slice, got %#v", ctx7.Capabilities)
	}

	legacy, ok := index.LatestVersion(types.ReleaseArtifactIdentity{Kind: types.ReleaseArtifactKindTool, ID: "legacy-tool"})
	if !ok || legacy.Capabilities != nil {
		t.Fatalf("legacy tool without capabilities field must decode as nil, got %#v", legacy.Capabilities)
	}
}

func TestDecodeIndexRejectsInvalidOrNonToolCapabilities(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{
			name: "non-standard capability",
			payload: `{
				"schemaVersion": 2,
				"updatedAt": "2026-12-24T08:00:00Z",
				"artifacts": [{
					"kind": "tool",
					"id": "demo",
					"versions": [{
						"version": "0.1.0",
						"publishedAt": "2026-12-24T08:00:00Z",
						"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
						"capabilities": [{"id": "root-shell", "access": "write", "name": "越权"}],
						"packages": [{
							"platform": "windows-x64",
							"fileName": "tool-demo_0.1.0_windows-x64.zip",
							"sizeBytes": 1024,
							"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
							"url": "https://example.com/tool-demo_0.1.0_windows-x64.zip"
						}]
					}]
				}]
			}`,
		},
		{
			name: "forged grantRequired flag",
			payload: `{
				"schemaVersion": 2,
				"updatedAt": "2026-12-24T08:00:00Z",
				"artifacts": [{
					"kind": "tool",
					"id": "demo",
					"versions": [{
						"version": "0.1.0",
						"publishedAt": "2026-12-24T08:00:00Z",
						"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
						"capabilities": [{"id": "workspace", "access": "read", "name": "工作区", "grantRequired": true}],
						"packages": [{
							"platform": "windows-x64",
							"fileName": "tool-demo_0.1.0_windows-x64.zip",
							"sizeBytes": 1024,
							"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
							"url": "https://example.com/tool-demo_0.1.0_windows-x64.zip"
						}]
					}]
				}]
			}`,
		},
		{
			name: "plugin must not declare tool capabilities",
			payload: `{
				"schemaVersion": 2,
				"updatedAt": "2026-12-24T08:00:00Z",
				"artifacts": [{
					"kind": "plugin",
					"id": "time-plugin",
					"versions": [{
						"version": "0.1.0",
						"publishedAt": "2026-12-24T08:00:00Z",
						"compatibility": {"minimumVersion": "0.1.0", "maximumVersionExclusive": "0.2.0"},
						"capabilities": [{"id": "workspace", "access": "read", "name": "工作区"}],
						"packages": [{
							"platform": "windows-x64",
							"fileName": "plugin-time-plugin_0.1.0_windows-x64.zip",
							"sizeBytes": 1024,
							"sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
							"url": "https://example.com/plugin-time-plugin_0.1.0_windows-x64.zip"
						}]
					}]
				}]
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeIndex([]byte(tc.payload)); err == nil {
				t.Fatalf("DecodeIndex() expected error for %s", tc.name)
			}
		})
	}
}
