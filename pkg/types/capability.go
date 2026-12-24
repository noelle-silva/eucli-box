package types

import (
	"fmt"
	"sort"
	"strings"
)

// 标准能力标识：宿主与工具共同认知的唯一集合。
// 工具只能在清单中声明这些标准能力，宿主只承认声明过的能力。
const (
	ToolCapabilityWorkspace          = "workspace"
	ToolCapabilityWorkspaceIdentity  = "workspace-identity"
	ToolCapabilityWorkspaceDirectory = "workspace-directory"
	ToolCapabilitySessionAttachments = "session-attachments"
	ToolCapabilitySessionState       = "session-state"
	ToolCapabilitySessionDirectory   = "session-directory"
	ToolCapabilitySessionMessages    = "session-messages"
	// ToolCapabilitySessionMessage 是发送会话消息能力：工具请宿主把一个角色
	// 当成真实会话消息发送，并把角色停下后的最新一条消息交给工具。
	ToolCapabilitySessionMessage = "session-message"
	// ToolCapabilityRoleDirectory 是角色名册读取能力：工具按工作区限定向宿主
	// 索取角色名、角色标识与角色描述。
	ToolCapabilityRoleDirectory = "role-directory"
	// ToolCapabilityRoleProfile 是角色详情读取能力：工具读取单个角色的完整概况。
	ToolCapabilityRoleProfile = "role-profile"
	// ToolCapabilityToolConfirmation 是外部确认转呈能力：工具把「别处有件事要人点头」
	// 交给宿主摆到台面上，并等用户裁决后拿回结果。
	ToolCapabilityToolConfirmation = "tool-confirmation"
)

// 能力访问方式：声明与授权都以读、写、引用显式分离。
// 引用表示把会话中已有的附件挂入本次工具结果（不落盘、ID 不变），
// 与写入（产生一份新附件）是两种不同的动作。
const (
	ToolCapabilityAccessRead      = "read"
	ToolCapabilityAccessWrite     = "write"
	ToolCapabilityAccessReference = "reference"
)

// 能力所属的宿主资源域：用于能力全景组织与协议消费方分组展示。
const (
	ToolCapabilityDomainWorkspace          = "workspace"
	ToolCapabilityDomainSession            = "session"
	ToolCapabilityDomainSessionAttachments = "session-attachments"
	ToolCapabilityDomainRole               = "role"
	ToolCapabilityDomainInteraction        = "interaction"
)

// 能力交付方式：只描述宿主与工具之间的数据传递时机（启动注入、运行请求或两者皆有），
// 不代表本质区别，所有能力均统一受同一权限中间层裁决。
const (
	ToolCapabilityDeliveryInject  = "inject"
	ToolCapabilityDeliveryRequest = "request"
	ToolCapabilityDeliveryBoth    = "both"
)

// ToolCapabilitySpec 是宿主标准能力目录里的一条规格定义（唯一事实源）。
type ToolCapabilitySpec struct {
	ID       string
	Access   string
	Domain   string
	Delivery string
}

var standardToolCapabilitySpecs = []ToolCapabilitySpec{
	// 工作区域（workspace）
	{ID: ToolCapabilityWorkspace, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainWorkspace, Delivery: ToolCapabilityDeliveryBoth},
	{ID: ToolCapabilityWorkspaceIdentity, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainWorkspace, Delivery: ToolCapabilityDeliveryInject},
	{ID: ToolCapabilityWorkspaceDirectory, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainWorkspace, Delivery: ToolCapabilityDeliveryRequest},
	// 会话域（session）
	{ID: ToolCapabilitySessionState, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainSession, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilitySessionDirectory, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainSession, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilitySessionMessages, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainSession, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilitySessionMessage, Access: ToolCapabilityAccessWrite, Domain: ToolCapabilityDomainSession, Delivery: ToolCapabilityDeliveryRequest},
	// 会话附件域（session-attachments）
	{ID: ToolCapabilitySessionAttachments, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainSessionAttachments, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilitySessionAttachments, Access: ToolCapabilityAccessWrite, Domain: ToolCapabilityDomainSessionAttachments, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilitySessionAttachments, Access: ToolCapabilityAccessReference, Domain: ToolCapabilityDomainSessionAttachments, Delivery: ToolCapabilityDeliveryRequest},
	// 角色域（role）
	{ID: ToolCapabilityRoleDirectory, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainRole, Delivery: ToolCapabilityDeliveryRequest},
	{ID: ToolCapabilityRoleProfile, Access: ToolCapabilityAccessRead, Domain: ToolCapabilityDomainRole, Delivery: ToolCapabilityDeliveryRequest},
	// 宿主交互域（interaction）
	{ID: ToolCapabilityToolConfirmation, Access: ToolCapabilityAccessWrite, Domain: ToolCapabilityDomainInteraction, Delivery: ToolCapabilityDeliveryRequest},
}

// StandardToolCapabilities 返回宿主支持的全部标准能力规格副本。
func StandardToolCapabilities() []ToolCapabilitySpec {
	out := make([]ToolCapabilitySpec, len(standardToolCapabilitySpecs))
	copy(out, standardToolCapabilitySpecs)
	return out
}

// LookupToolCapabilitySpec 按 id+access 查找标准能力规格。
func LookupToolCapabilitySpec(id string, access string) (ToolCapabilitySpec, bool) {
	id = strings.TrimSpace(id)
	access = strings.TrimSpace(access)
	for _, spec := range standardToolCapabilitySpecs {
		if spec.ID == id && spec.Access == access {
			return spec, true
		}
	}
	return ToolCapabilitySpec{}, false
}

// ToolCapability 是工具在清单中声明的单项能力。
type ToolCapability struct {
	ID          string `json:"id"`
	Access      string `json:"access"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// 以下字段由宿主按标准能力规格派生，仅供协议消费方渲染；
	// 工具清单与远端索引不得自行声明（校验阶段一律拒绝），也不随工具定义落盘。
	GrantRequired bool   `json:"grantRequired,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Delivery      string `json:"delivery,omitempty"`
}

// ToolCapabilityGrantRequired 判定一项标准能力是否纳入统一权限层开关控制。
// 注入型与索取型能力彻底同构，所有标准能力一视同仁均受权限层把关。
func ToolCapabilityGrantRequired(id string, access string) bool {
	_, ok := LookupToolCapabilitySpec(id, access)
	return ok
}

// DecorateToolCapabilities 生成带宿主派生视图字段的能力列表（授权要求、资源域、交付方式），
// 供设置界面与协议消费方渲染；原切片不被修改。
func DecorateToolCapabilities(capabilities []ToolCapability) []ToolCapability {
	if len(capabilities) == 0 {
		return nil
	}
	out := make([]ToolCapability, len(capabilities))
	copy(out, capabilities)
	for index := range out {
		spec, ok := LookupToolCapabilitySpec(out[index].ID, out[index].Access)
		out[index].GrantRequired = ok
		if ok {
			out[index].Domain = spec.Domain
			out[index].Delivery = spec.Delivery
		}
	}
	return out
}

// StripToolCapabilityViewFields 清除宿主派生的视图字段，用于落盘工具定义。
func StripToolCapabilityViewFields(capabilities []ToolCapability) []ToolCapability {
	if len(capabilities) == 0 {
		return nil
	}
	out := make([]ToolCapability, len(capabilities))
	copy(out, capabilities)
	for index := range out {
		out[index].GrantRequired = false
		out[index].Domain = ""
		out[index].Delivery = ""
	}
	return out
}

// HasDeclaredCapabilityGrantFlags 报告清单或索引中是否出现越权声明的宿主派生字段。
func HasDeclaredCapabilityGrantFlags(capabilities []ToolCapability) bool {
	for _, capability := range capabilities {
		if capability.GrantRequired || strings.TrimSpace(capability.Domain) != "" || strings.TrimSpace(capability.Delivery) != "" {
			return true
		}
	}
	return false
}

// ToolCapabilityGrantKey 是能力项在工具授权设置中的稳定键。
func ToolCapabilityGrantKey(id string, access string) string {
	return strings.TrimSpace(id) + ":" + strings.TrimSpace(access)
}

// IsStandardToolCapability 判定 id+access 是否为宿主支持的标准能力组合。
func IsStandardToolCapability(id string, access string) bool {
	_, ok := LookupToolCapabilitySpec(id, access)
	return ok
}

// ValidateToolCapabilities 校验能力声明集合：只能是标准组合，每项必须有
// 展示名，同一组合不得重复声明。宿主、索引解析与打包核验共用同一判定。
func ValidateToolCapabilities(capabilities []ToolCapability) error {
	seen := map[string]struct{}{}
	for _, capability := range capabilities {
		id := strings.TrimSpace(capability.ID)
		access := strings.TrimSpace(capability.Access)
		if !IsStandardToolCapability(id, access) {
			return fmt.Errorf("tool capability is not a supported standard capability: %s:%s", id, access)
		}
		if strings.TrimSpace(capability.Name) == "" {
			return fmt.Errorf("tool capability name is required: %s:%s", id, access)
		}
		key := ToolCapabilityGrantKey(id, access)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("tool capability is declared more than once: %s", key)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// ToolCapabilitiesMatchSet 判定两组能力声明是否表达完全相同的标准能力集合（忽略顺序与展示文案）。
func ToolCapabilitiesMatchSet(left []ToolCapability, right []ToolCapability) bool {
	leftKeys := capabilityKeySet(left)
	rightKeys := capabilityKeySet(right)
	if len(leftKeys) != len(rightKeys) {
		return false
	}
	for key := range leftKeys {
		if _, ok := rightKeys[key]; !ok {
			return false
		}
	}
	return true
}

func capabilityKeySet(capabilities []ToolCapability) map[string]struct{} {
	keys := make(map[string]struct{}, len(capabilities))
	for _, capability := range capabilities {
		key := ToolCapabilityGrantKey(capability.ID, capability.Access)
		if key != ":" {
			keys[key] = struct{}{}
		}
	}
	return keys
}

// ToolDeclaresCapability 判定工具定义是否声明了指定能力。
func ToolDeclaresCapability(tool ToolDefinition, id string, access string) bool {
	target := ToolCapabilityGrantKey(id, access)
	for _, capability := range tool.Capabilities {
		if ToolCapabilityGrantKey(capability.ID, capability.Access) == target {
			return true
		}
	}
	return false
}

// ToolCapabilityGranted 判定工具定义上该项能力当前是否被允许：
// 未声明一律拒绝；已声明则默认开启，除非在 CapabilityGrants 中被显式置为 false。
func ToolCapabilityGranted(tool ToolDefinition, id string, access string) bool {
	if !ToolDeclaresCapability(tool, id, access) {
		return false
	}
	key := ToolCapabilityGrantKey(id, access)
	if tool.CapabilityGrants == nil {
		return true
	}
	granted, exists := tool.CapabilityGrants[key]
	if !exists {
		return true
	}
	return granted
}

// ResolveToolCapabilityGrants 为工具声明的每一项能力生成完整的显式开关表（默认 true，显式禁用为 false）。
func ResolveToolCapabilityGrants(capabilities []ToolCapability, overrides map[string]bool) map[string]bool {
	if len(capabilities) == 0 {
		return nil
	}
	out := make(map[string]bool, len(capabilities))
	for _, capability := range capabilities {
		key := ToolCapabilityGrantKey(capability.ID, capability.Access)
		if key == ":" {
			continue
		}
		if overrides != nil {
			if granted, exists := overrides[key]; exists {
				out[key] = granted
				continue
			}
		}
		out[key] = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ExtractDisabledToolCapabilities 从开关表中提取所有显式关闭的能力键（排序去重）；
// 无关闭项时返回 nil。用于 v1.1.0 持久化层落盘。
func ExtractDisabledToolCapabilities(grants map[string]bool) []string {
	if len(grants) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for key, granted := range grants {
		key = strings.TrimSpace(key)
		if key == "" || granted {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// ToolCapabilityGrantsFromDisabled 把持久化层保存的禁用清单还原为覆盖开关表（禁用键 -> false）。
func ToolCapabilityGrantsFromDisabled(disabled []string) map[string]bool {
	if len(disabled) == 0 {
		return nil
	}
	out := make(map[string]bool, len(disabled))
	for _, key := range disabled {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		out[key] = false
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ToolWorkspaceContext 是注入给工具的工作区路径值：注册目录表与身份。
type ToolWorkspaceContext struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Directories []WorkspaceDirectory `json:"directories,omitempty"`
}

// ToolWorkspaceInfo 是工作区名册里的一项摘要。
type ToolWorkspaceInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	DirectoryCount int    `json:"directoryCount"`
}

// ToolWorkspaceDirectoryResult 是工作区名册读取响应。
type ToolWorkspaceDirectoryResult struct {
	Workspaces []ToolWorkspaceInfo `json:"workspaces"`
}

// ToolPathBaseDirectory 是工具解析相对路径（含命令行工作目录）的基准：
// 工作区上下文存在且注册了目录时，以首个目录为基准；否则退回宿主工作目录。
// 宿主围栏以同一基准判断路径是否出圈，两端尺子保持一致。
func ToolPathBaseDirectory(input ToolExecutionInput) string {
	if input.Workspace != nil {
		for _, directory := range input.Workspace.Directories {
			if base := strings.TrimSpace(directory.Path); base != "" {
				return base
			}
		}
	}
	return strings.TrimSpace(input.HostWorkingDirectory)
}

// 会话动态状态（活值）的标准键；含义由宿主声明。
const (
	SessionStateKeyCurrentTime          = "current-time"
	SessionStateKeySessionTitle         = "session-title"
	SessionStateKeySessionMessageCount  = "session-message-count"
	SessionStateKeySessionTokenEstimate = "session-token-estimate"
	SessionStateKeyRoleName             = "role-name"
	SessionStateKeyWorkspaceName        = "workspace-name"
)

// SessionStateValue 是宿主声明的一项活值：键、含义与当前快照。
type SessionStateValue struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Value       any    `json:"value,omitempty"`
}

// SessionStateRequest 是活值读取请求；键留空表示读取宿主声明的全部活值。
type SessionStateRequest struct {
	Key string `json:"key,omitempty"`
}

// SessionStateResult 是活值读取响应。
type SessionStateResult struct {
	Values []SessionStateValue `json:"values"`
}

// ToolSessionDirectoryRequest 是会话列表读取请求：角色与工作区标识留空时默认取当前执行作用域。
type ToolSessionDirectoryRequest struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	RoleID      string `json:"roleId,omitempty"`
}

// ToolSessionSummaryInfo 是会话列表里的一项只读摘要。
type ToolSessionSummaryInfo struct {
	ID           string `json:"id"`
	RoleID       string `json:"roleId"`
	WorkspaceID  string `json:"workspaceId,omitempty"`
	Title        string `json:"title"`
	MessageCount int    `json:"messageCount"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

// ToolSessionDirectoryResult 是会话列表读取响应。
type ToolSessionDirectoryResult struct {
	WorkspaceID string                   `json:"workspaceId,omitempty"`
	RoleID      string                   `json:"roleId"`
	Sessions    []ToolSessionSummaryInfo `json:"sessions"`
}

// ToolSessionMessagesRequest 是会话历史消息读取请求：作用域留空默认取当前会话；支持 offset/limit 分页。
type ToolSessionMessagesRequest struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	RoleID      string `json:"roleId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	Offset      int    `json:"offset,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// ToolSessionMessageItem 是会话历史消息的只读投影（不含物理附件路径）。
type ToolSessionMessageItem struct {
	ID              string `json:"id"`
	Type            string `json:"type"`
	Content         string `json:"content"`
	AttachmentCount int    `json:"attachmentCount,omitempty"`
	CreatedAt       string `json:"createdAt,omitempty"`
}

// ToolSessionMessagesResult 是会话历史消息读取响应。
type ToolSessionMessagesResult struct {
	WorkspaceID string                   `json:"workspaceId,omitempty"`
	RoleID      string                   `json:"roleId"`
	SessionID   string                   `json:"sessionId"`
	Title       string                   `json:"title,omitempty"`
	Total       int                      `json:"total"`
	Offset      int                      `json:"offset"`
	HasMore     bool                     `json:"hasMore"`
	Messages    []ToolSessionMessageItem `json:"messages"`
}

// SessionAttachmentsReadRequest 是会话附件读取请求：列出清单或读取单张图片。
const (
	SessionAttachmentOperationList = "list"
	SessionAttachmentOperationRead = "read"
)

type SessionAttachmentsReadRequest struct {
	Operation    string `json:"operation"`
	AttachmentID string `json:"attachmentId,omitempty"`
}

// SessionAttachmentInfo 是会话附件的逻辑标识信息，不含任何物理路径。
type SessionAttachmentInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime,omitempty"`
}

// SessionAttachmentsListResult 是会话图片附件清单响应。
type SessionAttachmentsListResult struct {
	Attachments []SessionAttachmentInfo `json:"attachments"`
}

// SessionAttachmentData 是单张会话图片附件的数据响应。
type SessionAttachmentData struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Mime    string `json:"mime,omitempty"`
	DataURL string `json:"dataUrl"`
}

// SessionAttachmentWriteRequest 是会话附件写入的标准操作意图：
// 工具只提交图片数据与名称，落盘与挂载全部由宿主代写。
type SessionAttachmentWriteRequest struct {
	Name    string `json:"name"`
	DataURL string `json:"dataUrl"`
}

// SessionAttachmentReferenceRequest 是会话附件引用的标准操作意图：
// 工具只提交既有附件的逻辑标识，宿主把该附件挂入本次工具结果——
// 不落盘、ID 不变、路径不变，只让它在本次回复处再出现一次。
type SessionAttachmentReferenceRequest struct {
	AttachmentID string `json:"attachmentId"`
}

// ToolMessageRequest 是发送会话消息的意图：工作区标识与会话标识都可留空，
// 会话标识留空即“新建会话”，因此新建与指定会话共用同一份结构。
type ToolMessageRequest struct {
	RoleID      string `json:"roleId"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	Message     string `json:"message,omitempty"`
	// ResumeRunID 非空表示「不再发新消息，只接着等这条运行」：
	// 转呈确认之后用它续等，避免重复发消息。
	ResumeRunID string `json:"resumeRunId,omitempty"`
}

// ToolMessageStatus 是发送会话消息的结果状态，按时间顺序分两种时相：
//   - 受理时相：accepted 表示消息已经落进目标会话并起跑，会话身份此刻就已确定，
//     工具据此立刻拿到会话标识，不必等角色把话说完；
//   - 落定时相：replied 表示角色已经停下并给出答复，failed 表示这次运行没能跑完，
//     confirmation_required 表示角色卡在一件需要用户点头的事上。
//
// failed 与 confirmation_required 都属于「会话已经建立」，因此同样带着会话身份。
const (
	ToolMessageStatusAccepted             = "accepted"
	ToolMessageStatusReplied              = "replied"
	ToolMessageStatusFailed               = "failed"
	ToolMessageStatusConfirmationRequired = "confirmation_required"
)

// ToolConfirmationFact 是「角色那边正在等确认」这件事的完整事实：
// 哪个决策、哪个工具、被拦下的原因与入参，以及在哪个会话里等。
type ToolConfirmationFact struct {
	DecisionID string         `json:"decisionId"`
	ToolName   string         `json:"toolName"`
	Reason     string         `json:"reason,omitempty"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	SessionID  string         `json:"sessionId"`
	RoleID     string         `json:"roleId"`
}

// ToolMessageResult 是发送会话消息的响应：状态决定其余字段的含义。
//   - accepted：带回会话身份与运行标识，消息字段留空；
//   - replied：带回角色停下后最新的一条消息；
//   - failed：带回会话身份与运行标识，原因放在 Error；
//   - confirmation_required：带回待确认的决策事实，消息字段留空。
//
// 除「消息还没送进会话」这一种情况外，会话身份一律非空，
// 让调用方在任何结局下都能凭它回去料理这个会话。
type ToolMessageResult struct {
	Status       string                `json:"status"`
	RunID        string                `json:"runId,omitempty"`
	SessionID    string                `json:"sessionId"`
	MessageID    string                `json:"messageId,omitempty"`
	RoleID       string                `json:"roleId"`
	Message      string                `json:"message,omitempty"`
	Error        string                `json:"error,omitempty"`
	Confirmation *ToolConfirmationFact `json:"confirmation,omitempty"`
}

// ToolConfirmationOutcome 是外部确认的落定结论：宿主把用户裁决原样交回工具。
const (
	ToolConfirmationStatusApproved = "approved"
	ToolConfirmationStatusRejected = "rejected"
	// ToolConfirmationStatusExpired 表示该决策在台面上已不存在（已失效或已收尾）。
	ToolConfirmationStatusExpired = "expired"
	// ToolConfirmationStatusFailed 表示裁决已被受理，但应用裁决这一步出错：
	// 原因如实带回，不与「失效」混为一谈。
	ToolConfirmationStatusFailed = "failed"
)

type ToolConfirmationOutcome struct {
	Status     string `json:"status"`
	DecisionID string `json:"decisionId"`
	Reason     string `json:"reason,omitempty"`
}

// ToolRoleInfo 是角色名册里的一项：名、标识与角色自己的描述。
type ToolRoleInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ToolRoleDirectoryRequest 是角色名册读取请求：工作区标识留空即索取全局名册，
// 带上则只索取注册在该工作区里的角色。
type ToolRoleDirectoryRequest struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
}

// ToolRoleDirectoryResult 是角色名册响应：带回本次索取的范围与角色清单。
type ToolRoleDirectoryResult struct {
	WorkspaceID string         `json:"workspaceId,omitempty"`
	Roles       []ToolRoleInfo `json:"roles"`
}

// ToolRoleProfileRequest 是角色详情读取请求；roleId 留空默认读取当前执行角色。
type ToolRoleProfileRequest struct {
	RoleID string `json:"roleId,omitempty"`
}

// ToolRoleProfileResult 是角色详情的只读投影（不含敏感配置或原始提示词正文）。
type ToolRoleProfileResult struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	PromptCount int      `json:"promptCount"`
}
