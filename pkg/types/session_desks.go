package types

// SessionDesks 是工作桌面的事实：一组有序桌面集合（至少保留 1 张桌面）。
//
// 每张桌面（SessionDesk）是一份彼此独立的有序条目清单（Items）：
//   - chat  一条会话引用，直接摆在该桌面上
//   - group 一个命名分组，名字、颜色、折叠与成员都由它自己持有
//
// 单张桌面内同一条会话只能出现一次；不同桌面彼此隔离，同一会话可在不同桌面共存。
// 历史单桌面结构在数据迁移 1.1.0 -> 1.2.0 中一次性升级，业务层只认当前结构。
type SessionDesks struct {
	Desks []SessionDesk `json:"desks"`
}

// SessionDesk 是一张独立的工作桌面。
type SessionDesk struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Color     string            `json:"color,omitempty"`
	Items     []SessionDeskItem `json:"items"`
	CreatedAt int64             `json:"createdAt"`
	UpdatedAt int64             `json:"updatedAt"`
}

// SessionDeskItem 是某张桌面顶层的一项：要么一条会话，要么一个分组。
type SessionDeskItem struct {
	Type  string              `json:"type"`
	Chat  *SessionDeskChatRef `json:"chat,omitempty"`
	Group *SessionDeskGroup   `json:"group,omitempty"`
}

const (
	SessionDeskItemChat  = "chat"
	SessionDeskItemGroup = "group"

	DefaultSessionDeskID   = "desk-default"
	DefaultSessionDeskName = "默认桌面"
)

// SessionDeskGroup 是桌面上一个命名分组。
// Chats 的顺序即组内顺序；Collapsed 是「这组现在收起来了」这一事实本身。
type SessionDeskGroup struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Color     string               `json:"color,omitempty"`
	Collapsed bool                 `json:"collapsed,omitempty"`
	Chats     []SessionDeskChatRef `json:"chats"`
	CreatedAt int64                `json:"createdAt"`
	UpdatedAt int64                `json:"updatedAt"`
}

// SessionDeskChatRef 指向某个目标下的某条会话。
// workspace 目标带 roleId（同一工作区里不同角色各有各的会话），其余目标不带。
type SessionDeskChatRef struct {
	TargetKind string `json:"targetKind"`
	TargetID   string `json:"targetId"`
	RoleID     string `json:"roleId,omitempty"`
	ChatID     string `json:"chatId"`
	AddedAt    int64  `json:"addedAt"`
}
