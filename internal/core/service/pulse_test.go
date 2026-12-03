package service

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
)

func pulsePaths(pulses []domain.Pulse) []string {
	paths := make([]string, 0, len(pulses))
	for i := range pulses {
		paths = append(paths, pulses[i].World+pulses[i].Path)
	}
	return paths
}

// The log lists each document once, at its latest write under any spelling of
// its world, newest first, and keeps only the latest pulseCap.
func TestPulseLogKeepsEachDocumentOnce(t *testing.T) {
	var l pulseLog
	clock := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	write := func(world, path, op string) {
		clock = clock.Add(time.Second)
		l.record(domain.Pulse{World: world, Path: path, Op: op, At: clock})
	}
	write("h.example.org", "/a.md", "publish")
	write("h.example.org", "/b.md", "publish")
	write("h.example.org:6309", "/a.md", "append")
	got := l.visible(hostIndex{})
	if want := []string{"h.example.org:6309/a.md", "h.example.org/b.md"}; !slices.Equal(pulsePaths(got), want) {
		t.Fatalf("pulse = %v, want %v", pulsePaths(got), want)
	}
	if got[0].Op != "append" {
		t.Errorf("a.md shows %q, want its latest write", got[0].Op)
	}

	for i := range pulseCap + 3 {
		write("h.example.org", fmt.Sprintf("/%d.md", i), "publish")
	}
	got = l.visible(hostIndex{})
	if len(got) != pulseCap || got[0].Path != fmt.Sprintf("/%d.md", pulseCap+2) {
		t.Errorf("after a flood: %d entries, newest %s; want %d, newest last written", len(got), got[0].Path, pulseCap)
	}
}

// A reader's pulse lists writes only in worlds their world list carries (a
// host is the open network); a resync adds nothing, and each write signals.
func TestPulseMasksByTheReadersWorlds(t *testing.T) {
	ctx := port.WithReader(t.Context(), "a")
	svc := newTestService(fakeGateway{worlds: []domain.WorldInfo{{Name: "team-a"}}}, fakeRenderer{})
	signal := svc.WatchPulse(ctx)

	svc.FollowChanges(ctx, fakeFeed{
		{World: "team-a", Path: "/a.md", Op: "publish"},
		{World: "team-b", Path: "/b.md", Op: "publish"},
		{World: "team-a", Resync: true},
		{World: "h.example.org", Path: "/c.md", Op: "archive"},
	})

	got, err := svc.Pulse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"h.example.org/c.md", "team-a/a.md"}; !slices.Equal(pulsePaths(got), want) {
		t.Errorf("pulse = %v, want %v", pulsePaths(got), want)
	}
	if !pending(signal) {
		t.Error("pulse watcher not signalled")
	}
}

// A derived write, such as a world-graph checkpoint, is no one's activity: it
// neither lists nor signals.
func TestPulseSkipsDerivedWrites(t *testing.T) {
	ctx := port.WithReader(t.Context(), "a")
	svc := newTestService(fakeGateway{worlds: []domain.WorldInfo{{Name: "team-a"}}}, fakeRenderer{})
	signal := svc.WatchPulse(ctx)

	svc.FollowChanges(ctx, fakeFeed{{World: "team-a", Path: "/graph/worlds/team-a/9.md", Op: "publish", Derived: true}})

	got, err := svc.Pulse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("pulse = %v, want none", pulsePaths(got))
	}
	if pending(signal) {
		t.Error("pulse watcher signalled by a derived write")
	}
}

// A reader whose world list fails gets the error, never an unmasked pulse.
func TestPulseFailsWithTheWorldList(t *testing.T) {
	ctx := port.WithReader(t.Context(), "a")
	svc := newTestService(fakeGateway{worldsErr: domain.ErrUnauthorized}, fakeRenderer{})
	svc.pulse.record(domain.Pulse{World: "team-a", Path: "/a.md"})
	if got, err := svc.Pulse(ctx); !errors.Is(err, domain.ErrUnauthorized) || got != nil {
		t.Errorf("Pulse = %v, %v; want nothing and unauthorized", got, err)
	}
}

// Two replicas that heard the same writes in different orders, one live and
// one from a backlog after a gap, list the same documents in the same order;
// a replayed write older than the newest pulseCap falls off.
func TestPulseLogConvergesOnWriteTime(t *testing.T) {
	base := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	worlds := []string{"hub.example.org", "servicing.example.org"} // hosts: every reader's mask shows them
	writes := make([]domain.Pulse, 0, pulseCap+2)
	for i := range pulseCap + 2 {
		// Pairs share a second and a path, so only the world tells them apart.
		writes = append(writes, domain.Pulse{World: worlds[i%2], Path: fmt.Sprintf("/%d.md", i/2), Op: "publish", At: base.Add(time.Duration(i/2) * time.Second)})
	}
	var live, replayed pulseLog
	for _, p := range writes {
		live.record(p)
	}
	for _, world := range slices.Backward(worlds) {
		for _, p := range writes {
			if p.World == world {
				replayed.record(p)
			}
		}
	}
	got, want := pulsePaths(replayed.visible(hostIndex{})), pulsePaths(live.visible(hostIndex{}))
	if !slices.Equal(got, want) {
		t.Fatalf("replayed order %v, live order %v: replicas disagree", got, want)
	}
	if len(want) != pulseCap || slices.Contains(want, "hub.example.org/0.md") {
		t.Fatalf("pulse = %v, want the newest %d without the oldest write", want, pulseCap)
	}
	live.record(writes[0])
	if slices.Contains(pulsePaths(live.visible(hostIndex{})), "hub.example.org/0.md") {
		t.Error("a replayed write older than every listed one was listed")
	}
}

// The pulse dates a write by the world's stamp, and by when the room heard
// it only when the world sent none.
func TestPulseDatesByTheWorldsStamp(t *testing.T) {
	ctx := port.WithReader(t.Context(), "a")
	svc := newTestService(fakeGateway{worlds: []domain.WorldInfo{{Name: "team-a"}}}, fakeRenderer{})
	stamped := time.Date(2026, 12, 3, 13, 50, 7, 0, time.UTC)
	before := time.Now()
	svc.FollowChanges(ctx, fakeFeed{
		{World: "team-a", Path: "/old.md", Op: "publish", At: stamped},
		{World: "team-a", Path: "/unstamped.md", Op: "publish"},
	})
	got, err := svc.Pulse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Path != "/unstamped.md" || got[0].At.Before(before) || !got[1].At.Equal(stamped) {
		t.Fatalf("pulse = %+v, want the unstamped write at the time heard, then old.md at its stamp", got)
	}
}

// Writes heard in one microsecond, as a backlog replay can be, still get
// distinct cursors in the order heard, so the live graph streams each.
func TestPulseLogHeardIsDistinct(t *testing.T) {
	var l pulseLog
	heard := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	for _, path := range []string{"/a.md", "/b.md", "/c.md"} {
		l.record(domain.Pulse{World: "h.example.org", Path: path, Op: "publish", At: heard, Heard: heard})
	}
	got := l.visible(hostIndex{})
	slices.SortFunc(got, func(a, b domain.Pulse) int { return a.Heard.Compare(b.Heard) })
	for i := 1; i < len(got); i++ {
		if got[i].Heard.UnixMicro() <= got[i-1].Heard.UnixMicro() {
			t.Fatalf("heard %v then %v: cursors not distinct", got[i-1].Heard, got[i].Heard)
		}
	}
	if paths := pulsePaths(got); !slices.Equal(paths, []string{"h.example.org/a.md", "h.example.org/b.md", "h.example.org/c.md"}) {
		t.Errorf("cursor order %v, want the order heard", paths)
	}
}
