package broker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/latebit-io/demarkus-library/internal/adapter/bearer"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// fakeCaller scripts one tool response and records what the gateway sent.
type fakeCaller struct {
	text      string
	isToolErr bool
	err       error

	gotToken string
	gotTool  string
	gotArgs  map[string]any
}

func (f *fakeCaller) callTool(_ context.Context, token, tool string, args map[string]any) (text string, isToolError bool, err error) {
	f.gotToken, f.gotTool, f.gotArgs = token, tool, args
	return f.text, f.isToolErr, f.err
}

func authedCtx(t *testing.T) context.Context {
	t.Helper()
	return bearer.WithToken(t.Context(), "tok-123")
}

func TestFetchParsesResult(t *testing.T) {
	fc := &fakeCaller{text: "status: ok\nversion: 3\ntitle: Hello\n\n# Hello\n\nbody text"}
	g := &Gateway{caller: fc}

	raw, err := g.Fetch(authedCtx(t), "soul", "/index.md")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if fc.gotToken != "tok-123" {
		t.Errorf("token = %q", fc.gotToken)
	}
	if fc.gotTool != "mark_fetch" {
		t.Errorf("tool = %q", fc.gotTool)
	}
	if got := fc.gotArgs["url"]; got != "mark://soul/index.md" {
		t.Errorf("url arg = %v", got)
	}
	if raw.Source != "soul" || raw.Path != "/index.md" {
		t.Errorf("raw = %+v", raw)
	}
	// Body must survive intact, including its own blank lines.
	if raw.Body != "# Hello\n\nbody text" {
		t.Errorf("body = %q", raw.Body)
	}
	if raw.Metadata["version"] != "3" || raw.Metadata["title"] != "Hello" {
		t.Errorf("metadata = %v", raw.Metadata)
	}
}

func TestFetchPinnedKnowledgeCredits(t *testing.T) {
	fc := &fakeCaller{text: `status: ok
version: 4
modified: 2026-12-01T10:45:03Z
agent: notebook
user: mira+docs@example.org

# Guide
user: another@example.org`}
	g := &Gateway{caller: fc}
	raw, err := g.Fetch(authedCtx(t), "team", "/guide.md/v4")
	if err != nil {
		t.Fatal(err)
	}
	if fc.gotTool != "mark_fetch" || fc.gotArgs["url"] != "mark://team/guide.md/v4" ||
		fc.gotArgs["verbose"] != true || fc.gotArgs["force"] != true || fc.gotToken != "tok-123" {
		t.Fatalf("pinned read = %s %v", fc.gotTool, fc.gotArgs)
	}
	if raw.Metadata["version"] != "4" || raw.Metadata["user"] != "mira+docs@example.org" || raw.Metadata["agent"] != "notebook" {
		t.Errorf("pinned credits = %v", raw.Metadata)
	}
}

func TestVerbsAndArgs(t *testing.T) {
	cases := []struct {
		name     string
		call     func(g *Gateway, ctx context.Context) (domain.RawDocument, error)
		wantTool string
		wantURL  string
	}{
		{"List", func(g *Gateway, ctx context.Context) (domain.RawDocument, error) {
			return g.List(ctx, "soul", "/plans/")
		},
			"mark_list", "mark://soul/plans/"},
		{"Versions", func(g *Gateway, ctx context.Context) (domain.RawDocument, error) {
			return g.Versions(ctx, "soul", "/x.md")
		},
			"mark_versions", "mark://soul/x.md"},
		{"Lookup", func(g *Gateway, ctx context.Context) (domain.RawDocument, error) {
			return g.Lookup(ctx, "soul", domain.LookupQuery{Scope: "/", Query: "hex"})
		},
			"mark_lookup", "mark://soul/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeCaller{text: "status: ok\n\nbody"}
			g := &Gateway{caller: fc}
			if _, err := tc.call(g, authedCtx(t)); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if fc.gotTool != tc.wantTool {
				t.Errorf("tool = %q, want %q", fc.gotTool, tc.wantTool)
			}
			if got := fc.gotArgs["url"]; got != tc.wantURL {
				t.Errorf("url = %v, want %q", got, tc.wantURL)
			}
		})
	}

	// Lookup carries the query argument too; the empty filter is omitted
	// entirely so the broker applies its own default.
	fc := &fakeCaller{text: "status: ok\n\nbody"}
	g := &Gateway{caller: fc}
	if _, err := g.Lookup(authedCtx(t), "soul", domain.LookupQuery{Scope: "/", Query: "hexagonal"}); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got := fc.gotArgs["query"]; got != "hexagonal" {
		t.Errorf("query arg = %v", got)
	}
	if _, present := fc.gotArgs["filter"]; present {
		t.Errorf("empty filter must be omitted, got %v", fc.gotArgs["filter"])
	}
	if _, present := fc.gotArgs["limit"]; present {
		t.Errorf("zero limit must be omitted (server default), got %v", fc.gotArgs["limit"])
	}

	// A non-empty filter and a positive limit ride along (tag pages: tag=<tag>;
	// the match-all index/map callers cap the catalog explicitly).
	fc = &fakeCaller{text: "status: ok\n\nbody"}
	g = &Gateway{caller: fc}
	if _, err := g.Lookup(authedCtx(t), "soul", domain.LookupQuery{Scope: "/", Query: "adr", Filter: "tag=adr", Limit: 500}); err != nil {
		t.Fatalf("Lookup with filter: %v", err)
	}
	if got := fc.gotArgs["filter"]; got != "tag=adr" {
		t.Errorf("filter arg = %v, want tag=adr", got)
	}
	if got := fc.gotArgs["limit"]; got != 500 {
		t.Errorf("limit arg = %v, want 500", got)
	}
	if got := fc.gotArgs["verbose"]; got != true {
		t.Errorf("verbose arg = %v, want every tag asked for", got)
	}
	if _, present := fc.gotArgs["match"]; present {
		t.Errorf("empty match must be omitted (catalog mode), got %v", fc.gotArgs["match"])
	}

	// Body match rides along for both the per-world and the universe lookup.
	for _, lookup := range []func(*Gateway) error{
		func(g *Gateway) error {
			_, err := g.Lookup(authedCtx(t), "soul", domain.LookupQuery{Scope: "/", Query: "sysctl", Match: domain.MatchBody})
			return err
		},
		func(g *Gateway) error {
			_, err := g.LookupAll(authedCtx(t), domain.LookupQuery{Scope: "/", Query: "sysctl", Match: domain.MatchBody})
			return err
		},
	} {
		fc = &fakeCaller{text: "status: ok\nmatch: body\n\nbody"}
		if err := lookup(&Gateway{caller: fc}); err != nil {
			t.Fatalf("body lookup: %v", err)
		}
		if got := fc.gotArgs["match"]; got != domain.MatchBody {
			t.Errorf("%s match arg = %v, want body", fc.gotTool, got)
		}
	}
}

func TestLookupAllBuildsArgsAndAcceptsPartial(t *testing.T) {
	fc := &fakeCaller{text: "status: partial\nworlds: 3\nfailed: 1\n\n| Path | Importance | Title | Tags |\n|---|---|---|---|\n| mark://root/index.md | 0.90 | Root | hub |"}
	g := &Gateway{caller: fc}

	raw, err := g.LookupAll(authedCtx(t), domain.LookupQuery{Scope: "/docs/", Query: "architecture", Filter: "tag=guide", Limit: 250})
	if err != nil {
		t.Fatalf("LookupAll: %v", err)
	}
	if fc.gotTool != "mark_lookup_all" {
		t.Errorf("tool = %q, want mark_lookup_all", fc.gotTool)
	}
	if fc.gotArgs["scope"] != "/docs/" || fc.gotArgs["query"] != "architecture" || fc.gotArgs["verbose"] != true ||
		fc.gotArgs["filter"] != "tag=guide" || fc.gotArgs["limit"] != 250 {
		t.Errorf("args = %#v", fc.gotArgs)
	}
	if _, ok := fc.gotArgs["url"]; ok {
		t.Errorf("LookupAll sent world URL: %#v", fc.gotArgs)
	}
	if raw.Metadata["status"] != "partial" || raw.Metadata["failed"] != "1" {
		t.Errorf("metadata = %#v", raw.Metadata)
	}
	if !strings.Contains(raw.Body, "mark://root/index.md") {
		t.Errorf("body = %q", raw.Body)
	}
}

func TestPartialStatusRejectedOutsideLookupAll(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{text: "status: partial\n\nbody"}}
	if _, err := g.Fetch(authedCtx(t), "root", "/index.md"); err == nil {
		t.Fatal("Fetch accepted partial status")
	}
}

func TestStatusMapping(t *testing.T) {
	cases := []struct {
		status string
		want   error
	}{
		{"not-found", domain.ErrNotFound},
		{"archived", domain.ErrArchived},
		{"unauthorized", domain.ErrUnauthorized},
		{"not-permitted", domain.ErrUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			fc := &fakeCaller{text: "status: " + tc.status + "\n"}
			g := &Gateway{caller: fc}
			if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}

	// The broker maps the two absences the same way the direct gateway does:
	// archived is a kind of absent, and absent is never reported as archived.
	t.Run("archived is also absent", func(t *testing.T) {
		g := &Gateway{caller: &fakeCaller{text: "status: archived\n"}}
		if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("archived must still satisfy ErrNotFound, got %v", err)
		}
	})
	t.Run("missing is not archived", func(t *testing.T) {
		g := &Gateway{caller: &fakeCaller{text: "status: not-found\n"}}
		if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); errors.Is(err, domain.ErrArchived) {
			t.Error("a missing document must not report as archived")
		}
	})

	// Unknown status is an explicit failure, not a silent empty document.
	fc := &fakeCaller{text: "status: weird\n"}
	g := &Gateway{caller: fc}
	if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); err == nil {
		t.Error("unknown status accepted")
	}
}

func TestNoBearerIsUnauthorized(t *testing.T) {
	fc := &fakeCaller{}
	g := &Gateway{caller: fc}
	if _, err := g.Fetch(t.Context(), "soul", "/x.md"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
	if fc.gotTool != "" {
		t.Error("gateway called the broker without a bearer")
	}
}

func TestToolErrorMapping(t *testing.T) {
	// Broker-level isError payloads (toolErrorFor).
	fc := &fakeCaller{text: `not authorized for world "soul"`, isToolErr: true}
	g := &Gateway{caller: fc}
	if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}

	fc = &fakeCaller{text: "fetch failed: world dial timeout", isToolErr: true}
	g = &Gateway{caller: fc}
	_, err := g.Fetch(authedCtx(t), "soul", "/x.md")
	if err == nil || errors.Is(err, domain.ErrUnauthorized) || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want generic broker error", err)
	}
}

func TestTransportAuthRejection(t *testing.T) {
	// gatewayAuth 401s surface from mcp-go as the typed
	// transport.ErrUnauthorized sentinel (possibly wrapped); they must
	// become ErrUnauthorized (login redirect), not a 502.
	fc := &fakeCaller{err: fmt.Errorf("initialize: %w", transport.ErrUnauthorized)}
	g := &Gateway{caller: fc}
	if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}

	// A non-auth transport failure must NOT redirect to login — including
	// messages that merely contain 401-ish substrings (e.g. port 4010).
	fc = &fakeCaller{err: errors.New("dial tcp 10.0.0.1:4010: connection refused")}
	g = &Gateway{caller: fc}
	if _, err := g.Fetch(authedCtx(t), "soul", "/x.md"); errors.Is(err, domain.ErrUnauthorized) {
		t.Error("transport failure misread as auth rejection")
	}
}

// mcpTestServer is a real mcp-go StreamableHTTPServer — the same server type
// the broker wraps — behind a bearer-checking gate mirroring gatewayAuth. It
// counts session handshakes and can be "restarted" (fresh server-side
// session state) to exercise the pool's rebuild path.
type mcpTestServer struct {
	ts *httptest.Server

	mu         sync.Mutex
	streamable *mcpserver.StreamableHTTPServer
	handshakes int  // server/discover, or initialize on the pre-2026 protocol
	failNext   bool // 404 the next tools/call once (simulated session loss)
}

func newMCPTestServer(t *testing.T) *mcpTestServer {
	t.Helper()
	m := &mcpTestServer{}
	m.restart()

	gate := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-token" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		m.mu.Lock()
		if bytes.Contains(body, []byte(`"method":"server/discover"`)) || bytes.Contains(body, []byte(`"method":"initialize"`)) {
			m.handshakes++
		}
		if m.failNext && bytes.Contains(body, []byte(`"method":"tools/call"`)) {
			m.failNext = false
			m.mu.Unlock()
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		streamable := m.streamable
		m.mu.Unlock()
		streamable.ServeHTTP(w, r)
	})
	m.ts = httptest.NewServer(gate)
	t.Cleanup(m.ts.Close)
	return m
}

// restart swaps in a fresh streamable server: all session ids the client
// holds become unknown, exactly as after a broker redeploy.
func (m *mcpTestServer) restart() {
	srv := mcpserver.NewMCPServer("test-broker", "0.0.1", mcpserver.WithToolCapabilities(false))
	srv.AddTool(
		mcp.NewTool("mark_fetch", mcp.WithString("url", mcp.Required())),
		func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			url, _ := req.RequireString("url")
			if url != "mark://soul/index.md" {
				return mcp.NewToolResultError("unexpected url: " + url), nil
			}
			return mcp.NewToolResultText("status: ok\ntitle: Soul\n\n# Soul hub"), nil
		},
	)
	srv.AddTool(mcp.NewTool("mark_worlds"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("| world | url |\n|---|---|\n| root | mark://root/ |\n| soul | mark://soul/ |"), nil
	})
	m.mu.Lock()
	m.streamable = mcpserver.NewStreamableHTTPServer(srv)
	m.mu.Unlock()
}

func (m *mcpTestServer) handshakeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.handshakes
}

// gateway builds the production Gateway against the test server. NewGateway
// appends /mcp; the test server serves MCP at its root, so wire the caller
// directly.
func (m *mcpTestServer) gateway() *Gateway {
	return &Gateway{
		caller: &mcpCaller{mcpURL: m.ts.URL, now: time.Now, pool: make(map[string]*pooledEntry)},
	}
}

// TestEndToEndSessionReuse drives the production mcpCaller end to end and
// pins the pool's reason for existing: N reads, one handshake.
func TestEndToEndSessionReuse(t *testing.T) {
	srv := newMCPTestServer(t)
	g := srv.gateway()
	defer g.Close()
	ctx := bearer.WithToken(t.Context(), "good-token")

	for range 5 {
		raw, err := g.Fetch(ctx, "soul", "/index.md")
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if raw.Body != "# Soul hub" || raw.Metadata["title"] != "Soul" {
			t.Fatalf("raw = %+v", raw)
		}
	}
	if n := srv.handshakeCount(); n != 1 {
		t.Errorf("handshake count = %d after 5 reads, want 1 (session reused)", n)
	}

	// A rejected bearer maps to ErrUnauthorized through the real transport.
	if _, err := g.Fetch(bearer.WithToken(t.Context(), "bad-token"), "soul", "/index.md"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("bad bearer: err = %v, want ErrUnauthorized", err)
	}
}

// TestEndToEndSessionLost 404s one tools/call mid-stream (the shape of a
// server-side session loss); the pool must invalidate, rebuild, and retry
// transparently — the reader sees a successful read, not an error page.
//
// Note a plain broker redeploy does NOT invalidate sessions: mcp-go's
// default session manager validates id format, not existence. This guards
// the rebuild path for the failures that do occur (LB resets, future
// stateful session managers).
func TestEndToEndSessionLost(t *testing.T) {
	srv := newMCPTestServer(t)
	g := srv.gateway()
	defer g.Close()
	ctx := bearer.WithToken(t.Context(), "good-token")

	if _, err := g.Fetch(ctx, "soul", "/index.md"); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	srv.mu.Lock()
	srv.failNext = true
	srv.mu.Unlock()

	raw, err := g.Fetch(ctx, "soul", "/index.md")
	if err != nil {
		t.Fatalf("Fetch after session loss: %v", err)
	}
	if raw.Body != "# Soul hub" {
		t.Errorf("raw = %+v", raw)
	}
	if n := srv.handshakeCount(); n != 2 {
		t.Errorf("handshake count = %d, want 2 (rebuild after loss)", n)
	}
}

// TestEndToEndConcurrentSingleHandshake hammers a cold pool from many
// goroutines; the entry lock must single-flight the handshake.
func TestEndToEndConcurrentSingleHandshake(t *testing.T) {
	srv := newMCPTestServer(t)
	g := srv.gateway()
	defer g.Close()
	ctx := bearer.WithToken(t.Context(), "good-token")

	const readers = 8
	var wg sync.WaitGroup
	errs := make([]error, readers)
	for i := range readers {
		wg.Go(func() {
			_, errs[i] = g.Fetch(ctx, "soul", "/index.md")
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("reader %d: %v", i, err)
		}
	}
	if n := srv.handshakeCount(); n != 1 {
		t.Errorf("handshake count = %d under %d concurrent readers, want 1", n, readers)
	}
}

// TestPoolEviction pins the lazy lifecycle: idle entries vanish after
// idleTTL, and the cap holds under bearer churn.
func TestPoolEviction(t *testing.T) {
	clock := time.Date(2026, 6, 11, 12, 0, 0, 0, time.UTC)
	caller := &mcpCaller{mcpURL: "http://unused.invalid", now: func() time.Time { return clock }, pool: make(map[string]*pooledEntry)}

	caller.entryFor("bearer-a", time.Time{}, "")
	clock = clock.Add(idleTTL + time.Minute)
	caller.entryFor("bearer-b", time.Time{}, "") // sweep runs here

	caller.mu.Lock()
	_, aLives := caller.pool["bearer-a"]
	size := len(caller.pool)
	caller.mu.Unlock()
	if aLives || size != 1 {
		t.Errorf("idle entry survived: aLives=%v size=%d", aLives, size)
	}

	// Cap: maxPool fresh bearers, then one more — size must not exceed maxPool.
	for i := range maxPool {
		caller.entryFor(fmt.Sprintf("bearer-%d", i), time.Time{}, "")
	}
	caller.entryFor("bearer-overflow", time.Time{}, "")
	caller.mu.Lock()
	size = len(caller.pool)
	caller.mu.Unlock()
	if size > maxPool {
		t.Errorf("pool size = %d, want <= %d", size, maxPool)
	}
}

func TestWorldsParsesTable(t *testing.T) {
	// Three-column form: world | url | address. The address (internal dial
	// host) is the topology-graph join key; url is the optional public address.
	fc := &fakeCaller{text: "status: ok\ncount: 2\n\n| world | url | address |\n|-------|-----|---------|\n" +
		"| team-a | mark://team-a.example.org:6309 | mark://team-a.team-a.svc.cluster.local:6309 |\n| hub |  | mark://hub.hub.svc.cluster.local:6309 |\n"}
	g := &Gateway{caller: fc}
	worlds, err := g.Worlds(authedCtx(t))
	if err != nil {
		t.Fatalf("Worlds: %v", err)
	}
	if fc.gotTool != "mark_worlds" {
		t.Errorf("tool = %q", fc.gotTool)
	}
	if len(worlds) != 2 ||
		worlds[0] != (domain.WorldInfo{Name: "team-a", URL: "mark://team-a.example.org:6309", Address: "mark://team-a.team-a.svc.cluster.local:6309"}) ||
		worlds[1] != (domain.WorldInfo{Name: "hub", Address: "mark://hub.hub.svc.cluster.local:6309"}) {
		t.Errorf("worlds = %+v", worlds)
	}
}

func TestWorldsParsesLegacyTwoColumnTable(t *testing.T) {
	// Older brokers emit only world | url; address is absent (empty), and the
	// floor falls back to URL as the join key.
	fc := &fakeCaller{text: "status: ok\ncount: 1\n\n| world | url |\n|-------|-----|\n| team-a | mark://team-a.example.org:6309 |\n"}
	g := &Gateway{caller: fc}
	worlds, err := g.Worlds(authedCtx(t))
	if err != nil {
		t.Fatalf("Worlds: %v", err)
	}
	if len(worlds) != 1 || worlds[0] != (domain.WorldInfo{Name: "team-a", URL: "mark://team-a.example.org:6309"}) {
		t.Errorf("worlds = %+v", worlds)
	}
}

func TestWorldsNoBearerIsUnauthorized(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{}}
	if _, err := g.Worlds(t.Context()); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

func TestWorldsEmptyUniverse(t *testing.T) {
	fc := &fakeCaller{text: "status: ok\ncount: 0\n"}
	g := &Gateway{caller: fc}
	worlds, err := g.Worlds(authedCtx(t))
	if err != nil || worlds != nil {
		t.Errorf("got (%v, %v), want (nil, nil)", worlds, err)
	}
}

func TestPublishBuildsArgsAndParsesVersion(t *testing.T) {
	fc := &fakeCaller{text: "status: ok\nversion: 8\n"}
	g := &Gateway{caller: fc}

	res, err := g.Publish(authedCtx(t), domain.PublishRequest{
		World:           "root",
		Path:            "/adr/7.md",
		Body:            "# body",
		Meta:            domain.PublishMeta{Title: "ADR 7", Tags: []string{"adr", "status:accepted"}, Importance: "0.9"},
		ExpectedVersion: 7,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.Version != 8 || res.Merge != nil {
		t.Errorf("result = %+v, want version 8, no merge", res)
	}
	if fc.gotTool != "mark_publish" || fc.gotToken != "tok-123" {
		t.Errorf("tool/token = %q/%q", fc.gotTool, fc.gotToken)
	}
	if fc.gotArgs["url"] != "mark://root/adr/7.md" || fc.gotArgs["body"] != "# body" {
		t.Errorf("url/body args = %v / %v", fc.gotArgs["url"], fc.gotArgs["body"])
	}
	if fc.gotArgs["expected_version"] != 7 {
		t.Errorf("expected_version = %v, want 7", fc.gotArgs["expected_version"])
	}
	if fc.gotArgs["on_conflict"] != "merge" {
		t.Errorf("on_conflict = %v, want merge (a non-zero version is an edit)", fc.gotArgs["on_conflict"])
	}
	// Metadata travels in the metadata object, never the body.
	meta, ok := fc.gotArgs["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata arg = %T, want map", fc.gotArgs["metadata"])
	}
	if meta["title"] != "ADR 7" || meta["tags"] != "adr,status:accepted" || meta["importance"] != "0.9" {
		t.Errorf("metadata = %v", meta)
	}
}

func TestPublishParsesMergeCandidate(t *testing.T) {
	// A stale edit (on_conflict="merge") comes back as a normal result with
	// status: merge-candidate — the merged body plus the version to resolve at.
	mergedBody := "intro\n<<<<<<< yours\nmine\n=======\ntheirs\n>>>>>>> current\ntail\n"
	fc := &fakeCaller{text: "status: merge-candidate\nyour-version: 7\ncurrent-version: 9\npublish-at-version: 9\nhas-markers: true\n\n" + mergedBody}
	g := &Gateway{caller: fc}

	res, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine", ExpectedVersion: 7})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.Merge == nil {
		t.Fatalf("want a merge candidate, got %+v", res)
	}
	if res.Merge.PublishAtVersion != 9 || !res.Merge.HasMarkers || res.Merge.Body != mergedBody {
		t.Errorf("candidate = %+v", res.Merge)
	}
}

func TestPublishMergeCandidateNeedsValidVersion(t *testing.T) {
	// A merge-candidate payload missing publish-at-version must NOT yield a
	// candidate with version 0 (which would resolve at the create sentinel).
	fc := &fakeCaller{text: "status: merge-candidate\nhas-markers: false\n\nmerged body"}
	g := &Gateway{caller: fc}
	res, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine", ExpectedVersion: 7})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if res.Merge != nil {
		t.Errorf("candidate without publish-at-version must be rejected, got %+v", res.Merge)
	}
}

func TestPublishCreateUsesFailNotMerge(t *testing.T) {
	// expected_version 0 is a create — a path-taken conflict must be a hard
	// error, not a merge target, so on_conflict is "fail".
	fc := &fakeCaller{text: "status: ok\nversion: 1\n"}
	g := &Gateway{caller: fc}
	if _, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/new.md", Body: "b"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if fc.gotArgs["on_conflict"] != "fail" {
		t.Errorf("create on_conflict = %v, want fail", fc.gotArgs["on_conflict"])
	}
}

func TestPublishMapsConflict(t *testing.T) {
	fc := &fakeCaller{text: "expected version 5 but current is 6", isToolErr: true}
	g := &Gateway{caller: fc}
	if _, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "b", ExpectedVersion: 5}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
}

func TestPublishNoBearerIsUnauthorized(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{}}
	if _, err := g.Publish(t.Context(), domain.PublishRequest{World: "root", Path: "/x.md", Body: "b"}); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

func TestAppendBuildsArgsAndParsesVersion(t *testing.T) {
	fc := &fakeCaller{text: "status: ok\nversion: 9\n"}
	g := &Gateway{caller: fc}

	v, err := g.Append(authedCtx(t), "root", "/log.md", "\n- another line")
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if v != 9 {
		t.Errorf("new version = %d, want 9", v)
	}
	if fc.gotTool != "mark_append" {
		t.Errorf("tool = %q, want mark_append", fc.gotTool)
	}
	if fc.gotArgs["url"] != "mark://root/log.md" || fc.gotArgs["body"] != "\n- another line" {
		t.Errorf("args = %v", fc.gotArgs)
	}
	// Append omits expected_version — the broker auto-resolves it.
	if _, present := fc.gotArgs["expected_version"]; present {
		t.Errorf("append must not send expected_version (auto-resolved)")
	}
}

func TestAppendNoBearerIsUnauthorized(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{}}
	if _, err := g.Append(t.Context(), "root", "/x.md", "more"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized", err)
	}
}

// TestFetchForcesFullBody pins the force=true contract on mark_fetch: the
// gateway's agent ergonomics (broker 0.5.0+) would otherwise return an
// outline for >8KB documents (the floor lost graph.md's federation edges
// this way) or a bodyless `status: unchanged` for a re-fetched document
// (readers saw already-opened documents as unreachable). The library is a
// programmatic renderer — every fetch wants the real body.
func TestFetchForcesFullBody(t *testing.T) {
	fc := &fakeCaller{text: "status: ok\n\nbody"}
	g := &Gateway{caller: fc}
	if _, err := g.Fetch(authedCtx(t), "soul", "/index.md"); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := fc.gotArgs["force"]; got != true {
		t.Errorf("force arg = %v, want true", got)
	}
	if got := fc.gotArgs["verbose"]; got != true {
		t.Errorf("verbose arg = %v, want true: the margin needs every metadata key", got)
	}
}

// TestFetchRejectsUnchangedStatus documents the failure mode force
// prevents: a dedup short-circuit response is not a document, and the
// parser must refuse it rather than render an empty body.
func TestFetchRejectsUnchangedStatus(t *testing.T) {
	fc := &fakeCaller{text: "status: unchanged\nversion: 5\n\nunchanged since v5 — pass force=true to re-read it"}
	g := &Gateway{caller: fc}
	_, err := g.Fetch(authedCtx(t), "soul", "/index.md")
	if err == nil || !strings.Contains(err.Error(), "unchanged") {
		t.Errorf("unchanged status must surface as an error naming it, got %v", err)
	}
}
