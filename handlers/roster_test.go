package handlers

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

// After the draft an organizer takes a smurf off their team and puts a reserve in the free place; the draft
// stays done, the removed player is neither on a team nor a reserve, and undo is closed.
func TestRosterRemoveAndAdd(t *testing.T) {
	ts := newTestServer(t)
	org, csrf := ts.organizer(t)
	id := func(n uint) string { return strconv.Itoa(int(n)) }
	remove := func(team, player uint, note string) *http.Response {
		return ts.post(t, "/admin/teams/"+id(team)+"/remove", url.Values{"csrf": {csrf}, "player_id": {id(player)}, "note": {note}}, org)
	}
	add := func(team, player uint) *http.Response {
		return ts.post(t, "/admin/teams/"+id(team)+"/add", url.Values{"csrf": {csrf}, "player_id": {id(player)}}, org)
	}

	ts.draftTeams(t, org, csrf, 2)
	reserve := ts.addPlayer(t, models.Player{DiscordID: "9001", DiscordUsername: "reserve1", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(1)})
	state := ts.draftState(t)
	team := state.Teams[0]
	smurf := team.Members[2]

	if res := remove(team.ID, team.CaptainPlayerID, "smurf"); res.StatusCode != http.StatusConflict {
		t.Fatalf("removing the captain: %d", res.StatusCode)
	}
	if res := remove(team.ID, smurf.PlayerID, "  "); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("removing without a reason: %d", res.StatusCode)
	}
	if res := remove(state.Teams[1].ID, smurf.PlayerID, "smurf"); res.StatusCode != http.StatusConflict {
		t.Fatalf("removing from a team the player is not on: %d", res.StatusCode)
	}
	if res := remove(team.ID, smurf.PlayerID, "smurf: main account 20k"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", res.StatusCode)
	}

	state = ts.draftState(t)
	if !state.Done() || len(state.Teams[0].Members) != 4 {
		t.Fatalf("after the removal the draft must stay done with 4 members, got done=%v members=%d", state.Done(), len(state.Teams[0].Members))
	}
	if slices.ContainsFunc(state.Pool, func(m draftMember) bool { return m.PlayerID == smurf.PlayerID }) {
		t.Fatal("a removed player must not go back to the reserve")
	}
	var removed models.Player
	ts.DB.First(&removed, smurf.PlayerID)
	if removed.RemovedAt == nil || removed.RemovedNote != "smurf: main account 20k" || removed.RemovedBy == "" {
		t.Fatalf("removal not recorded: %+v", removed)
	}
	page := body(t, ts.get(t, "/admin/draft", org))
	if !strings.Contains(page, "smurf: main account 20k") || !strings.Contains(page, `action="/admin/teams/`+id(team.ID)+`/add"`) {
		t.Error("the organizer's page must list the removal and offer the free place")
	}
	if strings.Contains(body(t, ts.get(t, "/players")), ">"+removed.DiscordUsername+"<") {
		t.Error("the public player list must leave a removed player out")
	}
	cookie, _ := ts.login(t, &removed)
	if page := body(t, ts.get(t, "/register", cookie)); !strings.Contains(page, "Тэмцээнээс <em>хасагдсан</em>") || strings.Contains(page, "Нөөц <em>тоглогч</em>") {
		t.Error("the removed player's page must say they are out, not a reserve")
	}

	last := state.Picks
	if res := ts.post(t, "/admin/draft/undo", url.Values{"csrf": {csrf}, "pick": {strconv.Itoa(last)}}, org); res.StatusCode != http.StatusConflict {
		t.Fatalf("undo after a roster change: %d", res.StatusCode)
	}

	if res := add(team.ID, smurf.PlayerID); res.StatusCode != http.StatusConflict {
		t.Fatalf("adding a removed player: %d", res.StatusCode)
	}
	if res := add(state.Teams[1].ID, reserve.ID); res.StatusCode != http.StatusConflict {
		t.Fatalf("adding to a full team: %d", res.StatusCode)
	}
	if res := add(team.ID, reserve.ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("add: %d", res.StatusCode)
	}
	state = ts.draftState(t)
	members := state.Teams[0].Members
	i := slices.IndexFunc(members, func(m draftMember) bool { return m.PlayerID == reserve.ID })
	if len(members) != 5 || i < 0 || members[i].Round != smurf.Round || !state.Done() {
		t.Fatalf("the reserve must take the removed player's round %d: %+v", smurf.Round, members)
	}
	rc, _ := ts.login(t, reserve)
	if page := body(t, ts.get(t, "/register", rc)); !strings.Contains(page, state.Teams[0].Label()) || strings.Contains(page, "Нөөц <em>тоглогч</em>") {
		t.Error("the added reserve's page must show their team")
	}

	// Restoring a removal sends the player back to the reserve.
	if res := ts.post(t, "/admin/players/"+id(smurf.PlayerID)+"/restore", url.Values{"csrf": {csrf}}, org); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("restore: %d", res.StatusCode)
	}
	if !slices.ContainsFunc(ts.draftState(t).Pool, func(m draftMember) bool { return m.PlayerID == smurf.PlayerID }) {
		t.Fatal("a restored player is back in the reserve")
	}
	if res := ts.post(t, "/admin/players/"+id(smurf.PlayerID)+"/restore", url.Values{"csrf": {csrf}}, org); res.StatusCode != http.StatusConflict {
		t.Fatalf("restoring twice: %d", res.StatusCode)
	}
}

// Before the draft is over the roster tools are closed (undo is the tool then), and only organizers may use them.
func TestRosterNeedsFinishedDraftAndOrganizer(t *testing.T) {
	ts := newTestServer(t)
	org, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, org, csrf, p[0].ID, p[1].ID)
	state := ts.draftState(t)
	if res := ts.post(t, "/admin/teams/"+strconv.Itoa(int(state.Teams[0].ID))+"/add", url.Values{"csrf": {csrf}, "player_id": {strconv.Itoa(int(p[5].ID))}}, org); res.StatusCode != http.StatusConflict {
		t.Fatalf("add before the draft is done: %d", res.StatusCode)
	}

	cookie, pcsrf := ts.login(t, p[3])
	if res := ts.post(t, "/admin/teams/"+strconv.Itoa(int(state.Teams[0].ID))+"/remove", url.Values{"csrf": {pcsrf}, "player_id": {strconv.Itoa(int(p[0].ID))}, "note": {"x"}}, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("a player must not reach the roster tools: %d", res.StatusCode)
	}
}
