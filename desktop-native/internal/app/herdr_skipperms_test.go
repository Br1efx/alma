package app

import (
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestHerdrApplySkipPermsDefaultToolMode(t *testing.T) {
	defer herdr.SetSkipPermissions(false)

	cases := []struct {
		name      string
		tree      map[string]any
		wantMode  string
		wantCodex []string
		wantAgy   []string
	}{
		{
			name:      "empty",
			tree:      map[string]any{},
			wantMode:  herdr.PermissionModeAsk,
			wantCodex: nil,
			wantAgy:   nil,
		},
		{
			name:      "defaultToolMode bypass",
			tree:      map[string]any{"security": map[string]any{"defaultToolMode": "bypass"}},
			wantMode:  herdr.PermissionModeBypass,
			wantCodex: []string{"--dangerously-bypass-approvals-and-sandbox"},
			wantAgy:   []string{"--dangerously-skip-permissions"},
		},
		{
			name:      "defaultToolMode ask",
			tree:      map[string]any{"security": map[string]any{"defaultToolMode": "ask"}},
			wantMode:  herdr.PermissionModeAsk,
			wantCodex: nil,
			wantAgy:   nil,
		},
		{
			name:      "defaultToolMode auto",
			tree:      map[string]any{"security": map[string]any{"defaultToolMode": "auto"}},
			wantMode:  herdr.PermissionModeAsk,
			wantCodex: nil,
			wantAgy:   nil,
		},
		{
			name:      "legacy autoApproveToolRequests",
			tree:      map[string]any{"security": map[string]any{"autoApproveToolRequests": true}},
			wantMode:  herdr.PermissionModeBypass,
			wantCodex: []string{"--dangerously-bypass-approvals-and-sandbox"},
			wantAgy:   []string{"--dangerously-skip-permissions"},
		},
		{
			name: "explicit herdrSkipPermissions true overrides ask",
			tree: map[string]any{
				"general":  map[string]any{"herdrSkipPermissions": true},
				"security": map[string]any{"defaultToolMode": "ask"},
			},
			wantMode:  herdr.PermissionModeBypass,
			wantCodex: []string{"--dangerously-bypass-approvals-and-sandbox"},
			wantAgy:   []string{"--dangerously-skip-permissions"},
		},
		{
			name: "explicit herdrSkipPermissions false overrides bypass",
			tree: map[string]any{
				"general":  map[string]any{"herdrSkipPermissions": false},
				"security": map[string]any{"defaultToolMode": "bypass"},
			},
			wantMode:  herdr.PermissionModeAsk,
			wantCodex: nil,
			wantAgy:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			herdrApplySkipPerms(tc.tree)
			if got := herdr.DefaultPermissionMode(); got != tc.wantMode {
				t.Fatalf("DefaultPermissionMode() = %q, want %q", got, tc.wantMode)
			}
			if got := herdr.StartArgs("codex"); !slices.Equal(got, tc.wantCodex) {
				t.Fatalf("StartArgs(codex) = %v, want %v", got, tc.wantCodex)
			}
			if got := herdr.StartArgs("agy"); !slices.Equal(got, tc.wantAgy) {
				t.Fatalf("StartArgs(agy) = %v, want %v", got, tc.wantAgy)
			}
		})
	}
}
