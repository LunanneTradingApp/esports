package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// scoreCup is a BO1 whose web veto left Nuke, loaded on the server and live, with one kill in round 1 and
// round 1 won by team 1 on CT by eliminating everyone.
func scoreCup(t *testing.T) (*testServer, matchView, string) {
	t.Helper()
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": m.ID, "num_maps": 1, "team1": map[string]any{"name": "a"}, "team2": map[string]any{"name": "b"}})
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	ts.event(t, token, kill(m.ID, 1, "100", "A-0", "ct", "200", "B-0", "t"))
	ts.event(t, token, map[string]any{"event": "round_end", "matchid": m.ID, "map_number": 0, "round_number": 0, "reason": 8,
		"winner": map[string]any{"side": "ct", "team": "team1"}, "team1": statsTeam("A", 1, 1, 100), "team2": statsTeam("B", 0, 1, 200)})
	return ts, m, token
}

func kill(id uint, round int, ks, kn, kside, vs, vn, vside string) map[string]any {
	return map[string]any{"event": "player_death", "matchid": id, "map_number": 0, "round_number": round - 1, // MatchZy counts rounds from 0
		"attacker": map[string]any{"steamid": ks, "name": kn, "side": kside}, "player": map[string]any{"steamid": vs, "name": vn, "side": vside},
		"weapon": map[string]any{"name": "ak47"}, "headshot": true}
}

func (ts *testServer) liveOf(t *testing.T, id uint) *liveView {
	t.Helper()
	b, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	m := b.findMatch(id)
	if m == nil || m.Live == nil {
		t.Fatalf("no live state for %d", id)
	}
	return m.Live
}

// With the veto made on the site, MatchZy names no map: the site takes it from its veto.
func TestScorebotMapFromWebVeto(t *testing.T) {
	ts, m, token := scoreCup(t)
	if v := ts.liveOf(t, m.ID); v.MapName() != "Nuke" {
		t.Fatalf("map %q", v.MapName())
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	var g models.MatchGame
	ts.DB.Where("match_id = ?", m.ID).First(&g)
	if g.Map != "Nuke" || g.Score1 != 13 {
		t.Fatalf("game %+v", g)
	}
}

func TestScorebotRoundsSidesDead(t *testing.T) {
	ts, m, token := scoreCup(t)
	v := ts.liveOf(t, m.ID)
	if len(v.Rounds) != 1 || v.Rounds[0] != (roundMark{N: 1, Team: 1, Side: "ct", Kind: "kill", Score1: 1, Score2: 0}) {
		t.Fatalf("rounds %+v", v.Rounds)
	}
	if v.SideOf(1) != "ct" || v.SideOf(2) != "t" || v.Now() != 2 {
		t.Fatalf("sides %q %q, round %d", v.SideOf(1), v.SideOf(2), v.Now())
	}
	if len(v.Dead) != 0 {
		t.Fatalf("dead after the round %v", v.Dead)
	}
	// Round 2: a team 2 player dies; after the half, team 1 plays T.
	ts.event(t, token, kill(m.ID, 2, "201", "B-1", "t", "101", "A-1", "ct"))
	if v := ts.liveOf(t, m.ID); !v.Dead["101"] || len(v.Dead) != 1 {
		t.Fatalf("dead %v", v.Dead)
	}
	ts.event(t, token, map[string]any{"event": "round_end", "matchid": m.ID, "map_number": 0, "round_number": 1, "reason": 1,
		"winner": map[string]any{"side": "t", "team": "team2"}, "team1": statsTeam("A", 1, 2, 100), "team2": statsTeam("B", 1, 2, 200)})
	ts.event(t, token, kill(m.ID, 3, "100", "A-0", "t", "200", "B-0", "ct"))
	v = ts.liveOf(t, m.ID)
	if v.Rounds[1].Kind != "bomb" || v.Rounds[1].Team != 2 || v.SideOf(1) != "t" {
		t.Fatalf("round 2 %+v, team 1 side %q", v.Rounds[1], v.SideOf(1))
	}
	// The game log: newest round first, its kills newest first, each finished round closed by its result.
	log := v.Log()
	if len(log) != 3 || log[0].N != 3 || log[0].Over != nil || len(log[0].Items) != 1 || log[0].Items[0].Kill == nil || log[1].Over == nil || log[1].Over.Kind != "bomb" {
		t.Fatalf("log %+v", log)
	}
}

func TestScorebotFreezeTimeSides(t *testing.T) {
	for _, tc := range []struct {
		round int
		swap  bool
	}{{12, false}, {13, true}, {24, false}, {25, false}, {28, true}, {31, false}, {34, true}, {40, true}} {
		t.Run(fmt.Sprint(tc.round), func(t *testing.T) {
			for _, old := range []string{"t", "ct"} {
				other := map[string]string{"ct": "t", "t": "ct"}[old]
				v := liveView{Round: tc.round - 1, Rounds: []roundMark{{N: tc.round - 1, Team: 2, Side: old}}}
				if got := v.SideOf(2); got != old {
					t.Fatalf("round end: got %s, want %s", got, old)
				}
				for _, kind := range []string{"start", "restore"} {
					v.Notes = []liveNote{{Kind: kind, Round: tc.round}}
					want1, want2 := other, old
					if tc.swap {
						want1, want2 = old, other
					}
					if a, b := v.SideOf(1), v.SideOf(2); a != want1 || b != want2 {
						t.Fatalf("%s: sides %s/%s, want %s/%s", kind, a, b, want1, want2)
					}
				}
			}
		})
	}
}

func TestScorebotRoundKinds(t *testing.T) {
	for reason, want := range map[int]string{1: "bomb", 7: "defuse", 8: "kill", 9: "kill", 12: "time", 17: "kill"} {
		if got := roundKind(reason); got != want {
			t.Fatalf("reason %d: %q, want %q", reason, got, want)
		}
	}
}

// The live page: the map strip with the map's picture, the veto as a short list, the round, the round
// history and the game log.
func TestScorebotPage(t *testing.T) {
	ts, m, token := scoreCup(t)
	ts.event(t, token, map[string]any{"event": "map_picked", "matchid": m.ID, "map_name": "de_nuke", "team": "decider", "map_number": 0})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if strings.Count(page, `<ol class="veto-list">`) != 1 || strings.Count(page, "Nuke үлдсэн") != 1 || strings.Contains(page, `<section class="veto">`) {
		t.Fatal("the web and server vetoes should share one history in Maps")
	}
	for _, want := range []string{`class="strip is-live"`, "map-de_nuke.webp", `class="veto-list"`, "R 2", `class="rh-round ct"`, `class="gl-over`, "Бүгдийг алсан", `class="sb-team ct"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("page has no %q", want)
		}
	}
	if strings.Contains(page, `class="wv-grid"`) {
		t.Fatal("the veto board is still shown during the map")
	}
	// Bracket card: the map and score.
	if br := body(t, ts.get(t, "/bracket")); !strings.Contains(br, "Nuke 1:0") {
		t.Fatal("bracket card without the map score")
	}
}

func TestScorebotStrips(t *testing.T) {
	ts, m, _ := scoreCup(t)
	page, err := ts.loadMatchPage(m.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	strips := page.Strips()
	if len(strips) != 1 || strips[0].Map != "de_nuke" || strips[0].State != "live" || strips[0].Score1 != 1 || strips[0].Pick != 0 {
		t.Fatalf("strips %+v", strips)
	}
	if !slices.Equal(page.M.Veto.Plays(), []string{"de_nuke"}) {
		t.Fatal("plays")
	}
}

// A result taken back takes its maps' lines with it: a replay starts with an empty page.
func TestScorebotClearDropsMapLines(t *testing.T) {
	ts, m, token := scoreCup(t)
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	cookie, csrf := ts.organizerSession(t)
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", m.ID), url.Values{"csrf": {csrf}, "note": {"replay"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("clear: %d", res.StatusCode)
	}
	var n int64
	ts.DB.Model(&models.MapStat{}).Where("match_id = ?", m.ID).Count(&n)
	if n != 0 {
		t.Fatalf("%d map lines left", n)
	}
	ts.DB.Model(&models.MapLog{}).Where("match_id = ?", m.ID).Count(&n)
	if n != 0 {
		t.Fatalf("%d map logs left", n)
	}
}

// organizerSession is a fresh session for the test cup's organizer.
func (ts *testServer) organizerSession(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	var p models.Player
	if err := ts.DB.Where("discord_id = ?", "900").First(&p).Error; err != nil {
		t.Fatal(err)
	}
	return ts.login(t, &p)
}

// Kills keep the game's weapon name for its icon; knives of any kind share one, fire takes the molotov's,
// and a weapon without an icon falls back to its name.
func TestScorebotWeaponIcons(t *testing.T) {
	ts, m, _ := scoreCup(t)
	if v := ts.liveOf(t, m.ID); v.Kills[0].WeaponID != "ak47" {
		t.Fatalf("weapon id %q", v.Kills[0].WeaponID)
	}
	for in, want := range map[string]string{"ak47": "/media/wpn-ak47.svg", "weapon_awp": "/media/wpn-awp.svg", "knife_karambit": "/media/wpn-knife.svg",
		"bayonet": "/media/wpn-knife.svg", "inferno": "/media/wpn-molotov.svg", "usp_silencer_off": "/media/wpn-usp_silencer.svg", "mp5sd": "", "": "", "../x": ""} {
		if got := ts.weaponIcon(in); got != want {
			t.Fatalf("%q: %q, want %q", in, got, want)
		}
	}
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); !strings.Contains(page, `src="/media/wpn-ak47.svg"`) {
		t.Fatal("game log without the weapon icon")
	}
}

// A played map's strip shows its score, not «the map to play».
func TestPlayedStripNoPlayLabel(t *testing.T) {
	ts, m, token := scoreCup(t)
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); strings.Contains(page, "Knife round-аар") {
		t.Fatal("the live strip calls the map the one to play")
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "winner": map[string]any{"side": "ct", "team": "team1"},
		"team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	ts.event(t, token, map[string]any{"event": "series_end", "matchid": m.ID, "winner": map[string]any{"side": "ct", "team": "team1"}, "team1_series_score": 1, "team2_series_score": 0, "time_until_restore": 10})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if !strings.Contains(page, `class="strip is-played"`) {
		t.Fatal("no played strip")
	}
	if strings.Contains(page, "Knife round-аар") {
		t.Fatal("the played strip still calls the map the one to play")
	}
}

// A finished map keeps its round history and its whole game log on the match page, every kill of it.
func TestFinishedMapKeepsLog(t *testing.T) {
	ts, m, token := scoreCup(t)
	for i := 0; i < 70; i++ { // more kills than the live feed used to keep
		ts.event(t, token, kill(m.ID, 2, "100", fmt.Sprintf("K-%02d", i), "ct", "200", "B-0", "t"))
	}
	for r := 3; r <= 9; r++ { // more rounds than the live log shows
		ts.event(t, token, kill(m.ID, r, "100", fmt.Sprintf("R-%d", r), "ct", "200", "B-0", "t"))
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "winner": map[string]any{"side": "ct", "team": "team1"},
		"team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	ts.event(t, token, map[string]any{"event": "series_end", "matchid": m.ID, "winner": map[string]any{"side": "ct", "team": "team1"}, "team1_series_score": 1, "team2_series_score": 0, "time_until_restore": 10})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	for _, want := range []string{`class="rh-round ct"`, `class="gl-over`, "K-00", "K-69", "A-0", "R-3", "R-9"} {
		if !strings.Contains(page, want) {
			t.Fatalf("finished map page has no %q", want)
		}
	}
	var n int64
	ts.DB.Model(&models.MapLog{}).Where("match_id = ?", m.ID).Count(&n)
	if n != 1 {
		t.Fatalf("map logs: %d", n)
	}
}

// The round history as HLTV draws it: both teams over 24 places, a break at the half and at each overtime
// half, and each half's score.
func TestRoundHistoryHalves(t *testing.T) {
	v := &liveView{Rounds: []roundMark{
		{N: 1, Team: 1, Side: "ct", Kind: "kill"}, {N: 2, Team: 1, Side: "ct", Kind: "defuse"}, {N: 13, Team: 2, Side: "ct", Kind: "bomb"},
	}}
	h := roundHist(nil, nil, v)
	if len(h.Rows) != 2 || len(h.Rows[0].Cells) != 24 || len(h.Rows[1].Cells) != 24 {
		t.Fatalf("rows %+v", h.Rows)
	}
	if c := h.Rows[0].Cells[0]; !c.Win || c.Side != "ct" || c.Kind != "kill" || c.N != 1 {
		t.Fatalf("round 1 %+v", c)
	}
	if h.Rows[1].Cells[0].Win || !h.Rows[1].Cells[12].Win || !h.Rows[0].Cells[12].Sep || h.Rows[0].Cells[11].Sep {
		t.Fatal("the half")
	}
	if len(h.Halves) != 2 || h.Halves[0] != [2]int{2, 0} || h.Halves[1] != [2]int{0, 1} {
		t.Fatalf("halves %v", h.Halves)
	}
	// Overtime: places to the end of its half of three, a break before each.
	v.Rounds = append(v.Rounds, roundMark{N: 26, Team: 2, Side: "t", Kind: "time"})
	h = roundHist(nil, nil, v)
	if n := len(h.Rows[0].Cells); n != 27 || !h.Rows[0].Cells[24].Sep || len(h.Halves) != 3 || h.Halves[2] != [2]int{0, 1} {
		t.Fatalf("overtime: %d places, halves %v", n, h.Halves)
	}
}

// Under the history, overtime is named by overtime, not by its halves of three: a 19:16 map that went to a
// second overtime reads «OT1 2:1 · 1:2», «OT2 2:1 · 2:0», so nobody counts four overtimes.
func TestRoundHistoryOvertimeGroups(t *testing.T) {
	h := histView{Halves: [][2]int{{8, 4}, {4, 8}, {2, 1}, {1, 2}, {2, 1}, {2, 0}}}
	g := h.Groups()
	want := []halfGroup{
		{Name: "1-р хагас", Scores: [][2]int{{8, 4}}},
		{Name: "2-р хагас", Scores: [][2]int{{4, 8}}},
		{Name: "OT1", Scores: [][2]int{{2, 1}, {1, 2}}},
		{Name: "OT2", Scores: [][2]int{{2, 1}, {2, 0}}},
	}
	if fmt.Sprint(g) != fmt.Sprint(want) {
		t.Fatalf("groups %v, want %v", g, want)
	}
	// An overtime still in its first half shows that half alone.
	if g := (histView{Halves: [][2]int{{6, 6}, {6, 6}, {1, 0}}}).Groups(); len(g) != 3 || g[2].Name != "OT1" || len(g[2].Scores) != 1 {
		t.Fatalf("first overtime half: %v", g)
	}
}

// The scoreboard's colours, as HLTV's: +/− and rating above or below par.
func TestScoreTones(t *testing.T) {
	if (liveLine{Kills: 20, Deaths: 10}).DiffTone() != "pos" || (liveLine{Kills: 5, Deaths: 10}).DiffTone() != "neg" || (liveLine{Kills: 5, Deaths: 5}).DiffTone() != "" {
		t.Fatal("diff tone")
	}
	if toneOf(1.25) != "hi" || toneOf(0.75) != "lo" || toneOf(1.0) != "" {
		t.Fatal("rating tone")
	}
}

// The live page as HLTV's scorebot: one panel over the map's picture with the round, the score in side
// colours and both teams' K A D ADR; the game log under a head with the teams, their scores and the round;
// and a roster of faces with each player's K / A / D, by the site's picture for the Steam ID.
func TestScorebotHLTVLayout(t *testing.T) {
	ts, m, token := scoreCup(t)
	var p models.Player
	ts.DB.First(&p, m.Team1.Members[0].PlayerID)
	ts.DB.Model(&p).Updates(map[string]any{"steam_id": "100", "discord_avatar": "https://cdn.discordapp.com/avatars/1/face.png"})
	ts.event(t, token, kill(m.ID, 2, "100", "A-0", "ct", "200", "B-0", "t"))
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	for _, want := range []string{`class="sb sbot"`, `--map: url(/media/map-de_nuke.webp)`, `<th title="Kills">K</th><th title="Assists">A</th><th title="Deaths">D</th><th title="Нэг round-д учруулсан дундаж damage">ADR</th>`,
		`class="gl-hud"`, `class="ro-team ct"`, `src="https://cdn.discordapp.com/avatars/1/face.png"`, `class="ro-slot dead"`} {
		if !strings.Contains(page, want) {
			t.Errorf("live page lacks %q", want)
		}
	}
}

func TestMissingRoundAndDepartedPlayer(t *testing.T) {
	ts, m, token := scoreCup(t)
	send := func(n int, name string, partial bool) {
		t.Helper()
		team := statsTeam("A", n, n, 100)
		if partial {
			team["players"] = team["players"].([]map[string]any)[1:]
		}
		ts.event(t, token, map[string]any{"event": "round_end", "matchid": m.ID, "map_number": 0, "map_name": name, "round_number": n - 1, "reason": 8, "winner": map[string]any{"team": "team1", "side": "ct"}, "team1": team, "team2": statsTeam("B", 0, n, 200)})
	}
	send(3, "de_dust2", true)
	v := ts.liveOf(t, m.ID)
	if len(v.Lines) != 10 || len(v.Rounds) != 3 || v.Rounds[1].Kind != "score" || v.Rounds[1].Score1 != 2 || v.Rounds[1].Team != 1 || v.Rounds[1].Side != "" {
		t.Fatalf("gap %+v", v.Rounds)
	}
	send(2, "de_dust2", false)
	v = ts.liveOf(t, m.ID)
	if v.Round != 3 || v.Score1 != 3 || len(v.Rounds) != 3 || v.Rounds[1].Kind != "kill" {
		t.Fatalf("late event %+v", v.Rounds)
	}
	ts.event(t, token, map[string]any{"event": "backup_loaded", "matchid": m.ID, "map_number": 0, "round_number": 1})
	v = ts.liveOf(t, m.ID)
	if v.Round != 1 || len(v.Lines) != 10 || v.Lines[0].Rounds != 1 {
		t.Fatalf("restore %+v", v.Lines)
	}
	send(2, "de_dust2", true)
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": map[string]any{"score": 2}, "team2": map[string]any{"score": 0}})
	var stat models.MapStat
	if err := ts.DB.Where("match_id=? AND steam=?", m.ID, "100").First(&stat).Error; err != nil || stat.Name != "A-0" || stat.Kills != 15 || stat.Rounds != 1 || stat.Map != "de_dust2" {
		t.Fatalf("archived player %+v, %v", stat, err)
	}
}
