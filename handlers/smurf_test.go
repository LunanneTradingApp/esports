package handlers

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// The public player list shows a red SMURF tag on players organizers marked, also once they are removed from
// the cup; removing a player with «Smurf» ticked marks them, and organizers can set or clear the tag by hand.
func TestSmurfTag(t *testing.T) {
	ts := newTestServer(t)
	org, csrf := ts.organizer(t)
	id := func(n uint) string { return strconv.Itoa(int(n)) }
	tag := `<span class="tag smurf"`
	row := func(page, name string) string {
		i := strings.Index(page, ">"+name+"<")
		if i < 0 {
			return ""
		}
		end := strings.Index(page[i:], "</tr>")
		return page[i : i+end]
	}

	ts.draftTeams(t, org, csrf, 2)
	state := ts.draftState(t)
	team := state.Teams[0]
	smurf, other := team.Members[2], team.Members[3]

	if page := body(t, ts.get(t, "/players")); strings.Contains(page, tag) {
		t.Fatal("nobody is tagged yet")
	}

	// Removing with «Smurf» ticked tags the player, and the list keeps them, tagged.
	res := ts.post(t, "/admin/teams/"+id(team.ID)+"/remove", url.Values{"csrf": {csrf}, "player_id": {id(smurf.PlayerID)}, "note": {"main 20k"}, "smurf": {"1"}}, org)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", res.StatusCode)
	}
	var p models.Player
	ts.DB.First(&p, smurf.PlayerID)
	if !p.Smurf || p.RemovedAt == nil {
		t.Fatalf("removal with «Smurf» must tag and remove: %+v", p)
	}
	page := body(t, ts.get(t, "/players"))
	if r := row(page, p.DiscordUsername); !strings.Contains(r, tag) {
		t.Fatalf("a removed smurf stays on the list with the tag: %q", r)
	}
	if !strings.Contains(body(t, ts.get(t, "/admin/draft", org)), "Smurf тэмдэг авах") {
		t.Error("the removed list must offer to clear the tag")
	}

	// A player still on a team can be tagged from the player table, and the tag cleared again.
	if res := ts.post(t, "/admin/players/"+id(other.PlayerID)+"/smurf", url.Values{"csrf": {csrf}, "smurf": {"1"}, "back": {"/admin?rank=ready#p" + id(other.PlayerID)}}, org); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin?rank=ready#p"+id(other.PlayerID) {
		t.Fatalf("tag: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	var o models.Player
	ts.DB.First(&o, other.PlayerID)
	if r := row(body(t, ts.get(t, "/players")), o.DiscordUsername); !strings.Contains(r, tag) {
		t.Fatalf("a tagged team member shows the tag: %q", r)
	}
	if !strings.Contains(body(t, ts.get(t, "/admin", org)), "Тэмдэг авах") {
		t.Error("the player table must show the tag and offer to clear it")
	}
	ts.post(t, "/admin/players/"+id(other.PlayerID)+"/smurf", url.Values{"csrf": {csrf}, "smurf": {"0"}, "back": {"//evil.example"}}, org)
	if r := row(body(t, ts.get(t, "/players")), o.DiscordUsername); r == "" || strings.Contains(r, tag) {
		t.Fatalf("a cleared tag is gone and the player stays listed: %q", r)
	}

	// Clearing the tag of a removed player takes them off the public list again.
	if res := ts.post(t, "/admin/players/"+id(smurf.PlayerID)+"/smurf", url.Values{"csrf": {csrf}, "smurf": {"0"}, "back": {"//evil.example"}}, org); res.Header.Get("Location") != "/admin" {
		t.Fatalf("a foreign back address must fall back to /admin: %q", res.Header.Get("Location"))
	}
	if strings.Contains(body(t, ts.get(t, "/players")), ">"+p.DiscordUsername+"<") {
		t.Error("a removed player without the tag is not listed")
	}

	cookie, pcsrf := ts.login(t, &o)
	if res := ts.post(t, "/admin/players/"+id(other.PlayerID)+"/smurf", url.Values{"csrf": {pcsrf}, "smurf": {"1"}}, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("a player must not reach the tag: %d", res.StatusCode)
	}
}
