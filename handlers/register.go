package handlers

import (
	"fmt"
	"html/template"
	"slices"
	"strconv"
	"strings"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

type registerPage struct {
	Step                        string
	Player                      *models.Player
	CSRF                        string
	BankName                    string
	BankPrefix                  string
	BankAccount                 string
	Regions                     []rules.Region
	Other                       string
	DraftChannel, DraftEventURL string
	Form                        rules.Details
	Errors                      map[string]string
	RoleRequired                bool
	MonthsRequired              bool
	// CloseAt is when registration closes, as rules.CloseText writes it.
	CloseAt string
	// Team is the player's drafted team, once the draft placed them; captains can name it.
	Team      *draftTeam
	Captain   bool
	TeamError string
	// LogoPending is the captain's uploaded logo waiting for an organizer; LogoRejected says the last upload
	// was turned down; LogoError is the message for an upload that failed.
	LogoPending  template.URL
	LogoRejected bool
	LogoError    string
	// TeamLocked is set once an organizer locks the teams: the captain's name and logo forms give way to a note.
	TeamLocked bool
	// AfterDraft is set once the draft is over: the page is about the team and its matches, or, for a
	// player left without a team, about being a reserve.
	AfterDraft bool
	// Removed is set for a player an organizer took out of the cup after the draft: no team, and not a reserve.
	Removed bool
	// BracketMade, TeamMatches, TeamPlace and TeamOut follow the player's team through the cup: TeamOut once
	// it can play no more, TeamPlace the place it has or shares when that is known.
	BracketMade bool
	TeamMatches []matchView
	TeamPlace   string
	TeamOut     bool
	TeamNote    string // what comes next for a team that lost but is not out
}

// teamNote tells a team that lost a match but is not out what comes next: after round 1 of the
// second-chance format, the losers' ranking and then either the quarter-finals or the second chance; after
// a semi-final with a third-place match, that match. "" for every other team.
func teamNote(b bracketState, team uint) string {
	ms := teamMatches(b, team)
	if len(ms) == 0 {
		return ""
	}
	var rank int
	for _, t := range b.Seeded {
		if t.ID == team {
			rank = t.ChanceRank
		}
	}
	last := ms[len(ms)-1]
	lost := last.Status == models.MatchDone && last.WinnerTeamID != nil && *last.WinnerTeamID != team
	switch {
	case last.Stage == models.StageOpening && lost && rank == 0:
		return "Танай баг 1-р тойрогт хожигдсон ч хасагдаагүй. Хожигдогчдын эрэмбэ гарахыг хүлээнэ үү: 1-р байр шөвгийн 8-д шууд гарна, 2–5-р байр 2-р боломжид тоглоно."
	case last.Stage == models.StageOpening && lost && rank == 1:
		return "Танай баг хожигдогчдын эрэмбэд 1-р байр авч шөвгийн 8-д шууд гарлаа. Хуваарь гармагц энд харагдана."
	case last.Stage == models.StageChance && last.Status != models.MatchDone && rank > 0:
		return fmt.Sprintf("Танай баг хожигдогчдын эрэмбэд %d-р байр авч 2-р боломжид тоглоно. Хожвол шөвгийн 8-д гарна.", rank)
	case last.Stage == models.StageThird && last.Status != models.MatchDone,
		last.Stage == models.StagePlayoff && lost && last.LoserMatchID != nil:
		return "Танай баг хагас шигшээд хожигдсон ч 3-р байрын төлөө тоглоно."
	}
	return ""
}

// teamStanding says where the team stands: its final place once placings are out; before that, whether it
// is out of the cup and the place it shares if known (5–8 for a quarter-final loss, 9–10 for a second-chance
// loss), or a place it already holds (2 for the final's loser, 3 and 4 from the third-place match). A round-1
// loss in the second-chance format, a group loss and a semi-final loss with a third-place match to come are
// not out.
func teamStanding(b bracketState, team uint) (place string, out bool) {
	for _, p := range b.Placements {
		if p.Team != nil && p.Team.ID == team {
			return p.Place, false
		}
	}
	span := func(from, to int) string {
		if from == to {
			return strconv.Itoa(from)
		}
		return fmt.Sprintf("%d–%d", from, to)
	}
	lost := func(m matchView) bool {
		return m.Status == models.MatchDone && m.WinnerTeamID != nil && *m.WinnerTeamID != team
	}
	for _, m := range teamMatches(b, team) {
		switch {
		case m.Stage == models.StageThird && m.Status == models.MatchDone:
			if lost(m) {
				return "4", false
			}
			return "3", false
		case !lost(m) || m.Stage == models.StageOpening || m.Stage == models.StageGroup || m.LoserMatchID != nil:
			continue
		case m.Stage == models.StageChance:
			// The quarter-finals hold eight teams; the second-chance losers come after them.
			return span(9, 8+len(b.Chance)), true
		case m.Stage == models.StagePlayoff:
			for r, round := range b.Playoff {
				if !slices.ContainsFunc(round.Matches, func(x matchView) bool { return x.ID == m.ID }) {
					continue
				}
				if r == len(b.Playoff)-1 {
					return "2", false
				}
				played := 0
				for _, x := range round.Matches {
					if x.Status != models.MatchBye {
						played++
					}
				}
				return span(len(round.Matches)+1, len(round.Matches)+played), true
			}
		}
	}
	// Groups done and the playoff made without the team: out, its place given with the placings.
	if len(b.Groups) > 0 && len(b.Playoff) > 0 {
		in := false
		for _, r := range b.Playoff {
			for _, m := range r.Matches {
				in = in || (m.Team1ID != nil && *m.Team1ID == team) || (m.Team2ID != nil && *m.Team2ID == team)
			}
		}
		if !in {
			return "", true
		}
	}
	return "", false
}

// teamMatches lists the team's matches in the order they are played, byes left out.
func teamMatches(b bracketState, team uint) []matchView {
	all := slices.Clone(b.Opening)
	all = append(all, b.Chance...)
	for _, g := range b.Groups {
		all = append(all, g.Matches...)
	}
	for _, r := range b.Playoff {
		all = append(all, r.Matches...)
	}
	if b.Third != nil {
		all = append(all, *b.Third)
	}
	var out []matchView
	for _, m := range all {
		plays := (m.Team1ID != nil && *m.Team1ID == team) || (m.Team2ID != nil && *m.Team2ID == team)
		if plays && m.Status != models.MatchBye {
			out = append(out, m)
		}
	}
	return out
}

func (s *Server) step(p *models.Player) string {
	if p.Status == rules.StatusPaid || p.Status == rules.StatusCompleted {
		return p.Status
	}

	if s.Now().Before(rules.Open) && !s.Admins[p.DiscordID] {
		return "notopen"
	}

	if s.closed() {
		return "closed"
	}

	return p.Status
}

func (s *Server) registerPage(p *models.Player, session *models.Session) registerPage {
	prefix, account := splitAccount(s.BankNumber)
	return registerPage{
		Step:           s.step(p),
		RoleRequired:   rules.RoleRequired,
		MonthsRequired: rules.MonthsRequired,
		CloseAt:        rules.CloseText(s.closeAt()),
		Player:         p,
		CSRF:           session.CSRFToken,
		BankName:       s.BankName,
		BankPrefix:     prefix,
		BankAccount:    account,
		Regions:        rules.Regions,
		Other:          rules.RegionOther,
		DraftChannel:   rules.DraftChannel,
		DraftEventURL:  rules.DraftEventURL,
	}
}

// splitAccount separates the 10-digit account people type from the IBAN prefix before it.
func splitAccount(iban string) (prefix, account string) {
	digits := 0
	for i := len(iban) - 1; i >= 0; i-- {
		if iban[i] >= '0' && iban[i] <= '9' {
			if digits++; digits == 10 {
				return strings.TrimSpace(iban[:i]), iban[i:]
			}
		}
	}

	return "", iban
}

func (s *Server) register(c fiber.Ctx) error {
	player, session := s.Current(c)
	if player == nil {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/discord")
	}

	page := s.registerPage(player, session)
	page.Form.SteamURL = savedSteam(player)
	if msg, ok := steamErrors[c.Query("steam")]; ok {
		page.Errors = map[string]string{"SteamURL": msg}
	}
	if page.Step == "completed" {
		team, err := myTeam(s.DB, player.ID)
		if err != nil {
			return err
		}
		page.Team = team
		page.Captain = team != nil && team.CaptainPlayerID == player.ID
		page.TeamError = teamNameErrors[c.Query("team")]
		if page.Captain {
			if page.LogoPending, page.LogoRejected, err = captainLogo(s.DB, team.ID); err != nil {
				return err
			}
			if page.TeamLocked, err = teamsLocked(s.DB, team.TournamentID); err != nil {
				return err
			}
			page.LogoError = logoErrors[c.Query("logo")]
		}
		draft, err := loadDraft(s.DB)
		if err != nil {
			return err
		}
		page.AfterDraft = draft.Done()
		page.Removed = team == nil && player.RemovedAt != nil
		if page.AfterDraft && team != nil {
			b, err := loadBracket(s.DB)
			if err != nil {
				return err
			}
			page.BracketMade = b.Matches > 0
			page.TeamMatches = teamMatches(b, team.ID)
			page.TeamPlace, page.TeamOut = teamStanding(b, team.ID)
			if !page.TeamOut && page.TeamPlace == "" {
				page.TeamNote = teamNote(b, team.ID)
			}
		}
	}
	return s.render(c, "register", page)
}

func (s *Server) registerStatus(c fiber.Ctx) error {
	player, _ := s.Current(c)
	if player == nil {
		c.Set("HX-Redirect", "/auth/discord")
		return c.SendStatus(fiber.StatusOK)
	}

	if player.Status == rules.StatusEligible {
		return s.render(c, "paywait", nil)
	}

	c.Set("HX-Refresh", "true")

	return c.SendStatus(fiber.StatusOK)
}

func (s *Server) registerDetails(c fiber.Ctx) error {
	player, session := s.Current(c)
	if player == nil || !s.checkCSRF(c, session) || player.Status != rules.StatusPaid {
		return c.SendStatus(fiber.StatusForbidden)
	}

	form := detailsFrom(c)
	form.SteamURL = savedSteam(player) // only the URL Steam login verified counts
	if errs := rules.ValidateDetails(form); len(errs) > 0 {
		if _, ok := errs["SteamURL"]; ok {
			errs["SteamURL"] = "Эхлээд Steam-ээр нэвтэрнэ үү."
		}
		return s.detailsFailed(c, player, session, form, errs)
	}

	result := s.DB.Model(&models.Player{}).
		Where("id = ? AND status = ?", player.ID, rules.StatusPaid).
		Updates(withStatus(detailsUpdates(form), rules.StatusCompleted))

	if isUnique(result.Error) {
		log.Warn().Str("discord_id", player.DiscordID).Str("steam_url", form.SteamURL).Msg("Steam URL already registered")
		return s.detailsFailed(c, player, session, form, map[string]string{"SteamURL": "Энэ Steam хаягаар өөр тоглогч бүртгүүлсэн байна."})
	}

	if result.Error != nil {
		return result.Error
	}

	return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
}

func (s *Server) detailsFailed(c fiber.Ctx, p *models.Player, session *models.Session, form rules.Details, errs map[string]string) error {
	page := s.registerPage(p, session)
	page.Form = form
	page.Errors = errs

	c.Status(fiber.StatusUnprocessableEntity)

	return s.render(c, "register", page)
}

var steamErrors = map[string]string{
	"failed": "Steam-ээр нэвтэрч чадсангүй. Дахин оролдоно уу.",
	"taken":  "Энэ Steam хаягаар өөр тоглогч бүртгүүлсэн байна.",
}

func savedSteam(p *models.Player) string {
	if p.SteamURL == nil {
		return ""
	}
	return *p.SteamURL
}

func detailsFrom(c fiber.Ctx) rules.Details {
	form := rules.Details{Abroad: c.FormValue("abroad") == "1"}

	if form.Abroad {
		form.Region = c.FormValue("region")
	}

	if form.Region == rules.RegionOther {
		form.Country = strings.TrimSpace(c.FormValue("country"))
	}

	return form
}

func withStatus(fields map[string]any, status string) map[string]any {
	fields["status"] = status
	return fields
}

func detailsUpdates(form rules.Details) map[string]any {
	return map[string]any{
		"steam_url": form.SteamURL,
		"abroad":    form.Abroad,
		"region":    form.Region,
		"country":   form.Country,
	}
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
