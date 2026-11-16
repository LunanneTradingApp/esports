package handlers

import (
	"bytes"
	"encoding/base64"
	"errors"
	"html/template"
	"image"
	_ "image/gif" // decoders for image.Decode
	_ "image/jpeg"
	"image/png"
	"io"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
)

const (
	logoSize     = 256     // a saved logo is logoSize×logoSize pixels
	logoMaxBytes = 2 << 20 // the largest file a captain can upload
	logoMaxSide  = 4096    // the widest or tallest picture read, so a small file cannot unpack into a huge one
)

// logoErrors are the messages for /register?logo=<key>.
var logoErrors = map[string]string{
	"format": "Зураг уншигдсангүй. PNG, JPG эсвэл WebP зураг оруулна уу; тал бүр нь 4096 пикселээс ихгүй байна.",
	"size":   "Зураг 2 MB-аас том байна. Жижиг зураг оруулна уу.",
	"locked": "Bracket гарсан тул логог солих боломжгүй. Зохион байгуулагчтай холбогдоно уу.",
}

var (
	errLogoFormat = errors.New("format")
	errLogoSize   = errors.New("size")
	errLogoLocked = errors.New("locked")
)

// processLogo reads an uploaded picture, cuts the largest square from its middle and scales it to
// logoSize, and returns it as PNG. Writing a new PNG keeps nothing of the uploaded file but its pixels.
func processLogo(file []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(file))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > logoMaxSide || cfg.Height > logoMaxSide {
		return nil, errLogoFormat
	}
	img, _, err := image.Decode(bytes.NewReader(file))
	if err != nil {
		return nil, errLogoFormat
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	x, y := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	square := image.Rect(x, y, x+side, y+side)
	out := image.NewNRGBA(image.Rect(0, 0, logoSize, logoSize))
	draw.CatmullRom.Scale(out, out.Bounds(), img, square, draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// logoData puts a saved logo in a page as a data URL, for logos only the captain and organizers may see.
func logoData(pngFile []byte) template.URL {
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(pngFile))
}

// readUpload reads the form's «logo» file, refusing one over logoMaxBytes.
func readUpload(c fiber.Ctx) ([]byte, error) {
	header, err := c.FormFile("logo")
	if err != nil {
		return nil, errLogoFormat
	}
	if header.Size > logoMaxBytes {
		return nil, errLogoSize
	}
	f, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	file, err := io.ReadAll(io.LimitReader(f, logoMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(file) > logoMaxBytes {
		return nil, errLogoSize
	}
	return file, nil
}

// teamLogo takes a captain's logo upload; it waits for an organizer before anyone else sees it.
func (s *Server) teamLogo(c fiber.Ctx) error {
	player, session := s.Current(c)
	if player == nil || !s.checkCSRF(c, session) {
		return c.SendStatus(fiber.StatusForbidden)
	}
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		return err
	}
	var team models.Team
	if err := s.DB.Where("tournament_id = ? AND captain_player_id = ?", cup.ID, player.ID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return c.SendStatus(fiber.StatusForbidden) // not a captain
		}
		return err
	}

	file, err := readUpload(c)
	var logo []byte
	if err == nil {
		logo, err = processLogo(file)
	}
	if err == nil {
		err = s.DB.Transaction(func(tx *gorm.DB) error {
			var matches int64
			if err := tx.Model(&models.Match{}).Where("tournament_id = ?", team.TournamentID).Count(&matches).Error; err != nil {
				return err
			}
			if matches > 0 {
				return errLogoLocked
			}
			// The new upload replaces one still waiting and clears an earlier rejection.
			if err := tx.Where("team_id = ? AND status IN ?", team.ID, []string{models.LogoPending, models.LogoRejected}).Delete(&models.TeamLogo{}).Error; err != nil {
				return err
			}
			return tx.Create(&models.TeamLogo{TeamID: team.ID, Status: models.LogoPending, PNG: logo, UploadedBy: player.ID}).Error
		})
	}

	switch {
	case err == nil:
		log.Info().Uint("player", player.ID).Uint("team", team.ID).Msg("Team logo uploaded")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
	case errors.Is(err, errLogoFormat), errors.Is(err, errLogoSize), errors.Is(err, errLogoLocked):
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register?logo=" + err.Error() + "#team")
	}
	return err
}

// teamLogoImage serves a team's approved logo. Its address carries the approval time, so it can be cached.
func (s *Server) teamLogoImage(c fiber.Ctx) error {
	var logo models.TeamLogo
	err := s.DB.Where("team_id = ? AND status = ?", fiber.Params[uint](c, "id"), models.LogoApproved).First(&logo).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "image/png")
	c.Set(fiber.HeaderCacheControl, "public, max-age=31536000, immutable")
	return c.Send(logo.PNG)
}

var errNoPendingLogo = errors.New("no logo waiting")

// adminLogo approves or rejects a team's waiting logo, or removes its approved one.
func (s *Server) adminLogo(c fiber.Ctx) error {
	id, action := fiber.Params[uint](c, "id"), c.Params("action")
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var team models.Team
		if err := tx.First(&team, id).Error; err != nil {
			return err
		}
		var pending models.TeamLogo
		if action == "approve" || action == "reject" {
			err := tx.Where("team_id = ? AND status = ?", id, models.LogoPending).First(&pending).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNoPendingLogo
			}
			if err != nil {
				return err
			}
		}
		switch action {
		case "approve":
			if err := tx.Where("team_id = ? AND status = ?", id, models.LogoApproved).Delete(&models.TeamLogo{}).Error; err != nil {
				return err
			}
			if err := tx.Model(&pending).Update("status", models.LogoApproved).Error; err != nil {
				return err
			}
			now := s.Now()
			return tx.Model(&team).Update("logo_at", &now).Error
		case "reject":
			if err := tx.Where("team_id = ? AND status = ?", id, models.LogoRejected).Delete(&models.TeamLogo{}).Error; err != nil {
				return err
			}
			return tx.Model(&pending).Update("status", models.LogoRejected).Error
		case "remove":
			if err := tx.Where("team_id = ? AND status = ?", id, models.LogoApproved).Delete(&models.TeamLogo{}).Error; err != nil {
				return err
			}
			return tx.Model(&team).Update("logo_at", nil).Error
		}
		return fiber.ErrNotFound
	})
	switch {
	case err == nil:
		log.Info().Str("organizer", organizer(c)).Uint("team", id).Str("action", action).Msg("Team logo reviewed")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/draft#logos")
	case errors.Is(err, errNoPendingLogo):
		return c.Status(fiber.StatusConflict).SendString("Энэ багийн хүлээгдэж буй лого алга. Хуудсаа шинэчилнэ үү.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	}
	return err
}

// teamLogos are the logos waiting for the organizers and the approved ones, as the admin draft page lists them.
type teamLogos struct {
	Pending  []logoRow
	Approved []logoRow
}

type logoRow struct {
	Team draftTeam
	Data template.URL
}

func loadTeamLogos(db *gorm.DB, teams []draftTeam) (teamLogos, error) {
	var out teamLogos
	if len(teams) == 0 {
		return out, nil
	}
	byID := map[uint]draftTeam{}
	ids := make([]uint, 0, len(teams))
	for _, t := range teams {
		byID[t.ID] = t
		ids = append(ids, t.ID)
	}
	var logos []models.TeamLogo
	if err := db.Where("team_id IN ? AND status IN ?", ids, []string{models.LogoPending, models.LogoApproved}).Order("updated_at, id").Find(&logos).Error; err != nil {
		return out, err
	}
	for _, l := range logos {
		row := logoRow{Team: byID[l.TeamID], Data: logoData(l.PNG)}
		if l.Status == models.LogoPending {
			out.Pending = append(out.Pending, row)
		} else {
			out.Approved = append(out.Approved, row)
		}
	}
	return out, nil
}

// captainLogo is what a captain's page shows about their own upload: the logo waiting for approval, or that
// the last one was rejected.
func captainLogo(db *gorm.DB, teamID uint) (pending template.URL, rejected bool, err error) {
	var logos []models.TeamLogo
	if err := db.Where("team_id = ? AND status IN ?", teamID, []string{models.LogoPending, models.LogoRejected}).Find(&logos).Error; err != nil {
		return "", false, err
	}
	for _, l := range logos {
		if l.Status == models.LogoPending {
			pending = logoData(l.PNG)
		} else {
			rejected = true
		}
	}
	return pending, rejected && pending == "", nil
}
