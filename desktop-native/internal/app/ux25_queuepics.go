package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Pictures waiting to be sent can be looked at, as sent ones can: an image
// chip in the composer opens the lightbox, and a queued message shows its
// images as thumbnails that open it too, where before it read only
// "[1 file(s)]" (T3Code #33298: queued images open in the image viewer).

// ux25AttViewable reports whether at is an uploaded image the lightbox can
// show.
func ux25AttViewable(at *cmpAtt) bool {
	return strings.HasPrefix(at.mediaType, "image/") && !at.uploading && at.dataURL != "" && !strings.HasPrefix(at.dataURL, "data:text")
}

// ux25AttImgSet collects the viewable images in atts and positions the set at
// target, or returns an empty set when fewer than two are viewable or target
// is absent.
func ux25AttImgSet(atts []*cmpAtt, target *cmpAtt, threadID string) msgImgSet {
	var imgs []api.GwImage
	idx := -1
	for _, x := range atts {
		if x == nil || !ux25AttViewable(x) {
			continue
		}
		if x == target {
			idx = len(imgs)
		}
		imgs = append(imgs, api.GwImage{
			ID:        x.dataURL,
			URL:       x.dataURL,
			Filename:  x.name,
			MediaType: x.mediaType,
			ThreadID:  threadID,
		})
	}
	if len(imgs) < 2 || idx < 0 {
		return msgImgSet{}
	}
	return msgImgSet{imgs: imgs, idx: idx}
}

// ux25AttOpen opens at in the lightbox alongside its viewable siblings in atts.
func (a *App) ux25AttOpen(c *ui.Context, key string, atts []*cmpAtt, at *cmpAtt) {
	a.msgLightboxSet(c, ux25AttImgSet(atts, at, key), at.dataURL, at.name, key, false)
}

// ux25QueueThumbs is a queued message's images, small, each opening the
// lightbox.
func (a *App) ux25QueueThumbs(c *ui.Context, p *theme.Palette, key string, m *cmpQueued) {
	for _, at := range m.atts {
		if at.thumb == nil || !ux25AttViewable(at) {
			continue
		}
		b := ui.ButtonBase(c.Key("qt-"+at.id)).Size(22.75, 22.75).Shrink(0).Radius(radiusXs).Label(at.name).Tooltip(at.name).Cursor(ui.CursorPointer)
		op := float32(1)
		if b.Hovered() {
			op = .85
		}
		b.Opacity(fadeValue(b, ux25ThumbKey{}, op, hoverDuration)).Children(func() {
			ui.Image(c, at.thumb).Size(22.75, 22.75).Radius(radiusXs).Border(1, p.Border.Alpha(0.5))
		})
		if b.Clicked() {
			a.ux25AttOpen(c, key, m.atts, at)
		}
	}
}

type ux25ThumbKey struct{}

// ux25QueueLabel is a queued message's text; with none, the count of the
// files its thumbnails don't already show, or nothing when they show all.
func ux25QueueLabel(m *cmpQueued) string {
	if m.content != "" {
		return n3aReMention.ReplaceAllString(m.content, "@$1") // a reference shows by name
	}
	n := 0
	for _, at := range m.atts {
		if at.thumb == nil || !ux25AttViewable(at) {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return "[" + i18n.Counted(strconv.Itoa(n), i18n.T("chat.queuedMessages.files", "file(s)")) + "]"
}

func ux25Or(s, d string) string {
	if s != "" {
		return s
	}
	return d
}
