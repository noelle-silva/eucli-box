package toolcalling

import (
	"context"

	"eucli-box/pkg/toolcontrol"
	"eucli-box/pkg/types"
)

// readWorkspaceDirectory 返回宿主已注册的全部工作区只读摘要。
func (c *capabilitySession) readWorkspaceDirectory(ctx context.Context) toolcontrol.CapabilityResult {
	summaries, err := c.storage.ListWorkspaces(ctx)
	if err != nil {
		return capabilityFailed("读取工作区名册失败：" + err.Error())
	}
	workspaces := make([]types.ToolWorkspaceInfo, 0, len(summaries))
	for _, summary := range summaries {
		info := types.ToolWorkspaceInfo{
			ID:   summary.ID,
			Name: summary.Name,
		}
		if detail, loadErr := c.storage.LoadWorkspace(ctx, summary.ID); loadErr == nil {
			info.Description = detail.Description
			info.DirectoryCount = len(detail.Directories)
		}
		workspaces = append(workspaces, info)
	}
	return capabilitySuccess(types.ToolWorkspaceDirectoryResult{Workspaces: workspaces})
}
