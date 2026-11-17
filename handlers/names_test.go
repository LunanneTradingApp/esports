package handlers

import (
	"testing"

	"lunanne-esports/models"
)

// Pictures: the Discord avatar, unless it is Discord's default one; then the Steam avatar.
func TestShownAvatarSkipsDefault(t *testing.T) {
	for _, c := range []struct{ discord, steam, want string }{
		{"https://cdn.discordapp.com/avatars/1/abc.png", "s.jpg", "https://cdn.discordapp.com/avatars/1/abc.png"},
		{"https://cdn.discordapp.com/embed/avatars/1.png", "s.jpg", "s.jpg"},
		{"", "s.jpg", "s.jpg"},
		{"https://cdn.discordapp.com/embed/avatars/3.png", "", ""},
		{"", "https://cdn.discordapp.com/embed/avatars/3.png", ""}, // an old row with Discord's default stored as the Steam picture
	} {
		if got := shownAvatar(c.discord, c.steam); got != c.want {
			t.Fatalf("shownAvatar(%q, %q) = %q, want %q", c.discord, c.steam, got, c.want)
		}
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
	if k := v.Kills[0]; k.Killer != "Site Name" || k.Victim != "B-0" {
		t.Fatalf("kill %+v", k)
	}
}
