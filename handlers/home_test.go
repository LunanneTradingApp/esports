package handlers

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
)

// Before the bracket has matches, the landing page has no match list and no markers left behind.
func TestHomeWithoutMatches(t *testing.T) {
	ts := newTestServer(t)
	page := body(t, ts.get(t, "/"))
	for _, unwanted := range []string{`id="matches"`, `href="#matches"`, "<!--MATCHES"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("landing page has %q without matches", unwanted)
		}
	}
}

// A match to come is listed under its day with its start time, the row a link to its page; the list comes
// before the hero, so it is the first thing on the page, and the nav links to it.
func TestHomeListsUpcomingByDay(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	at := time.Date(2026, 11, 21, 10, 0, 0, 0, ulaanbaatar)
	if err := ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", at).Error; err != nil {
		t.Fatal(err)
	}
	page := body(t, ts.get(t, "/"))
	for _, want := range []string{
		`id="matches"`,
		fmt.Sprintf(`class="hm-row" href="/matches/%d"`, m.ID),
		"Бямба · 11.21",
		"<b>10:00</b>",
		`<li><a href="#matches">Тоглолтууд</a></li>`,
		`href="/matches">Бүх тоглолт`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("landing page lacks %q", want)
		}
	}
	if strings.Index(page, `id="matches"`) > strings.Index(page, `id="hero"`) {
		t.Error("match list comes after the hero")
	}
}

// A match being played heads the list with its map score, and once it ends it moves to the results.
func TestHomeListsLiveThenResult(t *testing.T) {
	ts, m, token := scoreCup(t)
	page := body(t, ts.get(t, "/"))
	if !strings.Contains(page, fmt.Sprintf(`class="hm-row is-live" href="/matches/%d"`, m.ID)) || !strings.Contains(page, `class="hm-sc up">1`) {
		t.Fatal("live match missing from the landing page")
	}
	ts.event(t, token, map[string]any{"event": "map_result", "matchid": m.ID, "map_number": 0, "team1": statsTeam("A", 13, 20, 100), "team2": statsTeam("B", 7, 20, 200)})
	frag := body(t, ts.get(t, "/home/matches"))
	if !strings.HasPrefix(frag, `<section id="matches"`) || !strings.Contains(frag, "Үр дүн") || !strings.Contains(frag, fmt.Sprintf(`class="hm-row is-done" href="/matches/%d"`, m.ID)) {
		t.Fatalf("result missing from /home/matches:\n%s", frag)
	}
	if strings.Contains(frag, "Явагдаж буй") {
		t.Error("finished match still listed as live")
	}
}
