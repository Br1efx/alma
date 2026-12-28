package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The context's images in the gauge popover (Discord: flydreamu2): every
// image the next request carries — attachments and tools' screenshots —
// as a thumbnail; a click takes one out of the context or puts it back,
// and the retention limit chips (Default / 1 / 3 / 5 / 7 / Unlimited) set
// how many recent images this chat automatically keeps active (or restore
// inheritance from the bot / global default). Taking one out changes only
// what the model is sent; the conversation still shows it.

const (
	cvImgSide    = 48.0
	cvImgGap     = 4.875
	cvImgMaxRows = 3
)

// cvImgsFetch loads the open thread's images and resolved limit metadata.
func (a *App) cvImgsFetch() {
	cl, id := a.client, a.current
	if cl == nil || id == "" {
		return
	}
	a.cv.imgsSeq++
	seq := a.cv.imgsSeq
	if a.cv.imgsThread != id {
		a.cv.imgs, a.cv.imgsThread = nil, id
	}
	update := a.cvUpdate()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		res, err := cl.ContextImages(ctx, id)
		update(func() {
			if a.client != cl || seq != a.cv.imgsSeq || a.cv.imgsThread != id || err != nil {
				return
			}
			a.cv.imgs = res
		})
	}()
}

// cvImgsApply runs a PUT /context-images mutation with optimistic UI state and
// immediate rollback on error.
func (a *App) cvImgsApply(optimistic func(), rpc func(ctx context.Context, cl *api.Client, id string) (*api.ContextImages, error)) {
	cl, id := a.client, a.cv.imgsThread
	if cl == nil || id == "" || a.cv.imgs == nil {
		return
	}
	prevImgs := slices.Clone(a.cv.imgs.Images)
	var prevLimit *api.ContextImageLimit
	if a.cv.imgs.Limit != nil {
		cp := *a.cv.imgs.Limit
		if cp.Thread != nil {
			v := *cp.Thread
			cp.Thread = &v
		}
		if cp.Bot != nil {
			v := *cp.Bot
			cp.Bot = &v
		}
		prevLimit = &cp
	}
	if optimistic != nil {
		optimistic()
	}
	a.cv.imgsSeq++
	seq := a.cv.imgsSeq
	a.cv.gaugeErr = ""
	update := a.cvUpdate()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		res, err := rpc(ctx, cl, id)
		update(func() {
			if a.client != cl || seq != a.cv.imgsSeq || a.cv.imgsThread != id {
				return
			}
			if err != nil {
				if a.cv.imgs != nil {
					a.cv.imgs.Images = prevImgs
					a.cv.imgs.Limit = prevLimit
				}
				headline, _ := uxSplitError(err.Error())
				a.cv.gaugeErr, a.cv.gaugeNotice = headline, false
				return
			}
			a.cv.imgs = res
			if model := a.pickModel(); model != "" {
				a.fetchContextUsage(id, model)
			}
		})
	}()
}

// cvImgsPut stores the exclusion set (keep < 0) or keeps the newest keep
// images (legacy endpoint mode).
func (a *App) cvImgsPut(excluded []string, keep int) {
	a.cvImgsApply(func() {
		if keep >= 0 {
			n := len(a.cv.imgs.Images)
			for i := range a.cv.imgs.Images {
				a.cv.imgs.Images[i].Excluded = i < n-keep
			}
		} else {
			exSet := make(map[string]bool, len(excluded))
			for _, k := range excluded {
				exSet[k] = true
			}
			for i := range a.cv.imgs.Images {
				a.cv.imgs.Images[i].Excluded = exSet[a.cv.imgs.Images[i].Key]
			}
		}
	}, func(ctx context.Context, cl *api.Client, id string) (*api.ContextImages, error) {
		return cl.SetContextImages(ctx, id, excluded, keep)
	})
}

// cvImgsToggle takes one image out of the context, or puts it back.
func (a *App) cvImgsToggle(key string) {
	if a.cv.imgs == nil {
		return
	}
	if a.cv.imgs.Limit != nil {
		wantEx := false
		for _, g := range a.cv.imgs.Images {
			if g.Key == key {
				wantEx = !g.Excluded
				break
			}
		}
		a.cvImgsApply(func() {
			for i := range a.cv.imgs.Images {
				if a.cv.imgs.Images[i].Key == key {
					a.cv.imgs.Images[i].Excluded = wantEx
					if wantEx {
						a.cv.imgs.Images[i].ExcludedBy = "manual"
					} else {
						a.cv.imgs.Images[i].ExcludedBy = ""
					}
					break
				}
			}
		}, func(ctx context.Context, cl *api.Client, id string) (*api.ContextImages, error) {
			return cl.ToggleContextImage(ctx, id, key, wantEx)
		})
		return
	}
	excluded := []string{}
	for _, g := range a.cv.imgs.Images {
		next := g.Excluded
		if g.Key == key {
			next = !next
		}
		if next {
			excluded = append(excluded, g.Key)
		}
	}
	a.cvImgsPut(excluded, -1)
}

// cvImgsSetLimit sets a per-thread image retention limit (nil restores
// inheritance from the bot / global default; 0 = unlimited; >0 = keep N).
func (a *App) cvImgsSetLimit(limit *int) {
	if a.cv.imgs == nil || a.cv.imgs.Limit == nil {
		return
	}
	var copyLim *int
	if limit != nil {
		v := *limit
		copyLim = &v
	}
	a.cvImgsApply(func() {
		l := a.cv.imgs.Limit
		if copyLim != nil {
			v := *copyLim
			l.Thread = &v
			l.Effective = v
			l.Source = "thread"
		} else {
			l.Thread = nil
			if l.Bot != nil {
				l.Effective = *l.Bot
				l.Source = "bot"
			} else {
				l.Effective = l.Global
				l.Source = "global"
			}
		}
		n := len(a.cv.imgs.Images)
		for i := range a.cv.imgs.Images {
			if a.cv.imgs.Images[i].ExcludedBy == "manual" {
				continue
			}
			if l.Effective > 0 && i < n-l.Effective {
				a.cv.imgs.Images[i].Excluded = true
				a.cv.imgs.Images[i].ExcludedBy = "limit"
			} else {
				a.cv.imgs.Images[i].Excluded = false
				a.cv.imgs.Images[i].ExcludedBy = ""
			}
		}
	}, func(ctx context.Context, cl *api.Client, id string) (*api.ContextImages, error) {
		return cl.SetContextImageLimit(ctx, id, copyLim)
	})
}

// cvImgsRestoreAll puts all images in the thread back into context.
func (a *App) cvImgsRestoreAll() {
	if a.cv.imgs == nil {
		return
	}
	if a.cv.imgs.Limit != nil {
		a.cvImgsApply(func() {
			for i := range a.cv.imgs.Images {
				a.cv.imgs.Images[i].Excluded = false
				a.cv.imgs.Images[i].ExcludedBy = ""
			}
		}, func(ctx context.Context, cl *api.Client, id string) (*api.ContextImages, error) {
			return cl.RestoreAllContextImages(ctx, id)
		})
		return
	}
	a.cvImgsPut([]string{}, -1)
}

// cvGaugeImages draws the section; nothing when the server hasn't loaded yet
// or (for legacy servers without limit metadata) the context has no images.
func (a *App) cvGaugeImages(c *ui.Context, p *theme.Palette) {
	im := a.cv.imgs
	if im == nil || a.cv.imgsThread != a.current || (len(im.Images) == 0 && im.Limit == nil) {
		return
	}
	in, out := 0, 0
	for _, g := range im.Images {
		if g.Excluded {
			out++
		} else {
			in++
		}
	}
	ui.Column(c).Padding(6.5, 11.375, 6.5, 11.375).Gap(6.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("chat.contextUsage.images", "Images in context")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground)
			if len(im.Images) > 0 {
				ui.Text(c, fmt.Sprintf("%d / %d", in, len(im.Images))).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
			} else if im.Limit != nil {
				ui.Text(c, contextImageLimitShortLabel(im.Limit.Effective)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
			}
		})
		if len(im.Images) > 0 {
			grid := func() {
				ui.Row(c).Wrap().Gap(cvImgGap).Children(func() {
					// Newest first: the ones kept active lead.
					for i := len(im.Images) - 1; i >= 0; i-- {
						col := (len(im.Images) - 1 - i) % 4
						a.cvGaugeImage(c, p, im.Images[i].Key, im.Images[i].URL, im.Images[i].ToolName, im.Images[i].Excluded, im.Images[i].ExcludedBy, col)
					}
				})
			}
			if rows := (len(im.Images) + 3) / 4; rows > cvImgMaxRows {
				ui.Scroll(c.Key("cv-ctx-imgs")).FillWidth().MaxHeight(cvImgMaxRows*cvImgSide + (cvImgMaxRows-1)*cvImgGap + cvImgSide/3).Children(grid)
			} else {
				grid()
			}
		}
		if im.Limit != nil {
			a.cvGaugeImageLimitRow(c, p, im.Limit, out)
		} else {
			a.cvGaugeImageLegacyControls(c, p, im, out)
		}
	})
}

// cvGaugeImageLimitRow draws the per-thread context image limit selector chips
// (Default / 1 / 3 / 5 / 7 / Unlimited) styled to match cvWinRow.
func (a *App) cvGaugeImageLimitRow(c *ui.Context, p *theme.Palette, lim *api.ContextImageLimit, out int) {
	T := i18n.T
	inheritedVal := lim.Global
	if lim.Bot != nil {
		inheritedVal = *lim.Bot
	}
	defLabel := T("chat.contextUsage.limitDefault", "Default ({{value}})", "value", contextImageLimitShortLabel(inheritedVal))
	defTip := T("chat.contextUsage.limitInheritGlobalTip", "Inherit global default ({{value}})", "value", contextImageLimitCountLabel(lim.Global))
	if lim.Bot != nil {
		botLabel := lim.BotName
		if botLabel == "" {
			botLabel = lim.BotID
		}
		defTip = T("chat.contextUsage.limitInheritBotTip", "Inherit {{bot}} default ({{value}})", "bot", botLabel, "value", contextImageLimitCountLabel(*lim.Bot))
	}

	presets := contextImageLimitPresets
	if lim.Thread != nil && !slices.Contains(presets, *lim.Thread) {
		presets = append(slices.Clone(presets), *lim.Thread)
	}

	ui.Column(c).Gap(3.25).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6.5).Children(func() {
			ui.Text(c, T("chat.contextUsage.keepLatest", "Keep latest")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			if out > 0 {
				label := T("chat.contextUsage.restoreAll", "Put all back")
				b := ui.ButtonBase(c.Key("cv-restore-imgs")).Label(label)
				fg := p.MutedForeground
				if b.Hovered() {
					fg = p.PopoverForeground
				}
				b.Children(func() {
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).NoWrap().TextColor(fg)
				})
				if b.Clicked() {
					a.cvImgsRestoreAll()
				}
			}
		})
		ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(3.25).Children(func() {
			// Inherit / Default chip.
			isDef := lim.Thread == nil
			db := ui.ButtonBase(c.Key("cv-img-lim-default")).Height(20).Padding(0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
				Label(defLabel).Tooltip(defTip)
			fg := p.MutedForeground
			if isDef {
				db.Background(p.Muted)
				fg = p.PopoverForeground
			} else if db.Hovered() {
				db.Background(rowHover(p))
				fg = p.PopoverForeground
			}
			db.Transition(colorFade(hoverDuration))
			db.Children(func() {
				ui.Text(c, defLabel).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(fg)
			})
			if db.Clicked() && !isDef {
				a.cvImgsSetLimit(nil)
			}

			// Explicit per-thread override chips: 1, 3, 5, 7, Unlimited.
			for _, n := range presets {
				sel := lim.Thread != nil && *lim.Thread == n
				label := contextImageLimitShortLabel(n)
				b := ui.ButtonBase(c.Key("cv-img-lim-"+strconv.Itoa(n))).Height(20).Padding(0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
					Label(label)
				fg := p.MutedForeground
				if sel {
					b.Background(p.Muted)
					fg = p.PopoverForeground
				} else if b.Hovered() {
					b.Background(rowHover(p))
					fg = p.PopoverForeground
				}
				b.Transition(colorFade(hoverDuration))
				b.Children(func() {
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(fg)
				})
				if b.Clicked() && !sel {
					v := n
					a.cvImgsSetLimit(&v)
				}
			}
		})
	})
}

// cvGaugeImageLegacyControls keeps the one-shot Keep latest 1/3/5 controls
// when connected to an older server without context image limit metadata.
func (a *App) cvGaugeImageLegacyControls(c *ui.Context, p *theme.Palette, im *api.ContextImages, out int) {
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(1.625).Children(func() {
			ui.Text(c, i18n.T("chat.contextUsage.keepLatest", "Keep latest")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 3.25, 0, 0)
			for _, n := range []int{1, 3, 5} {
				if n >= len(im.Images) && n != 1 {
					break
				}
				on := a.cvImgsNewestKept(n)
				b := ui.ButtonBase(c.Key("cv-keep-"+strconv.Itoa(n))).Height(19.5).Padding(0, 6.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
					Label(i18n.T("chat.contextUsage.keepLatest", "Keep latest") + " " + strconv.Itoa(n))
				fg := p.MutedForeground
				if on {
					b.Background(p.Muted)
					fg = p.PopoverForeground
				} else if b.Hovered() {
					b.Background(rowHover(p))
					fg = p.PopoverForeground
				}
				b.Transition(colorFade(hoverDuration))
				b.Children(func() {
					ui.Text(c, strconv.Itoa(n)).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").FontWeight(500).TextColor(fg)
				})
				if b.Clicked() && !on {
					a.cvImgsPut(nil, n)
				}
			}
		})
		if out > 0 {
			b := ui.ButtonBase(c.Key("cv-restore-imgs")).Height(19.5).Padding(0, 6.5).Radius(radiusMd).AlignItems(ui.Center).
				Label(i18n.T("chat.contextUsage.restoreAll", "Put all back"))
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(rowHover(p))
				fg = p.PopoverForeground
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				ui.Text(c, i18n.T("chat.contextUsage.restoreAll", "Put all back")).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
			})
			if b.Clicked() {
				a.cvImgsPut([]string{}, -1)
				for i := range im.Images {
					im.Images[i].Excluded = false
				}
			}
		}
	})
}

// cvImgsNewestKept reports whether exactly the newest n images are in.
func (a *App) cvImgsNewestKept(n int) bool {
	imgs := a.cv.imgs.Images
	for i, g := range imgs {
		if g.Excluded != (i < len(imgs)-n) {
			return false
		}
	}
	return true
}

// cvGaugeImage is one thumbnail: dimmed with an eye-off mark when it is
// out of the context.
func (a *App) cvGaugeImage(c *ui.Context, p *theme.Palette, key, url, tool string, excluded bool, excludedBy string, col int) {
	tip := i18n.T("chat.contextUsage.imageRemove", "Click to take it out of the context")
	if excluded {
		if excludedBy == "limit" {
			tip = i18n.T("chat.contextUsage.imageRestoreLimit", "Excluded by image limit — click to put it back")
		} else {
			tip = i18n.T("chat.contextUsage.imageRestore", "Out of the context — click to put it back")
		}
	}
	if tool != "" {
		tip = tool + " · " + tip
	}
	b := ui.ButtonBase(c.Key("cv-img-"+key)).Size(cvImgSide, cvImgSide).Radius(radiusMd).Clip().Shrink(0).
		Background(p.Muted).Border(1, p.Border.Alpha(0.6)).Label(tip).Description(tip)
	if b.Hovered() {
		b.BorderColor(p.Foreground.Alpha(0.35))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		var pic *gwPic
		if url != "" {
			pic = a.gwThumbFit(url, int(cvImgSide*2), int(cvImgSide*2))
		}
		img := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if excluded {
			img.Opacity(0.3)
		}
		img.Children(func() {
			if pic != nil && pic.src != nil {
				ui.Image(c, pic.src).Size(cvImgSide, cvImgSide).Fit(ui.Cover)
			}
		})
		if excluded {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, cviEyeOff).Size(14.625, 14.625).TextColor(p.PopoverForeground)
			})
		}
	})
	// Place the tooltip below the thumbnail (aligned to popover edges on outer
	// columns) so it never overlaps the "Images in context" header above it
	// or protrudes past the popover edge (Discord: tangcuyu).
	at, self, ox := ui.AnchorBottom, ui.AnchorTop, float32(0.5)
	switch col {
	case 0:
		at, self, ox = ui.AnchorBottomStart, ui.AnchorTopStart, 0
	case 3:
		at, self, ox = ui.AnchorBottomEnd, ui.AnchorTopEnd, 1
	}
	mrTipBase(c, b, "cv-img-tip:"+key, ox, 0, 0, -slide, func(t ui.Element) {
		tipShadow(t.AttachTo(b, at, self).Margin(6, 0, 0, 0).MaxWidth(220).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		t.Children(func() {
			ui.Text(c, tip).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
		})
	})
	if b.Clicked() {
		a.cvImgsToggle(key)
	}
}
