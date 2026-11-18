package models

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"lunanne-esports/rules"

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

	if err := db.AutoMigrate(&Tournament{}, &Team{}, &TeamLogo{}, &TeamMember{}, &DraftPick{}, &WheelSpin{}, &Match{}, &MatchGame{}, &SlotTime{}, &LiveMatch{}, &MapStat{}, &MapLog{}, &MatchVeto{}, &VetoStep{}, &Player{}, &Payment{}, &Session{}); err != nil {
		return nil, err
	}

	if err := seedTournament(db); err != nil {
		return nil, err
	}

	return db, nil
}

// seedTournament adds the current cup's row from the rules package the first time; a later
// edit to the row is kept, since the rules constants only describe where it started.
func seedTournament(db *gorm.DB) error {
	cup := Tournament{
		Slug:     rules.TournamentSlug,
		Name:     rules.TournamentName,
		Game:     rules.GameCS2,
		TeamSize: rules.TeamSize,
		Fee:      rules.Fee,
		OpenAt:   rules.Open,
		CloseAt:  rules.Close,
	}
	return db.Where(Tournament{Slug: cup.Slug}).Attrs(cup).FirstOrCreate(&Tournament{}).Error
}

// CurrentTournament is the cup the site runs now.
func CurrentTournament(db *gorm.DB) (Tournament, error) {
	var cup Tournament
	err := db.Where("slug = ?", rules.TournamentSlug).First(&cup).Error
	return cup, err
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
