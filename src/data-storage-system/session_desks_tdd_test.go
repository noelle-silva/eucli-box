package datastorage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"eucli-box/pkg/types"
)

// TestSessionDesksDefaultInitialization 验证全新数据目录初始化后默认含 1 张「默认桌面」。
func TestSessionDesksDefaultInitialization(t *testing.T) {
	system := newTestSystem(t)

	loaded, err := system.LoadSessionDesks(context.Background())
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	if len(loaded.Desks) != 1 {
		t.Fatalf("default desks count = %d, want 1 (%#v)", len(loaded.Desks), loaded)
	}
	first := loaded.Desks[0]
	if first.ID != types.DefaultSessionDeskID || first.Name != types.DefaultSessionDeskName {
		t.Fatalf("default desk = %#v", first)
	}
	if first.Items == nil || len(first.Items) != 0 {
		t.Fatalf("default desk items = %#v, want empty non-nil slice", first.Items)
	}
	if first.CreatedAt <= 0 || first.UpdatedAt <= 0 {
		t.Fatalf("default desk timestamps invalid: %#v", first)
	}
}

// TestSessionDesksMultiDeskRoundTrip 验证多张桌面的顺序、色标、会话与分组完整落盘回读。
func TestSessionDesksMultiDeskRoundTrip(t *testing.T) {
	system := newTestSystem(t)
	sharedRef := types.SessionDeskChatRef{TargetKind: "role", TargetID: "developer", ChatID: "session-shared", AddedAt: 10}
	desks := types.SessionDesks{
		Desks: []types.SessionDesk{
			{
				ID:    "desk-default",
				Name:  "默认桌面",
				Color: "hsl(210, 58%, 58%)",
				Items: []types.SessionDeskItem{
					{Type: types.SessionDeskItemChat, Chat: &sharedRef},
					{Type: types.SessionDeskItemGroup, Group: &types.SessionDeskGroup{
						ID:        "deskg-1",
						Name:      "进行中",
						Color:     "hsl(120, 58%, 58%)",
						Collapsed: true,
						Chats: []types.SessionDeskChatRef{
							{TargetKind: "workspace", TargetID: "ws-1", RoleID: "role-1", ChatID: "session-ws", AddedAt: 12},
						},
						CreatedAt: 10,
						UpdatedAt: 11,
					}},
				},
				CreatedAt: 1,
				UpdatedAt: 2,
			},
			{
				ID:    "desk-research",
				Name:  "调研空间",
				Color: "#2563eb",
				Items: []types.SessionDeskItem{
					// 跨桌面共存：同一会话可以同时出现在不同桌面。
					{Type: types.SessionDeskItemChat, Chat: &sharedRef},
				},
				CreatedAt: 3,
				UpdatedAt: 4,
			},
		},
	}

	saved, err := system.SaveSessionDesks(context.Background(), desks)
	if err != nil {
		t.Fatalf("SaveSessionDesks() error = %v", err)
	}
	assertFile(t, filepath.Join(system.paths.root, "sessions", "desks.json"))
	if len(saved.Desks) != 2 || saved.Desks[0].ID != "desk-default" || saved.Desks[1].ID != "desk-research" {
		t.Fatalf("saved desks order = %#v", saved.Desks)
	}
	if saved.Desks[1].Color != "#2563eb" || len(saved.Desks[1].Items) != 1 || saved.Desks[1].Items[0].Chat.ChatID != "session-shared" {
		t.Fatalf("second desk = %#v", saved.Desks[1])
	}

	loaded, err := system.LoadSessionDesks(context.Background())
	if err != nil {
		t.Fatalf("LoadSessionDesks() error = %v", err)
	}
	if len(loaded.Desks) != 2 {
		t.Fatalf("loaded desks count = %d, want 2", len(loaded.Desks))
	}
	if loaded.Desks[0].Items[1].Group == nil || loaded.Desks[0].Items[1].Group.Chats[0].RoleID != "role-1" {
		t.Fatalf("loaded first desk group = %#v", loaded.Desks[0])
	}
	if loaded.Desks[1].Items[0].Chat == nil || loaded.Desks[1].Items[0].Chat.ChatID != "session-shared" {
		t.Fatalf("loaded second desk shared chat = %#v", loaded.Desks[1])
	}
}

// TestSessionDesksValidationGuards 验证多桌面全部快速失败护栏。
func TestSessionDesksValidationGuards(t *testing.T) {
	system := newTestSystem(t)
	ctx := context.Background()
	ref := types.SessionDeskChatRef{TargetKind: "role", TargetID: "developer", ChatID: "session-1", AddedAt: 2}

	cases := []struct {
		name  string
		desks types.SessionDesks
	}{
		{
			name:  "empty desks rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{}},
		},
		{
			name: "duplicate desk id rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: "桌面 A", Items: []types.SessionDeskItem{}, CreatedAt: 1, UpdatedAt: 1},
				{ID: "desk-1", Name: "桌面 B", Items: []types.SessionDeskItem{}, CreatedAt: 2, UpdatedAt: 2},
			}},
		},
		{
			name: "blank desk name rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: "   ", Items: []types.SessionDeskItem{}, CreatedAt: 1, UpdatedAt: 1},
			}},
		},
		{
			name: "desk name with slash rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: "工作/日常", Items: []types.SessionDeskItem{}, CreatedAt: 1, UpdatedAt: 1},
			}},
		},
		{
			name: "desk name too long rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: strings.Repeat("桌", 61), Items: []types.SessionDeskItem{}, CreatedAt: 1, UpdatedAt: 1},
			}},
		},
		{
			name: "invalid desk color rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: "桌面", Color: "url(javascript:alert(1))", Items: []types.SessionDeskItem{}, CreatedAt: 1, UpdatedAt: 1},
			}},
		},
		{
			name: "missing desk timestamps rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{ID: "desk-1", Name: "桌面", Items: []types.SessionDeskItem{}, CreatedAt: 0, UpdatedAt: 1},
			}},
		},
		{
			name: "duplicate chat inside same desk rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{
					ID:   "desk-1",
					Name: "桌面",
					Items: []types.SessionDeskItem{
						{Type: types.SessionDeskItemChat, Chat: &ref},
						{Type: types.SessionDeskItemGroup, Group: &types.SessionDeskGroup{
							ID: "deskg-1", Name: "分组", Chats: []types.SessionDeskChatRef{ref}, CreatedAt: 1, UpdatedAt: 1,
						}},
					},
					CreatedAt: 1,
					UpdatedAt: 1,
				},
			}},
		},
		{
			name: "duplicate group id across desks rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{
					ID:   "desk-1",
					Name: "桌面 A",
					Items: []types.SessionDeskItem{
						{Type: types.SessionDeskItemGroup, Group: &types.SessionDeskGroup{
							ID: "deskg-dup", Name: "分组 A", Chats: []types.SessionDeskChatRef{}, CreatedAt: 1, UpdatedAt: 1,
						}},
					},
					CreatedAt: 1,
					UpdatedAt: 1,
				},
				{
					ID:   "desk-2",
					Name: "桌面 B",
					Items: []types.SessionDeskItem{
						{Type: types.SessionDeskItemGroup, Group: &types.SessionDeskGroup{
							ID: "deskg-dup", Name: "分组 B", Chats: []types.SessionDeskChatRef{}, CreatedAt: 2, UpdatedAt: 2,
						}},
					},
					CreatedAt: 2,
					UpdatedAt: 2,
				},
			}},
		},
		{
			name: "workspace chat without roleId rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{
					ID:   "desk-1",
					Name: "桌面",
					Items: []types.SessionDeskItem{
						{Type: types.SessionDeskItemChat, Chat: &types.SessionDeskChatRef{
							TargetKind: "workspace", TargetID: "ws-1", ChatID: "session-1", AddedAt: 2,
						}},
					},
					CreatedAt: 1,
					UpdatedAt: 1,
				},
			}},
		},
		{
			name: "invalid group color rejected",
			desks: types.SessionDesks{Desks: []types.SessionDesk{
				{
					ID:   "desk-1",
					Name: "桌面",
					Items: []types.SessionDeskItem{
						{Type: types.SessionDeskItemGroup, Group: &types.SessionDeskGroup{
							ID: "deskg-1", Name: "分组", Color: "expression(1)", Chats: []types.SessionDeskChatRef{}, CreatedAt: 1, UpdatedAt: 1,
						}},
					},
					CreatedAt: 1,
					UpdatedAt: 1,
				},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := system.SaveSessionDesks(ctx, tc.desks); err == nil {
				t.Fatalf("SaveSessionDesks(%s) succeeded, want validation error", tc.name)
			}
		})
	}
}
