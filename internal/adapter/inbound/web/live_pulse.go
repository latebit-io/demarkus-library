package web

// Only changes to the reader's Activity list trigger a swap, so a write in
// a hidden world sends nothing.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// LivePulsePath is the pulse stream; LongLived like the edition one.
const LivePulsePath = "/live/pulse"

// pulseSettle spaces one stream's re-lists, so an agent's crawl of hundreds of
// writes costs a swap a second, not one per write.
const pulseSettle = time.Second

var pulseRegions = sseRegions{"pulse": {"find .pulse-list", "outerHTML"}}

// livePulseURL is the stream the focused pane idx connects to; the trail
// rides along so the list's links continue it.
func livePulseURL(t trail, idx int) string {
	return LivePulsePath + "?" + trailQuery(t, idx).Encode()
}

func samePulse(a, b domain.Pulse) bool { return a.Change == b.Change }

// Only a bare pane that displays the feed can subscribe to the stream.
func showsPulse(p paneAddr) bool {
	return paneKinds[p.Kind].pulse && p == paneAddr{Kind: p.Kind}
}

// LivePulse streams a pane's recent activity until the reader leaves.
func (h LiveHandler) LivePulse(c *echo.Context) error {
	if crossSiteStream(c) {
		return echo.NewHTTPError(http.StatusForbidden, "cross-site stream rejected")
	}
	if h.pulse == nil {
		return echo.NewHTTPError(http.StatusNotFound, "the pulse is off")
	}
	t, err := trailFromQuery(c.QueryParams())
	if err != nil || !showsPulse(t.Panes[t.Focus]) {
		return echo.NewHTTPError(http.StatusBadRequest, "the pulse streams to the activity pane")
	}
	var shown []domain.Pulse
	return h.followPulse(c, pulseRegions, func(out *sseWriter, pulses []domain.Pulse, first bool) {
		// Always send the first list to catch changes since the page rendered.
		if first || !slices.EqualFunc(pulses, shown, samePulse) {
			out.send("pulse", fragment(c, "pulse-list", pulseList(pulses, shown, t, t.Focus)))
			shown = pulses
		}
	})
}

// followPulse streams the reader's recent activity into regions: it lists at
// connect and again, settled, after writes, handing each list to show, until
// the reader leaves or the world list is refused.
func (h LiveHandler) followPulse(c *echo.Context, regions sseRegions, show func(out *sseWriter, pulses []domain.Pulse, first bool)) error {
	ctx := c.Request().Context()
	// Subscribe before the first list, so a write between them still signals.
	changed := h.pulse.WatchPulse(ctx)
	out, err := openSSE(c, regions)
	if err != nil {
		return err
	}
	defer out.close()
	// relist hands one list to show; false ends the stream.
	relist := func(first bool) bool {
		for {
			pulses, err := h.pulse.Pulse(ctx)
			switch {
			case ctx.Err() != nil:
				return false
			case errors.Is(err, domain.ErrUnauthorized):
				endRefused(out, first)
				return false
			case err != nil:
				// Transient: retry unprompted, since no later write may come.
				c.Logger().Warn("live pulse list failed", "err", err)
				if !pulseWait(ctx) {
					return false
				}
				continue
			}
			show(out, pulses, first)
			return true
		}
	}
	if !relist(true) {
		return nil
	}
	for range changed {
		if !relist(false) || !pulseWait(ctx) {
			return nil
		}
	}
	return nil
}

// pulseWait waits out pulseSettle; writes meanwhile coalesce in the watcher's
// one pending signal. false means ctx ended.
func pulseWait(ctx context.Context) bool {
	timer := time.NewTimer(pulseSettle)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
