package librarian

import (
	"context"
	"maps"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	nibevent "github.com/latebit-io/nib/agent/event"
)

// A tool records only the addresses it actually returned. Keep these inside
// this ask, out of the transcript and the browser. Tools run concurrently.
func returned(ctx context.Context, id string, refs []domain.Ref) {
	r := runFrom(ctx)
	if r == nil || id == "" || len(refs) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.results == nil {
		r.results = make(map[string][]domain.Ref)
	}
	r.results[id] = refs
}

func (r *run) takeResults(id string) []domain.Ref {
	r.mu.Lock()
	defer r.mu.Unlock()
	refs := r.results[id]
	delete(r.results, id)
	return refs
}

// Only the translator touches the path. Siblings share the same snapshot:
// a fast tool finishing first cannot be the origin of a parallel call.
type retrievalPath struct {
	round   int
	starts  map[string]int
	prior   map[domain.Ref]int
	pending map[domain.Ref]int
	failed  int // calls that returned an error, for the usage line
}

func (p *retrievalPath) nextRound() {
	p.round++
	if p.round == 1 {
		p.starts = make(map[string]int)
		p.prior = make(map[domain.Ref]int)
		p.pending = make(map[domain.Ref]int)
	}
	maps.Copy(p.prior, p.pending)
	clear(p.pending)
	clear(p.starts)
}

func resultKey(ref domain.Ref) domain.Ref {
	ref.World = domain.WorldKey(ref.World)
	return ref
}

func (p *retrievalPath) start(r *run, e nibevent.ToolStart, step domain.LibrarianStep) {
	step.Visit.Tool = e.Name
	step.Visit.Round = p.round
	step.Visit.From = p.prior[resultKey(step.Ref)]
	p.starts[e.CallID] = r.trace(step)
}

func (p *retrievalPath) end(r *run, e nibevent.ToolEnd) {
	at := p.starts[e.CallID]
	refs := r.takeResults(e.CallID)
	if e.IsError {
		p.failed++
		r.trace(domain.LibrarianStep{Text: "⚠ " + firstLine(e.Result), Visit: domain.LibrarianVisit{FailedStep: at}})
		return
	}
	if e.Name == "open" && len(refs) > 0 {
		r.confirmOpen(at)
	}
	for _, ref := range refs {
		key := resultKey(ref)
		// Match the most recent result in transcript order, even if the
		// calls finished out of order.
		p.pending[key] = max(p.pending[key], at)
	}
}
