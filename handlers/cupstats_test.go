package handlers

import (
	"fmt"
	"strings"
	"testing"
)

// The cup's player stats sum every map MatchZy reported: one line a player, best rating first.
func TestCupStats(t *testing.T) {
	ts, m, token := scoreCup(t)
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	rows, err := ts.cupStats()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 10 {
		t.Fatalf("%d rows", len(rows))
	}
	// The players with kills (A-0 and B-0, 15 each) lead; each line carries its team and maps played.
	top := rows[0]
	if top.Line.Kills != 15 || top.Maps != 1 || top.Team == nil || top.Line.Rounds != 20 {
		t.Fatalf("top %+v", top)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Line.rating() > rows[i-1].Line.rating() {
			t.Fatalf("not sorted at %d", i)
		}
	}
	page := body(t, ts.get(t, "/stats"))
	for _, want := range []string{"A-0", "B-0", top.Line.Rating(), top.Team.Label, `class="tabs"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("stats page has no %q", want)
		}
	}
}

// Before any map is played the page says so.
func TestCupStatsEmpty(t *testing.T) {
	ts := newTestServer(t)
	if page := body(t, ts.get(t, "/stats")); !strings.Contains(page, "map тоглогдсоны дараа") {
		t.Fatal("empty stats page without its note")
	}
}

// The matches page lists live, upcoming and finished matches, each opening its match page.
func TestCupMatchesPage(t *testing.T) {
	ts, m, token := scoreCup(t)
	page := body(t, ts.get(t, "/matches"))
	if !strings.Contains(page, fmt.Sprintf(`href="/matches/%d"`, m.ID)) || !strings.Contains(page, "Явагдаж <em>буй</em>") {
		t.Fatal("live match missing from the matches page")
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	if page := body(t, ts.get(t, "/matches")); !strings.Contains(page, "Үр <em>дүн</em>") || !strings.Contains(page, "13") {
		t.Fatal("finished match missing from the results")
	}
}

// A live card shows the map's score, the leader in green and the other in red, as HLTV's bracket does.
func TestLiveCardScore(t *testing.T) {
	ts, m, _ := scoreCup(t) // team 1 leads 1:0 on the map
	b, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	mv := b.findMatch(m.ID)
	s1, s2 := side(*mv, 1), side(*mv, 2)
	if s1.LiveScore != "1" || s1.Trend != "up" || s2.LiveScore != "0" || s2.Trend != "down" {
		t.Fatalf("live sides %+v / %+v", s1, s2)
	}
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, `class="sc live up">1`) {
		t.Fatal("bracket card without the live score")
	}
}

// A match being played is not «next»: the banner leaves it to the live strip.
func TestNextPlateSkipsLive(t *testing.T) {
	ts, _, _ := scoreCup(t)
	if page := body(t, ts.get(t, "/bracket")); strings.Contains(page, "Дараагийн тоглолт") {
		t.Fatal("the live match is shown as next")
	}
}
