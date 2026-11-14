package handlers

import (
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestAssignMissingPayCodes(t *testing.T) {
	ts := newTestServer(t)
	joined := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	qualifies := ts.addPlayer(t, models.Player{DiscordID: "1", JoinedAt: &joined, HasRole: true, Status: rules.StatusIneligible})
	override := ts.addPlayer(t, models.Player{DiscordID: "2", EligibilityOverride: true, Status: rules.StatusIneligible})
	noRole := ts.addPlayer(t, models.Player{DiscordID: "3", JoinedAt: &joined, Status: rules.StatusIneligible})
	paid := ts.addPlayer(t, models.Player{DiscordID: "4", JoinedAt: &joined, HasRole: true, Status: rules.StatusPaid})
	hasCode := ts.addPlayer(t, models.Player{DiscordID: "5", JoinedAt: &joined, HasRole: true, Status: rules.StatusEligible, PayCode: code()})

	ts.AssignMissingPayCodes()

	reload := func(p *models.Player) models.Player {
		var got models.Player
		if err := ts.DB.First(&got, p.ID).Error; err != nil {
			t.Fatal(err)
		}
		return got
	}

	for _, p := range []*models.Player{qualifies, override} {
		if got := reload(p); got.Status != rules.StatusEligible || got.PayCode == nil {
			t.Errorf("player %s: status %q, code %v; want eligible with a code", p.DiscordID, got.Status, got.PayCode)
		}
	}
	if got := reload(noRole); got.Status != rules.StatusIneligible || got.PayCode != nil {
		t.Errorf("player without role: status %q, code %v", got.Status, got.PayCode)
	}
	if got := reload(paid); got.Status != rules.StatusPaid || got.PayCode != nil {
		t.Errorf("paid player: status %q, code %v", got.Status, got.PayCode)
	}
	if got := reload(hasCode); got.PayCode == nil || *got.PayCode != *code() {
		t.Errorf("existing code changed to %v", got.PayCode)
	}
}

func TestAssignMissingPayCodesKeepsFirstRun(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "1", EligibilityOverride: true, Status: rules.StatusIneligible})

	ts.AssignMissingPayCodes()
	var first models.Player
	ts.DB.First(&first, p.ID)
	ts.AssignMissingPayCodes()
	var second models.Player
	ts.DB.First(&second, p.ID)

	if first.PayCode == nil || second.PayCode == nil || *first.PayCode != *second.PayCode {
		t.Fatalf("code changed between runs: %v then %v", first.PayCode, second.PayCode)
	}
}
