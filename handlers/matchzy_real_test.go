package handlers

import (
	"fmt"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// Events as MatchZy 0.9.3 sends them, taken from the DatHost server on 2026-11-18 (Steam IDs and names
// replaced): rounds counted from 0, the winner's side as the game's team number ("2" T, "3" CT), the bullet's
// penetration as a count, the bomb site in lower case, and a map_result without players.

func realDeath(id uint, round, penetrated int, killer, ks, victim, vs, weapon string) map[string]any {
	return map[string]any{"event": "player_death", "matchid": id, "map_number": 0, "round_number": round, "round_time": 38609,
		"weapon": map[string]any{"name": weapon, "id": 2}, "bomb": false, "headshot": true, "thru_smoke": false, "penetrated": penetrated,
		"attacker_blind": false, "no_scope": false, "suicide": false, "friendly_fire": false, "assist": nil,
		"attacker": map[string]any{"steamid": killer, "name": "K-" + killer, "user_id": 0, "side": ks, "is_bot": false},
		"player":   map[string]any{"steamid": victim, "name": "V-" + victim, "user_id": 1, "side": vs, "is_bot": false}}
}

func realRoundEnd(id uint, round, reason int, side, team string, s1, s2 int) map[string]any {
	return map[string]any{"event": "round_end", "matchid": id, "map_number": 0, "round_number": round, "round_time": 38611, "reason": reason,
		"winner": map[string]any{"side": side, "team": team}, "team1": statsTeam("A", s1, round+1, 100), "team2": statsTeam("B", s2, round+1, 200)}
}

// The real events are all taken (none is refused as a bad event), and read as the site counts: round 1 is the
// first round, sides are ct/t, a bullet through a wall is a wallbang, the site is A.
func TestMatchzyRealEvents(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	id := m.ID
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": id, "num_maps": 1, "team1": map[string]any{"id": "1", "name": "A"}, "team2": map[string]any{"id": "2", "name": "B"}})
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 0})
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": id, "map_number": 0, "round_number": 0})
	ts.event(t, token, realDeath(id, 0, 0, "100", "t", "200", "ct", "glock"))
	ts.event(t, token, realDeath(id, 0, 1, "101", "t", "201", "ct", "ak47"))
	ts.event(t, token, realRoundEnd(id, 0, 9, "2", "team1", 1, 0))

	v := ts.liveOf(t, id)
	if len(v.Kills) != 2 {
		t.Fatalf("kills %+v", v.Kills)
	}
	if k := v.Kills[0]; !k.Wall || k.Round != 1 || k.KillerSide != "t" {
		t.Fatalf("wallbang kill %+v", k)
	}
	if v.Kills[1].Wall || v.Kills[1].Round != 1 {
		t.Fatalf("plain kill %+v", v.Kills[1])
	}
	if len(v.Rounds) != 1 || v.Rounds[0].N != 1 || v.Rounds[0].Side != "t" || v.Rounds[0].Team != 1 {
		t.Fatalf("round history %+v", v.Rounds)
	}
	if v.Round != 1 {
		t.Fatalf("rounds played %d, want 1", v.Round)
	}

	// Round 2: the bomb goes down on A and is defused; CT (team 2) wins.
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": id, "map_number": 0, "round_number": 1})
	ts.event(t, token, map[string]any{"event": "bomb_planted", "matchid": id, "map_number": 0, "round_number": 1, "round_time": 18096, "site": "a",
		"player": map[string]any{"steamid": "100", "name": "A-0", "user_id": 0, "side": "t", "is_bot": false}})
	ts.event(t, token, map[string]any{"event": "bomb_defused", "matchid": id, "map_number": 0, "round_number": 1, "round_time": 45002, "site": "a",
		"bomb_time_remaining": 13092, "player": map[string]any{"steamid": "200", "name": "B-0", "user_id": 1, "side": "ct", "is_bot": false}})
	ts.event(t, token, realRoundEnd(id, 1, 7, "3", "team2", 1, 1))
	v = ts.liveOf(t, id)
	if len(v.Rounds) != 2 || v.Rounds[1].N != 2 || v.Rounds[1].Side != "ct" || v.Rounds[1].Team != 2 || v.Rounds[1].Kind != "defuse" {
		t.Fatalf("round history %+v", v.Rounds)
	}
	for _, n := range v.Notes {
		if (n.Kind == "plant" || n.Kind == "defuse") && (n.Site != "A" || n.Round != 2) {
			t.Fatalf("bomb note %+v", n)
		}
	}
}

// A round restore: MatchZy respawns everyone as suicides by the world and ends the round with no winner. Neither
// is a kill or a round; the restored round is played again.
func TestMatchzyRealRestore(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	id := m.ID
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 0})
	ts.event(t, token, realDeath(id, 0, 0, "100", "t", "200", "ct", "glock"))
	ts.event(t, token, realRoundEnd(id, 0, 9, "2", "team1", 1, 0))
	ts.event(t, token, realRoundEnd(id, 1, 9, "2", "team1", 2, 0))
	ts.event(t, token, realRoundEnd(id, 2, 8, "3", "team2", 2, 1))

	// css_restore 2: back to the start of the third round, 2:0.
	ts.event(t, token, map[string]any{"event": "game_paused", "matchid": id, "map_number": 0, "team": "none", "pause_type": "backup"})
	ts.event(t, token, map[string]any{"event": "backup_loaded", "matchid": id, "map_number": 0, "round_number": 2, "filename": "matchzy_1_0_round02.json"})
	suicide := realDeath(id, 2, 0, "100", "t", "100", "t", "world")
	suicide["suicide"], suicide["friendly_fire"] = true, true
	ts.event(t, token, suicide)
	ts.event(t, token, realRoundEnd(id, 2, 10, "1", "none", 2, 0))
	ts.event(t, token, map[string]any{"event": "game_unpaused", "matchid": id, "map_number": 0, "team": "none", "pause_type": "backup"})

	v := ts.liveOf(t, id)
	if len(v.Kills) != 1 || v.Kills[0].Weapon == "World" {
		t.Fatalf("kills after the restore %+v", v.Kills)
	}
	if len(v.Rounds) != 2 || v.Rounds[1].N != 2 || v.Score1 != 2 || v.Score2 != 0 || v.Round != 2 {
		t.Fatalf("after the restore: rounds %+v, score %d:%d, played %d", v.Rounds, v.Score1, v.Score2, v.Round)
	}
}

// MatchZy sends map_result with no players: the map's lines are the last round_end's, kept for the match page.
func TestMatchzyRealMapResult(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	id := m.ID
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 0})
	ts.event(t, token, realRoundEnd(id, 19, 9, "2", "team1", 13, 7))
	empty := func(score int) map[string]any {
		return map[string]any{"id": "", "name": "X", "series_score": 1, "score": score, "score_ct": 0, "score_t": 0, "players": []any{}}
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": id, "map_number": 0, "winner": map[string]any{"side": "2", "team": "team1"},
		"team1": empty(13), "team2": empty(7)})
	ts.event(t, token, map[string]any{"event": "series_end", "matchid": id, "winner": map[string]any{"side": "2", "team": "team1"},
		"team1_series_score": 1, "team2_series_score": 0, "time_until_restore": 10})

	var match models.Match
	ts.DB.First(&match, id)
	if match.Status != models.MatchDone {
		t.Fatalf("match %s", match.Status)
	}
	var stats int64
	ts.DB.Model(&models.MapStat{}).Where("match_id = ?", id).Count(&stats)
	if stats != 10 {
		t.Fatalf("%d players' lines kept, want 10", stats)
	}
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", id))); strings.Contains(page, "stats серверээс ирээгүй") || !strings.Contains(page, "A-0") {
		t.Fatal("the match page has no lines for the map")
	}
}

// css_endmatch ends the map with no winner (0:0, team "none"): nothing is recorded and MatchZy is not refused.
func TestMatchzyRealEndMatchNoWinner(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	id := m.ID
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": id, "map_number": 0})
	none := map[string]any{"side": "0", "team": "none"}
	empty := map[string]any{"id": "", "name": "X", "series_score": 0, "score": 0, "score_ct": 0, "score_t": 0, "players": []any{}}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": id, "map_number": 0, "winner": none, "team1": empty, "team2": empty})
	ts.event(t, token, map[string]any{"event": "series_end", "matchid": id, "winner": none, "team1_series_score": 0, "team2_series_score": 0, "time_until_restore": 10})
	var match models.Match
	ts.DB.First(&match, id)
	if match.Status != models.MatchReady {
		t.Fatalf("a match ended with no winner is %s", match.Status)
	}
}

// MatchZy 0.9.3 always sends kast 0, so a KAST column would read 0% for everyone: the match page and the cup's
// stats leave it out.
func TestMatchzyRealNoKAST(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	ts.event(t, token, realRoundEnd(m.ID, 19, 9, "2", "team1", 13, 7))
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "winner": map[string]any{"side": "2", "team": "team1"},
		"team1": map[string]any{"score": 13, "players": []any{}}, "team2": map[string]any{"score": 7, "players": []any{}}})
	for _, path := range []string{fmt.Sprintf("/matches/%d", m.ID), "/stats"} {
		page := body(t, ts.get(t, path))
		if !strings.Contains(page, "A-0") {
			t.Fatalf("%s shows no player lines", path)
		}
		if strings.Contains(page, ">KAST<") {
			t.Fatalf("%s has a KAST column", path)
		}
	}
}

// MatchZy starts round 1 twice when the map goes live: the game log says it once.
func TestMatchzyRealRoundStartOnce(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": m.ID, "map_number": 0, "round_number": 0})
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": m.ID, "map_number": 0, "round_number": 0})
	starts := 0
	for _, n := range ts.liveOf(t, m.ID).Notes {
		if n.Kind == "start" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("%d «round started» lines for round 1", starts)
	}
	// The next round still gets its own.
	ts.event(t, token, realRoundEnd(m.ID, 0, 9, "2", "team1", 1, 0))
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": m.ID, "map_number": 0, "round_number": 1})
	starts = 0
	for _, n := range ts.liveOf(t, m.ID).Notes {
		if n.Kind == "start" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("%d «round started» lines after round 2 began", starts)
	}
}
