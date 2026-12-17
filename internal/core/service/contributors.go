package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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

var errCreditBudget = errors.New("contributor read exceeds remaining time budget")

// Allow two quick batches, then one batch per second across the service.
// A cold history must leave the broker capacity for ordinary reading.
func (s *ReadingService) waitCredit(ctx context.Context) error {
	if err := s.creditBudget.Wait(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// One token always fits the burst. The next slot is past the deadline.
		return fmt.Errorf("%w: %w", errCreditBudget, err)
	}
	return nil
}

// Contributors checks the pinned editions under this reader's identity.
// VERSIONS supplies only dates and links, so discard each body after reading its credits.
func (s *ReadingService) Contributors(ctx context.Context, ref domain.Ref, through int, progress func(int, int)) (domain.Contributions, error) {
	if err := s.waitCredit(ctx); err != nil {
		return domain.Contributions{}, fmt.Errorf("list contributor editions %s%s: %w", ref.World, ref.Path, err)
	}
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
				// A retained entry can vanish between listing and reading.
				if errors.Is(err, domain.ErrNotFound) {
					return nil
				}
				if err != nil {
					return fmt.Errorf("fetch contributor edition %s%s/v%d: %w", ref.World, ref.Path, listed.Version, err)
				}
				if credit.Modified.IsZero() {
					credit.Modified = listed.Modified
				}
				batch[i] = credit
				return nil
			})
		}
		if err = group.Wait(); err != nil {
			if errors.Is(err, errCreditBudget) || (errors.Is(err, context.DeadlineExceeded) && ctx.Err() == context.DeadlineExceeded) {
				break
			}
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
	if err == nil {
		err = ctx.Err()
	}
	if result.Checked > 0 && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errCreditBudget)) {
		return result, nil
	}
	return result, err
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
	if err := s.waitCredit(ctx); err != nil {
		return domain.EditionCredit{}, err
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
