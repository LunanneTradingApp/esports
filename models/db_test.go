package models

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
	if err := db.Create(&Player{DiscordID: "1", PayCode: str("LNABC234")}).Error; err != nil {
		t.Fatal(err)
	}
	if db.Create(&Player{DiscordID: "2", PayCode: str("LNABC234")}).Error == nil {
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
