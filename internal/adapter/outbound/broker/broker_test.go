package broker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/latebit-io/demarkus-library/internal/adapter/bearer"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus/client/docwrite"
	"github.com/latebit-io/demarkus/client/fetchtest"
	"github.com/latebit-io/demarkus/client/mcpfmt"
	"github.com/latebit-io/demarkus/protocol"
	"github.com/latebit-io/demarkus/protocol/docframe"
	"github.com/latebit-io/demarkus/protocol/hiddentext"
)

// fakeCaller scripts one tool response and records what the gateway sent.
type fakeCaller struct {
	text      string
	stored    string // answers mark_fetch when set
	isToolErr bool
	err       error

	gotToken string
	gotTool  string
	gotArgs  map[string]any
}

func (f *fakeCaller) callTool(_ context.Context, token, tool string, args map[string]any) (text string, isToolError bool, err error) {
	f.gotToken, f.gotTool, f.gotArgs = token, tool, args
	if tool == "mark_fetch" && f.stored != "" {
		return f.stored, false, nil
	}
	return f.text, f.isToolErr, f.err
}

type callerFunc func(tool string, args map[string]any) (string, error)

func (f callerFunc) callTool(_ context.Context, _, tool string, args map[string]any) (text string, isToolError bool, err error) {
	text, err = f(tool, args)
	return text, false, err
}

const storedV7 = "status: ok\nversion: 7\n\nold body\n"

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
		{"Fetch escapes the name", func(g *Gateway, ctx context.Context) (domain.RawDocument, error) {
			return g.Fetch(ctx, "soul", "/my notes/a#b?100%.md")
		},
			"mark_fetch", "mark://soul/my%20notes/a%23b%3F100%25.md"},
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

	raw, err := g.LookupAll(authedCtx(t), domain.LookupQuery{Scope: "/my docs/", Query: "architecture", Filter: "tag=guide", Limit: 250})
	if err != nil {
		t.Fatalf("LookupAll: %v", err)
	}
	if fc.gotTool != "mark_lookup" {
		t.Errorf("tool = %q, want mark_lookup", fc.gotTool)
	}
	if fc.gotArgs["url"] != "/my%20docs/" || fc.gotArgs["query"] != "architecture" || fc.gotArgs["verbose"] != true ||
		fc.gotArgs["filter"] != "tag=guide" || fc.gotArgs["limit"] != 250 {
		t.Errorf("args = %#v", fc.gotArgs)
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
	failNext   int  // answer the next tools/call with this HTTP status
	loseNext   bool // run the next tools/call, then drop its answer
	appends    int
	hold       *heldCalls // parks every tools/call when set
}

type heldCalls struct{ arrived, release chan struct{} }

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
		toolCall := bytes.Contains(body, []byte(`"method":"tools/call"`))
		if status := m.failNext; status != 0 && toolCall {
			m.failNext = 0
			m.mu.Unlock()
			http.Error(w, "refused", status)
			return
		}
		streamable := m.streamable
		lose := m.loseNext && toolCall
		if lose {
			m.loseNext = false
		}
		hold := m.hold
		m.mu.Unlock()
		if hold != nil && toolCall {
			hold.arrived <- struct{}{}
			<-hold.release
		}
		if lose {
			streamable.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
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
	srv.AddTool(mcp.NewTool("mark_append"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.appends++
		return mcp.NewToolResultText(fmt.Sprintf("status: created v%d\nversion: %d\n", m.appends, m.appends)), nil
	})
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
	srv.failNext = http.StatusNotFound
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

func (m *mcpTestServer) warmGateway(t *testing.T) (*Gateway, context.Context) {
	t.Helper()
	g := m.gateway()
	t.Cleanup(g.Close)
	ctx := bearer.WithToken(t.Context(), "good-token")
	if _, err := g.Fetch(ctx, "soul", "/index.md"); err != nil {
		t.Fatalf("warm up: %v", err)
	}
	return g, ctx
}

func TestEndToEndWriteIsNeverRunTwice(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks  func(*mcpTestServer)
		appends int
		unknown bool
	}{
		"answer lost":  {func(m *mcpTestServer) { m.loseNext = true }, 1, true},
		"session lost": {func(m *mcpTestServer) { m.failNext = http.StatusNotFound }, 1, false},
		"rate limited": {func(m *mcpTestServer) { m.failNext = http.StatusTooManyRequests }, 1, false},
		"proxy failed": {func(m *mcpTestServer) { m.failNext = http.StatusBadGateway }, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newMCPTestServer(t)
			g, ctx := srv.warmGateway(t)
			srv.mu.Lock()
			tc.breaks(srv)
			srv.mu.Unlock()
			_, err := g.Append(ctx, "soul", "/log.md", "more")
			if errors.Is(err, domain.ErrOutcomeUnknown) != tc.unknown || (err != nil) != tc.unknown {
				t.Errorf("err = %v, want outcome unknown: %v", err, tc.unknown)
			}
			srv.mu.Lock()
			if srv.appends != tc.appends {
				t.Errorf("append ran %d times, want %d", srv.appends, tc.appends)
			}
			srv.mu.Unlock()
		})
	}
}

func TestEndToEndReadIsResentWhenItsAnswerIsLost(t *testing.T) {
	srv := newMCPTestServer(t)
	g := srv.gateway()
	defer g.Close()
	srv.mu.Lock()
	srv.loseNext = true
	srv.mu.Unlock()
	if raw, err := g.Fetch(bearer.WithToken(t.Context(), "good-token"), "soul", "/index.md"); err != nil || raw.Body != "# Soul hub" {
		t.Errorf("fetch = %+v, %v, want the resent answer", raw, err)
	}
}

func TestEndToEndUnreachableBrokerIsAPlainFailure(t *testing.T) {
	srv := newMCPTestServer(t)
	g, ctx := srv.warmGateway(t)
	srv.ts.Close()
	if _, err := g.Append(ctx, "soul", "/log.md", "more"); err == nil || errors.Is(err, domain.ErrOutcomeUnknown) {
		t.Errorf("err = %v, want a failure that says nothing was written", err)
	}
}

func TestEndToEndTimedOutWriteIsUnconfirmed(t *testing.T) {
	srv := newMCPTestServer(t)
	g, ctx := srv.warmGateway(t)
	srv.mu.Lock()
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err := g.Append(ctx, "soul", "/log.md", "more")
	srv.mu.Unlock()
	if !errors.Is(err, domain.ErrOutcomeUnknown) {
		t.Errorf("err = %v, want ErrOutcomeUnknown", err)
	}
}

// A reader's calls share one session, so a call its own caller ends must
// leave it to the others.
func TestEndToEndCallEndedByItsCallerKeepsTheSession(t *testing.T) {
	tests := []struct {
		name  string
		limit func(context.Context) (context.Context, context.CancelFunc)
		end   bool // cancel once the call is running
		want  error
	}{
		{name: "cancelled", limit: context.WithCancel, end: true, want: context.Canceled},
		{name: "over the caller's budget", limit: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 100*time.Millisecond)
		}, want: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newMCPTestServer(t)
			g, ctx := srv.warmGateway(t)
			hold := &heldCalls{arrived: make(chan struct{}), release: make(chan struct{})}
			srv.mu.Lock()
			srv.hold = hold
			srv.mu.Unlock()

			saved := make(chan error, 1)
			go func() {
				_, err := g.Append(ctx, "soul", "/log.md", "more")
				saved <- err
			}()
			<-hold.arrived
			limited, cancel := tt.limit(ctx)
			defer cancel()
			go func() {
				<-hold.arrived
				if tt.end {
					cancel()
				}
			}()
			if _, err := g.Fetch(limited, "soul", "/index.md"); !errors.Is(err, tt.want) {
				t.Errorf("ended Fetch = %v, want %v", err, tt.want)
			}
			close(hold.release)

			if err := <-saved; err != nil {
				t.Errorf("save running beside the ended call = %v, want it untouched", err)
			}
			if n := srv.handshakeCount(); n != 1 {
				t.Errorf("handshake count = %d, want 1 (session kept)", n)
			}
		})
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
	fc := &fakeCaller{stored: storedV7, text: "status: ok\nversion: 8\n"}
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
	meta, ok := fc.gotArgs["metadata"].(map[string]string)
	if !ok {
		t.Fatalf("metadata arg = %T, want map", fc.gotArgs["metadata"])
	}
	if meta["title"] != "ADR 7" || meta["tags"] != "adr,status:accepted" || meta["importance"] != "0.9" {
		t.Errorf("metadata = %v", meta)
	}
}

func TestEditKeepsTheMetadataItDoesNotShow(t *testing.T) {
	fc := &fakeCaller{text: "status: created v8 (was v7)\nversion: 8\n", stored: "status: ok\nversion: 7\nmodified: 2026-12-01T00:00:00Z\netag: abc\n" +
		"agent: someone\nclassifier: flagged\ncontent-check-override: reviewed\ncontent-hash: sha256-1\ncontent-warning: steering\ndescription: How to: set up\ndrift: /a.md v1 is at v3\n" +
		"importance: 0.4\nnote: ask Ops first\nrel-based-on: /a.md/v1\nretention: 3\ntags: old\ntitle: Old\ntype: Guide\nuser: a@example.com\n\nold body\n"}
	g := &Gateway{caller: fc}
	kept := map[string]string{"type": "Guide", "rel-based-on": "/a.md/v1", "description": "How to: set up", "note": "ask Ops first"}
	for name, tc := range map[string]struct {
		form domain.PublishMeta
		sent map[string]string
	}{
		"changed":     {domain.PublishMeta{Title: "New", Tags: []string{"new"}, Importance: "0.9"}, map[string]string{"title": "New", "tags": "new", "importance": "0.9"}},
		"cleared":     {domain.PublishMeta{}, map[string]string{"title": "", "tags": "", "importance": ""}},
		"one cleared": {domain.PublishMeta{Title: "Old", Tags: []string{"old"}}, map[string]string{"title": "Old", "tags": "old", "importance": ""}},
	} {
		_, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "new", ExpectedVersion: 7, Meta: tc.form})
		want := maps.Clone(kept)
		maps.Copy(want, tc.sent)
		if got, _ := fc.gotArgs["metadata"].(map[string]string); err != nil || !maps.Equal(got, want) {
			t.Errorf("%s: metadata = %v (err %v), want %v", name, got, err, want)
		}
	}
}

func TestEditSendsNoBlankForAFieldWithoutAValue(t *testing.T) {
	for name, version := range map[string]int{"edit": 7, "create": 0} {
		t.Run(name, func(t *testing.T) {
			fc := &fakeCaller{text: "status: ok\nversion: 8\n", stored: "status: ok\nversion: 7\nimportance: \ntags: old\n\nold body\n"}
			_, err := (&Gateway{caller: fc}).Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "new", ExpectedVersion: version, Meta: domain.PublishMeta{Tags: []string{"old"}}})
			if got, _ := fc.gotArgs["metadata"].(map[string]string); err != nil || !maps.Equal(got, map[string]string{"tags": "old"}) {
				t.Errorf("metadata = %v (err %v), want the tags only", got, err)
			}
		})
	}
}

func TestEditKeepsTheDocumentsNewlines(t *testing.T) {
	for stored, want := range map[string]string{
		"# T\r\n\r\ntext\r\n": "# T\r\n\r\nedited\r\n",
		"# T\r\n\r\nadded\n":  "# T\r\n\r\nedited\r\n",
		"# T\n\ntext\n":       "# T\n\nedited\n",
		"# T\n\npasted\r\n":   "# T\n\nedited\n",
		"one line":            "# T\n\nedited\n",
	} {
		fc := &fakeCaller{text: "status: ok\nversion: 8\n", stored: "status: ok\nversion: 7\n\n" + docframe.Frame(stored)}
		_, err := (&Gateway{caller: fc}).Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "# T\n\nedited\n", ExpectedVersion: 7})
		if err != nil || fc.gotArgs["body"] != want {
			t.Errorf("over %q: sent %q (err %v), want %q", stored, fc.gotArgs["body"], err, want)
		}
	}
}

func TestEditReadsTheVersionItReplaces(t *testing.T) {
	var asked []string
	record := func(tool string, args map[string]any) (string, error) {
		asked = append(asked, fmt.Sprint(tool, " ", args["url"]))
		return "status: not-found\n", nil
	}
	g := &Gateway{caller: callerFunc(record)}
	_, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "new", ExpectedVersion: 7})
	if want := []string{"mark_fetch mark://root/x.md/v7", "mark_publish mark://root/x.md"}; !slices.Equal(asked, want) || !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("asked %v (err %v), want %v", asked, err, want)
	}

	asked = nil
	g = &Gateway{caller: callerFunc(func(tool string, args map[string]any) (string, error) {
		_, _ = record(tool, args) // The recorded answer is replaced by a failure.
		return "", errors.New("connection reset")
	})}
	if _, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "new", ExpectedVersion: 7}); err == nil || len(asked) != 1 {
		t.Errorf("metadata unreadable: asked %v, err %v, want no publish", asked, err)
	}

	asked = nil
	g = &Gateway{caller: callerFunc(record)}
	_, _ = g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "new"}) // Only the calls matter.
	if want := []string{"mark_publish mark://root/x.md"}; !slices.Equal(asked, want) {
		t.Errorf("a create asked %v, want %v", asked, want)
	}
}

func TestPublishParsesMergeCandidate(t *testing.T) {
	// A stale edit (on_conflict="merge") comes back as a normal result with
	// status: merge-candidate — the merged body plus the version to resolve at.
	mergedBody := "intro\n<<<<<<< yours\nmine\n=======\ntheirs\n>>>>>>> current\ntail\n"
	fc := &fakeCaller{stored: storedV7, text: "status: merge-candidate\nyour-version: 7\ncurrent-version: 9\npublish-at-version: 9\nhas-markers: true\n\n" + mergedBody}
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
	fc := &fakeCaller{stored: storedV7, text: "status: merge-candidate\nhas-markers: false\n\nmerged body"}
	g := &Gateway{caller: fc}
	res, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine", ExpectedVersion: 7})
	if err == nil {
		t.Errorf("unusable candidate reported as saved: %+v", res)
	}
}

// refusal is a refused write as the gateway words it.
func refusal(status, reason string) string {
	return mcpfmt.Full(fetchtest.Refused(status, reason))
}

func TestWritesReadTheAnswerStatus(t *testing.T) {
	refused := errors.New("any error")
	for _, tc := range []struct {
		answer  string
		version int
		want    error
	}{
		{"status: created v8 (was v7)\nversion: 8\nmodified: 2026-12-26T00:00:00Z\n", 8, nil},
		{"status: created v1\nversion: 1\nhubs:\n- /index.md: bullet added\n", 1, nil},
		{"status: ok\nversion: 4\n", 4, nil},
		{"status: ok\n", 0, nil},
		{refusal(protocol.StatusConflict, "the phrase may have landed here"), 0, domain.ErrConflict},
		{refusal(protocol.StatusNotFound, "/x.md not found"), 0, domain.ErrNotFound},
		{refusal(protocol.StatusArchived, "document is archived; unarchive first"), 0, domain.ErrArchived},
		{refusal(protocol.StatusNotPermitted, "no grant"), 0, domain.ErrUnauthorized},
		{refusal(protocol.StatusBadRequest, "invalid metadata"), 0, refused},
		{refusal(protocol.StatusServerError, "content exceeds size limit"), 0, refused},
		{refusal(protocol.StatusServerError, "write outcome unknown; it may have landed: fetch the document before retrying"), 0, domain.ErrOutcomeUnknown},
		{"", 0, refused},
	} {
		g := &Gateway{caller: &fakeCaller{text: tc.answer}}
		res, publishErr := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine"})
		appended, appendErr := g.Append(authedCtx(t), "root", "/x.md", "more")
		for tool, got := range map[string]error{"publish": publishErr, "append": appendErr} {
			if (got == nil) != (tc.want == nil) || (tc.want != refused && !errors.Is(got, tc.want)) {
				t.Errorf("%s answered %q: error %v, want %v", tool, tc.answer, got, tc.want)
			}
		}
		if res.Version != tc.version || appended != tc.version || res.Merge != nil {
			t.Errorf("%q: publish %+v, append %d, want version %d", tc.answer, res, appended, tc.version)
		}
	}
}

func TestRefusedWriteKeepsTheReason(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{text: refusal(protocol.StatusBadRequest, "secret found: aws-key at line 3")}}
	_, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine"})
	refused, ok := errors.AsType[*domain.RefusedError](err)
	if !ok || refused.Reason != "secret found: aws-key at line 3" {
		t.Errorf("reason lost: %v", err)
	}
	if !strings.Contains(err.Error(), "root/x.md") {
		t.Errorf("error names no document: %v", err)
	}
}

func TestFrameLineRefusalReachesTheReader(t *testing.T) {
	g := &Gateway{caller: &fakeCaller{isToolErr: true, text: "publish failed: " + docwrite.ErrFramed.Error()}}
	_, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine"})
	if refused, ok := errors.AsType[*domain.RefusedError](err); !ok || !strings.Contains(refused.Reason, "frame line") {
		t.Errorf("err = %v, want the gateway's reason", err)
	}
}

func TestRefusalReasonReachesTheLog(t *testing.T) {
	for status, reason := range map[string]string{protocol.StatusNotPermitted: "document quota exceeded", protocol.StatusServerError: "content exceeds size limit"} {
		g := &Gateway{caller: &fakeCaller{text: refusal(status, reason)}}
		_, err := g.Append(authedCtx(t), "root", "/x.md", "more")
		if err == nil || !strings.Contains(err.Error(), "root/x.md") || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: error lacks the document or the reason: %v", status, err)
		}
	}
}

func TestFetchReturnsTheDocumentWithoutItsFrame(t *testing.T) {
	inner := docframe.Frame("# Inner\n")
	for name, tc := range map[string]struct{ sent, want string }{
		"ends in a newline":     {docframe.Frame("# T\n\ntext\n"), "# T\n\ntext\n"},
		"no final newline":      {docframe.Frame("# T\n\ntext"), "# T\n\ntext"},
		"blank last line":       {docframe.Frame("text\n\n"), "text\n\n"},
		"empty":                 {docframe.Frame(""), ""},
		"holds a frame":         {docframe.Frame(inner + "after\n"), inner + "after\n"},
		"hidden text revealed":  {hiddentext.Reveal(docframe.Frame("a\u202eb\n")), "a<U+202E>b\n"},
		"older gateway":         {"# T\n\ntext\n", "# T\n\ntext\n"},
		"starts like a frame":   {"<doc-1>\ntext\n", "<doc-1>\ntext\n"},
		"looks like a frame":    {"<doc-1>\ntext\n</doc-1>\n", "<doc-1>\ntext\n</doc-1>\n"},
		"crlf document":         {docframe.Frame("# T\r\n\r\ntext\r\n"), "# T\r\n\r\ntext\r\n"},
		"open tag without pair": {"<doc-0123456789abcdef>\ntext\n", "<doc-0123456789abcdef>\ntext\n"},
	} {
		g := &Gateway{caller: &fakeCaller{text: "status: ok\nversion: 3\n\n" + tc.sent}}
		raw, err := g.Fetch(authedCtx(t), "root", "/x.md")
		if err != nil || raw.Body != tc.want {
			t.Errorf("%s: body %q, want %q (err %v)", name, raw.Body, tc.want, err)
		}
	}
}

func TestMergeCandidateHasNoFrame(t *testing.T) {
	merged := "# T\n\nboth edits\n"
	g := &Gateway{caller: &fakeCaller{stored: storedV7, text: "status: merge-candidate\npublish-at-version: 9\nhas-markers: false\n\n" +
		docframe.Frame(merged) + "content-warning: steering text\n"}}
	res, err := g.Publish(authedCtx(t), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine", ExpectedVersion: 7})
	if err != nil || res.Merge == nil || res.Merge.Body != merged {
		t.Errorf("merge = %+v, err %v, want body %q", res.Merge, err, merged)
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
	fc := &fakeCaller{stored: storedV7, text: "expected version 5 but current is 6", isToolErr: true}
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
