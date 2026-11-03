package models

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Open opens the database and migrates it. It allows one connection, so code
// inside db.Transaction must use the tx handle or it will deadlock.
func Open(path string) (*gorm.DB, error) {
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}

	sqlDB.SetMaxOpenConns(1)

	if err := db.AutoMigrate(&Player{}, &Payment{}, &Session{}); err != nil {
		return nil, err
	}

	return db, nil
}

// Backup writes one dated copy to dir and keeps the newest keep copies.
func Backup(db *gorm.DB, dir string, keep int, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	target := filepath.Join(dir, fmt.Sprintf("esports-%s.db", now.Format("2006-01-02")))
	tmp := target + ".tmp"
	_ = os.Remove(tmp)
	if err := db.Exec("VACUUM INTO ?", tmp).Error; err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}

	files, err := filepath.Glob(filepath.Join(dir, "esports-*.db"))
	if err != nil {
		return err
	}

	slices.Sort(files)

	for len(files) > keep {
		if err := os.Remove(files[0]); err != nil {
			return err
		}
		files = files[1:]
	}

	return nil
}
