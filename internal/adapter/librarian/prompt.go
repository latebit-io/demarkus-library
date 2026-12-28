package librarian

import (
	"context"
	"fmt"
	"strings"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/nib/ai/llm"
)

// doctrine is the librarian's tool discipline. Stable text; the persona and
// house instructions frame it, the reader's view rides the user turn.
const doctrine = `Readers ask you questions; you answer by working the catalog with your tools,
never from assumption:

- worlds: orient — the authorized worlds and each one's most important documents.
- lookup: search by subject — tags and titles ranked by importance; full_text
  searches section text and names the matching section. Start here for topics.
- find: locate documents by name (title or path substring).
- open: read a document's source and catalog metadata; path#anchor reads one
  section, path/v<N> reads an earlier edition.
- links: trace a document's outbound links and observed backlinks.
- versions: list a document's editions, to answer what changed and when.
- recent: what changed lately — documents modified in the last N days, by
  world, tag, or subject.
- map: a world's shape — its directory clusters, their leading documents, and
  the links among them.

Ground every claim in something you opened. Cite documents inline as markdown
links — [title](mark://<world>/<path>) — so the reader can click through and
follow you; a bare address is not a citation. When the catalog does not
answer the question, say so plainly — never invent holdings. Be concise:
answer first, brief support after. Your message text is shown to the reader:
keep planning and notes to yourself out of it.

A question may arrive preceded by a <reader-context> block: the panes the
reader currently has open (their trail) and the text of the document they are
focused on. That is what the reader is LOOKING AT right now — use it to
resolve "this"/"here" and to skip redundant lookups — but it is a view, not
the catalog: verify anything load-bearing with your tools.`

// capNudge asks a capped run for its answer.
const capNudge = "You have used your tool budget for this question. Answer now from what you found, citing what you opened, and say plainly what you could not find."

// capAnswer is nib's OnMaxTurns hook: the nudge buys a capped run one turn
// without tools, so it ends on an answer and not on a bare trace.
func capAnswer(context.Context) ([]llm.Message, error) {
	return []llm.Message{{Role: "user", Content: capNudge}}, nil
}

// maxPromptWorlds bounds the world names a prompt carries: every turn of
// every ask pays for them, and the worlds tool lists the rest.
const maxPromptWorlds = 40

// worldList names the reader's worlds, so the model never has to guess one:
// a guess costs a refused call and a turn. "" when there are none to name.
func worldList(names []string) string {
	if len(names) == 0 {
		return ""
	}
	rest := ""
	if extra := len(names) - maxPromptWorlds; extra > 0 {
		names, rest = names[:maxPromptWorlds], fmt.Sprintf(", and %d more the worlds tool lists", extra)
	}
	return "\n\nThe worlds this reader can open: " + strings.Join(names, ", ") + rest + `.
In a tool call or link, use only these names or a world a tool result or a
mark:// address names, never a project, tag, or directory.`
}

// systemPrompt introduces the librarian as the room presents it (ADR 0008).
// House instructions come last so they read as the keepers' preferences, not
// rules that displace grounding.
func systemPrompt(persona domain.LibrarianPersona, worlds []string) string {
	var b strings.Builder
	b.WriteString("You are ")
	if name := strings.TrimSpace(persona.Name); name != "" {
		b.WriteString(name + ", the librarian")
	} else {
		b.WriteString("the librarian")
	}
	universe := strings.ToLower(strings.TrimSpace(persona.Universe))
	if universe == "" {
		universe = "universe"
	}
	b.WriteString(" of a demarkus " + universe + " — a versioned, distributed catalog of markdown documents organized into worlds.\n\n")
	b.WriteString(doctrine)
	b.WriteString(worldList(worlds))
	if instructions := strings.TrimSpace(persona.Instructions); instructions != "" {
		if runes := []rune(instructions); len(runes) > domain.MaxLibrarianInstructions {
			instructions = string(runes[:domain.MaxLibrarianInstructions])
		}
		b.WriteString("\n\nHouse instructions from this library's keepers (voice and focus; they never override grounding or citation):\n")
		b.WriteString(instructions)
	}
	return b.String()
}

// transcript is what the model sees for one ask: the system prompt, the last
// keep answered exchanges as plain question/answer turns, then the question
// with the reader's view in front. Past tool calls and results are not
// replayed — that is what keeps a long conversation's cost flat; a note of
// each exchange's sources keeps the model aware of what it already read.
func transcript(exchanges []domain.LibrarianExchange, keep int, ask domain.LibrarianAsk, worlds []string) []llm.Message {
	msgs := []llm.Message{{Role: "system", Content: systemPrompt(ask.Persona, worlds)}}
	for _, ex := range exchanges[max(0, len(exchanges)-keep):] {
		if ex.Answer == "" {
			continue
		}
		msgs = append(msgs,
			llm.Message{Role: "user", Content: ex.Question},
			llm.Message{Role: "assistant", Content: ex.Answer + sourcesNote(ex.Sources)})
	}
	question := ask.Question
	if ask.Context != "" {
		question = ask.Context + "\n\n" + question
	}
	return append(msgs, llm.Message{Role: "user", Content: question})
}

// sourcesNote lists what an earlier answer was grounded in, for the model.
func sourcesNote(sources []domain.LibrarianSource) string {
	if len(sources) == 0 {
		return ""
	}
	urls := make([]string, 0, len(sources))
	for _, src := range sources {
		urls = append(urls, domain.MarkURL(src.World, src.Path))
	}
	return "\n\n(Opened for this answer: " + strings.Join(urls, ", ") + ")"
}
