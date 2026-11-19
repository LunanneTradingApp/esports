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
	connectLine  = `connect larkspur.dathost.net:26839; password secret77`
	connectSteam = `steam://connect/larkspur.dathost.net:26839/secret77`
)

// setServer saves the game server's address and password on Admin › Live холболт.
func (ts *testServer) setServer(t *testing.T, cookie *http.Cookie, csrf, address, password string) *http.Response {
	t.Helper()
	return ts.post(t, "/admin/live/server", url.Values{"csrf": {csrf}, "address": {address}, "password": {password}}, cookie)
}

// memberLogin signs in a member of the match's team 1 or 2: index 0 is the captain.
func (ts *testServer) memberLogin(t *testing.T, team *bracketTeam, i int) *http.Cookie {
	t.Helper()
	var p models.Player
	if err := ts.DB.First(&p, team.Members[i].PlayerID).Error; err != nil {
		t.Fatal(err)
	}
	cookie, _ := ts.login(t, &p)
	return cookie
}

// Once the organizer has loaded the match on the server, its players see the server as FACEIT's match room shows
// it: a Connect button that starts the game on the server, and the console line to copy. With the veto done but
// the server still on an earlier match, the card says to wait, without the address or password: joining then
// would only get them kicked. Nobody else sees the password: not guests, not other matches' players, not the
// stream's overlay.
func TestConnectCardForMatchPlayers(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	if res := ts.setServer(t, cookie, csrf, "larkspur.dathost.net:26839", "secret77"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("server settings: %d %s", res.StatusCode, body(t, res))
	}
	path := fmt.Sprintf("/matches/%d", m.ID)
	player := ts.memberLogin(t, m.Team2, 3)

	// Before the veto is done: nothing yet.
	if page := body(t, ts.get(t, path, player)); strings.Contains(page, "secret77") || strings.Contains(page, `id="connect"`) {
		t.Fatal("the server shows before the veto is done")
	}
	ts.moves(t, m.ID, 0, bo1Bans...)

	// Veto done, server not loaded with this match yet: wait.
	for _, p := range []string{path, fmt.Sprintf("/matches/%d/board", m.ID)} {
		page := body(t, ts.get(t, p, player))
		if !strings.Contains(page, `id="connect"`) || !strings.Contains(page, "өмнөх тоглолт") {
			t.Fatalf("no waiting card on %s", p)
		}
		if strings.Contains(page, "secret77") || strings.Contains(page, "steam://") || strings.Contains(page, "larkspur") {
			t.Fatalf("the server shows on %s before the match is loaded", p)
		}
	}
	ts.config(t, m.ID, token) // the organizer loads it

	for name, c := range map[string]*http.Cookie{"team 1 captain": ts.memberLogin(t, m.Team1, 0), "team 2 player": player, "organizer": cookie} {
		for _, p := range []string{path, fmt.Sprintf("/matches/%d/board", m.ID)} {
			page := body(t, ts.get(t, p, c))
			if !strings.Contains(page, `id="connect"`) || !strings.Contains(page, `href="`+connectSteam+`"`) || !strings.Contains(page, `data-command="`+connectLine+`"`) {
				t.Fatalf("%s sees no connect card on %s", name, p)
			}
			if strings.Contains(page, ">"+connectLine+"<") {
				t.Fatalf("%s: the password is written out on %s, not hidden", name, p)
			}
		}
	}

	// A guest, a player of another match and the overlay never get it.
	other := ts.addPlayer(t, models.Player{DiscordID: "777", DiscordUsername: "other"})
	otherCookie, _ := ts.login(t, other)
	for name, page := range map[string]string{
		"guest":          body(t, ts.get(t, path)),
		"another player": body(t, ts.get(t, path, otherCookie)),
		"overlay":        body(t, ts.get(t, path+"?obs=1", player)),
		"overlay board":  body(t, ts.get(t, fmt.Sprintf("/matches/%d/board?obs=1", m.ID), player)),
	} {
		if strings.Contains(page, "secret77") || strings.Contains(page, `id="connect"`) {
			t.Fatalf("%s sees the server password", name)
		}
	}

	// Once the match is decided, it goes.
	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if page := body(t, ts.get(t, path, player)); strings.Contains(page, "secret77") {
		t.Fatal("the server still shows after the match")
	}
}

// Without a password the line and the link carry the address alone; without an address there is no card.
func TestConnectCardWithoutPassword(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	path := fmt.Sprintf("/matches/%d", m.ID)
	if page := body(t, ts.get(t, path, cookie)); strings.Contains(page, `id="connect"`) {
		t.Fatal("a connect card with no server set")
	}
	ts.setServer(t, cookie, csrf, "larkspur.dathost.net:26839", "")
	page := body(t, ts.get(t, path, cookie))
	if !strings.Contains(page, `href="steam://connect/larkspur.dathost.net:26839"`) || !strings.Contains(page, `data-command="connect larkspur.dathost.net:26839"`) {
		t.Fatal("no address-only connect card")
	}
}

// The organizer sets the server on Admin › Live холболт; nonsense that would break the console line or the
// link is refused and keeps what was saved; guests cannot set it.
func TestServerSettings(t *testing.T) {
	ts, _, _, cookie, csrf := vetoCup(t, "1")
	ts.setServer(t, cookie, csrf, " larkspur.dathost.net:26839 ", "secret77")
	var cup models.Tournament
	ts.DB.First(&cup)
	if cup.ServerAddress != "larkspur.dathost.net:26839" || cup.ServerPassword != "secret77" {
		t.Fatalf("saved %q %q", cup.ServerAddress, cup.ServerPassword)
	}
	for _, bad := range [][2]string{{"larkspur.dathost.net", "x"}, {"host:port", "x"}, {"a b:27015", "x"}, {"h:27015; quit", "x"},
		{"h:27015", "two words"}, {"h:27015", `a"b`}, {"h:27015", "a;quit"}, {"h:27015", "a/b"}, {"h:27015", strings.Repeat("x", 65)}} {
		if res := ts.setServer(t, cookie, csrf, bad[0], bad[1]); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("server %q %q: %d", bad[0], bad[1], res.StatusCode)
		}
	}
	ts.DB.First(&cup)
	if cup.ServerAddress != "larkspur.dathost.net:26839" || cup.ServerPassword != "secret77" {
		t.Fatalf("a refused form changed it to %q %q", cup.ServerAddress, cup.ServerPassword)
	}
	if res := ts.post(t, "/admin/live/server", url.Values{"address": {"h:1"}, "password": {""}}, nil); res.StatusCode == http.StatusSeeOther {
		t.Fatal("a guest set the server")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `action="/admin/live/server"`) || !strings.Contains(page, `value="larkspur.dathost.net:26839"`) {
		t.Fatal("no server form on the admin bracket")
	}
	// An empty address takes the card away.
	ts.setServer(t, cookie, csrf, "", "")
	ts.DB.First(&cup)
	if cup.ServerAddress != "" || cup.ServerPassword != "" {
		t.Fatalf("not cleared: %q %q", cup.ServerAddress, cup.ServerPassword)
	}
}

// setRelay saves the server with a second, relayed address for players whose ISP takes a long road to it.
func (ts *testServer) setRelay(t *testing.T, cookie *http.Cookie, csrf, address, password, relay string) *http.Response {
	t.Helper()
	return ts.post(t, "/admin/live/server", url.Values{"csrf": {csrf}, "address": {address}, "password": {password}, "relay": {relay}}, cookie)
}

// With a relay set, the card offers it under the Connect button for players with a high ping: its own Connect
// link and console line, with the same password. Without one, the card has no such block.
func TestConnectCardRelay(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	path := fmt.Sprintf("/matches/%d", m.ID)
	player := ts.memberLogin(t, m.Team2, 3)

	ts.setServer(t, cookie, csrf, "149.40.54.214:26839", "secret77")
	if page := body(t, ts.get(t, path, player)); strings.Contains(page, `class="cn-alt"`) {
		t.Fatal("a relay block with no relay set")
	}

	if res := ts.setRelay(t, cookie, csrf, "149.40.54.214:26839", "secret77", " 34.92.238.152:26839 "); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("relay settings: %d %s", res.StatusCode, body(t, res))
	}
	page := body(t, ts.get(t, path, player))
	if !strings.Contains(page, `href="steam://connect/149.40.54.214:26839/secret77"`) {
		t.Fatal("the main Connect button went")
	}
	if !strings.Contains(page, `class="cn-alt"`) || !strings.Contains(page, "Ping өндөр") ||
		!strings.Contains(page, `href="steam://connect/34.92.238.152:26839/secret77"`) ||
		!strings.Contains(page, `data-command="connect 34.92.238.152:26839; password secret77"`) {
		t.Fatal("no relay Connect button and line under the main one")
	}
	if strings.Contains(page, ">connect 34.92.238.152:26839; password secret77<") {
		t.Fatal("the relay line writes the password out")
	}

	// Others still see nothing; the admin form keeps the relay; a bad relay is refused; clearing the server
	// clears the relay too.
	if page := body(t, ts.get(t, path)); strings.Contains(page, "34.92.238.152") {
		t.Fatal("a guest sees the relay")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `name="relay" value="34.92.238.152:26839"`) {
		t.Fatal("no relay field on the admin form")
	}
	if res := ts.setRelay(t, cookie, csrf, "149.40.54.214:26839", "secret77", "1.2.3.4:27015; quit"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("a bad relay: %d", res.StatusCode)
	}
	ts.setRelay(t, cookie, csrf, "", "", "34.92.238.152:26839")
	var cup models.Tournament
	ts.DB.First(&cup)
	if cup.RelayAddress != "" {
		t.Fatalf("relay kept without a server: %q", cup.RelayAddress)
	}
}
