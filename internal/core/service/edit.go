package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The cataloging desk's write use cases (Phase 3; plans/phase-3-cataloging-desk.md).
// The library stays a projection of the demarkus write protocol: EditDraft reads
// the source to pre-fill the form, Preview renders the edit buffer with the same
// renderer the reader uses, and Publish writes then re-reads live so the room
// shows fresh content immediately (focused-live policy).

// EditDraft fetches the source view for the edit form: the raw markdown plus the
// current out-of-band metadata and version. Metadata is split for the form — the
// status: axis becomes its own field so the picker round-trips the badge.
func (s *ReadingService) EditDraft(ctx context.Context, world, path string) (domain.EditDraft, error) {
	raw, err := s.world.Fetch(ctx, world, path)
	if err != nil {
		return domain.EditDraft{}, err
	}
	ordinary, status := splitStatusAxis(splitTags(raw.Metadata["tags"]))
	// A fetched existing document always carries a version; if it can't be read
	// we refuse the draft rather than silently using 0 (the create sentinel),
	// which would bypass the conflict guard on save (don't swallow the error).
	version, err := strconv.Atoi(strings.TrimSpace(raw.Metadata["version"]))
	if err != nil {
		return domain.EditDraft{}, fmt.Errorf("edit draft %q: unreadable version metadata %q: %w", path, raw.Metadata["version"], err)
	}
	return domain.EditDraft{
		Path:       raw.Path,
		Body:       raw.Body,
		Title:      raw.Metadata["title"],
		Tags:       ordinary,
		Importance: strings.TrimSpace(raw.Metadata["importance"]),
		Status:     status,
		Version:    version,
	}, nil
}

// Preview renders edit-buffer markdown to sanitized HTML — the desk's live
// preview. Same renderer as the reader, so what you see is what publishes.
func (s *ReadingService) Preview(markdown string) (domain.Rendered, error) {
	return s.renderer.Render(markdown)
}

// Publish writes the document, then re-reads it live so the cache refreshes
// (focused-live). A stale non-zero ExpectedVersion yields a MergeCandidate with
// nothing written; a create over an existing path is domain.ErrConflict.
func (s *ReadingService) Publish(ctx context.Context, req domain.PublishRequest) (domain.Document, *domain.MergeCandidate, error) {
	res, err := s.world.Publish(ctx, req)
	if err != nil {
		return domain.Document{}, nil, err
	}
	if res.Merge != nil {
		if res.Merge.Fields, err = s.mergedFields(ctx, &req, res.Merge.PublishAtVersion); err != nil {
			return domain.Document{}, nil, err
		}
		return domain.Document{}, res.Merge, nil
	}
	s.invalidateTopology(domain.Change{World: req.World, Path: req.Path})
	doc, err := s.Read(ctx, req.World, req.Path)
	return doc, nil, err
}

// invalidateTopology drops the floor, the universe name index and the world's
// map and name index under every spelling of the world, so a write shows at
// once instead of at the next TTL rebuild. The hub moves with its export.
func (s *ReadingService) invalidateTopology(change domain.Change) {
	world := domain.WorldKey(change.World)
	sameWorld := func(scope string) bool { return domain.WorldKey(scope) == world }
	s.floor.invalidate(universe)
	s.worldMaps.invalidateMatching(sameWorld)
	s.names.invalidateMatching(sameWorld)
	// Generated graph data is no catalog row, so its writes leave the
	// universe index standing.
	if !change.Derived {
		s.names.invalidate(universe)
	}
	if s.hub != "" && sameWorld(s.hub) && (change.Resync || change.Path == hubGraphPath) {
		s.hubs.invalidate(universe)
	}
}

// Append adds body to the end of the document then re-reads it live (refreshing
// the cache). The lightweight "add to" — metadata is preserved and the version
// auto-resolves, so it carries no PublishMeta.
func (s *ReadingService) Append(ctx context.Context, world, path, body string) (domain.Document, error) {
	if _, err := s.world.Append(ctx, world, path, body); err != nil {
		return domain.Document{}, err
	}
	s.invalidateTopology(domain.Change{World: world, Path: path})
	return s.Read(ctx, world, path)
}

// mergedFields keeps another editor's field changes unless req changed the
// same field: saving the candidate would otherwise undo them unseen.
func (s *ReadingService) mergedFields(ctx context.Context, req *domain.PublishRequest, newerVersion int) (domain.MetaFields, error) {
	opened, err := s.EditDraft(ctx, req.World, req.Path+"/v"+strconv.Itoa(req.ExpectedVersion))
	if err != nil {
		return domain.MetaFields{}, fmt.Errorf("merge fields: %w", err)
	}
	newer, err := s.EditDraft(ctx, req.World, req.Path+"/v"+strconv.Itoa(newerVersion))
	if err != nil {
		return domain.MetaFields{}, fmt.Errorf("merge fields: %w", err)
	}
	tags, status := splitStatusAxis(req.Meta.Tags)
	return domain.MetaFields{
		Title:      mergedField(opened.Title, req.Meta.Title, newer.Title),
		Tags:       mergedTags(opened.Tags, tags, newer.Tags),
		Importance: mergedField(opened.Importance, req.Meta.Importance, newer.Importance),
		Status:     mergedField(opened.Status, status, newer.Status),
	}, nil
}

func mergedField(opened, mine, newer string) string {
	if strings.TrimSpace(mine) == strings.TrimSpace(opened) {
		return newer
	}
	return mine
}

func mergedTags(opened, mine, newer []string) []string {
	var tags []string
	for _, tag := range newer {
		if slices.Contains(mine, tag) || !slices.Contains(opened, tag) {
			tags = append(tags, tag)
		}
	}
	for _, tag := range mine {
		if !slices.Contains(opened, tag) && !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}

// splitStatusAxis separates the status: axis tag (the trust-signal badge) from
// the ordinary tags — the form edits them as distinct controls (ADR 0005
// decision 7; status is a picker, not a free tag).
func splitStatusAxis(tags []string) (ordinary []string, status string) {
	for _, t := range tags {
		if v, ok := strings.CutPrefix(t, "status:"); ok {
			status = v
			continue
		}
		ordinary = append(ordinary, t)
	}
	return ordinary, status
}
