package handlers

import (
	"strings"
	"testing"
	"time"
)

// linkOf is the organizer's view of whether the match's server is reporting.
func (ts *testServer) linkOf(t *testing.T, id uint) liveLink {
	t.Helper()
	b, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	loads, err := ts.liveLoads(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range loads {
		if l.M.ID == id {
			return l.Link
		}
	}
	t.Fatalf("no live load for %d", id)
	return liveLink{}
}

func TestLiveLinkStates(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	start := ts.Now()
	at := func(d time.Duration) { ts.Now = func() time.Time { return start.Add(d) } }
	if l := ts.linkOf(t, m.ID); l.State != "" {
		t.Fatalf("not loaded: %+v", l)
	}
	// Loaded on the server: a moment to report, then a warning.
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	at(30 * time.Second)
	if l := ts.linkOf(t, m.ID); l.State != "loading" {
		t.Fatalf("just loaded: %+v", l)
	}
	at(90 * time.Second)
	if l := ts.linkOf(t, m.ID); l.State != "waiting" {
		t.Fatalf("no report: %+v", l)
	}
	// Reporting: the server's last word, the round and the score.
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": m.ID, "num_maps": 1, "team1": map[string]any{"name": "a"}, "team2": map[string]any{"name": "b"}})
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	ts.event(t, token, map[string]any{"event": "round_end", "matchid": m.ID, "map_number": 0, "round_number": 3, "reason": 8,
		"winner": map[string]any{"side": "ct", "team": "team1"}, "team1": statsTeam("A", 2, 3, 100), "team2": statsTeam("B", 1, 3, 200)})
	at(95 * time.Second)
	l := ts.linkOf(t, m.ID)
	if l.State != "live" || l.Phase != "live" || l.Round != 4 || l.Score1 != 2 || l.Score2 != 1 || !l.At.Equal(start.Add(90*time.Second)) {
		t.Fatalf("reporting: %+v", l)
	}
	// Quiet for a while: the organizer should look at the server.
	at(5 * time.Minute)
	if l := ts.linkOf(t, m.ID); l.State != "quiet" {
		t.Fatalf("quiet: %+v", l)
	}
}

func TestLiveLinkOnAdminPage(t *testing.T) {
	ts, m, token, cookie, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(2 * time.Minute) }
	page := body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(page, `data-livelink="`) || !strings.Contains(page, "мэдээлэл ирээгүй") {
		t.Fatal("admin page without the waiting warning")
	}
}
