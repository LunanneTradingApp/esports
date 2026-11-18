package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

const (
	voice1 = "https://discord.com/channels/1039783402737516584/1572308968368246914"
	voice2 = "https://discord.com/channels/1039783402737516584/1572309389623435264"
)

// setVoices saves the teams' voice channel links on Admin › Live холболт.
func (ts *testServer) setVoices(t *testing.T, cookie *http.Cookie, csrf string, links map[uint]string) *http.Response {
	t.Helper()
	form := url.Values{"csrf": {csrf}}
	for id, link := range links {
		form.Set(fmt.Sprintf("voice_%d", id), link)
	}
	return ts.post(t, "/admin/live/voice", form, cookie)
}

// A match's players get a button to their own team's Discord voice channel as soon as the match is set, the
// veto included; organizers get both teams'. Guests, other players and the overlay get none.
func TestVoiceButtonForTeams(t *testing.T) {
	ts, m, _, cookie, csrf := vetoCup(t, "1")
	if res := ts.setVoices(t, cookie, csrf, map[uint]string{m.Team1.ID: voice1, m.Team2.ID: voice2}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("voice links: %d %s", res.StatusCode, body(t, res))
	}
	path := fmt.Sprintf("/matches/%d", m.ID)

	for name, c := range map[string]struct {
		cookie   *http.Cookie
		has, not string
	}{
		"team 1 player":  {ts.memberLogin(t, m.Team1, 2), voice1, voice2},
		"team 2 captain": {ts.memberLogin(t, m.Team2, 0), voice2, voice1},
	} {
		for _, p := range []string{path, fmt.Sprintf("/matches/%d/board", m.ID)} {
			page := body(t, ts.get(t, p, c.cookie))
			if !strings.Contains(page, `id="voice"`) || !strings.Contains(page, `href="`+c.has+`"`) {
				t.Fatalf("%s has no button to their voice on %s", name, p)
			}
			// The button opens the Discord app at the channel; the https link stays as the web fallback.
			if app := strings.Replace(c.has, "https://discord.com/channels/", "discord://-/channels/", 1); !strings.Contains(page, `href="`+app+`"`) {
				t.Fatalf("%s's voice button does not open the Discord app on %s", name, p)
			}
			if strings.Contains(page, c.not) {
				t.Fatalf("%s sees the other team's voice on %s", name, p)
			}
		}
	}
	if page := body(t, ts.get(t, path, cookie)); !strings.Contains(page, voice1) || !strings.Contains(page, voice2) {
		t.Fatal("the organizer does not get both teams' voice")
	}

	other := ts.addPlayer(t, models.Player{DiscordID: "777", DiscordUsername: "other"})
	otherCookie, _ := ts.login(t, other)
	player := ts.memberLogin(t, m.Team1, 2)
	for name, page := range map[string]string{
		"guest":          body(t, ts.get(t, path)),
		"another player": body(t, ts.get(t, path, otherCookie)),
		"overlay":        body(t, ts.get(t, path+"?obs=1", player)),
	} {
		if strings.Contains(page, `id="voice"`) || strings.Contains(page, voice1) {
			t.Fatalf("%s sees a team's voice", name)
		}
	}

	// Once the match is decided, it goes.
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if page := body(t, ts.get(t, path, player)); strings.Contains(page, voice1) {
		t.Fatal("the voice button stays after the match")
	}
}

// A team without a link gets no button; links that are not a Discord channel are refused and change nothing;
// an empty field clears a team's link; guests cannot set them.
func TestVoiceLinks(t *testing.T) {
	ts, m, _, cookie, csrf := vetoCup(t, "1")
	ts.setVoices(t, cookie, csrf, map[uint]string{m.Team1.ID: " " + voice1 + " "})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID), ts.memberLogin(t, m.Team2, 1)))
	if strings.Contains(page, `id="voice"`) {
		t.Fatal("a team without a voice link gets a button")
	}
	var team models.Team
	ts.DB.First(&team, m.Team1.ID)
	if team.VoiceURL != voice1 {
		t.Fatalf("saved %q", team.VoiceURL)
	}
	for _, bad := range []string{"https://evil.example/channels/1/2", "discord.com/channels/1/2", "https://discord.com/invite/abc",
		"https://discord.com/channels/1/2?x=1", "javascript:alert(1)"} {
		if res := ts.setVoices(t, cookie, csrf, map[uint]string{m.Team1.ID: bad}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d", bad, res.StatusCode)
		}
	}
	ts.DB.First(&team, m.Team1.ID)
	if team.VoiceURL != voice1 {
		t.Fatalf("a refused form changed it to %q", team.VoiceURL)
	}
	if res := ts.post(t, "/admin/live/voice", url.Values{fmt.Sprintf("voice_%d", m.Team1.ID): {voice2}}, nil); res.StatusCode == http.StatusSeeOther {
		t.Fatal("a guest set a voice link")
	}
	if admin := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(admin, `action="/admin/live/voice"`) || !strings.Contains(admin, `value="`+voice1+`"`) {
		t.Fatal("no voice form on the admin bracket")
	}
	ts.setVoices(t, cookie, csrf, map[uint]string{m.Team1.ID: ""})
	ts.DB.First(&team, m.Team1.ID)
	if team.VoiceURL != "" {
		t.Fatalf("not cleared: %q", team.VoiceURL)
	}
}
