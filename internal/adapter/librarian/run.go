package librarian

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	nibagent "github.com/latebit-io/nib/agent"
	nibevent "github.com/latebit-io/nib/agent/event"
)

// run is one ask's working state: the trace and sources its exchange will
// record, and the replay log its subscriptions read. Tools and the provider's
// retry narration write from nib's goroutines while the translator and the
// subscriptions read, hence the mutex.
type run struct {
	id       string
	question string
	started  time.Time
	grace    time.Duration
	cancel   context.CancelCauseFunc // ends the run; set before the run is published

	// The translator's alone: the latest message settled, as the model wrote
	// it, and the bytes of thinking kept from the reader so far.
	settled string
	hidden  int

	mu      sync.Mutex
	steps   []domain.LibrarianStep
	results map[string][]domain.Ref // tool call ID → addresses awaiting ToolEnd
	sources []domain.LibrarianSource

	// log holds every published event but tokens; message is the message
	// streaming now, and messages counts completed ones so a subscription
	// knows when its offset into message went stale.
	log      []domain.LibrarianEvent
	message  strings.Builder
	messages int
	done     bool
	stopped  bool
	changed  chan struct{} // closed and replaced on every change
	attached int           // live subscriptions
	abandon  *time.Timer   // the grace countdown while nobody is attached
}

func newRun(id, question string, started time.Time, grace time.Duration) *run {
	return &run{id: id, question: question, started: started, grace: grace, changed: make(chan struct{})}
}

type runKey struct{}

// withRun carries the run to the tools: nib hands each Execute the run's ctx.
func withRun(ctx context.Context, r *run) context.Context {
	return context.WithValue(ctx, runKey{}, r)
}

// runFrom returns the run a tool call belongs to; nil outside a run.
func runFrom(ctx context.Context) *run {
	r, _ := ctx.Value(runKey{}).(*run)
	return r
}

// trace publishes step and returns its one-based place in this exchange.
func (r *run) trace(step domain.LibrarianStep) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, step)
	r.log = append(r.log, step.TraceEvent())
	r.changedLocked()
	return len(r.steps)
}

// notice traces a line of plain text, one that names no document.
func (r *run) notice(text string) {
	r.trace(domain.LibrarianStep{Text: text})
}

// addSource records an opened document once, however often it was opened.
func (r *run) addSource(src domain.LibrarianSource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, have := range r.sources {
		if have.Ref == src.Ref {
			return
		}
	}
	r.sources = append(r.sources, src)
}

// Sources are unique per document, but only a matching ToolEnd confirms
// the particular section this step asked for. Parallel calls can finish
// in either order, even when they share a source.
func (r *run) confirmOpen(at int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if at < 1 || at > len(r.steps) {
		return
	}
	step := &r.steps[at-1]
	for _, src := range r.sources {
		if src.Ref == step.Ref {
			step.Visit.Read = true
			r.log = append(r.log, domain.LibrarianEvent{
				Kind: domain.LibrarianSourceOpened, Text: src.Title, Ref: src.Ref, ReadStep: at,
			})
			r.changedLocked()
			return
		}
	}
}

// exchange is the run as the transcript keeps it, owning its own slices.
// stopped says the reader ended it.
func (r *run) exchange(answer string, stopped bool) domain.LibrarianExchange {
	r.mu.Lock()
	defer r.mu.Unlock()
	return domain.LibrarianExchange{
		Question: r.question,
		Answer:   answer,
		Steps:    slices.Clone(r.steps),
		Sources:  slices.Clone(r.sources),
		Stopped:  stopped,
	}
}

// publish hands ev to every subscription: a token extends the message in
// progress, anything else joins the log.
func (r *run) publish(ev domain.LibrarianEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ev.Kind == domain.LibrarianToken {
		r.message.WriteString(ev.Text)
	} else {
		r.log = append(r.log, ev)
	}
	r.changedLocked()
}

const thinkOpen, thinkClose = "<think>", "</think>"

// answerText is message without the block of thinking some models put in
// front of their answer: "" while that is all there is, even part of its tag.
func answerText(message string) string {
	text := strings.TrimSpace(message)
	if !strings.HasPrefix(text, thinkOpen) && !strings.HasPrefix(thinkOpen, text) {
		return message
	}
	_, answer, _ := strings.Cut(text, thinkClose)
	return strings.TrimSpace(answer)
}

// completeMessage ends the message in progress: content is its authoritative
// text, logged as an answer when it says anything to the reader.
func (r *run) completeMessage(content string) {
	answer := answerText(content)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hidden += len(content) - len(answer)
	if content != "" {
		r.settled = content
	}
	if answer == "" && r.message.Len() == 0 {
		return // nothing streamed, nothing to settle
	}
	if answer != "" {
		r.log = append(r.log, domain.LibrarianEvent{Kind: domain.LibrarianAnswer, Text: answer})
	}
	r.message.Reset()
	r.messages++
	r.changedLocked()
}

// lastAnswer is the text of the latest answer logged, "" before any.
func (r *run) lastAnswer() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range slices.Backward(r.log) {
		if ev.Kind == domain.LibrarianAnswer {
			return ev.Text
		}
	}
	return ""
}

// finish marks the run done: subscriptions deliver LibrarianDone and close.
func (r *run) finish(stopped bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	r.stopped = stopped
	r.stopAbandonLocked()
	r.changedLocked()
}

func (r *run) changedLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *run) stopAbandonLocked() {
	if r.abandon != nil {
		r.abandon.Stop()
		r.abandon = nil
	}
}

// subscribe streams the run into a new channel: the log so far, the message
// in progress as one token, then live changes until done or ctx ends. Each
// subscription reads at its own pace, so none holds up the run.
func (r *run) subscribe(ctx context.Context) <-chan domain.LibrarianEvent {
	out := make(chan domain.LibrarianEvent, outBufferSize)
	r.attach()
	go func() {
		defer close(out)
		defer r.detach()
		var cursor, offset, messages int
		var batch []domain.LibrarianEvent
		for {
			r.mu.Lock()
			// Copied, never aliased: appending the tail must not write into
			// the log's spare capacity.
			batch = latestAnswerOnly(append(batch[:0], r.log[cursor:]...))
			cursor = len(r.log)
			if messages != r.messages {
				messages, offset = r.messages, 0
			}
			if text := answerText(r.message.String()); len(text) > offset {
				batch = append(batch, domain.LibrarianEvent{Kind: domain.LibrarianToken, Text: text[offset:]})
				offset = len(text)
			}
			done, changed := r.done, r.changed
			if done {
				batch = append(batch, domain.LibrarianEvent{Kind: domain.LibrarianDone, Stopped: r.stopped})
			}
			r.mu.Unlock()
			for _, ev := range batch {
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
			if done {
				return
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// latestAnswerOnly drops each answer a later one in batch supersedes: the
// reader only ever sees the latest, so a replay renders it once.
func latestAnswerOnly(batch []domain.LibrarianEvent) []domain.LibrarianEvent {
	last := -1
	for i, ev := range batch {
		if ev.Kind == domain.LibrarianAnswer {
			last = i
		}
	}
	kept := batch[:0]
	for i, ev := range batch {
		if ev.Kind != domain.LibrarianAnswer || i == last {
			kept = append(kept, ev)
		}
	}
	return kept
}

// attach counts a subscription and calls off any abandon countdown.
func (r *run) attach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attached++
	r.stopAbandonLocked()
}

// detach drops a subscription; with none left on a live run the grace
// countdown starts, ending the run unless someone attaches first.
func (r *run) detach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attached--
	if r.attached > 0 || r.done {
		return
	}
	r.abandon = time.AfterFunc(r.grace, func() { r.cancel(nil) })
}

// translate drains one run's nib events into its log and owns its end:
// AgentEnd records the exchange and finish releases the subscriptions.
func (l *Librarian) translate(conv *conversation, current *run) {
	defer current.cancel(nil)
	defer l.release(conv, current) // frees the slot should the loop ever exit early

	var path retrievalPath
	for ev := range conv.events {
		switch e := ev.(type) {
		case nibevent.TurnStart:
			path.nextRound()
		case nibevent.MessageStart:
			current.completeMessage("") // whatever streamed before is over
		case nibevent.MessageUpdate:
			current.publish(domain.LibrarianEvent{Kind: domain.LibrarianToken, Text: e.Delta})
		case nibevent.MessageEnd:
			// The authoritative full message — deltas are droppable under
			// backpressure (nib's contract); consumers reconcile on this.
			current.completeMessage(e.Message.Content)
		case nibevent.ToolStart:
			path.start(current, e, l.describe(e.Name, e.Args))
		case nibevent.ToolEnd:
			path.end(current, e)
		case nibevent.MaxTurnsReached:
			current.notice(fmt.Sprintf("stopped at the turn cap (%d turns) — answering with what I have", e.Turns))
		case nibevent.Error:
			current.publish(domain.LibrarianEvent{Kind: domain.LibrarianError, Text: e.Err})
		case nibevent.AgentEnd:
			// FinalText is the latest message with text. One that broke off
			// got no MessageEnd: settle it here, or subscriptions keep only
			// the droppable tokens of it.
			if e.FinalText != current.settled {
				current.completeMessage(e.FinalText)
			}
			// What the reader was last shown, so a reload shows the same;
			// cloned so it does not pin nib's builder.
			answer := strings.Clone(current.lastAnswer())
			outcome, note := endOutcome(e)
			if note != "" {
				current.notice(note)
			}
			// The exchange is all a later ask needs: drop the agent's copy of
			// the transcript, tool results included, while it sits idle.
			if err := conv.agent.ReplaceMessages(nil); err != nil {
				l.cfg.Logger.Warn("librarian: release transcript", "conversation", conversationTag(conv.key), "err", err)
			}
			l.mu.Lock()
			conv.exchanges = append(conv.exchanges, current.exchange(answer, outcome == outcomeStopped))
			conv.lastAskID = current.id
			l.releaseLocked(conv, current)
			l.mu.Unlock()
			l.cfg.Logger.Info("librarian ask",
				"conversation", conversationTag(conv.key), "outcome", outcome,
				"turns", e.Usage.Turns, "tool_calls", e.Usage.ToolCalls, "failed_calls", path.failed,
				"thinking_bytes", current.hidden,
				"prompt_tokens", e.Usage.PromptTokens, "completion_tokens", e.Usage.CompletionTokens,
				"cached_tokens", e.Usage.CachedTokens, "cache_write_tokens", e.Usage.CacheWriteTokens,
				"duration_ms", l.now().Sub(current.started).Milliseconds())
			current.finish(outcome == outcomeStopped)
			return
		}
	}
}

// outcomeStopped is the usage line's word for a run its reader ended.
const outcomeStopped = "stopped"

// endOutcome names how the run ended for the usage line, with the word a
// reader is owed about it, if any. An aborted run's Err is the cause its ctx
// was cancelled with; a bare cancel is the grace countdown's.
func endOutcome(end nibevent.AgentEnd) (outcome, note string) {
	switch {
	case end.Reason == nibevent.EndCompleted:
		return "answered", ""
	case end.Reason == nibevent.EndMaxTurns:
		return "capped", ""
	case end.Reason != nibevent.EndAborted:
		return string(end.Reason), "" // error, truncated
	case errors.Is(end.Err, nibagent.ErrAborted):
		return outcomeStopped, "stopped at your request"
	case errors.Is(end.Err, context.DeadlineExceeded):
		return "timed out", "stopped: this answer ran past its time limit"
	}
	return "abandoned", ""
}

// release frees the conversation's run slot if r still holds it.
func (l *Librarian) release(conv *conversation, r *run) {
	l.mu.Lock()
	l.releaseLocked(conv, r)
	l.mu.Unlock()
}

// releaseLocked frees the slot only if r still holds it: a later ask may
// already have taken the slot this run gave up.
func (l *Librarian) releaseLocked(conv *conversation, r *run) {
	if conv.run == r {
		conv.run = nil
	}
}

// conversationTag correlates a conversation's log lines without logging its
// key, which is the reader's session id.
func conversationTag(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:6])
}

// firstLine truncates multi-line tool errors to their first line for the
// margin-sized trace.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
