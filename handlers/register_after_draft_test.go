package handlers

import (
	"net/url"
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
	if page := body(t, ts.get(t, "/register", reserveCookie)); !strings.Contains(page, "Draft-д хэрхэн нэгдэх вэ?") || strings.Contains(page, "нөөц тоглогч") {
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
	if !strings.Contains(page, "нөөц тоглогч") || !strings.Contains(page, "төлбөр төлсөн данс руу") || strings.Contains(page, "Draft-д хэрхэн нэгдэх вэ?") {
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
	if want := map[bool]string{true: "1-р байр", false: "2-р байр"}[won]; !strings.Contains(page, "Танай баг "+want) {
		t.Errorf("the page must say the team's place: %q", want)
	}
}
