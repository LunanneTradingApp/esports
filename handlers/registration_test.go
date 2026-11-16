package handlers

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestAdminMovesRegistrationClose(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close.Add(time.Hour) }
	cookie, csrf := ts.organizer(t)
	player, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()}))

	if page := body(t, ts.get(t, "/register", player)); !strings.Contains(page, "Бүртгэл 11.15, 23:59-д хаагдсан.") {
		t.Fatal("closed at the seeded time")
	}
	if page := body(t, ts.get(t, "/admin", cookie)); !strings.Contains(page, `value="2026-11-16T00:00"`) || !strings.Contains(page, "<b>Хаагдсан</b>") {
		t.Fatal("admin shows the close time")
	}

	if res := ts.post(t, "/admin/registration", url.Values{"csrf": {csrf}, "close_at": {"bad"}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad time: status %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/registration", url.Values{"csrf": {csrf}, "close_at": {"2026-11-16T19:00"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("reopen: status %d", res.StatusCode)
	}
	if cup, _ := models.CurrentTournament(ts.DB); !cup.CloseAt.Equal(time.Date(2026, 11, 16, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("close at %v, want 19:00 +08:00", cup.CloseAt)
	}
	if page := body(t, ts.get(t, "/register", player)); strings.Contains(page, "хаагдсан") || !strings.Contains(page, "Бүртгэл 11.16, 19:00 хүртэл") {
		t.Fatal("reopened until 19:00")
	}
	if page := body(t, ts.get(t, "/")); !strings.Contains(page, "<span>11.16, 19:00 хүртэл</span>") || !strings.Contains(page, `datetime="2026-11-16T19:00+08:00"`) {
		t.Fatal("landing page follows the close time")
	}

	if res := ts.post(t, "/admin/registration", url.Values{"csrf": {csrf}, "now": {"1"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close now: status %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/register", player)); !strings.Contains(page, "хаагдсан") {
		t.Fatal("closed now")
	}
	if page := body(t, ts.get(t, "/")); !strings.Contains(page, "<b>Бүртгэл хаагдсан</b>") {
		t.Fatal("landing page closed")
	}
}

func TestRegistrationCloseNeedsOrganizer(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible}))
	if res := ts.post(t, "/admin/registration", url.Values{"csrf": {csrf}, "now": {"1"}}, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player: status %d", res.StatusCode)
	}
	if cup, _ := models.CurrentTournament(ts.DB); !cup.CloseAt.Equal(rules.Close) {
		t.Fatal("a player moved the close time")
	}
}

// A player who did not pay before the close still gets the way to the cup's public pages.
func TestClosedRegistrationLinksToCup(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close.Add(time.Hour) }
	player, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()}))

	page := body(t, ts.get(t, "/register", player))
	if !strings.Contains(page, "хаагдсан") {
		t.Fatal("registration closed")
	}
	for _, link := range []string{`<a href="/players">`, `<a href="/draft">`, `<a href="/bracket">`} {
		if strings.Count(page, link) < 2 {
			t.Errorf("%s: want it in the header and on the closed message", link)
		}
	}
	// The cup's information stays: the rules, the prizes and the draft's Discord event; the payment does not.
	for _, want := range []string{"<h2>Дүрэм</h2>", "Хураамж ба шагнал", rules.DraftEventURL, "Discord Event харах"} {
		if !strings.Contains(page, want) {
			t.Errorf("closed page lacks %q", want)
		}
	}
	if strings.Contains(page, `id="pay"`) || strings.Contains(page, "Хураамж төлөх") {
		t.Error("closed page still offers the payment")
	}
}

// A player who finished registering keeps the rules and prizes on their page, after the close too.
func TestCompletedRegistrationShowsRules(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close.Add(time.Hour) }
	player, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted, PayCode: code()}))

	page := body(t, ts.get(t, "/register", player))
	for _, want := range []string{"Бүртгэл <em>амжилттай</em>", "<h2>Дүрэм</h2>", "Хураамж ба шагнал", rules.DraftEventURL} {
		if !strings.Contains(page, want) {
			t.Errorf("completed page lacks %q", want)
		}
	}
	if strings.Contains(page, `id="pay"`) || strings.Contains(page, "Хураамж төлөх") {
		t.Error("completed page offers the payment")
	}
}
