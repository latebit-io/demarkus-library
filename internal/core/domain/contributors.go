package domain

import (
	"iter"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ListedEdition is a VERSIONS result before the snapshot has been read.
type ListedEdition struct {
	Path    string
	Version int
	Stamp   string
}

// ListedEditions accepts only matching labels and addresses for this
// document. Retention can leave gaps, so never infer the intervening paths.
func ListedEditions(body, path string) iter.Seq[ListedEdition] {
	return func(yield func(ListedEdition) bool) {
		for line := range strings.SplitSeq(body, "\n") {
			row, ok := strings.CutPrefix(line, "- [v")
			if !ok {
				continue
			}
			label, rest, _ := strings.Cut(row, "](")
			n, err := strconv.Atoi(label)
			if err != nil || n <= 0 {
				continue
			}
			href, tail, ok := strings.Cut(rest, ")")
			target, err := url.PathUnescape(href)
			if !ok || err != nil || target != path+"/v"+strconv.Itoa(n) {
				continue
			}
			if !yield(ListedEdition{Path: target, Version: n, Stamp: strings.TrimPrefix(tail, " - ")}) {
				return
			}
		}
	}
}

// EditionCredit keeps a stored user (often an email) and the writing agent
// together. A world can supply either, both or neither.
type EditionCredit struct {
	Version     int
	Modified    time.Time
	User, Agent string
	Unavailable bool // listed by history but the snapshot could not be verified
}

// Contributions covers listed editions through the one on screen, newest
// first. Retention or unavailable editions can leave Checked below Through.
type Contributions struct {
	Editions   []EditionCredit
	Through    int
	Checked    int
	Uncredited int // read successfully, with neither user nor agent
}
