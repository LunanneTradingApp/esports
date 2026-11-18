package handlers

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Round 2 on the scoreCup map: it starts, a kill with every extra the game marks, the bomb goes down on B and is
// defused, and a player drops.
func round2(t *testing.T, ts *testServer, id uint, token string) {
	t.Helper()
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": id, "map_number": 0, "round_number": 2})
	k := kill(id, 2, "201", "B-1", "t", "101", "A-1", "ct")
	k["no_scope"], k["thru_smoke"], k["attacker_blind"], k["penetrated"] = true, true, true, true
	k["assist"] = map[string]any{"player": map[string]any{"steamid": "202", "name": "B-2", "side": "t"}, "flash_assist": true, "friendly_fire": false}
	ts.event(t, token, k)
	ts.event(t, token, map[string]any{"event": "bomb_planted", "matchid": id, "map_number": 0, "round_number": 2, "round_time": 50000,
		"player": map[string]any{"steamid": "203", "name": "B-3", "side": "t"}, "site": "B"})
}

func TestScorebotRoundStartAndBomb(t *testing.T) {
	ts, m, token := scoreCup(t)
	planted := ts.Now()
	round2(t, ts, m.ID, token)
	v := ts.liveOf(t, m.ID)
	if v.Bomb == nil || v.Bomb.Site != "B" || !v.Bomb.Ends.Equal(planted.Add(40*time.Second)) {
		t.Fatalf("bomb %+v", v.Bomb)
	}
	log := v.Log()
	if log[0].N != 2 || len(log[0].Items) != 2 || log[0].Items[0].Note == nil || log[0].Items[0].Note.Kind != "plant" || log[0].Items[1].Kill == nil {
		t.Fatalf("round 2 log %+v", log[0])
	}
	k := log[0].Items[1].Kill
	if !k.NoScope || !k.Smoke || !k.Blind || !k.Wall || k.Assister != "B-2" || !k.Flash || k.AssistSide != "t" {
		t.Fatalf("kill extras %+v", k)
	}
	ts.event(t, token, map[string]any{"event": "bomb_defused", "matchid": m.ID, "map_number": 0, "round_number": 2, "round_time": 80000,
		"player": map[string]any{"steamid": "100", "name": "A-0", "side": "ct"}, "site": "B", "bomb_time_remaining": 3200})
	v = ts.liveOf(t, m.ID)
	if n := v.Log()[0].Items[0].Note; v.Bomb != nil || n == nil || n.Kind != "defuse" || n.Name != "A-0" || n.Left != 3 {
		t.Fatalf("defuse: bomb %+v note %+v", v.Bomb, n)
	}
}

// A round started with no kill yet still opens its round in the game log.
func TestScorebotRoundStartAlone(t *testing.T) {
	ts, m, token := scoreCup(t)
	ts.event(t, token, map[string]any{"event": "round_start", "matchid": m.ID, "map_number": 0, "round_number": 2})
	if log := ts.liveOf(t, m.ID).Log(); log[0].N != 2 || len(log[0].Items) != 0 || log[0].Over != nil {
		t.Fatalf("log %+v", log[0])
	}
}

func TestScorebotDisconnectAndRestore(t *testing.T) {
	ts, m, token := scoreCup(t)
	round2(t, ts, m.ID, token)
	ts.event(t, token, map[string]any{"event": "player_disconnect", "matchid": m.ID, "player": map[string]any{"steamid": "104", "name": "A-4", "side": "ct"}})
	if n := ts.liveOf(t, m.ID).Log()[0].Items[0].Note; n == nil || n.Kind != "disconnect" || n.Name != "A-4" {
		t.Fatalf("disconnect %+v", n)
	}
	// .restore 1: round 1 is played again; its result and everything after it go.
	ts.event(t, token, map[string]any{"event": "backup_loaded", "matchid": m.ID, "map_number": 0, "round_number": 1, "filename": "matchzy_1_0_round01.txt"})
	v := ts.liveOf(t, m.ID)
	if len(v.Rounds) != 0 || v.Round != 0 || v.Bomb != nil {
		t.Fatalf("after restore: rounds %+v round %d bomb %+v", v.Rounds, v.Round, v.Bomb)
	}
	log := v.Log()
	if len(log) != 1 || log[0].N != 1 || len(log[0].Items) != 1 || log[0].Items[0].Note == nil || log[0].Items[0].Note.Kind != "restore" {
		t.Fatalf("log after restore %+v", log)
	}
}

func TestScorebotLivePage(t *testing.T) {
	ts, m, token := scoreCup(t)
	round2(t, ts, m.ID, token)
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	for _, want := range []string{`class="gl-plant`, "B-3", `data-bomb="`, `class="ki ki-noscope"`, `class="ki ki-smoke"`, `class="ki ki-blind"`, `class="ki ki-wall"`, `class="ki ki-flash"`, "B-2"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page has no %q", want)
		}
	}
}

func pause(id uint, on bool, team, kind string) map[string]any {
	ev := map[string]any{"event": "game_unpaused", "matchid": id, "map_number": 0, "team": team, "pause_type": kind}
	if on {
		ev["event"] = "game_paused"
	}
	return ev
}

// The rules give each team 10 minutes of technical pauses a map: the site counts them, a running one too;
// tactical timeouts do not count.
func TestScorebotTechPauseTime(t *testing.T) {
	ts, m, token := scoreCup(t)
	start := ts.Now()
	at := func(d time.Duration) { ts.Now = func() time.Time { return start.Add(d) } }
	ts.event(t, token, pause(m.ID, true, "team2", "technical"))
	at(3 * time.Minute)
	v := ts.liveOf(t, m.ID)
	if !v.Paused || v.PauseTeam != 2 || v.PauseType != "technical" || v.TechUsed(2) != 180 || v.TechLeft(2) != 420 || v.TechUsed(1) != 0 {
		t.Fatalf("running pause: %+v used %d", v, v.TechUsed(2))
	}
	ts.event(t, token, pause(m.ID, false, "team2", "technical"))
	ts.event(t, token, pause(m.ID, true, "team1", "tactical"))
	at(4 * time.Minute)
	ts.event(t, token, pause(m.ID, false, "team1", "tactical"))
	ts.event(t, token, pause(m.ID, true, "team2", "technical"))
	at(12 * time.Minute)
	v = ts.liveOf(t, m.ID)
	if v.TechUsed(2) != 180+480 || v.TechLeft(2) != 0 || !v.TechOver(2) || v.TechUsed(1) != 0 {
		t.Fatalf("over budget: used %d left %d", v.TechUsed(2), v.TechLeft(2))
	}
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if !strings.Contains(page, `class="sb-pause`) || !strings.Contains(page, "10:00") {
		t.Fatal("page without the pause clock")
	}
	// A new map starts with a full allowance.
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	if v := ts.liveOf(t, m.ID); v.TechUsed(2) != 0 || v.Paused {
		t.Fatalf("new map: used %d paused %v", v.TechUsed(2), v.Paused)
	}
}
