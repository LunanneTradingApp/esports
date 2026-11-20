package handlers

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
)

// matchzyCup drafts two teams, makes their final with the given best-of, gives every player but the last a
// Steam ID, and makes a live token. It returns the final, the token and the organizer's cookie.
func (ts *testServer) matchzyCup(t *testing.T, bo string) (matchView, string, *http.Cookie) {
	t.Helper()
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 2)
	res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {bo}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	var players []models.Player
	if err := ts.DB.Where("discord_id <> ?", "900").Order("id").Find(&players).Error; err != nil {
		t.Fatal(err)
	}
	for _, p := range players[:len(players)-1] {
		if err := ts.DB.Model(&p).Update("steam_id", fmt.Sprintf("7656119800000%04d", p.ID)).Error; err != nil {
			t.Fatal(err)
		}
	}
	if res := ts.post(t, "/admin/live/token", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("token: %d", res.StatusCode)
	}
	cup, err := models.CurrentTournament(ts.DB)
	if err != nil || cup.LiveToken == "" {
		t.Fatalf("no token: %v", err)
	}
	b := ts.bracketState(t)
	return b.Playoff[0].Matches[0], cup.LiveToken, cookie
}

func (ts *testServer) bearer(t *testing.T, method, path, token, payload string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return ts.do(t, req)
}

// event posts one MatchZy event and expects it taken.
func (ts *testServer) event(t *testing.T, token string, ev map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(ev)
	if res := ts.bearer(t, http.MethodPost, "/api/matchzy/events", token, string(raw)); res.StatusCode != http.StatusNoContent {
		t.Fatalf("%s: %d %s", ev["event"], res.StatusCode, body(t, res))
	}
}

// statsTeam is a team in a round_end or map_result event: five players, the first with kills.
func statsTeam(name string, score, rounds, base int) map[string]any {
	var players []map[string]any
	for i := range 5 {
		kills := 0
		if i == 0 {
			kills = 15
		}
		players = append(players, map[string]any{"steamid": fmt.Sprint(base + i), "name": fmt.Sprintf("%s-%d", name, i), "stats": map[string]any{
			"kills": kills, "deaths": 10, "assists": 3, "damage": 1800, "headshot_kills": 6, "rounds_played": rounds, "kast": rounds * 3 / 4,
			"1k": 5, "2k": 3, "3k": 1, "4k": 0, "5k": 0, "first_kills_t": 2, "first_kills_ct": 1, "first_deaths_t": 1, "first_deaths_ct": 1,
		}})
	}
	return map[string]any{"id": "", "name": name, "series_score": 0, "score": score, "score_ct": 0, "score_t": score, "players": players}
}

func TestMatchzyNeedsToken(t *testing.T) {
	ts := newTestServer(t)
	m, token, _ := ts.matchzyCup(t, "1")
	for _, tok := range []string{"", "wrong"} {
		if res := ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", m.ID), tok, ""); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("config with %q: %d", tok, res.StatusCode)
		}
		if res := ts.bearer(t, http.MethodPost, "/api/matchzy/events", tok, `{"event":"going_live","matchid":1}`); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("event with %q: %d", tok, res.StatusCode)
		}
	}
	if res := ts.bearer(t, http.MethodGet, "/api/matchzy/match/9999", token, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown match: %d", res.StatusCode)
	}
	if res := ts.bearer(t, http.MethodPost, "/api/matchzy/events", token, `{"event":"going_live","matchid":9999,"map_number":0}`); res.StatusCode != http.StatusNotFound {
		t.Fatalf("event for unknown match: %d", res.StatusCode)
	}
	if res := ts.bearer(t, http.MethodPost, "/api/matchzy/events", token, `not json`); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad body: %d", res.StatusCode)
	}
}

func TestMatchzyConfig(t *testing.T) {
	ts := newTestServer(t)
	m, token, cookie := ts.matchzyCup(t, "3")
	res := ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", m.ID), token, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("config: %d %s", res.StatusCode, body(t, res))
	}
	var cfg struct {
		MatchID int `json:"matchid"`
		Team1   struct {
			Captain string            `json:"captain"`
			Name    string            `json:"name"`
			Players map[string]string `json:"players"`
		} `json:"team1"`
		Team2 struct {
			Captain string            `json:"captain"`
			Name    string            `json:"name"`
			Players map[string]string `json:"players"`
		} `json:"team2"`
		PlayersPerTeam int               `json:"players_per_team"`
		MinReady       int               `json:"min_players_to_ready"`
		NumMaps        int               `json:"num_maps"`
		Maplist        []string          `json:"maplist"`
		SkipVeto       bool              `json:"skip_veto"`
		Cvars          map[string]string `json:"cvars"`
		Spectators     *struct {
			Players map[string]string `json:"players"`
		} `json:"spectators"`
	}
	if err := json.Unmarshal([]byte(body(t, res)), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.MatchID != int(m.ID) || cfg.NumMaps != 3 || len(cfg.Maplist) != 7 || cfg.SkipVeto || cfg.Team1.Name != m.Team1.Label || cfg.Team2.Name != m.Team2.Label {
		t.Fatalf("config %+v", cfg)
	}
	if cfg.MinReady != 5 || cfg.PlayersPerTeam != 5 || cfg.Cvars["matchzy_ready_mode"] != "0" || cfg.Cvars["matchzy_allow_force_ready"] != "0" {
		t.Fatal("expected five individual readies per side")
	}
	for i, team := range []*bracketTeam{m.Team1, m.Team2} {
		for _, member := range team.Members {
			if member.Round == 0 && []string{cfg.Team1.Captain, cfg.Team2.Captain}[i] != fmt.Sprintf("7656119800000%04d", member.PlayerID) {
				t.Fatal("wrong captain", i)
			}
		}
	}
	// Every player has a Steam ID but the last one made, who is left out.
	if got := len(cfg.Team1.Players) + len(cfg.Team2.Players); got != 9 {
		t.Fatalf("players %d: %v %v", got, cfg.Team1.Players, cfg.Team2.Players)
	}
	if cfg.Cvars["matchzy_remote_log_url"] != "http://localhost/api/matchzy/events" || cfg.Cvars["matchzy_remote_log_header_value"] != "Bearer "+token {
		t.Fatalf("cvars %v", cfg.Cvars)
	}
	if cfg.Spectators != nil {
		t.Fatalf("spectators without an organizer Steam ID: %v", cfg.Spectators)
	}

	// An organizer with a Steam ID watches as a spectator, so MatchZy does not kick them; a playing one does not.
	if err := ts.DB.Model(&models.Player{}).Where("discord_id = ?", "900").Update("steam_id", "76561198000000900").Error; err != nil {
		t.Fatal(err)
	}
	cfg.Spectators = nil
	if err := json.Unmarshal([]byte(body(t, ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", m.ID), token, ""))), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Spectators == nil || len(cfg.Spectators.Players) != 1 || cfg.Spectators.Players["76561198000000900"] == "" {
		t.Fatalf("spectators %+v", cfg.Spectators)
	}
	var playing string
	for id := range cfg.Team1.Players {
		playing = id
	}
	if err := ts.DB.Model(&models.Player{}).Where("discord_id = ?", "900").Update("steam_id", playing).Error; err != nil {
		t.Fatal(err)
	}
	cfg.Spectators = nil
	if err := json.Unmarshal([]byte(body(t, ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", m.ID), token, ""))), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Spectators != nil {
		t.Fatalf("a playing organizer is also a spectator: %+v", cfg.Spectators)
	}

	// The organizer's page gives the console line and names the player MatchZy will not know.
	page := body(t, ts.get(t, "/admin/bracket", cookie))
	line := fmt.Sprintf(`matchzy_loadmatch_url &#34;http://localhost/api/matchzy/match/%d&#34; &#34;Authorization&#34; &#34;Bearer %s&#34;`, m.ID, token)
	if !strings.Contains(page, line) || !strings.Contains(page, "Steam ID байхгүй") {
		t.Fatalf("admin live section missing:\n%s", page[strings.Index(page, `id="live"`):][:1500])
	}
}

func TestMatchzyBestOfOne(t *testing.T) {
	ts := newTestServer(t)
	m, token, _ := ts.matchzyCup(t, "1")
	id := m.ID

	ts.event(t, token, map[string]any{"event": "series_start", "matchid": id, "num_maps": 1, "team1": map[string]any{"name": "a"}, "team2": map[string]any{"name": "b"}})
	for i, mp := range []string{"de_ancient", "de_anubis", "de_dust2", "de_inferno", "de_nuke", "de_cache"} {
		ts.event(t, token, map[string]any{"event": "map_vetoed", "matchid": id, "team": fmt.Sprintf("team%d", i%2+1), "map_name": mp})
		if i == 0 {
			page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", id)))
			if !strings.Contains(page, "хассан Ancient") || strings.Contains(page, `class="strip-card"`) {
				t.Fatal("expected the first ban before any map has been picked")
			}
		}
	}
	ts.event(t, token, map[string]any{"event": "map_picked", "matchid": id, "team": "decider", "map_name": "de_mirage", "map_number": 0})
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 0})
	ts.event(t, token, map[string]any{"event": "round_end", "matchid": id, "map_number": 0, "round_number": 8, "round_time": 50000, "reason": 8,
		"winner": map[string]any{"side": "t", "team": "team1"}, "team1": statsTeam("A", 6, 9, 100), "team2": statsTeam("B", 3, 9, 200)})
	ts.event(t, token, map[string]any{"event": "player_death", "matchid": id, "map_number": 0, "round_number": 9, "round_time": 3000,
		"player":   map[string]any{"steamid": "200", "name": "B-0", "user_id": 3, "side": "ct", "is_bot": false},
		"attacker": map[string]any{"steamid": "100", "name": "A-0", "user_id": 2, "side": "t", "is_bot": false},
		"weapon":   map[string]any{"name": "ak47", "id": 7}, "headshot": true})
	ts.event(t, token, map[string]any{"event": "game_paused", "matchid": id, "map_number": 0, "team": "team2", "pause_type": "technical"})
	ts.event(t, token, map[string]any{"event": "some_future_event", "matchid": id})

	// The bracket shows the match live, paused, on Mirage 6:3; the match page has both tables and the kill.
	b, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	live := b.LiveMatches()
	if len(live) != 1 || live[0].Live.MapName() != "Mirage" || live[0].Live.Score1 != 6 || live[0].Live.Score2 != 3 || !live[0].Live.Paused || len(live[0].Live.Veto) != 7 {
		t.Fatalf("live %+v", live)
	}
	if res := ts.get(t, "/bracket"); !strings.Contains(body(t, res), `class="live-card"`) {
		t.Fatal("bracket has no live card")
	}
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", id)))
	for _, want := range []string{"A-0", "B-4", "AK-47", "Mirage", "Пауз", `class="veto-list"`, "Mirage үлдсэн"} {
		if !strings.Contains(page, want) {
			t.Fatalf("match page lacks %q", want)
		}
	}
	// The board answers 204 while nothing changed.
	v := regexpVersion(t, page)
	if res := ts.get(t, fmt.Sprintf("/matches/%d/board?v=%s", id, v)); res.StatusCode != http.StatusNoContent {
		t.Fatalf("unchanged board: %d", res.StatusCode)
	}

	// The map ends 13:7: the match is decided for team 1, with the map and every player's line kept.
	result := map[string]any{"event": "map_result", "matchid": id, "map_number": 0, "winner": map[string]any{"side": "ct", "team": "team1"},
		"team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)}
	ts.event(t, token, result)
	ts.event(t, token, result) // MatchZy may send it twice
	ts.event(t, token, map[string]any{"event": "series_end", "matchid": id, "winner": map[string]any{"side": "ct", "team": "team1"}, "team1_series_score": 1, "team2_series_score": 0, "time_until_restore": 10})

	b = ts.bracketState(t)
	done := b.Playoff[0].Matches[0]
	if done.Status != models.MatchDone || done.WinnerTeamID == nil || *done.WinnerTeamID != done.Team1.ID || done.ReportedBy != "MatchZy" {
		t.Fatalf("result %+v", done.Match)
	}
	if len(done.Games) != 1 || done.Games[0].Map != "Mirage" || done.Games[0].Score1 != 13 || done.Games[0].Score2 != 7 {
		t.Fatalf("games %+v", done.Games)
	}
	var stats int64
	ts.DB.Model(&models.MapStat{}).Where("match_id = ?", id).Count(&stats)
	if stats != 10 {
		t.Fatalf("stat rows %d", stats)
	}
	if b, _ := ts.liveBracket(); len(b.LiveMatches()) != 0 {
		t.Fatal("a decided match is still live")
	}
	page = body(t, ts.get(t, fmt.Sprintf("/matches/%d", id)))
	if strings.Count(page, `<ol class="veto-list">`) != 1 || !strings.Contains(page, "Mirage үлдсэн") {
		t.Fatal("finished map is missing its server veto history")
	}
	if !strings.Contains(page, "Map 1 · Mirage <em>13:7</em>") || !strings.Contains(page, "A-0") {
		t.Fatalf("finished map lines missing")
	}
	// Later events for the finished match change nothing.
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 1})
}

func TestMatchzyBestOfThree(t *testing.T) {
	ts := newTestServer(t)
	m, token, _ := ts.matchzyCup(t, "3")
	id := m.ID
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": fmt.Sprint(id), "num_maps": 3})
	for n, mp := range []string{"de_mirage", "de_nuke", "de_ancient"} {
		ts.event(t, token, map[string]any{"event": "map_picked", "matchid": id, "team": "team1", "map_name": mp, "map_number": n})
	}
	scores := [][2]int{{13, 10}, {8, 13}, {16, 14}}
	for n, s := range scores {
		ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": n})
		ts.event(t, token, map[string]any{"event": "map_result", "matchid": id, "map_number": n,
			"team1": statsTeam("A", s[0], s[0]+s[1], 100), "team2": statsTeam("B", s[1], s[0]+s[1], 200)})
		b := ts.bracketState(t)
		got := b.Playoff[0].Matches[0]
		if n < 2 && got.Status != models.MatchReady {
			t.Fatalf("decided after map %d", n+1)
		}
		if len(got.Games) != n+1 {
			t.Fatalf("after map %d: games %+v", n+1, got.Games)
		}
	}
	got := ts.bracketState(t).Playoff[0].Matches[0]
	if got.Status != models.MatchDone || *got.WinnerTeamID != got.Team1.ID || got.Games[2].Map != "Ancient" || got.Games[1].Map != "Nuke" {
		t.Fatalf("bo3 result %+v %+v", got.Match, got.Games)
	}
}

func TestMatchzyGoesQuiet(t *testing.T) {
	ts := newTestServer(t)
	m, token, _ := ts.matchzyCup(t, "1")
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	if b, _ := ts.liveBracket(); len(b.LiveMatches()) != 1 {
		t.Fatal("not live")
	}
	later := time.Now().Add(liveFresh + time.Minute)
	ts.Now = func() time.Time { return later }
	if b, _ := ts.liveBracket(); len(b.LiveMatches()) != 0 {
		t.Fatal("still live after MatchZy went quiet")
	}
}

func TestRating(t *testing.T) {
	// An average line: 0.679 kills, 0.317 survival and 1.277 multi-kill points a round rates 1.00.
	l := liveLine{Rounds: 1000, Kills: 679, Deaths: 683, Multi: [5]int{1277}}
	if r := l.rating(); math.Abs(r-1) > 0.001 {
		t.Fatalf("rating %.3f", r)
	}
	l = liveLine{Rounds: 20, Kills: 15, Deaths: 10, Damage: 1800, Headshots: 6, KAST: 15}
	if l.ADR() != "90" || l.HS() != "40%" || l.KASTPct() != "75%" || l.Diff() != "+5" {
		t.Fatalf("line %s %s %s %s", l.ADR(), l.HS(), l.KASTPct(), l.Diff())
	}
	if mapLabel("de_dust2") != "Dust2" || mapLabel("") != "" {
		t.Fatal("map label")
	}
}

// regexpVersion reads the board's version from the page's poll address.
func regexpVersion(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, "/board?v=")
	if i < 0 {
		t.Fatal("no poll on the match page")
	}
	rest := page[i+len("/board?v="):]
	return rest[:strings.IndexAny(rest, `"&`)]
}
