package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// In the second-chance format an organizer plans the start of matches not made yet: the bracket shows the
// time on the empty card, the match takes it when made, and an empty field clears the plan.
func TestPlannedSlotTimes(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)

	admin := body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(admin, `action="/admin/bracket/slots"`) || !strings.Contains(admin, `name="at0"`) || !strings.Contains(admin, `name="at9"`) {
		t.Fatal("the organizer's page must offer the planned times of the matches not made yet")
	}

	// 2·1 at 15:30, quarter-final A at 17:30; a bad time is refused.
	if res := ts.post(t, "/admin/bracket/slots", url.Values{"csrf": {csrf}, "at0": {"tomorrow"}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("a bad time: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/bracket/slots", url.Values{"csrf": {csrf}, "at0": {"2026-11-21T15:30"}, "at1": {""}, "at2": {"2026-11-21T17:30"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d", res.StatusCode)
	}
	page := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(page, `<span class="mcode">#6</span><span class="m-when" title="11.21 15:30">Бямба 15:30</span>`) || !strings.Contains(page, `<span class="mcode">A</span><span class="m-when" title="11.21 17:30">Бямба 17:30</span>`) {
		t.Fatal("the empty cards must show their planned times")
	}
	if !strings.Contains(page, "Дараагийн <em>тоглолтууд</em>") {
		t.Fatal("the narrow pages must list the planned matches")
	}
	if strings.Contains(body(t, ts.get(t, "/bracket?obs=1")), "Дараагийн <em>тоглолтууд</em>") {
		t.Error("the overlay leaves the planned list out")
	}

	// Round 1 played, the second chance made: 2·1 takes 15:30, 2·2 has no time.
	for i, m := range ts.bracketState(t).Opening {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {fmt.Sprint(i + 1)}})
	}
	ts.post(t, "/admin/bracket/chance", url.Values{"csrf": {csrf}}, cookie)
	b := ts.bracketState(t)
	want := time.Date(2026, 11, 21, 15, 30, 0, 0, ulaanbaatar)
	if at := b.Chance[0].ScheduledAt; at == nil || !at.Equal(want) {
		t.Fatalf("2·1 must take its planned time: %v", at)
	}
	if b.Chance[1].ScheduledAt != nil {
		t.Fatalf("2·2 had no plan: %v", b.Chance[1].ScheduledAt)
	}
	if strings.Contains(body(t, ts.get(t, "/admin/bracket", cookie)), `name="at0"`) {
		t.Error("a place with a match is planned on the match itself")
	}

	// A cleared plan leaves quarter-final A without a time when the playoff is made.
	ts.post(t, "/admin/bracket/slots", url.Values{"csrf": {csrf}, "at2": {""}, "at3": {"2026-11-21T18:30"}}, cookie)
	for _, m := range b.Chance {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"4"}})
	}
	ts.post(t, "/admin/bracket/playoff", url.Values{"csrf": {csrf}, "bo": {"1"}, "semi_bo": {"3"}, "final_bo": {"3"}, "third_bo": {"3"}}, cookie)
	q := ts.bracketState(t).Playoff[0].Matches
	if q[0].ScheduledAt != nil {
		t.Fatalf("A's plan was cleared: %v", q[0].ScheduledAt)
	}
	if at := q[1].ScheduledAt; at == nil || !at.Equal(time.Date(2026, 11, 21, 18, 30, 0, 0, ulaanbaatar)) {
		t.Fatalf("B must take its planned time: %v", at)
	}
}
