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
	Players string `json:"players,omitempty"` // reported cumulative stats of players present at round end
	N       int    `json:"n"`
	Team    int    `json:"team"` // the match's team 1 or 2
	Side    string `json:"side"` // "ct" or "t"
	Kind    string `json:"kind"` // "kill", "bomb", "defuse" or "time"
	Score1  int    `json:"s1"`
	Score2  int    `json:"s2"`
}

// Rebuild the lines from the retained timeline after a restore or a late round.
func roundPlayers(rounds []roundMark) string {
	var players []liveLine
	seen := map[string]bool{}
	for i := len(rounds) - 1; i >= 0; i-- {
		var lines []liveLine
		_ = json.Unmarshal([]byte(rounds[i].Players), &lines)
		for _, l := range lines {
			if !seen[l.Steam] {
				players = append(players, l)
				seen[l.Steam] = true
			}
		}
	}
	out, _ := json.Marshal(players)
	return string(out)
}

// A single missing round can be scored from the two adjacent results. The
// scoreboard does not tell us how it ended. Keep that distinction in the feed.
func visibleRounds(rounds []roundMark) []roundMark {
	var result []roundMark
	var previous roundMark
	for _, next := range rounds {
		if next.N == previous.N+2 && previous.Score1+previous.Score2 == previous.N && next.Score1+next.Score2 == next.N {
			s1, s2 := next.Score1, next.Score2
			switch next.Team {
			case 1:
				s1--
			case 2:
				s2--
			}
			missing := roundMark{N: next.N - 1, Score1: s1, Score2: s2, Kind: "score"}
			switch {
			case s1 == previous.Score1+1 && s2 == previous.Score2:
				missing.Team = 1
			case s2 == previous.Score2+1 && s1 == previous.Score1:
				missing.Team = 2
			}
			if missing.Team != 0 && (next.Team == 1 || next.Team == 2) {
				result = append(result, missing)
			}
		}
		next.Players = "" // internal restore snapshot
		result = append(result, next)
		previous = next
	}
	return result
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
	case "score":
		return "Оноогоор нөхсөн"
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

// During freeze time, project the last reported side to the round MatchZy has started.
// A kill from a known player in that round is direct evidence of the current side.
func (v liveView) SideOf(team int) string {
	started := v.Round
	for _, n := range v.Notes {
		if n.Kind == "start" || n.Kind == "restore" {
			started = max(started, n.Round)
		}
	}
	teamOf := map[string]int{}
	for _, l := range v.Lines {
		teamOf[l.Steam] = l.Side
	}
	flip := func(side string) string {
		return map[string]string{"ct": "t", "t": "ct"}[side]
	}
	for _, k := range v.Kills { // newest first
		if k.Round != max(started, v.Now()) {
			continue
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
	for i := len(v.Rounds) - 1; i >= 0; i-- {
		last := v.Rounds[i]
		if last.N <= 0 || (last.Side != "ct" && last.Side != "t") || (last.Team != 1 && last.Team != 2) {
			continue
		}
		side := last.Side
		if last.Team != team {
			side = flip(side)
		}
		if (sideSwapsBefore(started)-sideSwapsBefore(last.N))%2 != 0 {
			side = flip(side)
		}
		return side
	}
	return ""
}

// MR12 / MR3: swap at regulation halftime and halfway through each overtime.
// Entering a new overtime keeps the sides from the preceding round.
func sideSwapsBefore(round int) int {
	if round <= 12 {
		return 0
	}
	if round < 28 {
		return 1
	}
	return 2 + (round-28)/6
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

// notesKept is how many notes the live state keeps: every one of a map, overtime included.
const notesKept = 300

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
		if len(notes) > 0 && notes[0].Kind == "start" && notes[0].Round == n.Round {
			return nil // MatchZy starts round 1 twice when the map goes live: the log says it once
		}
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
			live.Score1, live.Score2, live.Players = last.Score1, last.Score2, roundPlayers(rounds)
		} else {
			live.Score1, live.Score2, live.Players = 0, 0, ""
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

// gameLogRounds is how many rounds the game log shows while the map is played.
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
	if !v.whole {
		ns = ns[:min(len(ns), gameLogRounds)]
	}
	var out []logRound
	for _, n := range ns {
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
	Pick           int        // the team that picked it; 0 for the map left over
	Halves         []halfPart // the half scores, «(8:4; 5:0)» under the map as HLTV writes them; nil without a round history
	Stats          bool       // the page has the map's stats lower down, for the card's STATS link
}

// sideScore is one half's score with the side team 1 played in it ("ct", "t", or "" when unknown), so the
// card colours each number by its team's side, as HLTV does.
type sideScore struct {
	A, B  int
	SideA string
}

// SideB is the side team 2 played in the half.
func (s sideScore) SideB() string { return map[string]string{"ct": "t", "t": "ct"}[s.SideA] }

// halfPart is one label of a map's half scores: a regulation half, or an overtime with both its halves.
type halfPart struct {
	Label  string // "" for a regulation half, «OT1», «OT2»… for an overtime
	Scores []sideScore
}

// halfParts are a map's half scores from its round history, each with the side team 1 played; nil without one.
func halfParts(v *liveView) []halfPart {
	if v == nil || len(v.Rounds) == 0 {
		return nil
	}
	h := roundHist(nil, nil, v)
	sides := make([]string, len(h.Halves))
	for _, r := range v.Rounds {
		i := histHalf(r.N)
		if i < 0 || i >= len(sides) || sides[i] != "" || (r.Side != "ct" && r.Side != "t") {
			continue
		}
		switch r.Team {
		case 1:
			sides[i] = r.Side
		case 2:
			sides[i] = map[string]string{"ct": "t", "t": "ct"}[r.Side]
		}
	}
	var out []halfPart
	for i, sc := range h.Halves {
		s := sideScore{A: sc[0], B: sc[1], SideA: sides[i]}
		switch {
		case i < 2:
			out = append(out, halfPart{Scores: []sideScore{s}})
		case i%2 == 0:
			out = append(out, halfPart{Label: fmt.Sprintf("OT%d", i/2), Scores: []sideScore{s}})
		default:
			out[len(out)-1].Scores = append(out[len(out)-1].Scores, s)
		}
	}
	return out
}

// halfLine is a map's half scores as text: «8:4; 5:0», with each overtime as «OT1 2:1 · 1:2».
func halfLine(v *liveView) string {
	var parts []string
	for _, p := range halfParts(v) {
		var sc []string
		for _, s := range p.Scores {
			sc = append(sc, fmt.Sprintf("%d:%d", s.A, s.B))
		}
		parts = append(parts, strings.TrimSpace(p.Label+" "+strings.Join(sc, " · ")))
	}
	return strings.Join(parts, "; ")
}

// halvesFor is the half scores only when they add up to the score on the card: a result re-entered by hand or
// a lost round report would otherwise put two different scores side by side.
func halvesFor(v *liveView, score1, score2 int) []halfPart {
	parts := halfParts(v)
	w1, w2 := 0, 0
	for _, p := range parts {
		for _, s := range p.Scores {
			w1, w2 = w1+s.A, w2+s.B
		}
	}
	if len(parts) == 0 || w1 != score1 || w2 != score2 {
		return nil
	}
	return parts
}

// Strips uses the web veto when complete, otherwise the maps MatchZy or the result identified.
func (p matchPage) Strips() []mapStrip {
	v := p.M.Veto
	pick := map[string]int{}
	plays := make([]string, p.M.BestOf)
	if v != nil && v.Done {
		plays = v.Plays()
		for _, c := range v.Cards() {
			if c.State == "pick" {
				pick[mapLabel(c.Map)] = c.Side
			}
		}
	} else {
		setMap := func(n int, name string) {
			if n < 1 || n > len(plays) || name == "" {
				return
			}
			for _, key := range mapPool {
				if strings.EqualFold(mapLabel(key), mapLabel(name)) {
					plays[n-1] = key
					return
				}
			}
		}
		for _, ms := range p.Maps {
			setMap(ms.N, ms.Map)
		}
		for _, g := range p.M.Games {
			setMap(g.N, g.Map)
		}
		if l := p.M.Live; l != nil {
			for i, name := range l.mapOrder {
				setMap(i+1, name)
			}
			setMap(l.MapNumber+1, l.Map)
			for _, step := range l.Veto {
				if step.Action == "pick" {
					pick[mapLabel(step.Map)] = step.Side
				}
			}
		}
	}
	var out []mapStrip
	for i, mp := range plays {
		if mp == "" {
			continue
		}
		s := mapStrip{N: i + 1, Map: mp, State: "next", Pick: pick[mapLabel(mp)]}
		if g := gameAt(p.M.Games, i+1); g.N != 0 {
			s.State, s.Score1, s.Score2 = "played", g.Score1, g.Score2
		} else if l := p.M.Live; l != nil && l.Phase == "live" && l.MapNumber == i {
			s.State, s.Score1, s.Score2 = "live", l.Score1, l.Score2
			s.Halves = halvesFor(l, l.Score1, l.Score2)
		}
		for _, ms := range p.Maps {
			if ms.N == i+1 {
				s.Stats = len(ms.Lines) > 0
				if s.State == "played" {
					s.Halves = halvesFor(ms.Hist, s.Score1, s.Score2)
				}
			}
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

type sitePlayer struct {
	Discord, Steam, avatar string
}

func (s *Server) sitePlayers() (map[string]sitePlayer, error) {
	var rows []models.Player
	if err := s.DB.Select("steam_id", "steam_name", "discord_id", "discord_name", "discord_username", "discord_avatar", "steam_avatar").Where("steam_id <> ''").Find(&rows).Error; err != nil {
		return nil, err
	}
	players := make(map[string]sitePlayer, len(rows))
	for _, p := range rows {
		players[p.SteamID] = sitePlayer{shownName(p.DiscordName, p.DiscordUsername), p.SteamName, shownAvatar(p.DiscordAvatar, p.SteamAvatar, p.DiscordID)}
	}
	return players, nil
}

func renameLine(l *liveLine, players map[string]sitePlayer) {
	p, ok := players[l.Steam]
	if !ok {
		return
	}
	l.Avatar = p.avatar
	if p.Discord == "" {
		return
	}
	game := l.Name
	if game == "" || game == p.Discord {
		// MatchZy can send the roster name in place of the player's in-game name.
		game = p.Steam
	}
	if game != p.Discord {
		l.Game = game
	}
	l.Name = p.Discord
}

func (v *liveView) rename(players map[string]sitePlayer) {
	for i := range v.Lines {
		renameLine(&v.Lines[i], players)
	}
}

// histCell is one place in the round history: the round, whether this team won it, on which side and how.
// Sep starts a new half.
type histCell struct {
	N         int
	Win       bool
	Side      string
	Kind      string
	KindLabel string
	Sep       bool
}

type histRow struct {
	T     *bracketTeam
	Cells []histCell
}

// histView is a map's round history as HLTV draws it: a row per team over the regulation's 24 places (and
// overtime's to the end of its half of three), and each half's score.
type histView struct {
	Rows   []histRow
	Halves [][2]int
	Played int // the last round played; 0 before the first
}

// halfGroup is one label under the history: a regulation half with its score, or an overtime with the scores of
// its halves of three.
type halfGroup struct {
	Name   string
	Scores [][2]int
}

// Groups are the labels under the history: the two halves, then each overtime with both its halves, so a map
// that went to a second overtime reads «OT1 2:1 · 1:2», «OT2 2:1 · 2:0».
func (h histView) Groups() []halfGroup {
	var out []halfGroup
	for i, sc := range h.Halves {
		switch {
		case i == 0:
			out = append(out, halfGroup{Name: "1-р хагас", Scores: [][2]int{sc}})
		case i == 1:
			out = append(out, halfGroup{Name: "2-р хагас", Scores: [][2]int{sc}})
		case i%2 == 0:
			out = append(out, halfGroup{Name: fmt.Sprintf("OT%d", i/2), Scores: [][2]int{sc}})
		default:
			out[len(out)-1].Scores = append(out[len(out)-1].Scores, sc)
		}
	}
	return out
}

// histHalf is the half a round belongs to: 0 and 1 in regulation, then one per overtime half of three.
func histHalf(n int) int {
	if n <= 24 {
		return (n - 1) / 12
	}
	return 2 + (n-25)/3
}

func roundHist(t1, t2 *bracketTeam, v *liveView) histView {
	last := 24
	for _, r := range v.Rounds {
		last = max(last, r.N)
	}
	if last > 24 {
		last = 24 + (last-24+2)/3*3
	}
	won := map[int]roundMark{}
	for _, r := range v.Rounds {
		won[r.N] = r
	}
	h := histView{Rows: []histRow{{T: t1}, {T: t2}}, Halves: make([][2]int, histHalf(last)+1)}
	for n := 1; n <= last; n++ {
		r, played := won[n]
		if played && (r.Team == 1 || r.Team == 2) {
			h.Halves[histHalf(n)][r.Team-1]++
		}
		for i := range h.Rows {
			c := histCell{N: n, Sep: n > 1 && histHalf(n) != histHalf(n-1)}
			if played && r.Team == i+1 {
				c.Win, c.Side, c.Kind, c.KindLabel = true, r.Side, r.Kind, r.KindLabel()
			}
			h.Rows[i].Cells = append(h.Rows[i].Cells, c)
		}
	}
	// Halves not started yet show no score.
	h.Halves = h.Halves[:histHalf(max(lastPlayed(v), 1))+1]
	h.Played = lastPlayed(v)
	return h
}

func lastPlayed(v *liveView) int {
	n := 0
	for _, r := range v.Rounds {
		n = max(n, r.N)
	}
	return n
}

// toneOf is how a rating reads beside par, as HLTV colours it: "hi" from 1.10, "lo" under 0.90.
func toneOf(r float64) string {
	switch {
	case r >= 1.10:
		return "hi"
	case r < 0.90:
		return "lo"
	}
	return ""
}

// RatingTone and DiffTone colour a scoreboard line.
func (l liveLine) RatingTone() string { return toneOf(l.rating()) }

func (l liveLine) DiffTone() string {
	switch {
	case l.Kills > l.Deaths:
		return "pos"
	case l.Kills < l.Deaths:
		return "neg"
	}
	return ""
}
