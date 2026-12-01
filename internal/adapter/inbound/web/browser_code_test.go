//go:build browser && unix

package web

import (
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// Code blocks take the palette of the room's color-scheme, not the OS's
// (#126): a theme forcing one scheme gets that scheme's palette. .na and .py
// each leave one palette unset, so the block's own text shows through.
func TestBrowserCodeFollowsColorScheme(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: `<pre class="chroma"><code><span class="line hl"><span class="ln">1</span>` +
			`<span class="cl"><span class="kd">func</span> main <span class="na">attr</span> <span class="py">prop</span></span></span></code></pre>`},
	}}
	srv := browserServer(t, readingApp(t, svc))
	b := launchBrowser(t)

	const darkText, lightText = "rgb(230, 237, 243)", "rgb(31, 35, 40)"
	dark := map[string]string{"bg": "rgb(13, 17, 23)", "text": darkText, "kd": "rgb(255, 123, 114)",
		"na": darkText, "py": "rgb(121, 192, 255)", "ln": "rgb(110, 118, 129)", "hl": "rgb(110, 118, 129)"}
	light := map[string]string{"bg": "rgb(255, 255, 255)", "text": lightText, "kd": "rgb(0, 0, 0)",
		"na": "rgb(0, 128, 128)", "py": lightText, "ln": "rgb(127, 127, 127)", "hl": "rgb(229, 229, 229)"}
	cases := []struct {
		name, os, scheme string
		want             map[string]string
	}{
		{name: "theme forces dark on a light OS", os: "light", scheme: "only dark", want: dark},
		{name: "theme forces light on a dark OS", os: "dark", scheme: "only light", want: light},
		{name: "room follows a dark OS", os: "dark", want: dark},
		{name: "room follows a light OS", os: "light", want: light},
	}
	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b.emulateScheme(t, c.os)
			raw := b.eval(t, `(() => {
				document.documentElement.style.colorScheme = "`+c.scheme+`";
				const pre = document.querySelector(".pane.focused pre.chroma");
				const block = getComputedStyle(pre);
				const color = sel => getComputedStyle(pre.querySelector(sel)).color;
				return { bg: block.backgroundColor, text: block.color, kd: color(".kd"), na: color(".na"), py: color(".py"),
					ln: color(".ln"), hl: getComputedStyle(pre.querySelector(".hl")).backgroundColor };
			})()`)
			got, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("measuring the code block returned %v", raw)
			}
			for key, want := range c.want {
				if got[key] != want {
					t.Errorf("%s = %v, want %s", key, got[key], want)
				}
			}
		})
	}
}
