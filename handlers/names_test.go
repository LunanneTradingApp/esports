package handlers

import (
	"fmt"
	"strings"
	"testing"

	"lunanne-esports/models"
)

func TestMatchShowsBothNamesWhenIdentical(t *testing.T) {
	ts, m, _ := scoreCup(t)
	ts.DB.Model(&models.Player{}).Where("id = ?", m.Team1.Members[0].PlayerID).
		Updates(map[string]any{"steam_id": "100", "discord_name": "A-0", "steam_name": "A-0"})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	for _, want := range []string{`<small class="ign">Steam · A-0</small>`, `<small class="gl-discord">Discord · A-0</small>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing name in match page: %s", want)
		}
	}
	ts.DB.Model(&models.Player{}).Where("steam_id = ?", "100").Update("steam_name", "<ding>")
	page = body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	for _, class := range []string{"ign", "gl-discord"} {
		if !strings.Contains(page, `<small class="`+class+`">Steam · &lt;ding&gt;</small>`) {
			t.Fatalf("registered Steam name missing from %s", class)
		}
	}
}

// Pictures: the Discord avatar, unless it is Discord's default one; then the Steam avatar; with neither, the
// coloured default logo Discord gives that person.
func TestShownAvatarSkipsDefault(t *testing.T) {
	const id = "987654321098765432" // Discord's default for this ID is logo 3
	for _, c := range []struct{ discord, steam, want string }{
		{"https://cdn.discordapp.com/avatars/1/abc.png", "s.jpg", "https://cdn.discordapp.com/avatars/1/abc.png"},
		{"https://cdn.discordapp.com/embed/avatars/1.png", "s.jpg", "s.jpg"},
		{"", "s.jpg", "s.jpg"},
		{"https://cdn.discordapp.com/embed/avatars/4.png", "", "https://cdn.discordapp.com/embed/avatars/4.png"}, // the one Discord shows now
		{"", "https://cdn.discordapp.com/embed/avatars/2.png", "https://cdn.discordapp.com/embed/avatars/2.png"}, // an old row with it stored as the Steam picture
		{"", "", "https://cdn.discordapp.com/embed/avatars/3.png"},
	} {
		if got := shownAvatar(c.discord, c.steam, id); got != c.want {
			t.Fatalf("shownAvatar(%q, %q) = %q, want %q", c.discord, c.steam, got, c.want)
		}
	}
	if got := shownAvatar("", "", "not-a-number"); got != "https://cdn.discordapp.com/embed/avatars/0.png" {
		t.Fatalf("bad ID: %q", got)
	}
}

// Names: the LUNANNE server nickname, else the Discord display name, else the username.
func TestMemberNameNickFirst(t *testing.T) {
	nick, global, blank := "Ryū [LUNA]", "Ryūbay", " "
	if got := memberName(&nick, &global, "yabreyo"); got != nick {
		t.Fatalf("nick: %q", got)
	}
	if got := memberName(&blank, &global, "yabreyo"); got != global {
		t.Fatalf("display name: %q", got)
	}
	if got := memberName(nil, nil, "yabreyo"); got != "yabreyo" {
		t.Fatalf("username: %q", got)
	}
}

// The live pages name players as the site does, by their Steam ID; the in-game name stays beside it.
func TestLiveNamesFromSite(t *testing.T) {
	ts, m, token := scoreCup(t)
	var p models.Player
	ts.DB.First(&p, m.Team1.Members[0].PlayerID)
	ts.DB.Model(&p).Updates(map[string]any{"steam_id": "100", "discord_name": "Site Name"})
	ts.event(t, token, kill(m.ID, 2, "100", "A-0", "ct", "200", "B-0", "t"))
	v := ts.liveOf(t, m.ID)
	var line liveLine
	for _, l := range v.Lines {
		if l.Steam == "100" {
			line = l
		}
	}
	if line.Name != "Site Name" || line.Game != "A-0" {
		t.Fatalf("line %+v", line)
	}
	// The game log keeps the in-game names: two names would make its lines too long.
	if k := v.Kills[0]; k.Killer != "A-0" || k.Victim != "B-0" {
		t.Fatalf("kill %+v", k)
	}
}

// The Steam name shows small under the site's name in the hover card and the overview's rosters, unless it is
// the same name. The draft's chips leave it to their pop-up card.
func TestSteamNameUnderName(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.DB.Model(&models.Player{}).Where("id = ?", m.Team1.Members[0].PlayerID).Update("steam_name", "s1mple_mgl")
	ts.DB.Model(&models.Player{}).Where("id = ?", m.Team1.Members[1].PlayerID).Update("steam_name", m.Team1.Members[1].Name)
	want := `<small class="steam-alt">s1mple_mgl</small>`
	if strings.Contains(body(t, ts.get(t, "/draft")), want) {
		t.Fatal("draft chips show the Steam name; their pop-up card has it")
	}
	for _, path := range []string{"/bracket", fmt.Sprintf("/matches/%d/peek", m.ID)} {
		page := body(t, ts.get(t, path))
		if !strings.Contains(page, want) {
			t.Fatalf("%s has no Steam name under the name", path)
		}
		if strings.Contains(page, `<small class="steam-alt">`+m.Team1.Members[1].Name+`</small>`) {
			t.Fatalf("%s repeats a Steam name equal to the name", path)
		}
	}
}
