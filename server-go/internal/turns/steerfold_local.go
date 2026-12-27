package turns

// G7 (d): the steering fold of a Node-less turn (steerfold.go's local
// branch). Node holds neither the queue (the registry's, genreg
// SteerAppend) nor the turn, so the fold sends no steer_folded frame: the
// folded ids leave the registry's queue (Runner.SteerTake) and the bubble
// the fold leaves behind is settled here — Node's settleSteeredBubble:
//
//	parts = settleFinishedStepParts(row.message.parts)  // reasoning/text
//	                                                     // streaming → done
//	updateMessageContent(id, {...row.message, parts})    // message, updatedAt,
//	                                                     // gallery sync, FTS
//	broadcast message_updated (enrich, extractAndPersistImages)
//
// A bubble Go would not write as Node's update does (images, a part Go's
// stream write transforms, a row that does not parse as Node's does)
// leaves the fold undone: the steers stay queued and the turn's end starts
// the follow-up turn with them. The runner ends the turn there: while a
// steer is queued every tool call is skipped for it, so going on would only
// tell the model to read a message it cannot see.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// steerFilesLocal is steeringModelMessages' steps after the conversion for
// steers with files: processFilePartsToText, then the strip for a model that
// does not see. why names a file Go does not process (a PDF, one not in the
// gallery cache, a remote workspace's copy).
func (t *turn) steerFilesLocal(steers []ai.ModelMessage) (out []ai.ModelMessage, why string) {
	switch {
	case t.r.DataDir == "":
		return nil, "file part: no data dir"
	case t.p.WorkspaceHostID != nil && *t.p.WorkspaceHostID != "":
		return nil, "file part: a remote workspace"
	}
	out, why = processFilePartsInGo(steers, filepath.Join(t.r.DataDir, "gallery_cache"), filepath.Join(t.r.DataDir, "attachments"))
	if why != "" {
		return nil, "file part: " + why
	}
	return stripImagesForNonVisionModel(out, t.p.TurnVisionInput), ""
}

// recordSteerFiles is steeringModelMessages' recordAttachments: a record that
// fails does not drop the steer.
func (t *turn) recordSteerFiles(ctx context.Context) {
	if !(presendCarrier{t: t}).RecordTurnFiles(ctx, t.p.ThreadID) {
		log.Printf("[turns] turn %s: the steering files were not recorded", t.p.TurnID)
	}
}

// settleSteeredLocal settles the bubble id, or answers why the fold must not
// run (nothing was written then).
func (t *turn) settleSteeredLocal(ctx context.Context, db *sql.DB, id string) string {
	row, err := readFinalizeRow(ctx, db, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "" // `if (!row) return`
	case err != nil:
		return "settle read: " + err.Error()
	}
	partsChanged := settleFinishedStepParts(row.parts)
	alreadySteered := row.metadata != nil && row.metadata.Val("steered") == true
	needsSteered := !alreadySteered && (partsChanged || hasTrailingReasoningParts(row.parts))
	if !partsChanged && !needsSteered {
		return ""
	}
	meta := row.metadata
	if meta == nil {
		meta = jsonx.NewObject()
	}
	if needsSteered {
		meta.Set("steered", true)
	}
	metaStr := string(jsonx.Marshal(meta))

	var stored []byte
	if partsChanged {
		var images bool
		stored, images = t.rowPlan(jsonx.Marshal(row.message))
		switch {
		case stored == nil:
			return "settle: a row Node writes"
		case images:
			return "settle: images"
		}
	}
	err = func() error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var res sql.Result
		if partsChanged {
			res, err = tx.ExecContext(ctx, `UPDATE chat_messages SET message = ?, metadata = ?, updated_at = ? WHERE id = ?`, string(stored), metaStr, dbrow.Now(), id)
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE chat_messages SET metadata = ?, updated_at = ? WHERE id = ?`, metaStr, dbrow.Now(), id)
		}
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return sql.ErrNoRows
		}
		if partsChanged {
			// syncGalleryImagesForMessage of a row with no images.
			if _, err := tx.ExecContext(ctx, `DELETE FROM gallery_images WHERE message_id = ?`, id); err != nil {
				return err
			}
		}
		return tx.Commit()
	}()
	if errors.Is(err, sql.ErrNoRows) {
		return "" // gone meanwhile: updateMessageContent answers undefined
	}
	if err != nil {
		return "settle write: " + err.Error()
	}
	t.reindex("steer settle", id)
	log.Printf("[turns] turn %s: steered bubble %s settled in Go", t.p.TurnID, id)
	switch {
	case t.r.BroadcastRow == nil || t.r.Threads == nil:
		localGap(t, "the settled bubble is not broadcast (no row broadcast)")
	default:
		if b := t.r.BroadcastRow(ctx, id); b == nil {
			localGap(t, "the settled bubble is not one Go broadcasts")
		} else if err := t.r.Threads.Broadcast(ctx, "message_updated", b, nil); err != nil {
			log.Printf("[turns] turn %s: settled bubble message_updated: %v", t.p.TurnID, err)
		}
	}
	return ""
}

// hasTrailingReasoningParts reports whether parts' last non-step-start,
// non-blank-text item is a non-empty reasoning block.
func hasTrailingReasoningParts(parts []any) bool {
	for i := len(parts) - 1; i >= 0; i-- {
		po, ok := jsonx.AsObject(parts[i])
		if !ok {
			return false
		}
		typ, _ := po.Val("type").(string)
		txt, _ := po.Val("text").(string)
		if typ == "step-start" || (typ == "text" && strings.TrimSpace(txt) == "") {
			continue
		}
		return typ == "reasoning" && strings.TrimSpace(txt) != ""
	}
	return false
}

// settleFinishedStepParts sets every reasoning / text part still
// `streaming` to `done`, in place ({...part, state: 'done'} keeps the key's
// place); false: nothing changed (Node's null).
func settleFinishedStepParts(parts []any) bool {
	changed := false
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		if typ := po.Val("type"); (typ == "reasoning" || typ == "text") && po.Val("state") == "streaming" {
			po.Set("state", "done")
			changed = true
		}
	}
	return changed
}
