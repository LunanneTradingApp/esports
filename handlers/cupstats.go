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
	names, err := s.sitePlayers()
	if err != nil {
		return nil, err
	}
	out := make([]statRow, 0, len(order))
	for _, steam := range order {
		row := *by[steam]
		if n := names[steam].Discord; n != "" && n != row.Line.Name {
			row.Line.Game, row.Line.Name = row.Line.Name, n
		}
		out = append(out, row)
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
	page.Live, page.Next, page.Done = matchLists(b)
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "cupmatches", page)
}

// matchLists sorts the cup's matches as HLTV's matches page does: those being played, those to come by start
// time, and the results, latest first. Matches still waiting for a team are left out.
func matchLists(b bracketState) (live, next, done []matchView) {
	b.eachMatch(func(m *matchView) {
		switch {
		case m.Live != nil:
			live = append(live, *m)
		case m.Status == models.MatchDone && (m.Team1 != nil && m.Team2 != nil):
			done = append(done, *m)
		case m.Status == models.MatchReady && m.Team1 != nil && m.Team2 != nil:
			next = append(next, *m)
		}
	})
	slices.SortStableFunc(next, func(a, b matchView) int {
		if earlier(a.Match, b.Match) {
			return -1
		}
		if earlier(b.Match, a.Match) {
			return 1
		}
		return 0
	})
	slices.SortStableFunc(done, func(a, b matchView) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return live, next, done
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
	return fmt.Sprintf("%s %s", weekdays[u.Weekday()], u.Format("15:04"))
}

// weekdays names the days of the week, Sunday first as time.Weekday counts them.
var weekdays = [...]string{"Ням", "Даваа", "Мягмар", "Лхагва", "Пүрэв", "Баасан", "Бямба"}

// eventHead is what the event head shows: the tab the page is, and the bracket for its facts.
type eventHead struct {
	Tab string
	B   bracketState
}

func evHead(tab string, b bracketState) eventHead { return eventHead{Tab: tab, B: b} }

// peekPlayer is one player in a match's hover card: the cup rating once they played a map, else the draft level.
type peekPlayer struct {
	Name, Avatar string
	Steam        string // the Steam name, small under the name
	Captain      bool
	Rating       string // "" before a map
	Good         bool
	Level        *int
}

// peekView is a bracket card's hover card: both teams and their lineups side by side.
type peekView struct {
	M    matchView
	Rows [][2]*peekPlayer
}

// matchPeek is GET /matches/:id/peek, the hover card's content.
func (s *Server) matchPeek(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	m := b.findMatch(fiber.Params[uint](c, "id"))
	if m == nil || m.Team1 == nil || m.Team2 == nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	stats, err := s.cupStats()
	if err != nil {
		return err
	}
	rating := map[string]liveLine{}
	for _, r := range stats {
		rating[r.Line.Steam] = r.Line
	}
	var ids []uint
	for _, t := range []*bracketTeam{m.Team1, m.Team2} {
		for _, mb := range t.Members {
			ids = append(ids, mb.PlayerID)
		}
	}
	var players []models.Player
	if err := s.DB.Where("id IN ?", ids).Find(&players).Error; err != nil {
		return err
	}
	steam := map[uint]string{}
	for _, p := range players {
		steam[p.ID] = p.SteamID
	}
	lineup := func(t *bracketTeam) []*peekPlayer {
		var out []*peekPlayer
		for _, mb := range t.Members {
			p := &peekPlayer{Name: mb.Name, Avatar: mb.Avatar, Steam: mb.Steam, Captain: mb.Round == 0, Level: mb.Level}
			if l, ok := rating[steam[mb.PlayerID]]; ok && steam[mb.PlayerID] != "" && l.Rounds > 0 {
				p.Rating, p.Good = l.Rating(), l.Good()
			}
			out = append(out, p)
		}
		return out
	}
	left, right := lineup(m.Team1), lineup(m.Team2)
	page := peekView{M: *m}
	for i := range max(len(left), len(right)) {
		var row [2]*peekPlayer
		if i < len(left) {
			row[0] = left[i]
		}
		if i < len(right) {
			row[1] = right[i]
		}
		page.Rows = append(page.Rows, row)
	}
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "matchpeek", page)
}
