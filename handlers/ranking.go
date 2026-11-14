package handlers

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// ulaanbaatar is the organizers' clock for export times.
var ulaanbaatar = time.FixedZone("UTC+8", 8*60*60)

// Rank filters for the admin player list; "" shows everyone.
const (
	rankUnrated = "unrated"
	rankSuspect = "suspect"
	rankCaptain = "captain"
	rankReady   = "ready"
)

var rankFilters = []paymentTab{
	{Key: rankUnrated, Label: "Түвшин тогтоогоогүй"},
	{Key: rankSuspect, Label: "Сэжигтэй"},
	{Key: rankCaptain, Label: "Ахлагч"},
	{Key: rankReady, Label: "Draft-д бэлэн"},
}

// rankSummary counts where the draft pool stands; only paid and registered players count.
type rankSummary struct {
	Completed, PaidOnly, Rated, Suspect, Captains, Ready int
}

// Teams is how many full teams the ready players make.
func (r rankSummary) Teams() int { return r.Ready / rules.TeamSize }

// Left is how many ready players a full-team draft leaves without a team.
func (r rankSummary) Left() int { return r.Ready % rules.TeamSize }

// inPool limits a query to players who paid, the only ones the draft can use.
func inPool(db *gorm.DB) *gorm.DB {
	return db.Where("status IN ?", []string{rules.StatusPaid, rules.StatusCompleted})
}

// filterRank narrows the admin player list to one rank filter.
func filterRank(query *gorm.DB, key string) *gorm.DB {
	switch key {
	case rankUnrated:
		return inPool(query).Where("level IS NULL")
	case rankSuspect:
		return query.Where("review = ?", rules.ReviewSuspect)
	case rankCaptain:
		return query.Where("captain")
	case rankReady:
		return query.Where("status = ? AND review = ? AND level IS NOT NULL", rules.StatusCompleted, rules.ReviewOK)
	}
	return query
}

func (s *Server) rankSummary() (rankSummary, error) {
	var players []models.Player
	if err := inPool(s.DB).Select("status", "review", "level", "captain").Find(&players).Error; err != nil {
		return rankSummary{}, err
	}
	var sum rankSummary
	for _, p := range players {
		if p.Status == rules.StatusCompleted {
			sum.Completed++
		} else {
			sum.PaidOnly++
		}
		if p.Level != nil {
			sum.Rated++
		}
		if p.Review == rules.ReviewSuspect {
			sum.Suspect++
		}
		if p.Captain {
			sum.Captains++
		}
		if rules.DraftReady(p.Status, p.Review, p.Level) {
			sum.Ready++
		}
	}
	return sum, nil
}

// adminRank saves an organizer's level, check result, captain mark and note for one paid player.
func (s *Server) adminRank(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")

	updates := map[string]any{
		"level":     nil,
		"review":    c.FormValue("review"),
		"rank_note": strings.TrimSpace(c.FormValue("note")),
		"captain":   c.FormValue("captain") == "1",
		"ranked_by": organizer(c),
		"ranked_at": s.Now(),
	}
	// The FACEIT nickname field is on the rank form; a form without it leaves the nickname alone.
	if c.Request().PostArgs().Has("faceit") {
		nick := strings.TrimSpace(c.FormValue("faceit"))
		if len(nick) > 40 || strings.ContainsAny(nick, "/?# ") {
			return c.Status(fiber.StatusUnprocessableEntity).SendString("FACEIT nickname буруу байна.")
		}
		updates["faceit_nick"] = nick
	}
	if raw := c.FormValue("level"); raw != "" {
		level, err := strconv.Atoi(raw)
		if err != nil || level < rules.LevelMin || level > rules.LevelMax {
			return c.Status(fiber.StatusUnprocessableEntity).SendString(fmt.Sprintf("Түвшин %d–%d байна.", rules.LevelMin, rules.LevelMax))
		}
		updates["level"] = level
	}
	if r := updates["review"]; r != "" && r != rules.ReviewOK && r != rules.ReviewSuspect {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Шалгалтын төлөв буруу байна.")
	}
	if len(updates["rank_note"].(string)) > 500 {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тайлбар 500 тэмдэгтээс хэтэрсэн байна.")
	}

	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var player models.Player
		if err := tx.First(&player, id).Error; err != nil {
			return err
		}
		if player.Status != rules.StatusPaid && player.Status != rules.StatusCompleted {
			return errConflict
		}
		return tx.Model(&player).Updates(updates).Error
	})

	if err != nil {
		return s.adminResult(c, err)
	}

	log.Info().Str("organizer", organizer(c)).Uint("player", id).Any("level", updates["level"]).Any("review", updates["review"]).Msg("Player ranked")

	// Back to the same filtered list, at the row just saved, so rating a long list stays in place.
	back := url.Values{"pay": {paymentTabKey(c.FormValue("pay"))}}
	for _, key := range []string{"q", "status", "rank"} {
		if v := c.FormValue(key); v != "" {
			back.Set(key, v)
		}
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin?" + back.Encode()) // the page puts the row back where it was
}

// adminExport downloads every paid player with their draft data, for spreadsheets.
func (s *Server) adminExport(c fiber.Ctx) error {
	var players []models.Player
	if err := inPool(s.DB).Order("level DESC NULLS LAST, discord_username").Find(&players).Error; err != nil {
		return err
	}

	var out bytes.Buffer
	out.WriteRune(0xFEFF) // byte order mark, so Excel reads the Cyrillic as UTF-8
	w := csv.NewWriter(&out)
	_ = w.Write([]string{"discord_username", "discord_id", "status", "level", "review", "captain", "draft_ready", "note", "steam_url", "location", "paid_at"})
	for _, p := range players {
		level := ""
		if p.Level != nil {
			level = strconv.Itoa(*p.Level)
		}
		paid := ""
		if p.PaidAt != nil {
			paid = p.PaidAt.In(ulaanbaatar).Format("2006-01-02 15:04")
		}
		_ = w.Write([]string{
			csvSafe(p.DiscordUsername), p.DiscordID, p.Status, level, p.Review,
			yesNo(p.Captain), yesNo(rules.DraftReady(p.Status, p.Review, p.Level)),
			csvSafe(p.RankNote), savedSteam(&p), csvSafe(rules.RegionLabel(p.Abroad, p.Region, p.Country)), paid,
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}

	log.Info().Str("organizer", organizer(c)).Int("players", len(players)).Msg("Players exported")

	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="cs2-cup-players-%s.csv"`, s.Now().In(ulaanbaatar).Format("20060102-1504")))
	c.Set("Cache-Control", "no-store")
	c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8") // not c.Type: its lookup gives a Windows-only Excel type on dev machines
	return c.Send(out.Bytes())
}

// steamID is the 64-bit ID in a /profiles/ Steam URL, which stats sites look players up by; "" for a vanity /id/ URL.
func steamID(steamURL *string) string {
	if steamURL == nil {
		return ""
	}
	id, ok := strings.CutPrefix(strings.TrimSuffix(*steamURL, "/"), "https://steamcommunity.com/profiles/")
	if !ok || len(id) != 17 {
		return ""
	}
	return id
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// csvSafe stops a spreadsheet from running a player-chosen name such as "=HYPERLINK(...)" as a formula.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
