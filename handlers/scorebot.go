package handlers

import (
	"io/fs"
	"slices"
	"strings"

	"lunanne-esports/models"

	"gorm.io/gorm"
)

// The live scoreboard beyond the players' lines: each round's result for the round history, which side each
// team plays now, who has died this round, and the game log that groups the kills by round.

// roundMark is one finished round: the team that won it, on which side, how, and the score after it.
type roundMark struct {
	N      int    `json:"n"`
	Team   int    `json:"team"` // the match's team 1 or 2
	Side   string `json:"side"` // "ct" or "t"
	Kind   string `json:"kind"` // "kill", "bomb", "defuse" or "time"
	Score1 int    `json:"s1"`
	Score2 int    `json:"s2"`
}

// roundKind reads the game's round end reason: the bomb went off, it was defused, time ran out, or a team
// was eliminated (and anything else, such as a surrender, reads as that).
func roundKind(reason int) string {
	switch reason {
	case 1:
		return "bomb"
	case 7:
		return "defuse"
	case 12:
		return "time"
	}
	return "kill"
}

// KindLabel says how a round was won.
func (r roundMark) KindLabel() string {
	switch r.Kind {
	case "bomb":
		return "Бөмбөг дэлбэрсэн"
	case "defuse":
		return "Бөмбөг задалсан"
	case "time":
		return "Цаг дууссан"
	}
	return "Бүгдийг алсан"
}

// Now is the round being played: one after the rounds played.
func (v liveView) Now() int { return v.Round + 1 }

// SideOf is the side the match's team plays now: from this round's latest kill by a player whose team is
// known, else from the last round's winner; "" before anything tells.
func (v liveView) SideOf(team int) string {
	teamOf := map[string]int{}
	for _, l := range v.Lines {
		teamOf[l.Steam] = l.Side
	}
	flip := func(side string) string {
		return map[string]string{"ct": "t", "t": "ct"}[side]
	}
	for _, k := range v.Kills { // newest first
		if k.Round != v.Now() {
			break
		}
		for _, p := range [][2]string{{k.KSteam, k.KillerSide}, {k.VSteam, k.VictimSide}} {
			if t, ok := teamOf[p[0]]; ok && p[1] != "" {
				if t == team {
					return p[1]
				}
				return flip(p[1])
			}
		}
	}
	if len(v.Rounds) > 0 {
		last := v.Rounds[len(v.Rounds)-1]
		if last.Team == team {
			return last.Side
		}
		return flip(last.Side)
	}
	return ""
}

// logRound is one round in the game log: its kills, newest first, and its result once it is over.
type logRound struct {
	N     int
	Kills []liveKill
	Over  *roundMark
}

// gameLogRounds is how many rounds the game log shows.
const gameLogRounds = 5

// Log is the game log, newest round first.
func (v liveView) Log() []logRound {
	by := map[int]*logRound{}
	var ns []int
	get := func(n int) *logRound {
		if r, ok := by[n]; ok {
			return r
		}
		by[n] = &logRound{N: n}
		ns = append(ns, n)
		return by[n]
	}
	for _, k := range v.Kills {
		r := get(k.Round)
		r.Kills = append(r.Kills, k)
	}
	for i := range v.Rounds {
		get(v.Rounds[i].N).Over = &v.Rounds[i]
	}
	slices.SortFunc(ns, func(a, b int) int { return b - a })
	var out []logRound
	for _, n := range ns[:min(len(ns), gameLogRounds)] {
		out = append(out, *by[n])
	}
	return out
}

// mapStrip is one map of the series on the match page: its picture, who picked it, and its score once it is
// played or while it is live.
type mapStrip struct {
	N              int
	Map            string
	State          string // "played", "live" or "next"
	Score1, Score2 int
	Pick           int // the team that picked it; 0 for the map left over
}

// Strips are the series' maps from the web veto; none before the veto is finished.
func (p matchPage) Strips() []mapStrip {
	v := p.M.Veto
	if v == nil || !v.Done {
		return nil
	}
	pick := map[string]int{}
	for _, c := range v.Cards() {
		if c.State == "pick" {
			pick[c.Map] = c.Side
		}
	}
	var out []mapStrip
	for i, mp := range v.Plays() {
		s := mapStrip{N: i + 1, Map: mp, State: "next", Pick: pick[mp]}
		if g := gameAt(p.M.Games, i+1); g.N != 0 {
			s.State, s.Score1, s.Score2 = "played", g.Score1, g.Score2
		} else if l := p.M.Live; l != nil && l.Phase == "live" && l.MapNumber == i {
			s.State, s.Score1, s.Score2 = "live", l.Score1, l.Score2
		}
		out = append(out, s)
	}
	return out
}

// webPlays is the maps a finished web veto left to play, in order; nil when the match has none for its
// present teams or it is not finished.
func webPlays(tx *gorm.DB, m *models.Match) ([]string, error) {
	order, ok := vetoOrder[m.BestOf]
	if !ok || m.Team1ID == nil || m.Team2ID == nil {
		return nil, nil
	}
	var rows []models.MatchVeto
	if err := tx.Where("match_id = ?", m.ID).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	if rows[0].Team1ID != *m.Team1ID || rows[0].Team2ID != *m.Team2ID {
		return nil, nil
	}
	v := &vetoView{order: order}
	if err := tx.Where("match_id = ?", m.ID).Order("n").Find(&v.Steps).Error; err != nil {
		return nil, err
	}
	v.fill()
	if !v.Done {
		return nil, nil
	}
	return v.Plays(), nil
}

// weaponIcon is the address of the weapon's kill feed icon in media/, after the game's name for it; "" for a
// weapon without one, which the game log writes out instead.
func (s *Server) weaponIcon(name string) string {
	name = strings.TrimPrefix(strings.ToLower(name), "weapon_")
	switch {
	case strings.HasPrefix(name, "knife") || name == "bayonet":
		name = "knife"
	case name == "inferno":
		name = "molotov"
	}
	name = strings.TrimSuffix(name, "_off")
	if name == "" || strings.ContainsAny(name, "./\\") {
		return ""
	}
	if _, err := fs.Stat(s.Templates, "media/wpn-"+name+".svg"); err != nil {
		return ""
	}
	return "/media/wpn-" + name + ".svg"
}
