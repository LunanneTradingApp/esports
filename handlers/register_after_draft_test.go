package handlers

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

// Once the draft is over a player's page is about their team and its matches, not about joining the draft;
// a paid player the draft left without a team is told they are a reserve and when the fee comes back.
func TestRegisterAfterDraft(t *testing.T) {
	ts := newTestServer(t)
	org, orgCSRF := ts.organizer(t)
	reserve := ts.addPlayer(t, models.Player{DiscordID: "9999", DiscordUsername: "reserve", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(1)})
	reserveCookie, _ := ts.login(t, reserve)
	if page := body(t, ts.get(t, "/register", reserveCookie)); !strings.Contains(page, "Draft-д хэрхэн нэгдэх вэ?") || strings.Contains(page, "Нөөц <em>тоглогч</em>") {
		t.Fatal("before the draft the page must tell how to join it")
	}

	ts.draftTeams(t, org, orgCSRF, 2)
	state := ts.draftState(t)
	var captain models.Player
	ts.DB.First(&captain, state.Teams[0].CaptainPlayerID)
	cookie, _ := ts.login(t, &captain)

	page := body(t, ts.get(t, "/register", cookie))
	for _, want := range []string{">Тэмцээн</li>", "Тоглолтын хуваарь гармагц энд харагдана", `action="/team/name"`, state.Teams[0].Label()} {
		if !strings.Contains(page, want) {
			t.Errorf("captain's page after the draft lacks %q", want)
		}
	}
	if strings.Contains(page, "Draft-д хэрхэн нэгдэх вэ?") || strings.Contains(page, "Бүртгэл <em>амжилттай</em>") {
		t.Error("the page after the draft still tells how to join the draft")
	}

	page = body(t, ts.get(t, "/register", reserveCookie))
	if !strings.Contains(page, "Нөөц <em>тоглогч</em>") || !strings.Contains(page, "төлбөр төлсөн данс руу") || strings.Contains(page, "Draft-д хэрхэн нэгдэх вэ?") {
		t.Error("the reserve's page after the draft")
	}

	// With the bracket made the team's matches show, the next one first to play.
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"single"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, org)
	page = body(t, ts.get(t, "/register", cookie))
	if !strings.Contains(page, "Танай <em>тоглолтууд</em>") || !strings.Contains(page, state.Teams[1].Label()) || strings.Contains(page, "Тоглолтын хуваарь гармагц") {
		t.Fatal("the team's matches are missing once the bracket exists")
	}
	final := ts.bracketState(t).Playoff[0].Matches[0]
	ts.result(t, org, orgCSRF, final.ID, url.Values{"a1": {"13"}, "b1": {"5"}, "a2": {"13"}, "b2": {"7"}})
	page = body(t, ts.get(t, "/register", cookie))
	won := final.Team1.ID == state.Teams[0].ID
	if want := map[bool]string{true: "1-р байр", false: "2-р байр"}[won]; !strings.Contains(page, "Танай баг "+want+" эзэллээ") {
		t.Errorf("the page must say the team's place: %q", want)
	}
}

// A team that is out of the cup is told so on its players' pages, with the place it shares when that is
// known; losing round 1 of the second-chance format is not out. A member who is not the captain sees the
// team and its matches without the captain's forms.
func TestRegisterShowsEliminated(t *testing.T) {
	ts := newTestServer(t)
	org, orgCSRF := ts.organizer(t)
	ts.draftTeams(t, org, orgCSRF, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, org)
	// A page of a team's member who is not its captain.
	page := func(team uint) string {
		t.Helper()
		for _, dt := range ts.draftState(t).Teams {
			if dt.ID == team {
				var p models.Player
				ts.DB.First(&p, dt.Members[1].PlayerID)
				cookie, _ := ts.login(t, &p)
				return body(t, ts.get(t, "/register", cookie))
			}
		}
		t.Fatalf("no team %d", team)
		return ""
	}
	play := func(ms []matchView) {
		t.Helper()
		for i, m := range ms {
			ts.result(t, org, orgCSRF, m.ID, url.Values{"a1": {"13"}, "b1": {strconv.Itoa(i + 1)}})
		}
	}

	b := ts.bracketState(t)
	play(b.Opening)
	member := page(b.Opening[0].Team2.ID)
	if strings.Contains(member, "хасагдлаа") || !strings.Contains(member, "Хожигдогчдын эрэмбэ гарахыг хүлээнэ үү") {
		t.Error("a round-1 loser of the second-chance format is not out, and waits for the losers' ranking")
	}
	if p := page(b.Opening[0].Team1.ID); strings.Contains(p, "хүлээнэ үү") {
		t.Error("a round-1 winner gets the losers' note")
	}
	if !strings.Contains(member, "Танай <em>тоглолтууд</em>") || !strings.Contains(member, b.Opening[0].Team1.Label) || strings.Contains(member, `action="/team/name"`) || strings.Contains(member, `action="/team/logo"`) {
		t.Error("a member's page must show the team's matches without the captain's forms")
	}

	ts.post(t, "/admin/bracket/chance", url.Values{"csrf": {orgCSRF}}, org)
	b = ts.bracketState(t)
	if p := page(b.Losers[0].Team.ID); !strings.Contains(p, "шөвгийн 8-д шууд гарлаа") {
		t.Error("the best loser is told it goes straight to the quarter-finals")
	}
	if p := page(b.Chance[0].Team1.ID); !strings.Contains(p, "хожигдогчдын эрэмбэд 2-р байр авч 2-р боломжид тоглоно") {
		t.Error("a second-chance team is told its rank and that it plays the second chance")
	}
	play(b.Chance)
	for _, m := range b.Chance {
		if p := page(m.Team2.ID); !strings.Contains(p, "Танай баг хасагдлаа (9–10-р байр)") {
			t.Errorf("a second-chance loser must read as out in 9th–10th")
		}
		if p := page(m.Team1.ID); strings.Contains(p, "хасагдлаа") {
			t.Errorf("a second-chance winner is not out")
		}
	}

	ts.post(t, "/admin/bracket/playoff", url.Values{"csrf": {orgCSRF}, "bo": {"1"}, "semi_bo": {"1"}, "final_bo": {"1"}, "third_bo": {"1"}}, org)
	quarters := ts.bracketState(t).Playoff[0].Matches
	play(quarters)
	if p := page(quarters[0].Team2.ID); !strings.Contains(p, "Танай баг хасагдлаа (5–8-р байр)") {
		t.Error("a quarter-final loser must read as out in 5th–8th")
	}
	semis := ts.bracketState(t).Playoff[1].Matches
	play(semis)
	if p := page(semis[0].Team2.ID); strings.Contains(p, "хасагдлаа") || !strings.Contains(p, "3-р байрын төлөө тоглоно") {
		t.Error("a semi-final loser still plays for third place")
	}
}
