package librarian

import (
	"context"
	"fmt"
	"strings"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	nibagent "github.com/latebit-io/nib/agent"
	"github.com/latebit-io/nib/ai/llm"
)

const (
	// mapClusterDocs is how many leading documents a cluster shows the model;
	// the rest are a count, the way the world map draws a "+N more" bubble.
	mapClusterDocs = 6
	// mapMaxEdges bounds the link list; a dense world would otherwise flood a turn.
	mapMaxEdges = 40
)

// worldMapper is the slice of port.MapService the map tool reads: the last
// assembled map, built live only on a miss — the unfocused-pane read policy.
type worldMapper interface {
	WorldMapCached(ctx context.Context, world string) (domain.WorldMap, error)
}

// mapTool describes a world's shape: its directory clusters with their
// leading documents, and the links observed among the mapped documents.
type mapTool struct {
	maps         worldMapper
	defaultWorld string
}

type mapArgs struct {
	World string `json:"world"`
}

func (t *mapTool) Definition() llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.FunctionDef{
		Name:        "map",
		Description: "Map a world: its directory clusters with their leading documents, and the links among the mapped documents. Use it to see how a world hangs together; worlds lists the worlds to map, links traces one document's neighbors.",
		Parameters: llm.FunctionParams{Type: "object", Properties: map[string]llm.FunctionParam{
			"world": {Type: "string", Description: "world to map (default: the reading room's default world)"},
		}},
	}}
}

// world decodes the call's world, falling back to the room's default.
func (t *mapTool) world(args string) (string, error) {
	var in mapArgs
	if err := decodeArgs(args, &in); err != nil {
		return "", err
	}
	if w := strings.TrimSpace(in.World); w != "" {
		return w, nil
	}
	return t.defaultWorld, nil
}

func (t *mapTool) step(args string) domain.LibrarianStep {
	world, err := t.world(args)
	if err != nil {
		return domain.LibrarianStep{}
	}
	return domain.LibrarianStep{Text: "mapped world " + world, Visit: domain.LibrarianVisit{Subject: world}}
}

func (t *mapTool) Execute(ctx context.Context, call llm.ToolCall) nibagent.ToolResult {
	world, err := t.world(call.Function.Arguments)
	if err != nil {
		return errResult(err)
	}
	wm, err := t.maps.WorldMapCached(ctx, world)
	if err != nil {
		return errResult(err)
	}
	if wm.Unreadable {
		return errResult(fmt.Errorf("map: the catalog of world %s is unreadable", world))
	}
	mapped := 0
	for _, cl := range wm.Clusters {
		mapped += len(cl.Docs)
	}
	if mapped == 0 {
		return nibagent.ToolResult{Content: fmt.Sprintf("World %s holds no documents.\n", world)}
	}

	var b strings.Builder
	var refs []domain.Ref
	count, atLeast := wm.DocCount(mapped)
	plus := ""
	if atLeast {
		plus = "+"
	}
	fmt.Fprintf(&b, "world %s — %d%s documents", world, count, plus)
	if atLeast || count > mapped {
		fmt.Fprintf(&b, "; the top %d", mapped)
	}
	fmt.Fprintf(&b, " in %d clusters\n", len(wm.Clusters))
	for _, cl := range wm.Clusters {
		name := cl.Dir + "/"
		if cl.Dir == "" {
			name = "(root)"
		}
		fmt.Fprintf(&b, "%s (%d):\n", name, len(cl.Docs))
		shown := cl.Docs[:min(len(cl.Docs), mapClusterDocs)]
		refs = writeFloorDocs(&b, world, shown, refs)
		if rest := len(cl.Docs) - len(shown); rest > 0 {
			fmt.Fprintf(&b, "  +%d more under %s\n", rest, domain.EscapePath(cl.ListPath))
		}
	}
	if len(wm.Edges) > 0 {
		b.WriteString("links among the mapped documents:\n")
		for _, e := range wm.Edges[:min(len(wm.Edges), mapMaxEdges)] {
			refs = append(refs, domain.Ref{World: world, Path: e.From.Path}, domain.Ref{World: world, Path: e.To.Path})
			fmt.Fprintf(&b, "  %s -> %s\n", domain.EscapePath(e.From.Path), domain.EscapePath(e.To.Path))
		}
		if rest := len(wm.Edges) - mapMaxEdges; rest > 0 {
			fmt.Fprintf(&b, "  +%d more links\n", rest)
		}
	}
	returned(ctx, call.ID, refs)
	return nibagent.ToolResult{Content: b.String()}
}
