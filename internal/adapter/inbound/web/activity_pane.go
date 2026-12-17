package web

import (
	"context"
	"errors"
	"fmt"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// Use the full title on the spine and trail, the short name in the pane
// head and the palette.
const (
	activityTitle = "Recent activity"
	activityLabel = "activity"
)

// A refused list fails the pane. Other failures show as unavailable until
// the stream on the focused Activity pane can list again.
func (h spatialPanes) activityPane(ctx context.Context, t trail, i int) (paneVM, error) {
	vm := paneVM{
		Mode:     paneMode(t, i),
		Kind:     paneActivity,
		FocusURL: trailURL(trailFocused(t, i)),
		Title:    activityTitle,
		Label:    activityLabel,
	}
	if vm.Mode == "spine" {
		return vm, nil
	}
	if h.pulse == nil {
		vm.Activity = &pulseVM{Unavailable: true}
		return vm, nil
	}
	pulses, err := h.pulse.Pulse(ctx)
	if errors.Is(err, domain.ErrUnauthorized) {
		return paneVM{}, fmt.Errorf("list recent activity: %w", err)
	}
	vm.Activity = &pulseVM{Unavailable: err != nil}
	if err == nil {
		vm.Activity.List = pulseList(pulses, nil, t, i)
	}
	if i == t.Focus {
		vm.Activity.StreamURL = livePulseURL(t, i)
	}
	return vm, nil
}
