package web

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

type pulseVM struct {
	StreamURL   string // only the focused pane listens
	Presence    *presenceVM
	List        pulseListVM
	Unavailable bool
}

type pulseListVM struct {
	World string // show a shared world once, otherwise label each entry
	Days  []pulseDayVM
}

type pulseDayVM struct {
	Day   string
	Items []pulseItemVM
}

type pulseItemVM struct {
	World, Path, Folder string
	Title, Action, Op   string
	Link                *previewLinkVM // archived documents have no target
	EditionURL          string
	Version             int
	Person, Agent       string
	Clock, Stamp        string
	Fresh               bool
}

// The day belongs to the world's write, even after midnight or a reconnect.
// Only a change since a previous frame gets a moment of fresh ink.
func pulseList(pulses, previous []domain.Pulse, t trail, idx int) pulseListVM {
	var list pulseListVM
	if len(pulses) == 0 {
		return list
	}
	list.World = pulses[0].World
	for i := range pulses {
		p := &pulses[i]
		if p.World != list.World {
			list.World = ""
		}
		at := p.At.UTC()
		day := at.Format("Monday, 2 January 2006")
		if len(list.Days) == 0 || list.Days[len(list.Days)-1].Day != day {
			list.Days = append(list.Days, pulseDayVM{Day: day})
		}
		ref := domain.Ref{World: p.World, Path: p.Path}
		item := pulseItemVM{
			World: p.World, Path: p.Path, Folder: strings.Trim(path.Dir(p.Path), "/"),
			Title: activityTitleFor(ref), Action: pulseAction(p.Op), Op: p.Op,
			Version: p.Version, Person: p.User, Agent: p.Agent,
			Clock: at.Format("15:04"), Stamp: at.Format(time.RFC3339),
			Fresh: previous != nil && !slices.ContainsFunc(previous, func(old domain.Pulse) bool { return samePulse(old, *p) }),
		}
		if p.Op != domain.OpArchive {
			link := previewLink(ref, item.Title, trailDocLink(ref, t, idx))
			item.Link = &link
			if p.Version > 0 {
				ref.Path += "/v" + strconv.Itoa(p.Version)
				item.EditionURL = trailDocLink(ref, t, idx)
			}
		}
		group := &list.Days[len(list.Days)-1]
		group.Items = append(group.Items, item)
	}
	return list
}

// WATCH supplies paths, not titles. Give the file a readable label without
// fetching an entire catalog or a document for every edit. Hover reveals the
// actual heading and excerpt through the room's usual preview.
func activityTitleFor(ref domain.Ref) string {
	name := refTitle(ref)
	if name == "index" {
		name = relatedLabel(ref, "")
		if path.Dir(ref.Path) == "/" {
			return name
		}
	}
	if date, err := time.Parse(time.DateOnly, name); err == nil {
		label := date.Format("2 January 2006")
		if path.Base(path.Dir(ref.Path)) == "journal" {
			return "Journal · " + label
		}
		return label
	}
	name = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(name, "-", " "), "_", " "))
	if name == "" {
		return path.Base(ref.Path)
	}
	if path.Base(path.Dir(ref.Path)) == "adr" {
		number, subject, ok := strings.Cut(name, " ")
		if _, err := strconv.Atoi(number); ok && err == nil {
			return "ADR " + number + " · " + activityName(subject)
		}
	}
	return activityName(name)
}

func activityName(name string) string {
	first, size := utf8.DecodeRuneInString(name)
	if size == 0 {
		return name
	}
	return string(unicode.ToUpper(first)) + name[size:]
}

func pulseAction(op string) string {
	switch op {
	case domain.OpPublish:
		return "Published"
	case domain.OpAppend:
		return "Appended"
	case domain.OpArchive:
		return "Archived"
	}
	return "Written"
}
