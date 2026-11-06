package handlers

import (
	"slices"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestGrantDraftRoles(t *testing.T) {
	ts := newTestServer(t)
	paid := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusPaid})
	ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusCompleted})
	ts.addPlayer(t, models.Player{DiscordID: "3", Status: rules.StatusEligible})

	ts.discord.addFail = true
	ts.GrantDraftRoles()
	ts.DB.First(paid, paid.ID)
	if paid.DraftRoleAt != nil {
		t.Fatal("marked granted after a failed call")
	}

	ts.discord.addFail = false
	ts.GrantDraftRoles()
	ts.GrantDraftRoles()
	want := []string{"1:" + rules.DraftRole, "2:" + rules.DraftRole}
	slices.Sort(ts.discord.added)
	if !slices.Equal(ts.discord.added, want) {
		t.Fatalf("added %v, want %v", ts.discord.added, want)
	}
}
