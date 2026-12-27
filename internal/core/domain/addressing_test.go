package domain

import "testing"

func TestIsVersionPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/demarkus-library/plans/reading-room.md/v17", true},
		{"/index.md/v1", true},
		{"/a/b/c.md/v1234", true},
		{"/plans/reading-room.md", false},   // the document itself
		{"/plans/", false},                  // a listing
		{"/notes/v2", false},                // a document named v2, not an edition
		{"/plans/reading-room.md/v", false}, // no number
		{"/plans/reading-room.md/v1a", false},
		{"/plans/reading-room.md/draft", false},
		{"/v1", false}, // no parent document
		{"", false},
	} {
		if got := IsVersionPath(tc.path); got != tc.want {
			t.Errorf("IsVersionPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// A listing and an edition are different things and must not be confused.
func TestIsVersionPathIsDisjointFromListing(t *testing.T) {
	for _, p := range []string{"/plans/reading-room.md/v3", "/plans/", "/plans/x.md"} {
		if IsVersionPath(p) && IsListingPath(p) {
			t.Errorf("%q classified as both an edition and a listing", p)
		}
	}
}

func TestResolveHref(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, href string
		want       LinkTarget
		wantOK     bool
	}{
		{name: "relative joins the document dir", href: "rollback.md", want: LinkTarget{Ref: Ref{World: "root", Path: "/ops/rollback.md"}}, wantOK: true},
		{name: "absolute stays in world", href: "/index.md#top", want: LinkTarget{Ref: Ref{World: "root", Path: "/index.md"}, Fragment: "top"}, wantOK: true},
		{name: "mark URL crosses worlds", href: "mark://soul/adr/", want: LinkTarget{Ref: Ref{World: "soul", Path: "/adr/"}}, wantOK: true},
		{name: "bare mark authority is the world root", href: "mark://soul", want: LinkTarget{Ref: Ref{World: "soul", Path: "/"}}, wantOK: true},
		{name: "percent-encoded version path decodes", href: "%2Fops%2Fdeploy.md/v2", want: LinkTarget{Ref: Ref{World: "root", Path: "/ops/deploy.md/v2"}}, wantOK: true},
		{name: "escaped hash stays in the file name", href: "a%23b.md#top", want: LinkTarget{Ref: Ref{World: "root", Path: "/ops/a#b.md"}, Fragment: "top"}, wantOK: true},
		{name: "escaped question mark stays in the file name", href: "a%3Fb.md", want: LinkTarget{Ref: Ref{World: "root", Path: "/ops/a?b.md"}}, wantOK: true},
		{name: "external scheme is not ours", href: "https://example.com/x.md"},
		{name: "in-page anchor is not a target", href: "#steps"},
		{name: "empty href", href: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ResolveHref(tt.href, "root", "/ops/deploy.md")
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("ResolveHref(%q) = %+v, %v; want %+v, %v", tt.href, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestMarkURL_ReadsBackAsTheSameDocument(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, path, want string }{
		{"plain", "/plans/x.md", "mark://root/plans/x.md"},
		{"listing", "/plans/", "mark://root/plans/"},
		{"space and parentheses", "/my notes (1).md", "mark://root/my%20notes%20%281%29.md"},
		{"URL characters", "/a#b?100%.md", "mark://root/a%23b%3F100%25.md"},
		{"a name that looks escaped", "/a%20b.md", "mark://root/a%2520b.md"},
		{"other scripts stay readable", "/café/日本.md", "mark://root/café/日本.md"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := MarkURL("root", tt.path)
			if got != tt.want {
				t.Errorf("MarkURL(%q) = %q; want %q", tt.path, got, tt.want)
			}
			if back, ok := ResolveHref(got, "other", "/"); !ok || back != (LinkTarget{World: "root", Path: tt.path}) {
				t.Errorf("ResolveHref(%q) = %+v, %v; want %q in root", got, back, ok, tt.path)
			}
			if back := UnescapePath(EscapePath(tt.path)); back != tt.path {
				t.Errorf("UnescapePath(EscapePath(%q)) = %q", tt.path, back)
			}
		})
	}
	if got := UnescapePath("/100%.md"); got != "/100%.md" {
		t.Errorf("UnescapePath kept %q; want a path that was never escaped as written", got)
	}
}

func TestIsHostShaped(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"root", false},
		{"team-a", false},
		{"soul.demarkus.io", true},
		{"soul.demarkus.io:6309", true},
		{"localhost:6309", true},
		{"localhost", true},
		{"2001:db8::1", true},
	}
	for _, tc := range cases {
		if got := IsHostShaped(tc.in); got != tc.want {
			t.Errorf("IsHostShaped(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// HostKey appends the default port only when one is absent.
func TestHostKey(t *testing.T) {
	for in, want := range map[string]string{
		"soul.demarkus.io":      "soul.demarkus.io:6309",
		"soul.demarkus.io:6309": "soul.demarkus.io:6309",
		"localhost:6401":        "localhost:6401",
		"":                      "",
		// IPv6: a bare literal must be bracketed before the default port; a
		// bracketed literal that already carries a port is left alone.
		"2001:db8::1":        "[2001:db8::1]:6309",
		"[2001:db8::1]:6310": "[2001:db8::1]:6310",
	} {
		if got := HostKey(in); got != want {
			t.Errorf("HostKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorldKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b string
		want bool
	}{
		{"equal names", "root", "root", true},
		{"different names", "root", "team-a", false},
		{"host with and without port", "soul.demarkus.io", "soul.demarkus.io:6309", true},
		{"host case", "Soul.Demarkus.io:6309", "soul.demarkus.io", true},
		{"different ports, same host", "localhost:6309", "localhost:7000", false},
		{"different hosts", "a.example.org", "b.example.org", false},
		{"name never matches a host", "root", "root:6309", false},
		{"bracketed ipv6", "[::1]:6309", "::1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorldKey(tc.a) == WorldKey(tc.b); got != tc.want {
				t.Errorf("WorldKey(%q) == WorldKey(%q) is %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
