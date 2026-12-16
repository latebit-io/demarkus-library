package service

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"golang.org/x/sync/errgroup"
)

const (
	creditBatch = 4
	creditTTL   = 5 * time.Minute
)

// Contributors checks the pinned editions under this reader's identity.
// VERSIONS supplies only dates and links, so discard each body after reading its credits.
func (s *ReadingService) Contributors(ctx context.Context, ref domain.Ref, through int, progress func(int, int)) (domain.Contributions, error) {
	history, err := s.Versions(ctx, ref.World, ref.Path)
	if err != nil {
		return domain.Contributions{}, err
	}
	versions := retainedEditions(history.Body, ref.Path, through)
	if len(versions) == 0 {
		return domain.Contributions{}, domain.ErrNotFound
	}
	if through == 0 {
		through = max(versions[0].Version, metaCount(history.Metadata, "current"))
	}
	result := domain.Contributions{Through: through, Editions: versions}
	for offset := 0; offset < len(versions); offset += creditBatch {
		if ctx.Err() != nil {
			break
		}
		if progress != nil {
			progress(offset, len(versions))
		}
		batch := versions[offset:min(offset+creditBatch, len(versions))]
		group, batchCtx := errgroup.WithContext(ctx)
		for i, listed := range batch {
			group.Go(func() error {
				credit, err := s.readCredit(batchCtx, ref, listed.Version)
				if errors.Is(err, domain.ErrUnauthorized) {
					return err
				}
				// If a snapshot is missing, keep the dated entry from VERSIONS
				// and leave it marked unavailable, never anonymous.
				if err == nil {
					if credit.Modified.IsZero() {
						credit.Modified = listed.Modified
					}
					batch[i] = credit
				}
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return domain.Contributions{}, err
		}
	}
	for _, credit := range versions {
		if !credit.Unavailable {
			result.Checked++
			if credit.User == "" && credit.Agent == "" {
				result.Uncredited++
			}
		}
	}
	// A slow history still has a usable timeline. A retry only needs to
	// read the missing credits after re-checking the listing.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && result.Checked > 0 {
		return result, nil
	}
	return result, ctx.Err()
}

func retainedEditions(body, path string, through int) []domain.EditionCredit {
	var versions []domain.EditionCredit
	for row := range domain.ListedEditions(body, path) {
		if through > 0 && row.Version > through {
			continue
		}
		versions = append(versions, domain.EditionCredit{
			Version: row.Version, Modified: editionTime(row.Stamp), Unavailable: true,
		})
	}
	slices.SortStableFunc(versions, func(a, b domain.EditionCredit) int { return cmp.Compare(b.Version, a.Version) })
	return slices.CompactFunc(versions, func(a, b domain.EditionCredit) bool { return a.Version == b.Version })
}

// Older worlds may omit a timestamp. Keep the credit and show no guessed date.
func editionTime(stamp string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(stamp))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// A fresh history gates even a cache hit. Only immutable, verified edition
// numbers are cached, scoped to the requesting reader by ttlCache.
func (s *ReadingService) readCredit(ctx context.Context, ref domain.Ref, edition int) (domain.EditionCredit, error) {
	path := ref.Path + "/v" + strconv.Itoa(edition)
	key := ref.World + "\x00" + path
	if credit, ok := s.credits.getFresh(ctx, key, creditTTL); ok {
		return credit, nil
	}
	select {
	case s.creditReads <- struct{}{}:
		defer func() { <-s.creditReads }()
	case <-ctx.Done():
		return domain.EditionCredit{}, ctx.Err()
	}
	epoch := s.credits.epoch(key)
	raw, err := s.world.Fetch(ctx, ref.World, path)
	if err != nil {
		return domain.EditionCredit{}, err
	}
	if metaCount(raw.Metadata, "version") != edition {
		return domain.EditionCredit{}, errors.New("unexpected edition in contributor history")
	}
	// Broker fields can be slices of the entire response. Clone just the
	// two labels so the short-lived cache never retains document bodies.
	credit := domain.EditionCredit{
		Version:  edition,
		Modified: editionTime(raw.Metadata["modified"]),
		User:     strings.Clone(strings.TrimSpace(raw.Metadata["user"])),
		Agent:    strings.Clone(strings.TrimSpace(raw.Metadata["agent"])),
	}
	s.credits.put(ctx, key, epoch, credit)
	return credit, nil
}
