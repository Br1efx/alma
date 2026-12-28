package threadshttp

// G184: GET/PUT /api/threads/:threadId/context-images in Go (server.ts
// getThreadContextImages / setThreadContextImages over contextImages.ts):
// the images the next request would carry, from buildEffectiveMessages over
// the active path, and the thread's metadata.contextImageExclusions. A PUT
// sets the whole set ({excluded: [keys]}) or keeps the newest N images
// ({keepRecent: N}), with skipUpdatedAt and no broadcast, as Node's does.

import (
	"database/sql"
	"math"
	"net/http"

	"github.com/yetone/alma/server-go/internal/contextimages"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func registerContextImages(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/threads/:threadId/context-images", Group, false, s.contextImagesGet)
	r.Handle(http.MethodPut, "/api/threads/:threadId/context-images", Group, true, s.contextImagesPut)
}

// threadContextImages is server.ts threadContextImages' list: the latest
// place of each image, nil thread when there is none.
func (s *Service) threadContextImages(r *http.Request, db *sql.DB, id string) (*jsonx.Object, []contextimages.Image, error) {
	t, err := s.activePathThread(r, db, id)
	if err != nil || t == nil {
		return nil, nil, err
	}
	msgs, _ := t.Val("messages").([]any)
	rows, err := effRows(msgs)
	if err != nil {
		return nil, nil, err
	}
	zone := HostZone()
	if zone == "" {
		zone = "UTC" // the sent-at line is text: no image depends on it
	}
	built, err := buildEffective(rows, zone)
	if err != nil {
		return nil, nil, err
	}
	in := make([]contextimages.Message, 0, len(built))
	for _, m := range built {
		if m.hasParts {
			in = append(in, contextimages.Message{ID: m.id, Role: m.role, Parts: m.parts})
		}
	}
	return t, contextimages.Latest(contextimages.List(in)), nil
}

func contextImagesAnswer(id string, images []contextimages.Image, excluded, autoExcluded map[string]bool, lim contextimages.LimitResolution) []byte {
	list := make([]any, len(images))
	n := 0
	for i, img := range images {
		ex := excluded[img.Key]
		reason := ""
		if ex {
			n++
			if autoExcluded[img.Key] {
				reason = "limit"
			} else {
				reason = "manual"
			}
		}
		list[i] = img.ObjectWithReason(ex, reason)
	}
	o := jsonx.NewObject()
	o.Set("threadId", id)
	o.Set("images", list)
	o.Set("excludedCount", n)
	o.Set("limit", lim.Object())
	return jsonx.Marshal(o)
}

func (s *Service) contextImagesGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	id := router.Param(r, "threadId")
	t, images, err := s.threadContextImages(r, db, id)
	if err != nil {
		return err
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	meta := t.Val("metadata")
	lim := contextimages.ResolveForThread(r.Context(), db, id, meta)
	eff, autoEx := contextimages.EffectiveExclusions(images, lim.Effective, contextimages.Exclusions(meta), contextimages.Inclusions(meta))
	httpx.Send(w, r, 200, "application/json; charset=utf-8", contextImagesAnswer(id, images, eff, autoEx, lim))
	return nil
}

func toStringSet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, k := range keys {
		set[k] = true
	}
	return set
}

func removeKey(keys []string, target string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != target {
			out = append(out, k)
		}
	}
	return out
}

func stringsToAny(keys []string) []any {
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return out
}

func (s *Service) contextImagesPut(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return errDefer
	}
	id := router.Param(r, "threadId")
	t, images, err := s.threadContextImages(r, db, id)
	if err != nil {
		return err
	}
	if t == nil {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	meta := t.Val("metadata")
	oldLim := contextimages.ResolveForThread(r.Context(), db, id, meta)
	oldManualEx := contextimages.Exclusions(meta)
	oldManualInc := contextimages.Inclusions(meta)
	prevEffective, _ := contextimages.EffectiveExclusions(images, oldLim.Effective, oldManualEx, oldManualInc)

	nextLim := oldLim
	nextEx := contextimages.ExclusionsSlice(meta)
	nextInc := contextimages.InclusionsSlice(meta)
	patch := jsonx.NewObject()
	updateEx, updateInc, handled := false, false, false

	if limRaw, has := in.Get("limit"); has {
		parsed, ok := contextimages.ParseOptionalLimit(limRaw)
		if !ok {
			httpx.Error(w, r, http.StatusBadRequest, "limit must be unlimited, a positive whole number, or null")
			return nil
		}
		if parsed == nil {
			patch.Set("contextImageLimit", nil)
		} else {
			patch.Set("contextImageLimit", float64(*parsed))
		}
		nextLim = contextimages.ResolveLimit(parsed, oldLim.Bot, oldLim.Global, oldLim.BotID, oldLim.BotName)
		nextInc = []string{}
		updateInc = true
		handled = true
	}

	if tkRaw, has := in.Get("toggleKey"); has {
		key, ok := tkRaw.(string)
		if !ok || key == "" || len(key) > 200 {
			httpx.Error(w, r, http.StatusBadRequest, "toggleKey must be a non-empty string")
			return nil
		}
		wantEx := !prevEffective[key]
		if exRaw, hasEx := in.Get("excluded"); hasEx {
			b, isBool := exRaw.(bool)
			if !isBool {
				httpx.Error(w, r, http.StatusBadRequest, "excluded must be a boolean when used with toggleKey")
				return nil
			}
			wantEx = b
		}
		win := contextimages.WindowSet(images, nextLim.Effective)
		inWin := win == nil || win[key]
		nextEx = removeKey(nextEx, key)
		nextInc = removeKey(nextInc, key)
		if wantEx {
			if inWin {
				nextEx = append(nextEx, key)
			}
		} else {
			if !inWin {
				nextInc = append(nextInc, key)
			}
		}
		updateEx, updateInc, handled = true, true, true
	} else if jsonx.Truthy(in.Val("restoreAll")) {
		nextEx = []string{}
		nextInc = []string{}
		if win := contextimages.WindowSet(images, nextLim.Effective); win != nil {
			for _, img := range images {
				if !win[img.Key] {
					nextInc = append(nextInc, img.Key)
				}
			}
		}
		updateEx, updateInc, handled = true, true, true
	} else if kr, has := in.Get("keepRecent"); has {
		n := jsonx.ToNumber(kr) // Number(body.keepRecent)
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 0 {
			httpx.Error(w, r, http.StatusBadRequest, "keepRecent must be a whole number")
			return nil
		}
		nextEx = []string{}
		nextInc = []string{}
		keep := int(n)
		if keep < len(images) {
			for _, img := range images[:len(images)-keep] {
				nextEx = append(nextEx, img.Key)
			}
		}
		if win := contextimages.WindowSet(images, nextLim.Effective); win != nil {
			start := len(images) - keep
			if start < 0 {
				start = 0
			}
			for _, img := range images[start:] {
				if !win[img.Key] {
					nextInc = append(nextInc, img.Key)
				}
			}
		}
		updateEx, updateInc, handled = true, true, true
	} else if exRaw, has := in.Get("excluded"); has || !handled {
		nextEx, ok = contextimages.Sanitize(exRaw)
		if !ok {
			httpx.Error(w, r, http.StatusBadRequest, "excluded must be a list of image keys")
			return nil
		}
		nextInc = []string{}
		if win := contextimages.WindowSet(images, nextLim.Effective); win != nil {
			exSet := toStringSet(nextEx)
			for _, img := range images {
				if !win[img.Key] && !exSet[img.Key] {
					nextInc = append(nextInc, img.Key)
				}
			}
		}
		updateEx, updateInc, handled = true, true, true
	}

	if updateEx {
		patch.Set("contextImageExclusions", stringsToAny(nextEx))
	}
	if updateInc && (len(nextInc) > 0 || len(oldManualInc) > 0) {
		patch.Set("contextImageInclusions", stringsToAny(nextInc))
	}
	if msgs, ok := t.Val("messages").([]any); ok {
		if rows, rerr := effRows(msgs); rerr == nil {
			if usageMsgID := latestUsageMessageID(rows); usageMsgID != "" {
				if baseID, _, hasBase := contextimages.UsageBaseline(meta); !hasBase || baseID != usageMsgID {
					prev := contextimages.SortedKeys(prevEffective)
					base := jsonx.NewObject()
					base.Set("messageId", usageMsgID)
					base.Set("excluded", stringsToAny(prev))
					patch.Set("contextImageExclusionsBaseline", base)
				}
			}
		}
	}
	upd := jsonx.NewObject()
	upd.Set("metadata", patch)
	err = writeTx(r.Context(), db, func(tx *sql.Tx) error {
		_, err := updateRow(tx, id, upd, true)
		return err
	})
	if err != nil {
		return err
	}
	eff, autoEx := contextimages.EffectiveExclusions(images, nextLim.Effective, toStringSet(nextEx), toStringSet(nextInc))
	httpx.Send(w, r, 200, "application/json; charset=utf-8", contextImagesAnswer(id, images, eff, autoEx, nextLim))
	return nil
}
