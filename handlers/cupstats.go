package handlers

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
)

// The cup's hub pages beside the bracket, as an event page on HLTV has them: every match by when it is
// played, and the players' stats over every map MatchZy reported.

// statRow is one player's line over the cup.
type statRow struct {
	Line liveLine
	Maps int
	Team *bracketTeam
}

// cupStats sums every map line of the cup's matches by player, best rating first.
func (s *Server) cupStats() ([]statRow, error) {
	b, err := loadBracket(s.DB)
	if err != nil {
		return nil, err
	}
	matches := map[uint]*matchView{}
	b.eachMatch(func(m *matchView) { matches[m.ID] = m })
	if len(matches) == 0 {
		return nil, nil
	}
	ids := make([]uint, 0, len(matches))
	for id := range matches {
		ids = append(ids, id)
	}
	var rows []models.MapStat
	if err := s.DB.Where("match_id IN ?", ids).Order("match_id, map_number").Find(&rows).Error; err != nil {
		return nil, err
	}
	by := map[string]*statRow{}
	var order []string
	for _, r := range rows {
		row, ok := by[r.Steam]
		if !ok {
			row = &statRow{Line: liveLine{Steam: r.Steam}}
			by[r.Steam] = row
			order = append(order, r.Steam)
		}
		l := &row.Line
		l.Name = r.Name
		l.Kills += r.Kills
		l.Deaths += r.Deaths
		l.Assists += r.Assists
		l.Damage += r.Damage
		l.Headshots += r.Headshots
		l.KAST += r.KAST
		l.Rounds += r.Rounds
		l.FirstKills += r.FirstKills
		l.FirstDeaths += r.FirstDeaths
		for i, k := range []int{r.K1, r.K2, r.K3, r.K4, r.K5} {
			l.Multi[i] += k
		}
		row.Maps++
		if m := matches[r.MatchID]; m != nil {
			row.Team = map[int]*bracketTeam{1: m.Team1, 2: m.Team2}[r.Side]
		}
	}
	out := make([]statRow, 0, len(order))
	for _, steam := range order {
		out = append(out, *by[steam])
	}
	slices.SortStableFunc(out, func(a, b statRow) int {
		return cmp.Or(cmp.Compare(b.Line.rating(), a.Line.rating()), cmp.Compare(b.Line.Kills, a.Line.Kills))
	})
	return out, nil
}

// hubPage is a page of the cup's hub: the event head and the page's own content.
type hubPage struct {
	Tab     string
	Bracket bracketState
	Stats   []statRow
	Live    []matchView
	Next    []matchView
	Done    []matchView
}

// cupStatsPage is /stats.
func (s *Server) cupStatsPage(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	rows, err := s.cupStats()
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "cupstats", hubPage{Tab: "stats", Bracket: b, Stats: rows})
}

// cupMatchesPage is /matches: the matches being played, then the ones to come by start time, then the results,
// latest first.
func (s *Server) cupMatchesPage(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	page := hubPage{Tab: "matches", Bracket: b}
	b.eachMatch(func(m *matchView) {
		switch {
		case m.Live != nil:
			page.Live = append(page.Live, *m)
		case m.Status == models.MatchDone && (m.Team1 != nil && m.Team2 != nil):
			page.Done = append(page.Done, *m)
		case m.Status == models.MatchReady && m.Team1 != nil && m.Team2 != nil:
			page.Next = append(page.Next, *m)
		}
	})
	slices.SortStableFunc(page.Next, func(a, b matchView) int {
		if earlier(a.Match, b.Match) {
			return -1
		}
		if earlier(b.Match, a.Match) {
			return 1
		}
		return 0
	})
	slices.SortStableFunc(page.Done, func(a, b matchView) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "cupmatches", page)
}

// LiveCount is how many matches are being played, for the event head's LIVE mark.
func (b bracketState) LiveCount() int { return len(b.LiveMatches()) }

// TeamCount is how many teams play the cup.
func (b bracketState) TeamCount() int {
	if n := len(b.Seeded); n > 0 {
		return n
	}
	return len(b.Draft.Teams)
}

// dayClock writes a start time the way HLTV's cards do, the day's name and the time in Ulaanbaatar: «Бямба 10:00».
func dayClock(t *time.Time) string {
	if t == nil {
		return ""
	}
	u := ub(t)
	days := [...]string{"Ням", "Даваа", "Мягмар", "Лхагва", "Пүрэв", "Баасан", "Бямба"}
	return fmt.Sprintf("%s %s", days[u.Weekday()], u.Format("15:04"))
}

// eventHead is what the event head shows: the tab the page is, and the bracket for its facts.
type eventHead struct {
	Tab string
	B   bracketState
}

func evHead(tab string, b bracketState) eventHead { return eventHead{Tab: tab, B: b} }
