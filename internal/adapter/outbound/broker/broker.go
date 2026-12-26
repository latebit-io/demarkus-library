// Package broker is the outbound adapter that implements port.WorldGateway
// over the broker's MCP gateway (/mcp, Streamable HTTP) — the Phase 1b
// transport (ADR 0004). Where the world adapter dials a single world over
// QUIC with a static token, this one presents the logged-in reader's bearer
// (from the request context via the bearer package) and reads through the
// broker's mark_* tools.
//
// Connection model: one pooled MCP session per reader, keyed by bearer. The
// stateless-per-call model this replaced made ~3 HTTP requests per read
// (initialize → initialized → tools/call) and tripped the broker's
// per-subject rate limiter on the first live e2e (see debugging notes). The
// pool keeps a reader's initialized session across reads — one request per
// read after the first — while sessions stay identity-aligned: no MCP
// session is ever shared across bearers (a shared session with per-request
// header injection would work for reads today, but is exactly the identity
// sloppiness that turns into a bug when writes arrive). Token refresh
// rotates the bearer and so naturally retires entries; idle entries evict
// lazily; a failed call rebuilds the session once, transparently covering
// broker restarts. A write is resent only when it never ran.
package broker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/latebit-io/demarkus-library/internal/adapter/bearer"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
	"github.com/latebit-io/demarkus/client/docwrite"
	"github.com/latebit-io/demarkus/client/mcpwatch"
	"github.com/latebit-io/demarkus/protocol"
	"github.com/latebit-io/demarkus/protocol/contentcheck"
	"github.com/latebit-io/demarkus/protocol/docframe"
	"github.com/latebit-io/demarkus/protocol/toolvocab"
)

// toolCaller is the slice of MCP the gateway needs: call one tool with one
// bearer, get the text result back. An interface so tests fake the transport
// without a live broker; production uses mcpCaller.
type toolCaller interface {
	// callTool returns the tool's text payload and whether the tool
	// flagged it as an error (MCP isError — the broker's "world said no"
	// channel, distinct from transport failure).
	callTool(ctx context.Context, token, tool string, args map[string]any) (text string, isToolError bool, err error)
}

// Gateway adapts the broker MCP gateway to the WorldGateway port. The world
// is a knowledge-system world name, per call; the reader's bearer rides in on
// the request context.
type Gateway struct {
	caller toolCaller
}

// compile-time check that Gateway satisfies the outbound port.
var _ port.WorldGateway = (*Gateway)(nil)

// DefaultTimeout bounds every MCP call, on its context: the pooled clients
// also carry watch streams, which a client-level timeout would cut.
const DefaultTimeout = 15 * time.Second

// NewGateway builds the production gateway: brokerURL is the broker origin
// (https://broker.example.org). httpClient must set no Timeout, since watches
// hold streams open; nil gets a plain client.
func NewGateway(brokerURL string, httpClient *http.Client) *Gateway {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Gateway{
		caller: &mcpCaller{
			mcpURL: strings.TrimRight(brokerURL, "/") + "/mcp",
			http:   httpClient,
			now:    time.Now,
			pool:   make(map[string]*pooledEntry),
		},
	}
}

// Close shuts down all pooled MCP sessions. Called at process shutdown.
func (g *Gateway) Close() {
	if c, ok := g.caller.(*mcpCaller); ok {
		c.close()
	}
}

// Fetch reads a document through mark_fetch. force=true skips the gateway's
// outline gate for bodies over 8KB (the floor once lost graph.md's edges to
// it) and, before MCP 2026-07-28, its per-session unchanged-dedup.
func (g *Gateway) Fetch(ctx context.Context, world, path string) (domain.RawDocument, error) {
	return g.read(ctx, toolRead{
		Tool:  "mark_fetch",
		World: world,
		Path:  path,
		// verbose: servers before knowledge 0.56.0 hide every key but version
		// and title without it; later ones ignore it. The margin shows them all.
		Args: map[string]any{"url": markURL(world, path), "force": true, "verbose": true},
	})
}

// List reads a directory listing (the stacks) through mark_list.
func (g *Gateway) List(ctx context.Context, world, path string) (domain.RawDocument, error) {
	return g.read(ctx, toolRead{
		Tool:  "mark_list",
		World: world,
		Path:  path,
		Args:  map[string]any{"url": markURL(world, path)},
	})
}

// Versions reads the edition history through mark_versions.
func (g *Gateway) Versions(ctx context.Context, world, path string) (domain.RawDocument, error) {
	return g.read(ctx, toolRead{
		Tool:  "mark_versions",
		World: world,
		Path:  path,
		Args:  map[string]any{"url": markURL(world, path)},
	})
}

// Worlds enumerates the knowledge system's worlds through mark_worlds —
// the authorization-filtered list for the reader's bearer. Parses the
// tool's markdown table (| world | url |) into WorldInfo rows.
func (g *Gateway) Worlds(ctx context.Context) ([]domain.WorldInfo, error) {
	token := bearer.FromContext(ctx)
	if token == "" {
		return nil, domain.ErrUnauthorized
	}
	worlds, err := g.listWorlds(ctx)
	g.noteWorlds(token, worlds, err)
	return worlds, err
}

func (g *Gateway) listWorlds(ctx context.Context) ([]domain.WorldInfo, error) {
	text, err := g.call(ctx, "mark_worlds", nil, mapToolError)
	if err != nil {
		return nil, err
	}
	return parseWorldsTable(text), nil
}

// parseWorldsTable extracts WorldInfo rows from mark_worlds' markdown
// table. Header and separator rows are skipped by shape (first cell
// "world" or dashes); anything unparseable is dropped rather than failing
// the universe.
func parseWorldsTable(text string) []domain.WorldInfo {
	var out []domain.WorldInfo
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 1 {
			continue
		}
		name := strings.TrimSpace(cells[0])
		if name == "" || name == "world" || strings.HasPrefix(name, "-") {
			continue
		}
		url := ""
		if len(cells) > 1 {
			url = strings.TrimSpace(cells[1])
		}
		// The `address` column (internal dial host) was added after the
		// original two-column table; tolerate its absence for older brokers.
		address := ""
		if len(cells) > 2 {
			address = strings.TrimSpace(cells[2])
		}
		out = append(out, domain.WorldInfo{Name: name, URL: url, Address: address})
	}
	return out
}

// Lookup queries the catalog under req.Scope through mark_lookup. A non-empty
// filter rides along as the tool's comma-separated key=value predicate.
func (g *Gateway) Lookup(ctx context.Context, world string, q domain.LookupQuery) (domain.RawDocument, error) {
	// verbose: the room matches and badges on tags, so it needs every one.
	args := map[string]any{
		"url":     markURL(world, q.Scope),
		"query":   q.Query,
		"verbose": true,
	}
	if q.Filter != "" {
		args["filter"] = q.Filter
	}
	if q.Limit > 0 {
		args["limit"] = q.Limit
	}
	if q.Match != "" {
		args["match"] = q.Match
	}
	return g.read(ctx, toolRead{Tool: "mark_lookup", World: world, Path: q.Scope, Args: args})
}

// LookupAll queries the same scope across every world readable by the bearer.
func (g *Gateway) LookupAll(ctx context.Context, q domain.LookupQuery) (domain.RawDocument, error) {
	args := map[string]any{
		"scope":   q.Scope,
		"query":   q.Query,
		"verbose": true,
	}
	if q.Filter != "" {
		args["filter"] = q.Filter
	}
	if q.Limit > 0 {
		args["limit"] = q.Limit
	}
	if q.Match != "" {
		args["match"] = q.Match
	}
	return g.read(ctx, toolRead{
		Tool:               "mark_lookup_all",
		Path:               q.Scope,
		Args:               args,
		AdditionalStatuses: []string{"partial"},
	})
}

// Publish writes a document through mark_publish — the cataloging desk's write
// path (Phase 3). Metadata travels in the tool's metadata object (never a body
// fence; ADR 0005 decision 11). The result carries the new version, or a merge
// candidate when an edit raced a newer version.
func (g *Gateway) Publish(ctx context.Context, req domain.PublishRequest) (domain.PublishResult, error) {
	metadata := map[string]string{}
	if req.Meta.Title != "" {
		metadata["title"] = req.Meta.Title
	}
	if len(req.Meta.Tags) > 0 {
		metadata["tags"] = strings.Join(req.Meta.Tags, ",")
	}
	if req.Meta.Importance != "" {
		metadata["importance"] = req.Meta.Importance
	}
	if req.ExpectedVersion > 0 {
		edited, err := g.editedVersion(ctx, &req)
		if err != nil {
			return domain.PublishResult{}, err
		}
		metadata = keepMetadata(edited.Metadata, metadata)
		req.Body = keepNewlines(edited.Body, req.Body)
	}
	// on_conflict by intent: a create (version 0) wants a path-taken conflict to
	// be a hard error ("already exists"), so "fail"; an edit (non-zero version)
	// wants the broker to three-way-merge a stale write into a candidate the
	// desk can review, so "merge".
	onConflict := "merge"
	if req.ExpectedVersion == 0 {
		onConflict = "fail"
	}
	args := map[string]any{
		"url":              markURL(req.World, req.Path),
		"body":             req.Body,
		"expected_version": req.ExpectedVersion,
		"on_conflict":      onConflict,
	}
	if len(metadata) > 0 {
		args["metadata"] = metadata
	}

	text, err := g.call(ctx, "mark_publish", args, mapWriteError)
	if err != nil {
		return domain.PublishResult{}, err
	}
	answer := parseToolAnswer(text)
	if answer.Status == docwrite.StatusCandidate {
		candidate, err := mergeCandidate(answer)
		return domain.PublishResult{Merge: candidate}, err
	}
	version, err := landedVersion(answer)
	if err != nil {
		return domain.PublishResult{}, fmt.Errorf("broker: publish %s%s: %w", req.World, req.Path, err)
	}
	return domain.PublishResult{Version: version}, nil
}

// editedVersion reads the version an edit replaces, empty when missing.
func (g *Gateway) editedVersion(ctx context.Context, req *domain.PublishRequest) (domain.RawDocument, error) {
	path := protocol.VersionPath(req.Path, req.ExpectedVersion)
	edited, err := g.Fetch(ctx, req.World, path)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.RawDocument{}, nil // The publish answers for a missing version.
	}
	if err != nil {
		return domain.RawDocument{}, fmt.Errorf("broker: edited version %s%s: %w", req.World, path, err)
	}
	return edited, nil
}

// keepNewlines gives body the line ending most of stored uses.
func keepNewlines(stored, body string) string {
	if 2*strings.Count(stored, "\r\n") <= strings.Count(stored, "\n") {
		return body
	}
	return strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
}

// keepMetadata adds the stored keys the form does not show.
func keepMetadata(stored, form map[string]string) map[string]string {
	kept := docwrite.Carried(stored)
	for _, key := range notKept {
		delete(kept, key)
	}
	maps.Copy(kept, form)
	return kept
}

// notKept: the form's fields, mark_fetch's own lines, the check override.
var notKept = []string{"title", "tags", "importance", "drift", contentcheck.WarningKey, contentcheck.OverrideKey}

// mergeCandidate decodes a candidate; an unusable one is an error.
func mergeCandidate(answer toolAnswer) (*domain.MergeCandidate, error) {
	version, err := strconv.Atoi(answer.Meta["publish-at-version"])
	if err != nil {
		return nil, fmt.Errorf("broker: merge candidate version: %w", err)
	}
	return &domain.MergeCandidate{
		Body:             answer.Body,
		PublishAtVersion: version,
		HasMarkers:       answer.Meta["has-markers"] == "true",
	}, nil
}

// Append concatenates body onto the document through mark_append — the
// cataloging desk's "add to" (Phase 3). expected_version is omitted so the
// broker auto-resolves the current version (additive, low-conflict); metadata
// is preserved. Returns the new version.
func (g *Gateway) Append(ctx context.Context, world, path, body string) (int, error) {
	text, err := g.call(ctx, "mark_append", map[string]any{"url": markURL(world, path), "body": body}, mapWriteError)
	if err != nil {
		return 0, err
	}
	version, err := landedVersion(parseToolAnswer(text))
	if err != nil {
		return 0, fmt.Errorf("broker: append %s%s: %w", world, path, err)
	}
	return version, nil
}

// call runs one tool; toolError maps an isError text.
func (g *Gateway) call(ctx context.Context, tool string, args map[string]any, toolError func(string) error) (string, error) {
	token := bearer.FromContext(ctx)
	if token == "" {
		return "", domain.ErrUnauthorized
	}
	text, isToolError, err := g.caller.callTool(ctx, token, tool, args)
	if err != nil {
		if isUnauthorized(err) {
			return "", domain.ErrUnauthorized
		}
		return "", fmt.Errorf("broker: %s: %w", tool, err)
	}
	if isToolError {
		return "", toolError(text)
	}
	return text, nil
}

// landedVersion is the version written, 0 when unnamed.
func landedVersion(answer toolAnswer) (int, error) {
	// A landed write reads "ok" or "created v8 (was v7)".
	status, _, _ := strings.Cut(answer.Status, " ")
	if !protocol.IsWriteSuccess(status) {
		return 0, writeRefusal(status, answer.Body)
	}
	version, _ := docwrite.Version(answer.Meta) // Unreadable is 0; callers re-read.
	return version, nil
}

// outcomeUnknown is the gateway's wording for an unconfirmed write.
const outcomeUnknown = "may have landed"

// writeRefusal maps a refused write, keeping the world's reason.
func writeRefusal(status, body string) error {
	refusal := protocol.Response{Status: status, Body: body}.Refusal()
	switch {
	case status == protocol.StatusBadRequest:
		return &domain.RefusedError{Reason: strings.TrimPrefix(refusal, status+": ")}
	case status == protocol.StatusServerError && strings.Contains(body, outcomeUnknown):
		return domain.ErrOutcomeUnknown
	default:
		return fmt.Errorf("%w: %s", statusError(status), refusal)
	}
}

// mapWriteError maps mark_publish error payloads to domain errors. A version
// mismatch (the broker's conflict status) becomes ErrConflict so the desk
// prompts a reload; not-authorized stays ErrUnauthorized.
func mapWriteError(text string) error {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, outcomeUnknown):
		return domain.ErrOutcomeUnknown
	case strings.Contains(low, "frame line"):
		return &domain.RefusedError{Reason: text}
	case strings.Contains(low, "conflict") || strings.Contains(low, "expected version") || strings.Contains(low, "version mismatch"):
		return domain.ErrConflict
	case strings.Contains(low, "not authorized") || strings.Contains(low, "not permitted") || strings.Contains(low, "access denied"):
		return domain.ErrUnauthorized
	default:
		return errors.New("broker write error: " + text)
	}
}

// toolRead is one mark_* read: the tool to call, the (world, path) the result
// is attributed to, the tool arguments, and any non-ok statuses the caller
// accepts (mark_lookup_all's "partial").
type toolRead struct {
	Tool               string
	World              string
	Path               string
	Args               map[string]any
	AdditionalStatuses []string
}

// read runs one tool call and maps the outcome into the domain.
func (g *Gateway) read(ctx context.Context, call toolRead) (domain.RawDocument, error) {
	text, err := g.call(ctx, call.Tool, call.Args, mapToolError)
	if err != nil {
		return domain.RawDocument{}, err
	}
	return parseToolResult(call.World, call.Path, text, call.AdditionalStatuses...)
}

// isUnauthorized reports a 401 from the broker: mcp-go v1 returns
// ErrAuthorizationRequired for it, older transport paths ErrUnauthorized.
func isUnauthorized(err error) bool {
	return errors.Is(err, transport.ErrAuthorizationRequired) || errors.Is(err, transport.ErrUnauthorized)
}

// markURL builds the mark://<world><path> tool argument. path always starts
// with / on this port.
func markURL(world, path string) string {
	return "mark://" + world + path
}

// mapToolError translates the broker's isError text payloads (mcp_tools_read
// toolErrorFor) into domain errors.
func mapToolError(text string) error {
	if strings.Contains(text, "not authorized") {
		return domain.ErrUnauthorized
	}
	return errors.New("broker tool error: " + text)
}

// toolAnswer is a tool's text: status line, fields, body.
type toolAnswer struct {
	Status string
	Meta   map[string]string
	Body   string
}

func parseToolAnswer(text string) toolAnswer {
	head, body, _ := strings.Cut(text, "\n\n")
	head = strings.Clone(head) // Cached metadata must not pin the body.
	answer := toolAnswer{Meta: make(map[string]string), Body: unframe(body)}
	for i, line := range strings.Split(head, "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		if i == 0 && key == "status" {
			answer.Status = value
			continue
		}
		answer.Meta[key] = value
	}
	return answer
}

// unframe returns the document text inside a docframe.Frame.
func unframe(body string) string {
	open, rest, ok := strings.Cut(body, "\n")
	if !ok || !strings.HasPrefix(open, "<doc-") || !docframe.HasFrame(open) {
		return body
	}
	closeTag := "</" + open[1:] + "\n"
	text, _, ok := strings.CutLast(rest, closeTag)
	if !ok {
		return body
	}
	// Frame ends an unterminated text with a newline.
	if unpadded, ok := strings.CutSuffix(text, "\n"); ok && strings.HasPrefix(docframe.Frame(unpadded), open) {
		return unpadded
	}
	return text
}

// statusError maps a refusing status to its domain error.
func statusError(status string) error {
	switch status {
	case protocol.StatusNotFound:
		return domain.ErrNotFound
	case protocol.StatusArchived:
		return domain.ErrArchived
	case protocol.StatusUnauthorized, protocol.StatusNotPermitted:
		return domain.ErrUnauthorized
	case protocol.StatusConflict:
		return domain.ErrConflict
	default:
		return errors.New("broker returned status: " + status)
	}
}

// parseToolResult maps a read answer into the domain.
func parseToolResult(world, path, text string, additionalStatuses ...string) (domain.RawDocument, error) {
	answer := parseToolAnswer(text)
	if answer.Status != protocol.StatusOK {
		if !slices.Contains(additionalStatuses, answer.Status) {
			return domain.RawDocument{}, statusError(answer.Status)
		}
		answer.Meta["status"] = answer.Status
	}
	return domain.RawDocument{
		Source:   world,
		Path:     path,
		Body:     answer.Body,
		Metadata: answer.Meta,
	}, nil
}

// mcpCaller is the production toolCaller: a fresh Streamable HTTP MCP client
// per reader (see the package comment for the pooling rationale).
type mcpCaller struct {
	mcpURL string
	http   *http.Client
	now    func() time.Time

	// mu guards pool and every entry's lastUsed. Entries hold their own
	// mutex for session build/rebuild so a slow initialize for one reader
	// never blocks the pool.
	mu   sync.Mutex
	pool map[string]*pooledEntry
}

// pooledEntry is one reader's MCP session slot. conn is nil before the
// first call and after an invalidation; the entry mutex single-flights the
// (re)build so concurrent reads pay one initialize, not N.
type pooledEntry struct {
	mu       sync.Mutex
	conn     *mcpConn
	lastUsed time.Time // guarded by mcpCaller.mu
	expires  time.Time // the bearer's expiry, zero when unknown; guarded by mcpCaller.mu
	worlds   []string  // the reader's last world list, nil before one; guarded by mcpCaller.mu
	reader   string    // the reader's port key, "" when unknown; guarded by mcpCaller.mu
	refused  bool      // the broker refused this bearer, so it is not lent; guarded by mcpCaller.mu
}

// mcpConn is one initialized client and the listener that routes its watch
// notifications; mcp-go keeps notification handlers for the client's life.
type mcpConn struct {
	client   *mcpclient.Client
	listener *mcpwatch.Listener
}

const (
	// idleTTL evicts a reader's MCP session after inactivity. Generous
	// relative to page-view cadence; bearers also rotate on token refresh,
	// which retires entries naturally.
	idleTTL = 15 * time.Minute
	// maxPool bounds the pool against bearer churn (each token refresh
	// keys a new entry). Oldest-idle entries go first.
	maxPool = 256
)

// callTool resends once, never a write that may have run.
func (m *mcpCaller) callTool(ctx context.Context, token, tool string, args map[string]any) (text string, isToolError bool, err error) {
	entry := m.entryFor(token, bearer.ExpiryFromContext(ctx), port.ReaderKey(ctx))
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()

	callReq := mcp.CallToolRequest{}
	callReq.Params.Name = tool
	callReq.Params.Arguments = args

	var lastErr error
	for range 2 {
		c, err := m.connOf(ctx, entry, token)
		if err != nil {
			// Initialize failed against a fresh session — nothing to
			// retry; the broker's answer would not change.
			return "", false, fmt.Errorf("initialize mcp session: %w", err)
		}
		res, err := c.client.CallTool(ctx, callReq)
		if err == nil {
			var sb strings.Builder
			for _, content := range res.Content {
				if tc, ok := content.(mcp.TextContent); ok {
					sb.WriteString(tc.Text)
				}
			}
			return sb.String(), res.IsError, nil
		}
		if errors.Is(err, mcp.ErrInvalidParams) || errors.Is(err, mcp.ErrMethodNotFound) {
			// The broker answered on a live session: a rebuild would hear the same.
			return "", false, fmt.Errorf("call %s: %w", tool, err)
		}
		m.invalidate(entry, c)
		lastErr = fmt.Errorf("call %s: %w", tool, err)
		if class, _ := toolvocab.ClassOf(tool); class.Write && !neverRan(err) {
			return "", false, fmt.Errorf("%w: %w", domain.ErrOutcomeUnknown, lastErr)
		}
		if ctx.Err() != nil || isUnauthorized(err) {
			// Cancelled, or the bearer itself was rejected — a rebuild
			// would re-fail at initialize with the same answer.
			break
		}
	}
	return "", false, lastErr
}

// neverRan reports a call that failed before reaching its tool.
func neverRan(err error) bool {
	dial, ok := errors.AsType[*net.OpError](err)
	return isUnauthorized(err) || ok && dial.Op == "dial" || errors.Is(err, transport.ErrSessionTerminated) ||
		strings.Contains(err.Error(), "request failed with status 4") // mcp-go's wording for HTTP 4xx
}

// entryFor returns the bearer's pool slot, stamped with what the caller
// knows, and sweeps idle and overflow entries. The sweep spares the stamped
// entry, so no in-flight call loses its client; only invalidate closes one.
func (m *mcpCaller) entryFor(token string, expires time.Time, reader string) *pooledEntry {
	var toClose []*mcpclient.Client

	m.mu.Lock()
	now := m.now()
	entry, ok := m.pool[token]
	var worlds []string
	if !ok {
		// Before the sweep, which may evict the reader's only other entry.
		worlds = m.worldsOfLocked(reader)
	}
	for key, e := range m.pool {
		if key != token && now.Sub(e.lastUsed) >= idleTTL {
			if e.conn != nil {
				toClose = append(toClose, e.conn.client)
			}
			delete(m.pool, key)
		}
	}
	if len(m.pool) >= maxPool {
		toClose = append(toClose, m.evictOldestLocked(token)...)
	}
	if !ok {
		entry = &pooledEntry{worlds: worlds}
		m.pool[token] = entry
	}
	entry.lastUsed = now
	if !expires.IsZero() {
		entry.expires = expires
	}
	if reader != "" {
		entry.reader = reader
	}
	m.mu.Unlock()

	// Close evicted sessions outside the pool lock — Close does I/O.
	for _, c := range toClose {
		_ = c.Close()
	}
	return entry
}

// worldsOfLocked is reader's world list, the same on all its entries, nil
// when no bearer the broker accepts holds one. A refreshed bearer starts from
// it, or no watch could renew on it before its own list. Caller holds m.mu.
func (m *mcpCaller) worldsOfLocked(reader string) []string {
	if reader == "" {
		return nil
	}
	for _, e := range m.pool {
		if e.reader == reader && !e.refused && e.worlds != nil {
			return e.worlds
		}
	}
	return nil
}

// evictOldestLocked drops the longest-idle entry (never the current key) to
// hold the size cap. Caller holds m.mu.
func (m *mcpCaller) evictOldestLocked(current string) []*mcpclient.Client {
	var oldestKey string
	var oldest time.Time
	for key, e := range m.pool {
		if key == current {
			continue
		}
		if oldestKey == "" || e.lastUsed.Before(oldest) {
			oldestKey, oldest = key, e.lastUsed
		}
	}
	if oldestKey == "" {
		return nil
	}
	e := m.pool[oldestKey]
	delete(m.pool, oldestKey)
	if e.conn != nil {
		return []*mcpclient.Client{e.conn.client}
	}
	return nil
}

// connOf returns the entry's live MCP session, building one when absent. A
// bearer the broker refuses is marked, so no watch borrows it on the world
// list a refreshed entry holds unproven.
func (m *mcpCaller) connOf(ctx context.Context, entry *pooledEntry, token string) (*mcpConn, error) {
	conn, err := m.buildConn(ctx, entry, token)
	if isUnauthorized(err) {
		m.mu.Lock()
		entry.refused = true
		m.mu.Unlock()
	}
	return conn, err
}

// buildConn builds and initializes the entry's session under the entry lock,
// so concurrent reads pay one initialize.
func (m *mcpCaller) buildConn(ctx context.Context, entry *pooledEntry, token string) (*mcpConn, error) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.conn != nil {
		return entry.conn, nil
	}

	opts := []transport.StreamableHTTPCOption{
		transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + token}),
	}
	if m.http != nil {
		opts = append(opts, transport.WithHTTPBasicClient(m.http))
	}
	c, err := mcpclient.NewStreamableHttpClient(m.mcpURL, opts...)
	if err != nil {
		return nil, fmt.Errorf("build mcp client: %w", err)
	}
	if err := c.Start(ctx); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("start mcp client: %w", err)
	}
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "demarkus-library", Version: "0.1.0"}
	if _, err := c.Initialize(ctx, initReq); err != nil {
		_ = c.Close()
		return nil, err
	}
	entry.conn = &mcpConn{client: c, listener: mcpwatch.NewListener(c)}
	return entry.conn, nil
}

// invalidate retires a failed session so the next call rebuilds. The pointer
// compare makes it idempotent under races: only the goroutine that observes
// the still-current failed session nils and closes it; latecomers see a nil
// or already-rebuilt session and do nothing.
func (m *mcpCaller) invalidate(entry *pooledEntry, failed *mcpConn) {
	entry.mu.Lock()
	current := entry.conn == failed
	if current {
		entry.conn = nil
	}
	entry.mu.Unlock()
	if current {
		_ = failed.client.Close()
	}
}

// close shuts down every pooled session. Called from Gateway.Close at
// process shutdown.
func (m *mcpCaller) close() {
	m.mu.Lock()
	entries := make([]*pooledEntry, 0, len(m.pool))
	for _, e := range m.pool {
		entries = append(entries, e)
	}
	m.pool = make(map[string]*pooledEntry)
	m.mu.Unlock()

	for _, e := range entries {
		e.mu.Lock()
		if e.conn != nil {
			_ = e.conn.client.Close()
			e.conn = nil
		}
		e.mu.Unlock()
	}
}
