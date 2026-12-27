package acphost

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// onSessionTitle applies a title pushed by an ACP agent via
// session_info_update when no direct/auto-detected Tool Model is available.
// Mirrors handleACPSessionTitle in electron/server.ts:
//   - Never overwrites a title manually renamed by the user (metadata.titleByUser === true).
//   - Applies once when the thread still has its default title ("New Chat" / "").
//   - Otherwise updates only when chat.titleFollowsConversation is true and the
//     current title still matches metadata.autoTitle.
func (h *Host) onSessionTitle(threadID, title string) {
	if h == nil || threadID == "" || title == "" || h.d.DB == nil {
		return
	}
	db := h.d.DB()
	if db == nil {
		return
	}
	if res, err := toolmodel.Resolve(db, false); err == nil && res != nil {
		if model, _ := res.Val("model").(string); model != "" {
			return
		}
	}
	followEnabled := false
	if v, err := toolmodel.Setting(db, "chat", "titleFollowsConversation"); err == nil && v == true {
		followEnabled = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()

	var currentTitle string
	var rawMeta sql.NullString
	err := db.QueryRowContext(ctx, `SELECT title, metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&currentTitle, &rawMeta)
	if err != nil {
		return
	}

	meta := map[string]any{}
	if rawMeta.Valid && rawMeta.String != "" {
		_ = json.Unmarshal([]byte(rawMeta.String), &meta)
	}
	if byUser, _ := meta["titleByUser"].(bool); byUser {
		return
	}

	isDefault := currentTitle == "" || currentTitle == "New Chat"
	if !isDefault {
		if !followEnabled {
			return
		}
		if auto, _ := meta["autoTitle"].(string); auto != currentTitle {
			return
		}
		if title == currentTitle {
			return
		}
	}

	turns := 1
	if n, ok := meta["autoTitleTurns"].(float64); ok && n >= 1 {
		turns = int(n)
	}
	meta["autoTitle"] = title
	meta["autoTitleTurns"] = turns
	meta["titleSource"] = "acp"

	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return
	}
	if !isDefault {
		if _, err := db.ExecContext(ctx, `UPDATE chat_threads SET title = ?, metadata = ? WHERE id = ?`, title, string(metaJSON), threadID); err != nil {
			return
		}
	} else {
		now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if _, err := db.ExecContext(ctx, `UPDATE chat_threads SET title = ?, metadata = ?, updated_at = ? WHERE id = ?`, title, string(metaJSON), now, threadID); err != nil {
			return
		}
	}
	h.broadcast("title_generated", jsjson.Obj(
		"id", threadID,
		"title", title,
		"isGeneratingTitle", false,
	))
	if h.d.Log != nil {
		h.d.Log("[TitleGen] Applied ACP session_info_update title for %s: %q", threadID, title)
	}
}
