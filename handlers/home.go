package handlers

import (
	"bytes"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// The landing page's match list, as HLTV's front page has it: the matches being played, the ones to come
// grouped by day, then the latest results, each row a link straight to its match page. It stays off the page
// until the bracket has matches with both teams known.

// homeResults is how many results the landing page shows; /matches has the rest.
const homeResults = 5

// homeRow is one match on the landing page with its stage named.
type homeRow struct {
	M     matchView
	Stage string
}

// homeDay is the matches set for one day in Ulaanbaatar, «Бямба · 11.21»; "" heads the matches with no start time.
type homeDay struct {
	Label string
	Rows  []homeRow
}

type homeMatches struct {
	Live []homeRow
	Days []homeDay
	Done []homeRow
	More bool // results beyond homeResults, so the «all matches» link says so
}

// Any reports whether there is a match to list.
func (h homeMatches) Any() bool { return len(h.Live)+len(h.Days)+len(h.Done) > 0 }

func (s *Server) homeMatchList() (homeMatches, error) {
	b, err := s.liveBracket()
	if err != nil {
		return homeMatches{}, err
	}
	live, next, done := matchLists(b)
	row := func(m matchView) homeRow { return homeRow{M: m, Stage: stageLabel(&b, &m)} }
	var h homeMatches
	for _, m := range live {
		h.Live = append(h.Live, row(m))
	}
	for _, m := range next {
		label := ""
		if m.ScheduledAt != nil {
			label = weekdays[ub(m.ScheduledAt).Weekday()] + " · " + ub(m.ScheduledAt).Format("01.02")
		}
		if n := len(h.Days); n == 0 || h.Days[n-1].Label != label {
			h.Days = append(h.Days, homeDay{Label: label})
		}
		d := &h.Days[len(h.Days)-1]
		d.Rows = append(d.Rows, row(m))
	}
	if len(done) > homeResults {
		done, h.More = done[:homeResults], true
	}
	for _, m := range done {
		h.Done = append(h.Done, row(m))
	}
	return h, nil
}

// homeMatchesHTML is the landing page's match section; "" while there is no match to list.
func (s *Server) homeMatchesHTML() (string, error) {
	h, err := s.homeMatchList()
	if err != nil || !h.Any() {
		return "", err
	}
	var out bytes.Buffer
	s.parseTemplates()
	if err := s.templates.ExecuteTemplate(&out, "homematches", h); err != nil {
		return "", err
	}
	return out.String(), nil
}

// homeMatchesFragment is /home/matches: the section alone, which the landing page swaps in when a match changes.
func (s *Server) homeMatchesFragment(c fiber.Ctx) error {
	html, err := s.homeMatchesHTML()
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-cache")
	c.Type("html")
	return c.SendString(html)
}

// withHomeMatches puts the match section, its nav link and the hero's button into the landing page, or drops their markers.
func withHomeMatches(page, section string) string {
	link, hero := "", ""
	if section != "" {
		link = `<li><a href="#matches">Тоглолтууд</a></li>`
		hero = `<a href="#matches" class="pill pill-line">Тоглолтууд</a>`
	}
	return strings.NewReplacer("<!--MATCHES-->", section, "<!--MATCHES-NAV-->", link, "<!--MATCHES-HERO-->", hero).Replace(page)
}
