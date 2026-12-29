package app

// The bot room's speaking status: one entry per turn.
//
// A speaking member's chip in the room banner carries a pulsing dot on its
// avatar and nothing else; the turn's clock, spinner and avatar live in the
// speaking capsule above the composer (botTypingBanner). Nothing else draws a
// timer or a separate "Working" bar.

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botRoomClock is a speaking turn's elapsed text: "0:10", or "1:02:05" past
// an hour.
func botRoomClock(sec int64) string {
	sec = max(0, sec)
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

type botSpeakDotKey struct{ thread, bot string }

// botSpeakDotAlpha is the dot's breath: one cycle every 1.2s, opacity
// only (0.35 → 1 → 0.35) so its size never nudges the chip's layout.
func botSpeakDotAlpha(ease ui.Easing) func(time.Duration) float32 {
	const period = 1200 * time.Millisecond
	return func(ran time.Duration) float32 {
		t := float32(ran%period) / float32(period)
		if t < .5 {
			return .35 + .65*ease(t*2)
		}
		return 1 - .65*ease((t-.5)*2)
	}
}

// botSpeakingDot is the 6px dot on the speaking member's avatar corner,
// ringed in the surface behind it (the room banner's card) so it reads on
// any avatar.
func botSpeakingDot(c *ui.Context, threadID, botID string, col, ring ui.Color) {
	outer := ui.Box(c.Key("speak-dot")).Absolute().Right(-2.5).Bottom(-2.5).Size(9, 9).Radius(4.5).
		Background(ring).PassThrough()
	outer.Children(func() {
		d := ui.Box(c.Key("speak-dot-in")).Absolute().Left(1.5).Top(1.5).Size(6, 6).Radius(3).
			Background(col).PassThrough()
		if cvIndPulseStill {
			d.Opacity(.5)
			return
		}
		d1PaintPulse(c, d, botSpeakDotKey{thread: threadID, bot: botID},
			botSpeakDotAlpha(ui.Bounce(ui.CubicBezier(.4, 0, .6, 1))))
	})
}

// botSpeakingClock is the speaking capsule's timer, counting from when this
// window saw the turn start (ux50Since, as the hover card's "Working for …"
// does) and ticking each second. A turn this window first heard of from a
// snapshot has no start noted; it counts from now.
func botSpeakingClock(c *ui.Context, p *theme.Palette, threadID string) {
	since, ok := ux50Since[threadID]
	if !ok {
		since = time.Now()
		ux50Since[threadID] = since
	}
	sinceMs := since.UnixMilli()
	now := max(nowMs(), sinceMs)
	c.After(time.Duration(1000-(now-sinceMs)%1000) * time.Millisecond)
	ui.Text(c, botRoomClock((now-sinceMs)/1000)).FontSize(textXs).LineHeight(lhXs).
		FontFeatures("tnum").TextColor(p.MutedForeground).Unselectable()
}

// botMemberStopButton is a compact, restrained stop button attached to a
// thinking room member's capsule or status item. Clicking it cancels only
// that member's turn without interrupting teammates.
func (a *App) botMemberStopButton(c *ui.Context, p *theme.Palette, threadID, botID, name string, boxSz, iconSz float32) ui.Element {
	label := i18n.T("bots.room.stopMember", "Stop {{name}}", "name", name)
	stopping := a.bots.stopping[botSpeakDotKey{thread: threadID, bot: botID}]
	b := ui.ButtonBase(c).Size(boxSz, boxSz).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Label(label).Description(label)
	if stopping {
		b.Disabled(true).Opacity(.45)
	}
	fg := p.MutedForeground.Alpha(.75)
	if !stopping && b.Hovered() {
		fg = p.Destructive
		b.Background(p.Destructive.Alpha(.12))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	if !stopping {
		mgPress(b, .92, b.Pressed())
		tbTip(c.Key("tip"), p, b, label, "")
	}
	b.Children(func() {
		ui.Icon(c, icSquare).Size(iconSz, iconSz).TextColor(fg)
	})
	if !stopping && b.Clicked() {
		a.botRoomStopMember(threadID, botID)
	}
	return b
}
