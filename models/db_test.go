package models

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"lunanne-esports/rules"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func str(s string) *string { return &s }

func TestUniqueDiscordID(t *testing.T) {
	db := testDB(t)
	if err := db.Create(&Player{DiscordID: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Player{DiscordID: "1"}).Error == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestUniquePayCode(t *testing.T) {
	db := testDB(t)
	if err := db.Create(&Player{DiscordID: "1", PayCode: str("EAC2C34")}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Player{DiscordID: "2", PayCode: str("EAC2C34")}).Error == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestUniqueSteamURL(t *testing.T) {
	db := testDB(t)
	if err := db.Create(&Player{DiscordID: "1", SteamURL: str("u")}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Player{DiscordID: "2", SteamURL: str("u")}).Error == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestUniquePaymentUID(t *testing.T) {
	db := testDB(t)
	if err := db.Create(&Payment{UID: "a"}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Payment{UID: "a"}).Error == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestNullSteamURLsAllowed(t *testing.T) {
	db := testDB(t)
	for _, id := range []string{"1", "2"} {
		if err := db.Create(&Player{DiscordID: id}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupKeepsNewest(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	if err := db.Create(&Player{DiscordID: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 4, 3, 0, 0, 0, time.UTC)
	for i := range 3 {
		if err := Backup(db, dir, 2, base.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("kept %d files: %v", len(files), files)
	}
	newest := filepath.Join(dir, "esports-2026-11-06.db")
	if _, err := os.Stat(newest); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(newest)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := restored.Model(&Player{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
}

// legacyPlayer is the players table before the draft ranking columns.
type legacyPlayer struct {
	ID        uint   `gorm:"primaryKey"`
	DiscordID string `gorm:"uniqueIndex;not null"`
	Status    string
}

func (legacyPlayer) TableName() string { return "players" }

func TestMigrateAddsRankingToExistingPlayers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := old.AutoMigrate(&legacyPlayer{}); err != nil {
		t.Fatal(err)
	}
	old.Create(&legacyPlayer{DiscordID: "1", Status: "completed"})
	sqlDB, _ := old.DB()
	sqlDB.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var p Player
	if err := db.First(&p).Error; err != nil {
		t.Fatal(err)
	}
	if p.Level != nil || p.Review != "" || p.Captain || p.RankNote != "" {
		t.Fatalf("defaults %+v", p)
	}
}

func TestOpenSeedsCurrentTournament(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	cup, err := CurrentTournament(db)
	if err != nil {
		t.Fatal(err)
	}
	if cup.Slug != rules.TournamentSlug || cup.Name != rules.TournamentName || cup.Game != rules.GameCS2 {
		t.Fatalf("identity %+v", cup)
	}
	if cup.Fee != rules.Fee || cup.TeamSize != rules.TeamSize || !cup.OpenAt.Equal(rules.Open) || !cup.CloseAt.Equal(rules.Close) {
		t.Fatalf("settings %+v", cup)
	}

	// An organizer's later edit survives a restart, and a restart adds no second row.
	if err := db.Model(&cup).Update("name", "Edited").Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&Tournament{}).Count(&count)
	again, err := CurrentTournament(db)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || again.ID != cup.ID || again.Name != "Edited" {
		t.Fatalf("after reopen count=%d %+v", count, again)
	}
}

func TestUniqueTournamentSlug(t *testing.T) {
	db := testDB(t)
	if db.Create(&Tournament{Slug: rules.TournamentSlug, Name: "x", Game: rules.GameCS2}).Error == nil {
		t.Fatal("duplicate accepted")
	}
}

// twoTournaments gives the seeded cup and a second tournament, to check that limits hold per tournament.
func twoTournaments(t *testing.T, db *gorm.DB) (uint, uint) {
	t.Helper()
	cup, err := CurrentTournament(db)
	if err != nil {
		t.Fatal(err)
	}
	other := Tournament{Slug: "other", Name: "Other", Game: rules.GameCS2, TeamSize: 5}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	return cup.ID, other.ID
}

func TestTeamLimitsPerTournament(t *testing.T) {
	db := testDB(t)
	cup, other := twoTournaments(t, db)
	if err := db.Create(&Team{TournamentID: cup, CaptainPlayerID: 1, DraftOrder: order(1)}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Team{TournamentID: cup, CaptainPlayerID: 1, DraftOrder: order(2)}).Error == nil {
		t.Fatal("one player captained two teams in a tournament")
	}
	if db.Create(&Team{TournamentID: cup, CaptainPlayerID: 2, DraftOrder: order(1)}).Error == nil {
		t.Fatal("two teams shared a draft order")
	}
	if err := db.Create(&Team{TournamentID: other, CaptainPlayerID: 1, DraftOrder: order(1)}).Error; err != nil {
		t.Fatalf("same captain and order in another tournament: %v", err)
	}
}

func TestPlayerInOneTeamPerTournament(t *testing.T) {
	db := testDB(t)
	cup, other := twoTournaments(t, db)
	a := Team{TournamentID: cup, CaptainPlayerID: 1, DraftOrder: order(1)}
	b := Team{TournamentID: cup, CaptainPlayerID: 2, DraftOrder: order(2)}
	c := Team{TournamentID: other, CaptainPlayerID: 1, DraftOrder: order(1)}
	for _, team := range []*Team{&a, &b, &c} {
		if err := db.Create(team).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&TeamMember{TournamentID: cup, TeamID: a.ID, PlayerID: 7, PickedRound: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&TeamMember{TournamentID: cup, TeamID: b.ID, PlayerID: 7, PickedRound: 2}).Error == nil {
		t.Fatal("player joined two teams in one tournament")
	}
	if err := db.Create(&TeamMember{TournamentID: other, TeamID: c.ID, PlayerID: 7, PickedRound: 1}).Error; err != nil {
		t.Fatalf("same player in another tournament: %v", err)
	}
}

func order(n int) *int { return &n }

func TestUnspunTeamsShareNoOrder(t *testing.T) {
	db := testDB(t)
	cup, _ := twoTournaments(t, db)
	for captain := uint(1); captain <= 3; captain++ {
		if err := db.Create(&Team{TournamentID: cup, CaptainPlayerID: captain}).Error; err != nil {
			t.Fatalf("team without an order: %v", err)
		}
	}
}
