package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
)

// matchDayCup is the second-chance bracket with round 1 on 11.21 at 10:00–14:00 and the second chance's first
// match planned at 15:00, as the cup's day is set.
func matchDayCup(t *testing.T) (*testServer, bracketState, *http.Cookie, string) {
	t.Helper()
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	b := ts.bracketState(t)
	for i, m := range b.Opening {
		ts.post(t, fmt.Sprintf("/admin/matches/%d/schedule", m.ID), url.Values{"csrf": {csrf}, "at": {fmt.Sprintf("2026-11-21T%02d:00", 10+i)}}, cookie)
	}
	ts.post(t, "/admin/bracket/slots", url.Values{"csrf": {csrf}, "at0": {"2026-11-21T15:00"}}, cookie)
	return ts, ts.bracketState(t), cookie, csrf
}

func ubTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02T15:04", s, ulaanbaatar)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// An overtime runs long: the organizer moves every match not played yet from a time on by some minutes, the
// planned times of matches not made yet too; finished matches and earlier ones keep their time.
func TestShiftLaterMatches(t *testing.T) {
	ts, b, cookie, csrf := matchDayCup(t)
	done := b.Opening[2] // 12:00, played early
	ts.result(t, cookie, csrf, done.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	// A time stored in another zone (UTC) is the same moment: it moves too.
	ts.DB.Model(&models.Match{}).Where("id = ?", b.Opening[4].ID).Update("scheduled_at", ubTime(t, "2026-11-21T14:00").UTC())
	res := ts.post(t, "/admin/bracket/shift", url.Values{"csrf": {csrf}, "minutes": {"20"}, "from": {"2026-11-21T11:00"}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("shift: %d %s", res.StatusCode, body(t, res))
	}
	want := map[uint]string{b.Opening[0].ID: "2026-11-21T10:00", b.Opening[1].ID: "2026-11-21T11:20", done.ID: "2026-11-21T12:00",
		b.Opening[3].ID: "2026-11-21T13:20", b.Opening[4].ID: "2026-11-21T14:20"}
	for id, at := range want {
		var m models.Match
		ts.DB.First(&m, id)
		if m.ScheduledAt == nil || !m.ScheduledAt.Equal(ubTime(t, at)) {
			t.Errorf("match %d at %v, want %s", id, m.ScheduledAt, at)
		}
	}
	var slot models.SlotTime
	ts.DB.Where("stage = ? AND round = 1 AND position = 1", models.StageChance).First(&slot)
	if !slot.At.Equal(ubTime(t, "2026-11-21T15:20")) {
		t.Errorf("planned second chance at %v, want 15:20", slot.At)
	}
	// Nonsense is refused and changes nothing.
	for _, bad := range []url.Values{{"minutes": {"0"}, "from": {"2026-11-21T11:00"}}, {"minutes": {"x"}, "from": {"2026-11-21T11:00"}}, {"minutes": {"20"}, "from": {"soon"}}, {"minutes": {"999"}, "from": {"2026-11-21T11:00"}}} {
		bad.Set("csrf", csrf)
		if res := ts.post(t, "/admin/bracket/shift", bad, cookie); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("shift %v: %d", bad, res.StatusCode)
		}
	}
	var m models.Match
	ts.DB.First(&m, b.Opening[1].ID)
	if !m.ScheduledAt.Equal(ubTime(t, "2026-11-21T11:20")) {
		t.Errorf("a refused shift moved a match to %v", m.ScheduledAt)
	}
	// Only organizers.
	if res := ts.post(t, "/admin/bracket/shift", url.Values{"minutes": {"20"}, "from": {"2026-11-21T11:00"}}, nil); res.StatusCode == http.StatusSeeOther {
		t.Fatal("a guest shifted the schedule")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `action="/admin/bracket/shift"`) {
		t.Fatal("no shift form on the admin bracket")
	}
}

// Past its start time a match not under way shows the rules' 15-minute wait counting down, on its page and to
// organizers on the admin bracket; then that the wait is over. Before the start, or once the map is live, it
// shows nothing.
func TestLateTimer(t *testing.T) {
	ts, b, cookie, _ := matchDayCup(t)
	m := b.Opening[0]
	start := ubTime(t, "2026-11-21T10:00")
	until := fmt.Sprintf(`data-late-until="%d"`, start.Add(15*time.Minute).UnixMilli())
	path := fmt.Sprintf("/matches/%d", m.ID)

	ts.Now = func() time.Time { return start.Add(-time.Minute) }
	if page := body(t, ts.get(t, path)); strings.Contains(page, `data-late-until="`) {
		t.Fatal("a late timer before the start")
	}
	ts.Now = func() time.Time { return start.Add(3 * time.Minute) }
	page := body(t, ts.get(t, path))
	if !strings.Contains(page, until) || !strings.Contains(page, "Хүлээх хугацаа") || !strings.Contains(page, "12:00") {
		t.Fatalf("no late timer 3 minutes after the start")
	}
	if admin := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(admin, until) {
		t.Fatal("no late timer on the admin bracket")
	}
	ts.Now = func() time.Time { return start.Add(16 * time.Minute) }
	if page := body(t, ts.get(t, path)); !strings.Contains(page, "15 минут өнгөрсөн") {
		t.Fatal("the wait being over is not said")
	}
	// The map going live ends it.
	ts.DB.Create(&models.LiveMatch{MatchID: m.ID, Phase: "live", Map: "de_nuke", UpdatedAt: start.Add(16 * time.Minute)})
	if page := body(t, ts.get(t, path)); strings.Contains(page, `data-late-until="`) {
		t.Fatal("a late timer while the map is live")
	}
}

// One organizer casts from GOTV and runs the server from the DatHost console: the admin page lists the MatchZy
// commands a match may need, each ready to copy, with the console's css_ names.
func TestConsoleCheatSheet(t *testing.T) {
	ts, _, cookie, csrf := matchDayCup(t)
	ts.post(t, "/admin/live/token", url.Values{"csrf": {csrf}}, cookie)
	page := body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(page, `id="console-cheats"`) {
		t.Fatal("no console cheat sheet on the admin bracket")
	}
	for _, cmd := range []string{"css_start", "css_fp", "css_fup", "css_restore ", "css_asay ", "css_endmatch", "tv_status",
		"status", "mp_backup_restore_list_files", "kickid ", "css_roundknife", "css_restart", "get5_endmatch ",
		"matchzy_addplayer ", "matchzy_removeplayer "} {
		if !strings.Contains(page, fmt.Sprintf(`data-command="%s"`, cmd)) {
			t.Errorf("cheat sheet lacks %q", cmd)
		}
	}
	// After a series MatchZy can refuse the next match's start as «already started»: the sheet says how to get out.
	if !strings.Contains(page, "already started") || !strings.Contains(page, "css_endmatch") {
		t.Error("the sheet does not say what to do when the start is refused as already started")
	}
	// Restarting wipes the score: it is marked as dangerous.
	if !strings.Contains(page, `class="cheat danger"`) {
		t.Error("css_restart is not marked dangerous")
	}
}
