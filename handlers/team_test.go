package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

func TestCleanTeamName(t *testing.T) {
	for raw, want := range map[string]string{
		"  Steppe   Wolves ":    "Steppe Wolves",
		"Чоно":                  "Чоно",
		"A":                     "",
		strings.Repeat("я", 25): "",
		"bad\x00name":           "",
	} {
		got, err := cleanTeamName(raw)
		if (want == "") != (err != nil) || got != want {
			t.Errorf("%q: got %q err %v", raw, got, err)
		}
	}
}

func TestCaptainNamesTeam(t *testing.T) {
	ts := newTestServer(t)
	org, orgCSRF := ts.organizer(t)
	ts.draftTeams(t, org, orgCSRF, 2)
	state := ts.draftState(t)

	var captain, member, other models.Player
	ts.DB.First(&captain, state.Teams[0].CaptainPlayerID)
	ts.DB.First(&member, state.Teams[0].Members[1].PlayerID)
	ts.DB.First(&other, state.Teams[1].CaptainPlayerID)
	cookie, csrf := ts.login(t, &captain)

	name := func(c *http.Cookie, token, value string) *http.Response {
		return ts.post(t, "/team/name", url.Values{"csrf": {token}, "name": {value}}, c)
	}

	if res := name(cookie, csrf, "  Steppe  Wolves "); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register#team" {
		t.Fatalf("name: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if got := ts.draftState(t).Teams[0].Name; got != "Steppe Wolves" {
		t.Fatalf("saved %q", got)
	}
	page := body(t, ts.get(t, "/register", cookie))
	if !strings.Contains(page, "Таны <em>баг</em>") || !strings.Contains(page, `action="/team/name"`) || !strings.Contains(page, member.DiscordUsername) {
		t.Fatal("captain's page lacks the team")
	}

	if res := name(cookie, csrf, "x"); !strings.Contains(res.Header.Get("Location"), "team=length") {
		t.Fatalf("short name: %s", res.Header.Get("Location"))
	}
	otherCookie, otherCSRF := ts.login(t, &other)
	if res := name(otherCookie, otherCSRF, "steppe wolves"); !strings.Contains(res.Header.Get("Location"), "team=taken") {
		t.Fatalf("taken name: %s", res.Header.Get("Location"))
	}
	if page := body(t, ts.get(t, "/register?team=taken", otherCookie)); !strings.Contains(page, teamNameErrors["taken"]) {
		t.Fatal("error not shown")
	}

	memberCookie, memberCSRF := ts.login(t, &member)
	if res := name(memberCookie, memberCSRF, "Mine"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("member renamed: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/register", memberCookie)); !strings.Contains(page, "Steppe Wolves") || strings.Contains(page, `action="/team/name"`) {
		t.Fatal("member's page")
	}
	if res := name(cookie, "wrong", "Other"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("bad csrf: %d", res.StatusCode)
	}

	// Once the bracket exists only organizers rename.
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"single"}, "bo": {"1"}, "final_bo": {"1"}}, org)
	if res := name(cookie, csrf, "Late Name"); !strings.Contains(res.Header.Get("Location"), "team=locked") {
		t.Fatalf("locked: %s", res.Header.Get("Location"))
	}
	res := ts.post(t, fmt.Sprintf("/admin/teams/%d/name", state.Teams[0].ID), url.Values{"csrf": {orgCSRF}, "name": {"Late Name"}, "back": {"bracket"}}, org)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/bracket" || ts.draftState(t).Teams[0].Name != "Late Name" {
		t.Fatalf("admin rename: %d", res.StatusCode)
	}
	if res := ts.post(t, fmt.Sprintf("/admin/teams/%d/name", state.Teams[1].ID), url.Values{"csrf": {orgCSRF}, "name": {"LATE NAME"}}, org); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("admin duplicate: %d", res.StatusCode)
	}
}
