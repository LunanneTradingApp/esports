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

	if res := name(cookie, csrf, "  Steppe  Wolves "); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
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

	// The bracket's pairings are out, but no match has started: the captain still renames.
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"single"}, "bo": {"1"}, "final_bo": {"1"}}, org)
	if res := name(cookie, csrf, "Bracket Name"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
		t.Fatalf("rename after the bracket: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if page := body(t, ts.get(t, "/register", cookie)); !strings.Contains(page, `action="/team/name"`) || !strings.Contains(page, "Тэмцээний эхний тоглолт эхэлмэгц") {
		t.Fatal("captain's page after the bracket")
	}
	// A match whose start time has come locks names, so does a result; then only organizers rename.
	match := ts.bracketState(t).Playoff[0].Matches[0]
	ts.DB.Model(&models.Match{}).Where("id = ?", match.ID).Update("scheduled_at", ts.Now().Add(-time.Minute))
	if res := name(cookie, csrf, "Late Name"); !strings.Contains(res.Header.Get("Location"), "team=locked") {
		t.Fatalf("locked by the start time: %s", res.Header.Get("Location"))
	}
	ts.DB.Model(&models.Match{}).Where("id = ?", match.ID).Update("scheduled_at", ts.Now().Add(time.Hour))
	if res := name(cookie, csrf, "Later Name"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
		t.Fatalf("rename before a later start: %s", res.Header.Get("Location"))
	}
	ts.result(t, org, orgCSRF, match.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if res := name(cookie, csrf, "Late Name"); !strings.Contains(res.Header.Get("Location"), "team=locked") {
		t.Fatalf("locked by a result: %s", res.Header.Get("Location"))
	}
	if page := body(t, ts.get(t, "/register?team=locked", cookie)); !strings.Contains(page, teamNameErrors["locked"]) || strings.Contains(page, `action="/team/name"`) {
		t.Fatal("captain's page once play has started")
	}
	res := ts.post(t, fmt.Sprintf("/admin/teams/%d/name", state.Teams[0].ID), url.Values{"csrf": {orgCSRF}, "name": {"Late Name"}, "back": {"bracket"}}, org)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/bracket" || ts.draftState(t).Teams[0].Name != "Late Name" {
		t.Fatalf("admin rename: %d", res.StatusCode)
	}
	if res := ts.post(t, fmt.Sprintf("/admin/teams/%d/name", state.Teams[1].ID), url.Values{"csrf": {orgCSRF}, "name": {"LATE NAME"}}, org); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("admin duplicate: %d", res.StatusCode)
	}
}
