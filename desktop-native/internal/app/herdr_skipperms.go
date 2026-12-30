package app

import "github.com/yetone/alma/desktop-native/internal/herdr"

// herdrSkipPermsOn reports whether new coding agents should skip permission
// prompts: explicit general.herdrSkipPermissions wins when set, otherwise
// security.defaultToolMode == "bypass" (or legacy
// security.autoApproveToolRequests == true) enables bypass.
func herdrSkipPermsOn(tree map[string]any) bool {
	if g, ok := tree["general"].(map[string]any); ok {
		if on, ok := g["herdrSkipPermissions"].(bool); ok {
			return on
		}
	}
	if sec, ok := tree["security"].(map[string]any); ok {
		if mode, _ := sec["defaultToolMode"].(string); mode == herdr.PermissionModeBypass {
			return true
		}
		if auto, _ := sec["autoApproveToolRequests"].(bool); auto {
			return true
		}
	}
	return false
}

// herdrApplySkipPerms passes the effective skip-permissions setting to herdr:
// new Claude Code, Codex, agy, etc. agents then start with
// --dangerously-skip-permissions / --dangerously-bypass-approvals-and-sandbox.
func herdrApplySkipPerms(tree map[string]any) {
	herdr.SetSkipPermissions(herdrSkipPermsOn(tree))
}
