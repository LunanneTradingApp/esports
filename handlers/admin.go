package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const organizerKey = "organizer"

var errConflict = errors.New("conflict")

const tabAll = "all"

// paymentTabs are the payment list filters, in display order; the first is the default.
var paymentTabs = []paymentTab{
	{Key: models.PaymentReview, Label: "Танигдаагүй гүйлгээ"},
	{Key: models.PaymentIgnored, Label: "Бусад орлого"},
	{Key: models.PaymentMatched, Label: "Таарсан"},
	{Key: models.PaymentResolved, Label: "Шийдсэн"},
	{Key: tabAll, Label: "Бүгд"},
}

type paymentTab struct {
	Key, Label string
	Count      int64
}

// paymentRow is a payment with the username of the player it is linked to, if any.
type paymentRow struct {
	models.Payment
	Player string
}

// paymentTabKey returns key if it names a tab, else the default tab.
func paymentTabKey(key string) string {
	for _, tab := range paymentTabs {
		if tab.Key == key {
			return key
		}
	}
	return paymentTabs[0].Key
}

// actionable reports whether organizers may still link or resolve a payment in this state.
func actionable(state string) bool {
	return state == models.PaymentReview || state == models.PaymentIgnored
}

type adminPage struct {
	CSRF     string
	Q        string
	Status   string
	Players  []models.Player
	Unpaid   []models.Player
	Pay      string
	Tabs     []paymentTab
	Queue    []paymentRow
	Regions  []rules.Region
	Statuses []string
	Rank     string
	Ranks    []paymentTab
	Summary  rankSummary
	Levels   []int
	// Closed, CloseAt and CloseInput describe when registration closes: for reading, and for the form.
	Closed              bool
	CloseAt, CloseInput string
}

func (s *Server) adminRoutes(app *fiber.App) {
	admin := app.Group("/admin", s.requireAdmin)
	admin.Get("/", s.adminHome)
	admin.Post("/registration", s.adminRegistration)
	admin.Post("/payments/:id/link", s.adminLink)
	admin.Post("/payments/:id/resolve", s.adminResolve)
	admin.Post("/players/:id/override", s.adminOverride)
	admin.Post("/players/:id/details", s.adminDetails)
	admin.Post("/players/:id/paid", s.adminMarkPaid)
	admin.Post("/players/:id/rank", s.adminRank)
	admin.Get("/players.csv", s.adminExport)
	admin.Get("/draft", s.adminDraft)
	admin.Post("/draft/captains", s.adminDraftCaptains)
	admin.Post("/draft/pick", s.adminDraftPick)
	admin.Post("/draft/undo", s.adminDraftUndo)
	admin.Post("/draft/spin", s.adminDraftSpin)
	admin.Post("/teams/lock", s.adminTeamsLock)
	admin.Post("/teams/:id/name", s.adminTeamName)
	admin.Post("/teams/:id/logo/:action", s.adminLogo)
	admin.Post("/teams/:id/remove", s.adminRosterRemove)
	admin.Post("/teams/:id/add", s.adminRosterAdd)
	admin.Post("/players/:id/restore", s.adminRosterRestore)
	admin.Post("/players/:id/smurf", s.adminSmurf)
	admin.Get("/bracket", s.adminBracket)
	admin.Post("/bracket/create", s.adminBracketCreate)
	admin.Post("/bracket/playoff", s.adminBracketPlayoff)
	admin.Post("/bracket/playoff/reset", s.adminBracketPlayoffReset)
	admin.Post("/bracket/chance", s.adminBracketChance)
	admin.Post("/bracket/chance/reset", s.adminBracketChanceReset)
	admin.Post("/bracket/reset", s.adminBracketReset)
	admin.Post("/bracket/slots", s.adminSlotTimes)
	admin.Post("/bracket/shift", s.adminShift)
	admin.Post("/live/token", s.adminLiveToken)
	admin.Post("/live/server", s.adminServer)
	admin.Post("/live/voice", s.adminVoice)
	admin.Post("/live/stream", s.adminStream)
	admin.Post("/matches/:id/result", s.adminMatchResult)
	admin.Post("/matches/:id/clear", s.adminMatchClear)
	admin.Post("/matches/:id/schedule", s.adminMatchSchedule)
	admin.Post("/matches/:id/veto", s.adminVeto)
	admin.Post("/matches/:id/veto/reset", s.adminVetoRestart)
}

func (s *Server) requireAdmin(c fiber.Ctx) error {
	player, session := s.Current(c)
	if player == nil || !s.Admins[player.DiscordID] {
		return c.SendStatus(fiber.StatusNotFound)
	}
	if c.Method() == fiber.MethodPost && !s.checkCSRF(c, session) {
		return c.SendStatus(fiber.StatusForbidden)
	}
	c.Locals(organizerKey, player.DiscordID)
	c.Locals("csrf", session.CSRFToken)
	return c.Next()
}

func organizer(c fiber.Ctx) string {
	id, _ := c.Locals(organizerKey).(string)
	return id
}

func (s *Server) adminHome(c fiber.Ctx) error {
	csrf, _ := c.Locals("csrf").(string)
	page := adminPage{
		CSRF:     csrf,
		Q:        strings.TrimSpace(c.Query("q")),
		Status:   c.Query("status"),
		Pay:      paymentTabKey(c.Query("pay")),
		Regions:  rules.Regions,
		Statuses: []string{rules.StatusIneligible, rules.StatusEligible, rules.StatusPaid, rules.StatusCompleted},
		Rank:     c.Query("rank"),
		Ranks:    rankFilters,
	}
	closeAt := s.closeAt()
	page.Closed = !s.Now().Before(closeAt)
	page.CloseAt = rules.CloseText(closeAt)
	page.CloseInput = closeAt.In(rules.Zone).Format("2006-01-02T15:04")
	for level := rules.LevelMax; level >= rules.LevelMin; level-- {
		page.Levels = append(page.Levels, level)
	}

	query := s.DB.Order("id DESC")

	if page.Q != "" {
		like := "%" + page.Q + "%"
		query = query.Where("discord_username LIKE ? OR discord_id = ? OR pay_code = ?", like, page.Q, strings.ToUpper(page.Q))
	}

	if page.Status != "" {
		query = query.Where("status = ?", page.Status)
	}

	query = filterRank(query, page.Rank)

	if err := query.Find(&page.Players).Error; err != nil {
		return err
	}

	var err error
	if page.Summary, err = s.rankSummary(); err != nil {
		return err
	}

	if err := s.DB.Where("status NOT IN ?", []string{rules.StatusPaid, rules.StatusCompleted}).Order("discord_username").Find(&page.Unpaid).Error; err != nil {
		return err
	}

	var counts []struct {
		State string
		N     int64
	}
	if err := s.DB.Model(&models.Payment{}).Select("state, count(*) AS n").Group("state").Scan(&counts).Error; err != nil {
		return err
	}
	for _, tab := range paymentTabs {
		for _, c := range counts {
			if tab.Key == tabAll || tab.Key == c.State {
				tab.Count += c.N
			}
		}
		page.Tabs = append(page.Tabs, tab)
	}

	payments := s.DB.Table("payments").
		Select("payments.*, players.discord_username AS player").
		Joins("LEFT JOIN players ON players.id = payments.player_id")
	switch page.Pay {
	case tabAll:
		payments = payments.Order("payments.bank_time DESC")
	case models.PaymentReview:
		// The review queue is worked oldest first.
		payments = payments.Where("payments.state = ?", page.Pay).Order("payments.bank_time")
	default:
		payments = payments.Where("payments.state = ?", page.Pay).Order("payments.bank_time DESC")
	}
	if err := payments.Scan(&page.Queue).Error; err != nil {
		return err
	}

	return s.render(c, "admin", page)
}

func (s *Server) adminLink(c fiber.Ctx) error {
	id, playerID := fiber.Params[uint](c, "id"), parseID(c.FormValue("player_id"))
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var payment models.Payment
		if err := tx.First(&payment, id).Error; err != nil {
			return err
		}
		var player models.Player
		if err := tx.First(&player, playerID).Error; err != nil {
			return err
		}
		if !actionable(payment.State) || player.Status == rules.StatusPaid || player.Status == rules.StatusCompleted {
			return errConflict
		}
		updates := map[string]any{"state": models.PaymentMatched, "player_id": player.ID, "resolved_by": organizer(c)}
		if err := tx.Model(&payment).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Model(&player).Updates(map[string]any{"status": rules.StatusPaid, "paid_at": payment.BankTime}).Error
	})

	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("payment", id).Uint("player", playerID).Msg("Payment linked")
	}

	return s.adminResult(c, err)
}

func (s *Server) adminResolve(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	note := strings.TrimSpace(c.FormValue("note"))

	if note == "" {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тайлбар бичнэ үү.")
	}

	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var payment models.Payment
		if err := tx.First(&payment, id).Error; err != nil {
			return err
		}
		if !actionable(payment.State) {
			return errConflict
		}
		return tx.Model(&payment).Updates(map[string]any{"state": models.PaymentResolved, "resolved_by": organizer(c), "resolved_note": note}).Error
	})

	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("payment", id).Msg("Payment resolved")
	}

	return s.adminResult(c, err)
}

func (s *Server) adminOverride(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var player models.Player
		if err := tx.First(&player, id).Error; err != nil {
			return err
		}
		player.EligibilityOverride = true
		if err := assignStatus(&player, s.Now()); err != nil {
			return err
		}
		return tx.Save(&player).Error
	})

	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("player", id).Msg("Eligibility overridden")
	}

	return s.adminResult(c, err)
}

func (s *Server) adminDetails(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	form := detailsFrom(c)
	form.SteamURL = rules.NormalizeSteamURL(c.FormValue("steam_url")) // organizers still type it

	if errs := rules.ValidateDetails(form); len(errs) > 0 {
		return c.Status(fiber.StatusUnprocessableEntity).SendString(firstMessage(errs))
	}

	var player models.Player
	if err := s.DB.First(&player, id).Error; err != nil {
		return s.adminResult(c, err)
	}
	err := s.DB.Model(&player).Updates(detailsUpdates(form)).Error

	if isUnique(err) {
		return c.Status(fiber.StatusConflict).SendString("Энэ Steam хаягаар өөр тоглогч бүртгүүлсэн байна.")
	}

	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("player", id).Msg("Player details edited")
		go s.refreshSteamPlayer(id) // the Steam URL may have changed
	}

	return s.adminResult(c, err)
}

// adminMarkPaid covers payments that never reach the queue, such as a transfer
// that fell out of the bank's window, and leaves a record of who did it.
func (s *Server) adminMarkPaid(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	note := strings.TrimSpace(c.FormValue("note"))

	if note == "" {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тайлбар бичнэ үү.")
	}

	now := s.Now()
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var player models.Player
		if err := tx.First(&player, id).Error; err != nil {
			return err
		}
		if player.Status == rules.StatusPaid || player.Status == rules.StatusCompleted {
			return errConflict
		}
		record := models.Payment{
			UID:          fmt.Sprintf("manual-%d", player.ID),
			Amount:       rules.Fee,
			BankTime:     now,
			PlayerID:     &player.ID,
			State:        models.PaymentResolved,
			ResolvedBy:   organizer(c),
			ResolvedNote: note,
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		return tx.Model(&player).Updates(map[string]any{"status": rules.StatusPaid, "paid_at": now}).Error
	})

	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("player", id).Str("note", note).Msg("Player marked paid")
	}

	return s.adminResult(c, err)
}

func (s *Server) adminResult(c fiber.Ctx, err error) error {
	switch {
	case err == nil:
		go s.GrantDraftRoles() // an admin may have just marked someone paid
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin?pay=" + paymentTabKey(c.FormValue("pay")))
	case errors.Is(err, errConflict):
		return c.Status(fiber.StatusConflict).SendString("Энэ үйлдлийг хийх боломжгүй. Хуудсаа шинэчилнэ үү.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	}

	return err
}

func parseID(s string) uint {
	id, _ := strconv.ParseUint(s, 10, 64)
	return uint(id)
}

func firstMessage(errs map[string]string) string {
	for _, field := range []string{"SteamURL", "Region", "Country"} {
		if msg := errs[field]; msg != "" {
			return msg
		}
	}

	return "Мэдээлэл буруу байна."
}
