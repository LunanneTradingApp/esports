package handlers

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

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

// bombTimer is how long the planted bomb ticks (the cup's mp_c4timer).
const bombTimer = 40 * time.Second

// bombView is the bomb planted this round: its site and when it goes off.
type bombView struct {
	Site string
	Ends time.Time
}

// liveNote is a game log line other than a kill: a round's start (which only opens its round in the log), the
// bomb planted or defused, a player who left the server, a round restored.
type liveNote struct {
	Kind  string `json:"kind"` // "start", "plant", "defuse", "disconnect" or "restore"
	Steam string `json:"st,omitempty"`
	Round int    `json:"round"`
	Name  string `json:"name,omitempty"`
	Side  string `json:"side,omitempty"`
	Site  string `json:"site,omitempty"`
	Left  int    `json:"left,omitempty"` // defuse: whole seconds left on the bomb
	At    int64  `json:"at"`
}

// notesKept is how many notes the live state keeps.
const notesKept = 40

// applyNote takes the events that make game log notes, and the bomb and restores they change.
func (s *Server) applyNote(live *models.LiveMatch, e mzEvent) error {
	var notes []liveNote
	_ = json.Unmarshal([]byte(cmp.Or(live.Notes, "[]")), &notes)
	now := s.Now()
	n := liveNote{Kind: map[string]string{"round_start": "start", "bomb_planted": "plant", "bomb_defused": "defuse",
		"player_disconnect": "disconnect", "backup_loaded": "restore"}[e.Event], Round: cmp.Or(e.Round, live.Round+1), Site: e.Site, At: s.logTick()}
	if e.Player != nil {
		n.Name, n.Side, n.Steam = e.Player.Name, e.Player.Side, e.Player.Steam
	}
	switch e.Event {
	case "round_start":
		live.BombAt, live.BombSite = nil, ""
	case "bomb_planted":
		live.BombAt, live.BombSite = &now, e.Site
	case "bomb_defused":
		live.BombAt, live.BombSite = nil, ""
		n.Left = e.BombLeft / 1000
	case "backup_loaded":
		// The restored round is played again: its result, and every round after it, go.
		var rounds []roundMark
		var kills []liveKill
		_ = json.Unmarshal([]byte(cmp.Or(live.Rounds, "[]")), &rounds)
		_ = json.Unmarshal([]byte(cmp.Or(live.Kills, "[]")), &kills)
		rounds = slices.DeleteFunc(rounds, func(r roundMark) bool { return r.N >= e.Round })
		kills = slices.DeleteFunc(kills, func(k liveKill) bool { return k.Round >= e.Round })
		notes = slices.DeleteFunc(notes, func(o liveNote) bool { return o.Round >= e.Round })
		r, _ := json.Marshal(rounds)
		k, _ := json.Marshal(kills)
		live.Rounds, live.Kills = string(r), string(k)
		live.Round, live.BombAt, live.BombSite = e.Round-1, nil, ""
		if len(rounds) > 0 {
			last := rounds[len(rounds)-1]
			live.Score1, live.Score2 = last.Score1, last.Score2
		} else {
			live.Score1, live.Score2 = 0, 0
		}
	}
	notes = append([]liveNote{n}, notes...)
	out, _ := json.Marshal(notes[:min(len(notes), notesKept)])
	live.Notes = string(out)
	return nil
}

// logItem is one line of a round in the game log: a kill or a note.
type logItem struct {
	Kill *liveKill
	Note *liveNote
}

// logRound is one round in the game log: its lines, newest first, and its result once it is over.
type logRound struct {
	N     int
	Items []logItem
	Over  *roundMark
}

// gameLogRounds is how many rounds the game log shows.
const gameLogRounds = 5

// Log is the game log, newest round first. A round's start only opens it; the page writes that line itself.
func (v liveView) Log() []logRound {
	by := map[int]*logRound{}
	at := map[*logRound][]int64{}
	var ns []int
	get := func(n int) *logRound {
		if r, ok := by[n]; ok {
			return r
		}
		by[n] = &logRound{N: n}
		ns = append(ns, n)
		return by[n]
	}
	for i := range v.Kills {
		r := get(v.Kills[i].Round)
		r.Items = append(r.Items, logItem{Kill: &v.Kills[i]})
		at[r] = append(at[r], v.Kills[i].At)
	}
	for i := range v.Notes {
		r := get(v.Notes[i].Round)
		if v.Notes[i].Kind == "start" {
			continue
		}
		r.Items = append(r.Items, logItem{Note: &v.Notes[i]})
		at[r] = append(at[r], v.Notes[i].At)
	}
	for i := range v.Rounds {
		get(v.Rounds[i].N).Over = &v.Rounds[i]
	}
	for _, r := range by {
		// Newest first by when the site heard each line; lines kept before times were kept stay in their order.
		times := at[r]
		idx := make([]int, len(r.Items))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(a, b int) int {
			if times[a] == 0 || times[b] == 0 {
				return 0
			}
			return cmp.Compare(times[b], times[a])
		})
		items := make([]logItem, len(idx))
		for i, j := range idx {
			items[i] = r.Items[j]
		}
		r.Items = items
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

// logTick is the time of a game log line in milliseconds, one past the last line's when two would tie, so the
// log keeps the order the events came in.
func (s *Server) logTick() int64 {
	for {
		last, now := s.logClock.Load(), s.Now().UnixMilli()
		next := max(now, last+1)
		if s.logClock.CompareAndSwap(last, next) {
			return next
		}
	}
}

// techBudget is each team's technical pause time a map, by the rules.
const techBudget = 600

// endPause adds the running technical pause to its team's time.
func (s *Server) endPause(live *models.LiveMatch, now time.Time) {
	if live.PauseSince != nil && live.PauseType == "technical" {
		took := int(now.Sub(*live.PauseSince) / time.Second)
		switch live.PauseTeam {
		case 1:
			live.TechUsed1 += took
		case 2:
			live.TechUsed2 += took
		}
	}
	live.PauseTeam, live.PauseType, live.PauseSince = 0, "", nil
}

// TechUsed is the team's technical pause seconds on this map, the running pause included.
func (v liveView) TechUsed(team int) int {
	if team != 1 && team != 2 {
		return 0
	}
	used := v.techUsed[team]
	if v.Paused && v.PauseType == "technical" && v.PauseTeam == team && v.PauseSince != nil {
		used += int(v.now.Sub(*v.PauseSince) / time.Second)
	}
	return used
}

// TechLeft is what the team has left of its technical pause time on this map.
func (v liveView) TechLeft(team int) int { return max(techBudget-v.TechUsed(team), 0) }

// TechOver says the team has used all of it.
func (v liveView) TechOver(team int) bool { return v.TechUsed(team) >= techBudget }

// clock writes seconds as m:ss.
func clock(sec int) string {
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// siteNames are the names the site shows players by (nickname, display name, username), by Steam ID.
func (s *Server) siteNames() (map[string]string, error) {
	var players []models.Player
	if err := s.DB.Select("steam_id", "discord_name", "discord_username").Where("steam_id <> ''").Find(&players).Error; err != nil {
		return nil, err
	}
	out := make(map[string]string, len(players))
	for _, p := range players {
		out[p.SteamID] = shownName(p.DiscordName, p.DiscordUsername)
	}
	return out, nil
}

// renameLine shows a player by the site's name, keeping the in-game one beside it when it differs.
func renameLine(l *liveLine, names map[string]string) {
	if n, ok := names[l.Steam]; ok && n != "" && n != l.Name {
		l.Game, l.Name = l.Name, n
	}
}

// rename shows the live state's players by the site's names: the scoreboard, the kills and the notes.
func (v *liveView) rename(names map[string]string) {
	pick := func(steam, name string) string {
		if n, ok := names[steam]; ok && steam != "" && n != "" {
			return n
		}
		return name
	}
	for i := range v.Lines {
		renameLine(&v.Lines[i], names)
	}
	for i := range v.Kills {
		k := &v.Kills[i]
		k.Killer, k.Victim, k.Assister = pick(k.KSteam, k.Killer), pick(k.VSteam, k.Victim), pick(k.AsSteam, k.Assister)
	}
	for i := range v.Notes {
		v.Notes[i].Name = pick(v.Notes[i].Steam, v.Notes[i].Name)
	}
}
