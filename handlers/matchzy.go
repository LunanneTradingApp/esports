package handlers

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"html/template"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// The cup's matches are played on one CS2 server running the MatchZy plugin. An organizer pastes one console
// line per match: MatchZy loads the match from the site (teams, Steam IDs, maps, veto) and then posts every
// event of it back here, so the bracket and the match page show the veto, the score, each player's line and
// the kills as they happen, and a finished map is saved as a result on its own.

// mapPool is the Active Duty pool MatchZy vetoes from, in the order it lists them.
var mapPool = []string{"de_ancient", "de_anubis", "de_cache", "de_dust2", "de_inferno", "de_mirage", "de_nuke"}

// liveFresh is how long a match stays live on the pages after MatchZy last said something about it: warmups,
// vetoes and pauses can go quiet for minutes.
const liveFresh = 20 * time.Minute

// killFeedSize is how many of the latest kills the live state keeps: every kill of a map, overtime included,
// so the finished map keeps its whole game log.
const killFeedSize = 600

// liveCup checks the request's bearer token against the cup's live token.
func (s *Server) liveCup(c fiber.Ctx) (models.Tournament, bool) {
	cup, err := models.CurrentTournament(s.DB)
	if err != nil || cup.LiveToken == "" {
		return cup, false
	}
	got := strings.TrimPrefix(c.Get("Authorization"), "Bearer ")
	return cup, subtle.ConstantTimeCompare([]byte(got), []byte(cup.LiveToken)) == 1
}

// adminLiveToken makes a new live token; the old one stops working, so matches loaded with it stop reporting.
func (s *Server) adminLiveToken(c fiber.Ctx) error {
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		return err
	}
	token, err := randomToken()
	if err != nil {
		return err
	}
	if err := s.DB.Model(&models.Tournament{}).Where("id = ?", cup.ID).Update("live_token", token).Error; err != nil {
		return err
	}
	log.Info().Str("organizer", organizer(c)).Msg("Live token made")
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket#live")
}

// findMatch is a match of the bracket by ID, with its teams.
func (b *bracketState) findMatch(id uint) *matchView {
	var found *matchView
	b.eachMatch(func(m *matchView) {
		if m.ID == id {
			found = m
		}
	})
	return found
}

// eachMatch calls fn on every match of the bracket.
func (b *bracketState) eachMatch(fn func(*matchView)) {
	for i := range b.Opening {
		fn(&b.Opening[i])
	}
	for i := range b.Chance {
		fn(&b.Chance[i])
	}
	for g := range b.Groups {
		for i := range b.Groups[g].Matches {
			fn(&b.Groups[g].Matches[i])
		}
	}
	for r := range b.Playoff {
		for i := range b.Playoff[r].Matches {
			fn(&b.Playoff[r].Matches[i])
		}
	}
	if b.Third != nil {
		fn(b.Third)
	}
}

// rosterSteam is a team's players as MatchZy takes them, Steam ID to name, and the names of players the site
// has no Steam ID for: MatchZy cannot let those in.
func rosterSteam(db *gorm.DB, t *bracketTeam) (map[string]string, string, []string, error) {
	ids := make([]uint, len(t.Members))
	for i, m := range t.Members {
		ids[i] = m.PlayerID
	}
	var players []models.Player
	if err := db.Where("id IN ?", ids).Find(&players).Error; err != nil {
		return nil, "", nil, err
	}
	steam := map[uint]string{}
	for _, p := range players {
		steam[p.ID] = p.SteamID
	}
	var captain string
	roster, missing := map[string]string{}, []string{}
	for _, m := range t.Members {
		if id := steam[m.PlayerID]; id != "" {
			roster[id] = m.Name
			if m.Round == 0 {
				captain = id
			}
		} else {
			missing = append(missing, m.Name)
		}
	}
	return roster, captain, missing, nil
}

// matchzyConfig is the match as MatchZy loads it with matchzy_loadmatch_url: its teams and Steam IDs, the maps
// and the veto, and where to send the events.
func (s *Server) matchzyConfig(c fiber.Ctx) error {
	cup, ok := s.liveCup(c)
	if !ok {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	b, err := loadBracket(s.DB)
	if err != nil {
		return err
	}
	m := b.findMatch(fiber.Params[uint](c, "id"))
	if m == nil || m.TournamentID != cup.ID {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if m.Status != models.MatchReady || m.Team1 == nil || m.Team2 == nil {
		return c.Status(fiber.StatusConflict).SendString("match not ready")
	}
	team := func(t *bracketTeam) (map[string]any, error) {
		roster, captain, _, err := rosterSteam(s.DB, t)
		return map[string]any{"id": strconv.FormatUint(uint64(t.ID), 10), "name": t.Label, "players": roster, "captain": captain}, err
	}
	team1, err := team(m.Team1)
	if err != nil {
		return err
	}
	team2, err := team(m.Team2)
	if err != nil {
		return err
	}
	spectators, err := s.spectators(team1["players"].(map[string]string), team2["players"].(map[string]string))
	if err != nil {
		return err
	}
	// The web veto, locked from now on: finished, MatchZy plays its maps; unfinished, MatchZy runs its own.
	var veto *vetoView
	if err := s.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		if veto, err = s.loadVeto(tx, m); err != nil || veto == nil || veto.Served {
			return err
		}
		return tx.Model(&models.MatchVeto{}).Where("match_id = ?", m.ID).Update("served_at", s.Now()).Error
	}); err != nil {
		return err
	}
	s.hub.notify(m.ID) // the players' pages turn their waiting card into the Connect button
	cfg := map[string]any{
		"matchid":              m.ID,
		"team1":                team1,
		"team2":                team2,
		"num_maps":             m.BestOf,
		"maplist":              mapPool,
		"skip_veto":            false,
		"veto_first":           "team1",
		"side_type":            "standard",
		"players_per_team":     5,
		"min_players_to_ready": 5,
		"clinch_series":        true,
		"cvars": map[string]string{
			"matchzy_remote_log_url":          s.BaseURL + "/api/matchzy/events",
			"matchzy_remote_log_header_key":   "Authorization",
			"matchzy_remote_log_header_value": "Bearer " + cup.LiveToken,
			// Demos need GOTV on; MatchZy records each map once it goes live.
			"tv_enable":                      "1",
			"matchzy_demo_recording_enabled": "true",
			// The rules give a team 10 minutes of technical pauses a map: after 10 minutes the other team may resume.
			"matchzy_tech_pause_time":   "600",
			"matchzy_ready_mode":        "0",
			"matchzy_allow_force_ready": "0",
		},
	}
	if veto != nil && veto.Done {
		maps, sides := veto.MatchZy()
		cfg["skip_veto"], cfg["maplist"], cfg["map_sides"] = true, maps, sides
	}
	if len(spectators) > 0 {
		cfg["spectators"] = map[string]any{"players": spectators}
	}
	return c.JSON(cfg)
}

// spectators are the organizers with a Steam ID who are not playing in the match. MatchZy kicks anyone the match
// does not name; as spectators they stay on the server to watch, pause and restore rounds.
func (s *Server) spectators(playing ...map[string]string) (map[string]string, error) {
	ids := make([]string, 0, len(s.Admins))
	for id, ok := range s.Admins {
		if ok {
			ids = append(ids, id)
		}
	}
	var admins []models.Player
	if err := s.DB.Where("discord_id IN ? AND steam_id <> ''", ids).Find(&admins).Error; err != nil {
		return nil, err
	}
	out := map[string]string{}
next:
	for _, p := range admins {
		for _, team := range playing {
			if _, ok := team[p.SteamID]; ok {
				continue next
			}
		}
		out[p.SteamID] = cmp.Or(p.DiscordName, p.DiscordUsername, "Organizer")
	}
	return out, nil
}

// mzPlayer is a player as MatchZy names one in an event.
type mzPlayer struct {
	Steam string `json:"steamid"`
	Name  string `json:"name"`
	Side  string `json:"side"` // "ct" or "t"
	Bot   bool   `json:"is_bot"`
}

// mzStats is one player's numbers on the map so far, as MatchZy counts them.
type mzStats struct {
	Kills         int `json:"kills"`
	Deaths        int `json:"deaths"`
	Assists       int `json:"assists"`
	Damage        int `json:"damage"`
	Headshots     int `json:"headshot_kills"`
	Rounds        int `json:"rounds_played"`
	KAST          int `json:"kast"`
	K1            int `json:"1k"`
	K2            int `json:"2k"`
	K3            int `json:"3k"`
	K4            int `json:"4k"`
	K5            int `json:"5k"`
	FirstKillsT   int `json:"first_kills_t"`
	FirstKillsCT  int `json:"first_kills_ct"`
	FirstDeathsT  int `json:"first_deaths_t"`
	FirstDeathsCT int `json:"first_deaths_ct"`
}

type mzTeam struct {
	Name    string `json:"name"`
	Score   int    `json:"score"`
	Players []struct {
		Steam string  `json:"steamid"`
		Name  string  `json:"name"`
		Stats mzStats `json:"stats"`
	} `json:"players"`
}

// mzEvent holds the fields of every MatchZy event the site reads; each event fills the ones it has.
type mzEvent struct {
	Event     string          `json:"event"`
	MatchID   json.RawMessage `json:"matchid"`
	MapNumber int             `json:"map_number"`
	Round     int             `json:"round_number"`
	Team      string          `json:"team"` // "team1" or "team2" in veto and pause events
	PauseType string          `json:"pause_type"`
	MapName   string          `json:"map_name"`
	Side      string          `json:"side"`
	Team1     *mzTeam         `json:"team1"`
	Team2     *mzTeam         `json:"team2"`
	Player    *mzPlayer       `json:"player"`
	Attacker  *mzPlayer       `json:"attacker"`
	Weapon    struct {
		Name string `json:"name"`
	} `json:"weapon"`
	Headshot bool `json:"headshot"`
	Reason   int  `json:"reason"` // round_end: the game's round end reason
	// player_death extras, as the game's kill feed marks them
	NoScope    bool `json:"no_scope"`
	ThruSmoke  bool `json:"thru_smoke"`
	Blind      bool `json:"attacker_blind"`
	Penetrated int  `json:"penetrated"` // how many objects the bullet went through
	Suicide    bool `json:"suicide"`
	Assist     *struct {
		Player *mzPlayer `json:"player"`
		Flash  bool      `json:"flash_assist"`
	} `json:"assist"`
	Site     string `json:"site"`                // bomb_planted, bomb_defused: "A" or "B"
	BombLeft int    `json:"bomb_time_remaining"` // bomb_defused: milliseconds left on the bomb
	Winner   *struct {
		Side string `json:"side"`
		Team string `json:"team"`
	} `json:"winner"`
}

// normalize reads MatchZy 0.9.3's event as the site counts (seen on the cup's server, 2026-11-18): rounds from 1
// (MatchZy counts them from 0), a side as ct or t (MatchZy sends the game's team number, "2" T and "3" CT), and a
// bomb site in capitals.
func (e *mzEvent) normalize() {
	switch e.Event {
	case "round_start", "round_end", "player_death", "bomb_planted", "bomb_defused", "bomb_exploded", "backup_loaded":
		e.Round++
	}
	if e.Winner != nil {
		e.Winner.Side = sideName(e.Winner.Side)
	}
	e.Site = strings.ToUpper(e.Site)
}

// sideName is "t" or "ct" for the game's team number or name; anything else (no side) stays as it is.
func sideName(side string) string {
	switch side {
	case "2", "t", "T":
		return "t"
	case "3", "ct", "CT":
		return "ct"
	}
	return side
}

// match is the event's match ID; MatchZy sends it as a number, a string is taken too.
func (e mzEvent) match() uint {
	raw := strings.Trim(string(e.MatchID), `"`)
	id, _ := strconv.ParseUint(raw, 10, 64)
	return uint(id)
}

// liveLine is one player's line on a map, live or finished.
type liveLine struct {
	Steam       string `json:"steam"`
	Name        string `json:"name"`
	Side        int    `json:"side"` // the match's team 1 or 2
	Kills       int    `json:"k"`
	Deaths      int    `json:"d"`
	Assists     int    `json:"a"`
	Damage      int    `json:"dmg"`
	Headshots   int    `json:"hs"`
	KAST        int    `json:"kast"`
	Rounds      int    `json:"r"`
	FirstKills  int    `json:"fk"`
	FirstDeaths int    `json:"fd"`
	Multi       [5]int `json:"multi"` // rounds with 1…5 kills
	Game        string `json:"-"`     // Steam profile name, falling back to the match event
	Alias       string `json:"-"`     // distinct name seen in this match
	Avatar      string `json:"-"`     // the player's picture on the site, for the live roster
}

func lineOf(steam, name string, side int, st mzStats) liveLine {
	return liveLine{Steam: steam, Name: name, Side: side, Kills: st.Kills, Deaths: st.Deaths, Assists: st.Assists,
		Damage: st.Damage, Headshots: st.Headshots, KAST: st.KAST, Rounds: st.Rounds,
		FirstKills: st.FirstKillsT + st.FirstKillsCT, FirstDeaths: st.FirstDeathsT + st.FirstDeathsCT,
		Multi: [5]int{st.K1, st.K2, st.K3, st.K4, st.K5}}
}

// Diff is kills minus deaths, as the scoreboard shows it.
func (l liveLine) Diff() string {
	d := l.Kills - l.Deaths
	if d > 0 {
		return "+" + strconv.Itoa(d)
	}
	return strconv.Itoa(d)
}

func (l liveLine) per(n int) float64 {
	if l.Rounds == 0 {
		return 0
	}
	return float64(n) / float64(l.Rounds)
}

// ADR is damage per round.
func (l liveLine) ADR() string { return strconv.Itoa(int(math.Round(l.per(l.Damage)))) }

// HS is the share of kills that were headshots.
func (l liveLine) HS() string {
	if l.Kills == 0 {
		return "0%"
	}
	return strconv.Itoa(int(math.Round(100*float64(l.Headshots)/float64(l.Kills)))) + "%"
}

// KASTPct is the share of rounds with a kill, an assist, survival or a trade.
func (l liveLine) KASTPct() string { return strconv.Itoa(int(math.Round(100*l.per(l.KAST)))) + "%" }

// rating is HLTV's rating 1.0: kills, survival and multi-kill rounds per round against the averages.
func (l liveLine) rating() float64 {
	if l.Rounds == 0 {
		return 0
	}
	multi := l.Multi[0] + 4*l.Multi[1] + 9*l.Multi[2] + 16*l.Multi[3] + 25*l.Multi[4]
	kill := l.per(l.Kills) / 0.679
	survival := l.per(l.Rounds-l.Deaths) / 0.317
	return (kill + 0.7*survival + l.per(multi)/1.277) / 2.7
}

// Rating is the rating with two decimals.
func (l liveLine) Rating() string { return strconv.FormatFloat(l.rating(), 'f', 2, 64) }

// Good marks a rating above the average of 1.
func (l liveLine) Good() bool { return l.rating() >= 1.0 }

// liveKill is one kill of the feed.
type liveKill struct {
	KProfile, VProfile, AsProfile sitePlayer `json:"-"`
	Killer                        string     `json:"killer"`
	KillerSide                    string     `json:"ks"` // "ct", "t" or "" for the world
	Victim                        string     `json:"victim"`
	VictimSide                    string     `json:"vs"`
	Weapon                        string     `json:"weapon"`
	Headshot                      bool       `json:"hs"`
	Round                         int        `json:"round"`
	WeaponID                      string     `json:"wid,omitempty"` // the game's name, for the icon: ak47, m4a1_silencer
	NoScope                       bool       `json:"ns,omitempty"`
	Smoke                         bool       `json:"sm,omitempty"`
	Blind                         bool       `json:"bl,omitempty"`
	Wall                          bool       `json:"wb,omitempty"`
	Assister                      string     `json:"as,omitempty"`
	AsSteam                       string     `json:"ast,omitempty"`
	AssistSide                    string     `json:"ass,omitempty"`
	Flash                         bool       `json:"fa,omitempty"` // the assist was a flash
	At                            int64      `json:"at,omitempty"` // when the site heard of it, for the game log's order
	KSteam                        string     `json:"kst,omitempty"`
	VSteam                        string     `json:"vst,omitempty"`
}

// vetoStep is one ban, pick or side choice.
type vetoStep struct {
	Side   int    `json:"side"` // the match's team 1 or 2
	Action string `json:"action"`
	Map    string `json:"map"`
}

// liveView is what the pages show of a match being played.
type liveView struct {
	mapOrder              map[int]string
	whole                 bool // a finished map's log: every round, not just the latest
	Phase                 string
	MapNumber             int
	Map                   string
	Round, Score1, Score2 int
	Paused                bool
	Lines                 []liveLine
	Kills                 []liveKill
	Veto                  []vetoStep
	Rounds                []roundMark
	Notes                 []liveNote
	Bomb                  *bombView // the bomb planted this round; nil when none is
	PauseTeam             int       // the team whose pause is running
	PauseType             string    // "technical", "tactical", "admin" or "backup"
	PauseSince            *time.Time
	techUsed              [3]int // each team's finished technical pause seconds on this map
	now                   time.Time
	Dead                  map[string]bool // Steam IDs of the players who died in the round being played
	At                    time.Time
}

func newLiveView(l models.LiveMatch) *liveView {
	v := &liveView{Phase: l.Phase, MapNumber: l.MapNumber, Map: l.Map, Round: l.Round, Score1: l.Score1, Score2: l.Score2, Paused: l.Paused, At: l.UpdatedAt}
	_ = json.Unmarshal([]byte(l.Maps), &v.mapOrder)
	_ = json.Unmarshal([]byte(cmp.Or(l.Players, "[]")), &v.Lines)
	_ = json.Unmarshal([]byte(cmp.Or(l.Kills, "[]")), &v.Kills)
	_ = json.Unmarshal([]byte(cmp.Or(l.Veto, "[]")), &v.Veto)
	_ = json.Unmarshal([]byte(cmp.Or(l.Rounds, "[]")), &v.Rounds)
	v.Rounds = visibleRounds(v.Rounds)
	_ = json.Unmarshal([]byte(cmp.Or(l.Notes, "[]")), &v.Notes)
	if l.BombAt != nil {
		v.Bomb = &bombView{Site: l.BombSite, Ends: l.BombAt.Add(bombTimer)}
	}
	v.PauseTeam, v.PauseType, v.PauseSince, v.techUsed = l.PauseTeam, l.PauseType, l.PauseSince, [3]int{0, l.TechUsed1, l.TechUsed2}
	v.Dead = map[string]bool{}
	for _, k := range v.Kills {
		if k.Round == v.Now() && k.VSteam != "" {
			v.Dead[k.VSteam] = true
		}
	}
	return v
}

// MapName is the map as the site writes it: de_dust2 reads Dust2.
func (v liveView) MapName() string { return mapLabel(v.Map) }

// Team is one team's lines, most kills first, then fewest deaths.
func (v liveView) Team(side int) []liveLine { return teamLines(v.Lines, side) }

func teamLines(lines []liveLine, side int) []liveLine {
	var out []liveLine
	for _, l := range lines {
		if l.Side == side {
			out = append(out, l)
		}
	}
	slices.SortStableFunc(out, func(a, b liveLine) int {
		return cmp.Or(cmp.Compare(b.Kills, a.Kills), cmp.Compare(a.Deaths, b.Deaths))
	})
	return out
}

// mapLabel writes a map name the way the result form does: de_dust2 reads Dust2.
func mapLabel(name string) string {
	name = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(name), "de_"), "cs_")
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// side turns MatchZy's "team1" or "team2" into the match's side 1 or 2; 0 for anything else.
func sideOf(team string) int {
	switch team {
	case "team1":
		return 1
	case "team2":
		return 2
	}
	return 0
}

// apiMatchzyEvents takes one MatchZy event. Events the site does not use, and events for a match that already
// has its result, are taken and ignored, so MatchZy has nothing to retry.
func (s *Server) apiMatchzyEvents(c fiber.Ctx) error {
	cup, ok := s.liveCup(c)
	if !ok {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	var e mzEvent
	if err := json.Unmarshal(c.Body(), &e); err != nil || e.Event == "" {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("bad event")
	}
	e.normalize()
	id := e.match()
	if id == 0 {
		return c.SendStatus(fiber.StatusNoContent) // not about a match (or MatchZy's own scrim mode)
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var m models.Match
		if err := tx.Where("id = ? AND tournament_id = ?", id, cup.ID).First(&m).Error; err != nil {
			return err
		}
		if m.Team1ID == nil || m.Team2ID == nil || m.Status == models.MatchBye {
			return errConflict
		}
		var live models.LiveMatch
		if err := tx.Where("match_id = ?", m.ID).Limit(1).Find(&live).Error; err != nil {
			return err
		}
		live.MatchID = m.ID
		if m.Status == models.MatchDone && e.Event != "series_end" {
			return nil
		}
		if err := s.applyEvent(tx, &m, &live, e); err != nil {
			return err
		}
		live.HeardAt = s.Now()
		return tx.Save(&live).Error
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	case errors.Is(err, errConflict), errors.Is(err, errChanceMade), errors.Is(err, errQuartersMade), errors.Is(err, errLoserPlayed), errors.Is(err, errPlayoffMade), errors.Is(err, errLaterPlayed):
		log.Warn().Err(err).Uint("match", id).Str("event", e.Event).Msg("MatchZy event refused")
		return c.Status(fiber.StatusConflict).SendString("match not open")
	case err != nil:
		return err
	}
	s.hub.notify(id)
	return c.SendStatus(fiber.StatusNoContent)
}

// applyEvent changes a match's live state, and saves a finished map, for one event.
func (s *Server) applyEvent(tx *gorm.DB, m *models.Match, live *models.LiveMatch, e mzEvent) error {
	var veto []vetoStep
	var maps map[int]string
	_ = json.Unmarshal([]byte(cmp.Or(live.Veto, "[]")), &veto)
	_ = json.Unmarshal([]byte(cmp.Or(live.Maps, "{}")), &maps)
	if maps == nil {
		maps = map[int]string{}
	}
	saveVeto := func() {
		v, _ := json.Marshal(veto)
		mp, _ := json.Marshal(maps)
		live.Veto, live.Maps = string(v), string(mp)
	}
	startMap := func() {
		live.Phase, live.MapNumber, live.Round, live.Score1, live.Score2, live.Paused = "live", e.MapNumber, 0, 0, 0, false
		live.Map, live.Kills, live.Players, live.Rounds, live.Notes = maps[e.MapNumber], "", "", "", ""
		live.BombAt, live.BombSite = nil, ""
		live.PauseTeam, live.PauseType, live.PauseSince, live.TechUsed1, live.TechUsed2 = 0, "", nil, 0, 0
	}
	if (e.Event == "round_end" || e.Event == "map_result") && e.MapNumber > live.MapNumber {
		startMap()
	}
	if e.MapName != "" && (e.Event == "going_live" || e.Event == "round_end" || e.Event == "map_result") {
		maps[e.MapNumber] = e.MapName
		saveVeto()
	}
	switch e.Event {
	case "series_start":
		var games int64
		if err := tx.Model(&models.MatchGame{}).Where("match_id = ?", m.ID).Count(&games).Error; err != nil {
			return err
		}
		recorded := live.Recorded
		if games == 0 {
			recorded = "" // a result taken back: the maps count again
		}
		*live = models.LiveMatch{ID: live.ID, MatchID: m.ID, Phase: "veto", Recorded: recorded}
		// With the veto made on the site, MatchZy names no maps: take them from that veto.
		plays, err := webPlays(tx, m)
		if err != nil {
			return err
		}
		veto, maps = nil, map[int]string{}
		for i, mp := range plays {
			maps[i] = mp
		}
		saveVeto()
	case "map_vetoed", "map_picked", "side_picked":
		step := vetoStep{Side: sideOf(e.Team), Action: map[string]string{"map_vetoed": "ban", "map_picked": "pick", "side_picked": "side"}[e.Event], Map: mapLabel(e.MapName)}
		if e.Event == "side_picked" {
			step.Map += " · " + strings.ToUpper(e.Side)
		}
		veto = append(veto, step)
		if e.Event == "map_picked" {
			maps[e.MapNumber] = e.MapName
		}
		saveVeto()
		if live.Phase == "" {
			live.Phase = "veto"
		}
	case "going_live":
		startMap()
	case "round_end":
		if e.Team1 == nil || e.Team2 == nil || e.MapNumber != live.MapNumber {
			return nil
		}
		winner := e.Winner != nil && sideOf(e.Winner.Team) != 0
		var rounds []roundMark
		_ = json.Unmarshal([]byte(live.Rounds), &rounds)
		i, found := slices.BinarySearchFunc(rounds, e.Round, func(r roundMark, n int) int { return cmp.Compare(r.N, n) })
		received := eventLines(e)
		if e.Round < live.Round && !winner {
			return nil
		}
		if winner {
			snapshot, _ := json.Marshal(received)
			mark := roundMark{N: e.Round, Team: sideOf(e.Winner.Team), Side: e.Winner.Side, Kind: roundKind(e.Reason), Score1: e.Team1.Score, Score2: e.Team2.Score, Players: string(snapshot)}
			if found {
				rounds[i] = mark
			} else {
				rounds = slices.Insert(rounds, i, mark)
			}
			out, _ := json.Marshal(rounds)
			live.Rounds = string(out)
		}
		if e.Round < live.Round {
			live.Players = roundPlayers(rounds)
			return nil
		}
		if winner {
			live.Round = e.Round
		}
		live.Phase, live.Paused = "live", false
		live.Map = cmp.Or(maps[e.MapNumber], live.Map)
		live.Score1, live.Score2 = e.Team1.Score, e.Team2.Score
		live.BombAt, live.BombSite = nil, ""
		lines, _ := json.Marshal(mapPlayerLines(live.Players, received))
		live.Players = string(lines)
	case "player_death":
		if e.Player == nil || e.Player.Bot || (e.Suicide && e.Weapon.Name == "world") {
			return nil // a restore respawns everyone as a suicide by the world
		}
		var kills []liveKill
		_ = json.Unmarshal([]byte(cmp.Or(live.Kills, "[]")), &kills)
		k := liveKill{Victim: e.Player.Name, VictimSide: e.Player.Side, VSteam: e.Player.Steam, Weapon: weaponLabel(e.Weapon.Name), WeaponID: strings.TrimPrefix(strings.ToLower(e.Weapon.Name), "weapon_"), Headshot: e.Headshot, Round: e.Round}
		if e.Attacker != nil {
			k.Killer, k.KillerSide, k.KSteam = e.Attacker.Name, e.Attacker.Side, e.Attacker.Steam
		}
		k.NoScope, k.Smoke, k.Blind, k.Wall, k.At = e.NoScope, e.ThruSmoke, e.Blind, e.Penetrated > 0, s.logTick()
		if e.Assist != nil && e.Assist.Player != nil {
			k.Assister, k.AssistSide, k.Flash, k.AsSteam = e.Assist.Player.Name, e.Assist.Player.Side, e.Assist.Flash, e.Assist.Player.Steam
		}
		kills = append([]liveKill{k}, kills...)
		kills = kills[:min(len(kills), killFeedSize)]
		out, _ := json.Marshal(kills)
		live.Kills = string(out)
	case "round_start", "bomb_planted", "bomb_defused", "player_disconnect", "backup_loaded":
		return s.applyNote(live, e)
	case "game_paused":
		now := s.Now()
		s.endPause(live, now)
		live.Paused, live.PauseTeam, live.PauseType, live.PauseSince = true, sideOf(e.Team), e.PauseType, &now
	case "game_unpaused":
		s.endPause(live, s.Now())
		live.Paused = false
	case "map_result":
		if e.Team1 == nil || e.Team2 == nil {
			return nil
		}
		if e.Team1.Score == e.Team2.Score || (e.Winner != nil && e.Winner.Team == "none") {
			return nil // css_endmatch ends the map with no winner: nothing to record
		}
		live.Map = cmp.Or(maps[e.MapNumber], live.Map)
		live.Score1, live.Score2 = e.Team1.Score, e.Team2.Score
		previous := ""
		if live.MapNumber == e.MapNumber {
			previous = live.Players
		}
		lines := mapPlayerLines(previous, eventLines(e))
		out, _ := json.Marshal(lines)
		live.Players = string(out)
		return s.recordMap(tx, m, live, e, lines)
	case "series_end":
		live.Phase, live.Paused = "done", false
	}
	return nil
}

// eventLines are the players' lines in a round_end or map_result event, on the match's sides.
func eventLines(e mzEvent) []liveLine {
	var out []liveLine
	for side, t := range []*mzTeam{e.Team1, e.Team2} {
		for _, p := range t.Players {
			out = append(out, lineOf(p.Steam, p.Name, side+1, p.Stats))
		}
	}
	return out
}

// A round event contains cumulative lines for the players still connected.
func mapPlayerLines(previous string, lines []liveLine) []liveLine {
	seen := make(map[string]bool, len(lines))
	for _, l := range lines {
		seen[l.Steam] = true
	}
	var prior []liveLine
	_ = json.Unmarshal([]byte(previous), &prior)
	for _, l := range prior {
		if l.Steam != "" && !seen[l.Steam] {
			lines = append(lines, l)
		}
	}
	return lines
}

// recordMap saves a finished map as the organizer's result form would: in a best of one it decides the match;
// in a longer match the map is added and the match is decided once a team has won enough maps. The same map
// sent again changes nothing. Each player's line on the map is kept for the match page.
func (s *Server) recordMap(tx *gorm.DB, m *models.Match, live *models.LiveMatch, e mzEvent, lines []liveLine) error {
	n := strconv.Itoa(e.MapNumber)
	if slices.Contains(strings.Split(live.Recorded, ","), n) {
		return nil
	}
	if m.Status != models.MatchReady || e.Team1.Score == e.Team2.Score {
		return errConflict
	}
	if err := s.lockedByLater(tx, *m); err != nil {
		return err
	}
	var games []models.MatchGame
	if err := tx.Where("match_id = ?", m.ID).Order("n").Find(&games).Error; err != nil {
		return err
	}
	games = append(games, models.MatchGame{MatchID: m.ID, N: len(games) + 1, Map: mapLabel(live.Map), Score1: e.Team1.Score, Score2: e.Team2.Score})
	wins := [3]int{}
	for _, g := range games {
		if g.Score1 > g.Score2 {
			wins[1]++
		} else {
			wins[2]++
		}
	}
	need := m.BestOf/2 + 1
	switch {
	case wins[1] >= need:
		if err := saveResult(tx, m, games, 1, "MatchZy"); err != nil {
			return err
		}
	case wins[2] >= need:
		if err := saveResult(tx, m, games, 2, "MatchZy"); err != nil {
			return err
		}
	default:
		if err := tx.Create(&games[len(games)-1]).Error; err != nil {
			return err
		}
	}
	live.Recorded = strings.TrimPrefix(live.Recorded+","+n, ",")
	// The map's round history and game log stay for the match page.
	maplog := models.MapLog{MatchID: m.ID, MapNumber: e.MapNumber, Rounds: live.Rounds, Kills: live.Kills, Notes: live.Notes}
	if err := tx.Where("match_id = ? AND map_number = ?", m.ID, e.MapNumber).Delete(&models.MapLog{}).Error; err != nil {
		return err
	}
	if err := tx.Create(&maplog).Error; err != nil {
		return err
	}
	if err := tx.Where("match_id = ? AND map_number = ?", m.ID, e.MapNumber).Delete(&models.MapStat{}).Error; err != nil {
		return err
	}
	for _, l := range lines {
		row := models.MapStat{MatchID: m.ID, MapNumber: e.MapNumber, Map: live.Map, Side: l.Side, Steam: l.Steam, Name: l.Name,
			Rounds: l.Rounds, Kills: l.Kills, Deaths: l.Deaths, Assists: l.Assists, Damage: l.Damage, Headshots: l.Headshots,
			KAST: l.KAST, FirstKills: l.FirstKills, FirstDeaths: l.FirstDeaths,
			K1: l.Multi[0], K2: l.Multi[1], K3: l.Multi[2], K4: l.Multi[3], K5: l.Multi[4]}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	log.Info().Uint("match", m.ID).Int("map", e.MapNumber).Int("score1", e.Team1.Score).Int("score2", e.Team2.Score).Str("status", m.Status).Msg("Map result from MatchZy")
	return nil
}

// statLine is a stored map line as the pages show it.
func statLine(r models.MapStat) liveLine {
	return liveLine{Steam: r.Steam, Name: r.Name, Side: r.Side, Kills: r.Kills, Deaths: r.Deaths, Assists: r.Assists,
		Damage: r.Damage, Headshots: r.Headshots, KAST: r.KAST, Rounds: r.Rounds, FirstKills: r.FirstKills,
		FirstDeaths: r.FirstDeaths, Multi: [5]int{r.K1, r.K2, r.K3, r.K4, r.K5}}
}

// attachLive puts each match's live state on the bracket and drops the ones that are no longer live: a result
// is in, the series ended, or MatchZy has been quiet for liveFresh. The version changes with every update,
// so the polling pages refresh.
func (s *Server) attachLive(b *bracketState) error {
	var rows []models.LiveMatch
	if err := s.DB.Find(&rows).Error; err != nil {
		return err
	}
	names, err := s.sitePlayers()
	if err != nil {
		return err
	}
	byMatch := map[uint]models.LiveMatch{}
	for _, r := range rows {
		byMatch[r.MatchID] = r
	}
	now := s.Now()
	var stamp strings.Builder
	b.eachMatch(func(m *matchView) {
		r, ok := byMatch[m.ID]
		if !ok || m.Status != models.MatchReady || r.Phase == "done" || now.Sub(r.UpdatedAt) > liveFresh {
			return
		}
		m.Live = newLiveView(r)
		m.Live.now = now
		m.Live.rename(names)
		fmt.Fprintf(&stamp, ".%d:%d", m.ID, r.UpdatedAt.UnixNano())
	})
	b.Version += stamp.String()
	// The next match is a copy; once it is being played it is no longer next, and the live strip shows it.
	if b.Next != nil {
		if m := b.findMatch(b.Next.ID); m != nil && m.Live != nil {
			b.Next = nil
		}
	}
	return nil
}

// LiveMatches are the matches being played, for the live strip over the bracket.
func (b bracketState) LiveMatches() []matchView {
	var out []matchView
	b.eachMatch(func(m *matchView) {
		if m.Live != nil {
			out = append(out, *m)
		}
	})
	return out
}

// mapStats is one finished map of a match with each team's lines.
type mapStats struct {
	N              int
	Map            string
	Score1, Score2 int
	Lines          []liveLine
	Hist           *liveView // the map's round history and game log; nil for a map played before they were kept
}

func (m mapStats) Team(side int) []liveLine { return teamLines(m.Lines, side) }

type matchPage struct {
	M       matchView
	Maps    []mapStats
	OBS     bool
	Version string
	MySide  int          // 1 or 2 when the viewer captains that team of the match, for the veto; 0 otherwise
	Admin   bool         // the viewer is an organizer, who can make the veto step for the team on turn
	CSRF    string       // the viewer's form token
	Connect *connectInfo // the server to join, for the match's players and organizers once the veto is done
	Voices  []teamVoice  // the viewer's team's Discord voice channel; both teams' for an organizer
	// Stream is the cup's YouTube embed, shown under the score while the match is live (StreamLive); the
	// video sits outside the board that refreshes, so it never restarts. Empty on the overlay.
	Stream     template.URL
	StreamLive bool
	Watch      string // the stream on YouTube, for the Watch box; "" with no stream
	Stage      string // the match's stage for the Information box: «1-р тойрог», «Хагас шигшээ», «Финал»…
}

// stageLabel names a match's stage as the bracket does; the playoff's rounds count from its last round.
func stageLabel(b *bracketState, m *matchView) string {
	switch m.Stage {
	case models.StageOpening:
		return "1-р тойрог"
	case models.StageChance:
		return "2-р боломж"
	case models.StageGroup:
		return fmt.Sprintf("%c групп", 'A'+m.GroupNo-1)
	case models.StageThird:
		return "3-р байр"
	case models.StagePlayoff:
		last := m.Round
		b.eachMatch(func(o *matchView) {
			if o.Stage == models.StagePlayoff {
				last = max(last, o.Round)
			}
		})
		return roundName(m.Round, last)
	}
	return ""
}

// Name is the label of the match's team 1 or 2; "" for a step neither team took, like the decider.
func (p matchPage) Name(side int) string {
	var t *bracketTeam
	switch side {
	case 1:
		t = p.M.Team1
	case 2:
		t = p.M.Team2
	}
	if t == nil {
		return ""
	}
	return t.Label
}

// weaponLabel writes a weapon the way the game's kill feed does: ak47 reads AK-47, m4a1_silencer M4A1-S.
func weaponLabel(name string) string {
	if w, ok := map[string]string{"ak47": "AK-47", "m4a1_silencer": "M4A1-S", "m4a1": "M4A4", "usp_silencer": "USP-S",
		"hkp2000": "P2000", "deagle": "Deagle", "glock": "Glock-18", "awp": "AWP", "ssg08": "SSG 08", "mp9": "MP9",
		"mac10": "MAC-10", "galilar": "Galil AR", "famas": "FAMAS", "p250": "P250", "tec9": "Tec-9", "fiveseven": "Five-SeveN",
		"cz75a": "CZ75-Auto", "elite": "Dual Berettas", "revolver": "R8", "hegrenade": "HE", "inferno": "Molotov",
		"knife": "Knife", "taser": "Zeus", "sg556": "SG 553", "aug": "AUG", "ump45": "UMP-45", "p90": "P90"}[name]; ok {
		return w
	}
	if strings.HasPrefix(name, "knife") || strings.HasPrefix(name, "bayonet") {
		return "Knife"
	}
	return strings.ToUpper(strings.ReplaceAll(name, "_", " "))
}

// statTabView is one team's table of lines; live, with the side it plays and who has died this round.
type statTabView struct {
	T     *bracketTeam
	Lines []liveLine
	Dead  map[string]bool
	Live  bool // the map being played: K A D ADR as HLTV's scorebot, not the finished map's table
}

func statTab(t *bracketTeam, lines []liveLine) statTabView { return statTabView{T: t, Lines: lines} }

func liveTab(t *bracketTeam, lines []liveLine, dead map[string]bool) statTabView {
	return statTabView{T: t, Lines: lines, Dead: dead, Live: true}
}

// loadMatchPage is a match with its live state, its veto and its finished maps' lines, as viewer (nil when
// logged out) sees it.
func (s *Server) loadMatchPage(id uint, viewer *models.Player) (*matchPage, error) {
	b, err := s.liveBracket()
	if err != nil {
		return nil, err
	}
	m := b.findMatch(id)
	if m == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var rows []models.MapStat
	if err := s.DB.Where("match_id = ?", id).Order("map_number").Find(&rows).Error; err != nil {
		return nil, err
	}
	names, err := s.sitePlayers()
	if err != nil {
		return nil, err
	}
	page := &matchPage{M: *m}
	rawMap := map[int]string{} // de_mirage, by map number from 1, for the picture behind the map's log
	for _, r := range rows {
		rawMap[r.MapNumber+1] = r.Map
		if len(page.Maps) == 0 || page.Maps[len(page.Maps)-1].N != r.MapNumber+1 {
			page.Maps = append(page.Maps, mapStats{N: r.MapNumber + 1, Map: mapLabel(r.Map)})
		}
		last := &page.Maps[len(page.Maps)-1]
		last.Lines = append(last.Lines, statLine(r))
		renameLine(&last.Lines[len(last.Lines)-1], names)
	}
	var logs []models.MapLog
	if err := s.DB.Where("match_id = ?", id).Find(&logs).Error; err != nil {
		return nil, err
	}
	for i := range page.Maps {
		for _, l := range logs {
			if l.MapNumber+1 == page.Maps[i].N {
				page.Maps[i].Hist = newLiveView(models.LiveMatch{Phase: "done", Map: rawMap[page.Maps[i].N], Rounds: l.Rounds, Kills: l.Kills, Notes: l.Notes})
				page.Maps[i].Hist.whole = true
				page.Maps[i].Hist.rename(names)
			}
		}
		g := gameAt(m.Games, page.Maps[i].N)
		page.Maps[i].Score1, page.Maps[i].Score2 = g.Score1, g.Score2
		if page.Maps[i].Map == "" {
			page.Maps[i].Map = g.Map
		}
	}
	page.Version = fmt.Sprintf("%d.%s.%d", m.UpdatedAt.UnixNano(), m.Status, len(rows))
	if m.Live != nil {
		page.Version += fmt.Sprintf(".%d", m.Live.At.UnixNano())
	}
	if m.Veto != nil {
		page.Version += fmt.Sprintf(".v%d.%t", m.Veto.N, m.Veto.Served)
		if viewer != nil {
			side, err := s.captainSide(m, viewer.ID)
			if err != nil {
				return nil, err
			}
			page.MySide, page.Admin = side, s.Admins[viewer.DiscordID]
		}
	}
	page.Connect = s.connectFor(b.Tournament, m, viewer)
	if page.Voices, err = s.voicesFor(m, viewer); err != nil {
		return nil, err
	}
	for _, v := range page.Voices {
		page.Version += fmt.Sprintf(".t%d", len(v.URL)) // a link set later still reaches the open page
	}
	if page.Connect != nil {
		page.Version += ".c" // the card appears when the server is set, not only when the match changes
	}
	page.Stream, _ = streamEmbed(b.Tournament.StreamURL)
	page.StreamLive = page.Stream != "" && m.Live != nil && m.Live.Phase == "live"
	page.Watch, page.Stage = streamWatch(b.Tournament.StreamURL), stageLabel(&b, m)
	page.Version += fmt.Sprintf(".s%x", crc32.ChecksumIEEE([]byte(page.Stream))) // a stream set later reaches the open page
	return page, nil
}

// matchPageHandler is a match's page: the score, the live scoreboard and kill feed while it is played, the
// veto, and each finished map's lines.
func (s *Server) matchPageHandler(c fiber.Ctx) error {
	me, session := s.Current(c)
	page, err := s.loadMatchPage(fiber.Params[uint](c, "id"), me)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-cache")
	page.OBS = c.Query("obs") == "1"
	if page.OBS { // the stream's overlay never carries the password, the teams' voice or the stream itself
		page.Connect, page.Voices, page.Stream, page.StreamLive, page.Watch = nil, nil, "", false, ""
	}
	if session != nil {
		page.CSRF = session.CSRFToken
	}
	return s.render(c, "match", page)
}

// matchBoard is the part of the match page that polls.
func (s *Server) matchBoard(c fiber.Ctx) error {
	me, session := s.Current(c)
	page, err := s.loadMatchPage(fiber.Params[uint](c, "id"), me)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	if c.Query("v") == page.Version {
		return c.SendStatus(fiber.StatusNoContent)
	}
	page.OBS = c.Query("obs") == "1"
	if page.OBS { // the stream's overlay never carries the password, the teams' voice or the stream itself
		page.Connect, page.Voices, page.Stream, page.StreamLive, page.Watch = nil, nil, "", false, ""
	}
	if session != nil {
		page.CSRF = session.CSRFToken
	}
	return s.render(c, "matchboard", page)
}

// liveLoad is one ready match on the organizer's «Live холболт» list: the console line that loads it on the
// server, and the players MatchZy will not know.
type liveLoad struct {
	M       matchView
	Command string
	Missing []string
	Link    liveLink // whether the server it was loaded on is reporting
}

// liveLoads lists the ready matches with the line that loads each on the server.
func (s *Server) liveLoads(b bracketState) ([]liveLoad, error) {
	token := b.Tournament.LiveToken
	if token == "" {
		return nil, nil
	}
	var out []liveLoad
	var err error
	b.eachMatch(func(m *matchView) {
		if err != nil || m.Status != models.MatchReady || m.Team1 == nil || m.Team2 == nil {
			return
		}
		l := liveLoad{M: *m, Command: fmt.Sprintf(`matchzy_loadmatch_url "%s/api/matchzy/match/%d" "Authorization" "Bearer %s"`, s.BaseURL, m.ID, token)}
		for _, t := range []*bracketTeam{m.Team1, m.Team2} {
			var missing []string
			if _, _, missing, err = rosterSteam(s.DB, t); err != nil {
				return
			}
			l.Missing = append(l.Missing, missing...)
		}
		out = append(out, l)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]uint, len(out))
	for i, l := range out {
		ids[i] = l.M.ID
	}
	links, err := s.liveLinks(ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Link = links[out[i].M.ID]
	}
	slices.SortStableFunc(out, func(a, b liveLoad) int {
		if earlier(a.M.Match, b.M.Match) {
			return -1
		}
		if earlier(b.M.Match, a.M.Match) {
			return 1
		}
		return 0
	})
	return out, err
}
