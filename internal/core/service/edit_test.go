package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestEditDraftSplitsMetadataAndVersion(t *testing.T) {
	gw := fakeGateway{raw: domain.RawDocument{
		Path: "/adr/0007.md",
		Body: "# ADR 7\n\nbody",
		Metadata: map[string]string{
			"title":      "ADR 7",
			"tags":       "adr, decision, status:accepted",
			"importance": "0.9",
			"version":    "7",
		},
	}}
	draft, err := NewReadingService(gw, fakeRenderer{}, nil).EditDraft(t.Context(), "root", "/adr/0007.md")
	if err != nil {
		t.Fatalf("EditDraft: %v", err)
	}
	if draft.Body != "# ADR 7\n\nbody" || draft.Title != "ADR 7" || draft.Version != 7 {
		t.Errorf("draft = %+v", draft)
	}
	if draft.Status != "accepted" {
		t.Errorf("status = %q, want accepted (split from tags)", draft.Status)
	}
	if !reflect.DeepEqual(draft.Tags, []string{"adr", "decision"}) {
		t.Errorf("tags = %v, want [adr decision] (status axis removed)", draft.Tags)
	}
	if draft.Importance != "0.9" {
		t.Errorf("importance = %q", draft.Importance)
	}
}

func TestEditDraftRejectsUnreadableVersion(t *testing.T) {
	// A fetched doc with missing/malformed version must error, not silently
	// become version 0 (the create sentinel) and bypass the conflict guard.
	for _, bad := range []string{"", "nope"} {
		gw := fakeGateway{raw: domain.RawDocument{
			Path: "/x.md", Body: "# X", Metadata: map[string]string{"version": bad},
		}}
		if _, err := NewReadingService(gw, fakeRenderer{}, nil).EditDraft(t.Context(), "root", "/x.md"); err == nil {
			t.Errorf("version %q: EditDraft accepted, want error", bad)
		}
	}
}

func TestPublishWritesThenRereadsLive(t *testing.T) {
	called := ""
	gw := fakeGateway{
		called: &called,
		raw:    domain.RawDocument{Path: "/x.md", Body: "# X", Metadata: map[string]string{"version": "3"}},
	}
	doc, merge, err := NewReadingService(gw, fakeRenderer{html: "<h1>X</h1>"}, nil).
		Publish(t.Context(), domain.PublishRequest{
			World:           "root",
			Path:            "/x.md",
			Body:            "# X",
			Meta:            domain.PublishMeta{Tags: []string{"a"}},
			ExpectedVersion: 2,
		})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if merge != nil {
		t.Errorf("clean publish returned a merge candidate: %+v", merge)
	}
	// After Publish the gateway's last call must be the live re-read (Fetch),
	// so the room shows fresh content (focused-live).
	if called != "Fetch" {
		t.Errorf("last gateway call = %q, want Fetch (re-read after write)", called)
	}
	if doc.Path != "/x.md" || doc.HTML != "<h1>X</h1>" {
		t.Errorf("re-read doc = %+v", doc)
	}
}

func TestPublishPropagatesConflict(t *testing.T) {
	gw := fakeGateway{publishErr: domain.ErrConflict}
	_, _, err := NewReadingService(gw, fakeRenderer{}, nil).
		Publish(t.Context(), domain.PublishRequest{World: "root", Path: "/x.md", Body: "body", ExpectedVersion: 1})
	if err != domain.ErrConflict {
		t.Errorf("err = %v, want ErrConflict (no re-read, surfaced to the desk)", err)
	}
}

// editionGateway answers a fetch with the metadata of that path.
type editionGateway struct {
	fakeGateway
	editions map[string]map[string]string
}

func (g editionGateway) Fetch(_ context.Context, _, path string) (domain.RawDocument, error) {
	meta, ok := g.editions[path]
	if !ok {
		return domain.RawDocument{}, domain.ErrNotFound
	}
	return domain.RawDocument{Path: path, Metadata: meta}, nil
}

func TestMergeFieldsKeepsBothEditorsChanges(t *testing.T) {
	opened := map[string]string{"version": "7", "title": "Old", "tags": "a,b,status:draft"}
	newer := map[string]string{"version": "9", "title": "Theirs", "tags": "a,c,status:wip", "importance": "0.8"}
	for name, tc := range map[string]struct {
		mine domain.PublishMeta
		want domain.MetaFields
	}{
		"untouched": {
			domain.PublishMeta{Title: "Old", Tags: []string{"a", "b", "status:draft"}},
			domain.MetaFields{Title: "Theirs", Tags: []string{"a", "c"}, Importance: "0.8", Status: "wip"},
		},
		"changed": {
			domain.PublishMeta{Title: "Mine", Tags: []string{"b", "d", "status:accepted"}, Importance: "0.2"},
			domain.MetaFields{Title: "Mine", Tags: []string{"c", "d"}, Importance: "0.2", Status: "accepted"},
		},
		"cleared": {
			domain.PublishMeta{},
			domain.MetaFields{Tags: []string{"c"}, Importance: "0.8"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			gw := editionGateway{editions: map[string]map[string]string{"/x.md/v7": opened, "/x.md/v9": newer}}
			got, err := NewReadingService(gw, fakeRenderer{}, nil).
				MergeFields(t.Context(), domain.PublishRequest{World: "root", Path: "/x.md", Meta: tc.mine, ExpectedVersion: 7}, 9)
			if err != nil {
				t.Fatalf("MergeFields: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("fields = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestMergeFieldsNamesTheUnreadEdition(t *testing.T) {
	for name, editions := range map[string]map[string]map[string]string{
		"root/x.md/v7": {"/x.md/v9": {"version": "9"}},
		"root/x.md/v9": {"/x.md/v7": {"version": "7"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewReadingService(editionGateway{editions: editions}, fakeRenderer{}, nil).
				MergeFields(t.Context(), domain.PublishRequest{World: "root", Path: "/x.md", ExpectedVersion: 7}, 9)
			if !errors.Is(err, domain.ErrNotFound) || !strings.Contains(err.Error(), name) {
				t.Errorf("err = %v, want it to name %s", err, name)
			}
		})
	}
}

func TestPublishReturnsMergeCandidate(t *testing.T) {
	// A stale edit comes back as a merge candidate, not a written Document: the
	// service surfaces it and does NOT re-read (nothing was committed).
	called := ""
	gw := fakeGateway{
		called:       &called,
		publishMerge: &domain.MergeCandidate{Body: "merged", PublishAtVersion: 9, HasMarkers: true},
	}
	doc, merge, err := NewReadingService(gw, fakeRenderer{}, nil).
		Publish(t.Context(), domain.PublishRequest{World: "root", Path: "/x.md", Body: "mine", ExpectedVersion: 7})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if merge == nil || merge.Body != "merged" || merge.PublishAtVersion != 9 || !merge.HasMarkers {
		t.Errorf("merge = %+v, want the candidate", merge)
	}
	if doc.Path != "" || doc.HTML != "" {
		t.Errorf("a candidate must carry no Document, got %+v", doc)
	}
	if called != "Publish" {
		t.Errorf("last gateway call = %q, want Publish (no re-read on a candidate)", called)
	}
}

func TestAppendWritesThenRereadsLive(t *testing.T) {
	called := ""
	gw := fakeGateway{
		called: &called,
		raw:    domain.RawDocument{Path: "/log.md", Body: "# Log", Metadata: map[string]string{"version": "4"}},
	}
	doc, err := NewReadingService(gw, fakeRenderer{html: "<h1>Log</h1>"}, nil).
		Append(t.Context(), "root", "/log.md", "\n- entry")
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if called != "Fetch" {
		t.Errorf("last gateway call = %q, want Fetch (re-read after append)", called)
	}
	if doc.Path != "/log.md" || doc.HTML != "<h1>Log</h1>" {
		t.Errorf("re-read doc = %+v", doc)
	}
}

func TestAppendPropagatesError(t *testing.T) {
	gw := fakeGateway{publishErr: domain.ErrWriteUnsupported}
	_, err := NewReadingService(gw, fakeRenderer{}, nil).Append(t.Context(), "h.io", "/x.md", "more")
	if err != domain.ErrWriteUnsupported {
		t.Errorf("err = %v, want ErrWriteUnsupported", err)
	}
}

func TestPreviewRenders(t *testing.T) {
	r, err := NewReadingService(fakeGateway{}, fakeRenderer{html: "<p>hi</p>"}, nil).Preview("hi")
	if err != nil || r.HTML != "<p>hi</p>" {
		t.Errorf("Preview = %+v, %v", r, err)
	}
}
