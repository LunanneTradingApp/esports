package handlers

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// A signed-in player finds themself on the draft board («Та» on their row, their team's card marked) and
// their team on the bracket; signed-out viewers and the stream overlay get no marks.
func TestViewerMarkers(t *testing.T) {
	ts := newTestServer(t)
	org, orgCSRF := ts.organizer(t)
	if page := body(t, ts.get(t, "/players")); !strings.Contains(page, "11.16-ны 19:00") {
		t.Fatal("before the draft the players page tells when it is")
	}
	ts.draftTeams(t, org, orgCSRF, 2)
	team := ts.draftState(t).Teams[0]
	var p models.Player
	ts.DB.First(&p, team.Members[1].PlayerID)
	cookie, _ := ts.login(t, &p)

	for _, path := range []string{"/draft", "/draft/board"} {
		page := body(t, ts.get(t, path, cookie))
		if strings.Count(page, `<span class="tag me">Та</span>`) != 1 || strings.Count(page, `class="team mine"`) != 1 {
			t.Errorf("%s: the player's row and team are not marked once", path)
		}
		if page := body(t, ts.get(t, path)); strings.Contains(page, `class="tag me"`) || strings.Contains(page, `class="team mine"`) {
			t.Errorf("%s: a signed-out viewer gets marks", path)
		}
	}
	if page := body(t, ts.get(t, "/draft?obs=1", cookie)); strings.Contains(page, `class="tag me"`) {
		t.Error("the overlay marks the viewer")
	}
	if page := body(t, ts.get(t, "/register", cookie)); strings.Count(page, `<span class="tag me">Та</span>`) != 1 {
		t.Error("the player's own page does not mark their row on the team card")
	}

	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"single"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"1"}}, org)
	mine := fmt.Sprintf(`data-my-team="%d"`, team.ID)
	if page := body(t, ts.get(t, "/bracket", cookie)); !strings.Contains(page, mine) {
		t.Error("the bracket does not know the viewer's team")
	}
	if page := body(t, ts.get(t, "/bracket")); strings.Contains(page, "data-my-team") {
		t.Error("a signed-out viewer has a team on the bracket")
	}
	if page := body(t, ts.get(t, "/bracket?obs=1", cookie)); strings.Contains(page, "data-my-team") {
		t.Error("the overlay marks the viewer's team")
	}

	page := body(t, ts.get(t, "/players"))
	if strings.Contains(page, "11.16-ны 19:00") || !strings.Contains(page, "Багууд draft-аар бүрдсэн") {
		t.Error("after the draft the players page still tells when it will be")
	}
}
