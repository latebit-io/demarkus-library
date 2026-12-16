package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// pulseCap is the number of recent documents kept for Activity.
const pulseCap = 12

// pulseLog is the pod's recent writes, newest first by write time, each
// document once at its latest write. A feed's backlog refills it after a
// restart or a gap, so replicas converge on the worlds' own record.
type pulseLog struct {
	mu     sync.Mutex
	recent []domain.Pulse
	heard  time.Time // the last Heard given out
}

// A world's feed delivers in sequence, so a later arrival for a path is its
// later write, a replay included.
func (l *pulseLog) record(p domain.Pulse) {
	world := domain.WorldKey(p.World)
	l.mu.Lock()
	defer l.mu.Unlock()
	// Heard is the live graph's cursor, in microseconds: a burst such as a
	// backlog replay must not give two writes the same one.
	if next := l.heard.Add(time.Microsecond); p.Heard.Before(next) {
		p.Heard = next
	}
	l.heard = p.Heard
	l.recent = slices.DeleteFunc(l.recent, func(old domain.Pulse) bool {
		return old.Path == p.Path && domain.WorldKey(old.World) == world
	})
	at, _ := slices.BinarySearchFunc(l.recent, p, newerFirst)
	l.recent = slices.Insert(l.recent, at, p)
	l.recent = l.recent[:min(len(l.recent), pulseCap)]
}

// newerFirst orders by write time, newest first, then by world and path, so
// replicas that heard the same writes in another order list them alike.
func newerFirst(a, b domain.Pulse) int {
	return cmp.Or(b.At.Compare(a.At),
		strings.Compare(domain.WorldKey(a.World), domain.WorldKey(b.World)),
		strings.Compare(a.Path, b.Path))
}

// visible copies the writes in worlds the reader may see. A world mask is
// enough while a shared watch sees public paths only (ADR 0047 decision 10);
// identity-scoped knowledge reads would need a per-document check here.
func (l *pulseLog) visible(hosts hostIndex) []domain.Pulse {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]domain.Pulse, 0, len(l.recent))
	for i := range l.recent {
		if hosts.visible(l.recent[i].World) {
			out = append(out, l.recent[i])
		}
	}
	return out
}

// Pulse implements port.Pulse: the recent writes masked by the reader's world
// list, the floor's own mask.
func (s *ReadingService) Pulse(ctx context.Context) ([]domain.Pulse, error) {
	hosts, err := s.readerHosts(ctx)
	if err != nil {
		return nil, err
	}
	return s.pulse.visible(hosts), nil
}

// WatchPulse implements port.Pulse. Every recorded write signals, also one in
// a world the reader cannot see: the caller compares what it lists, not the signal.
func (s *ReadingService) WatchPulse(ctx context.Context) <-chan struct{} {
	return s.watchers.add(ctx, domain.Change.Activity)
}
