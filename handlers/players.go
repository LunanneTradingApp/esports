package handlers

import (
	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
)

// poolRow is what the public pool shows of a player: no Discord ID, Steam or payment data.
type poolRow struct {
	Name     string // server name, else Discord username
	Username string // Discord username
	Steam    string // Steam name
	Avatar   string
	SteamURL string
	Faceit   string
	Level    *int
	Captain  bool
	Smurf    bool // found on a lower account than their level: a red SMURF tag
	Location string
	Me       bool
}

type poolPage struct {
	Players   []poolRow
	LoggedIn  bool
	Closed    bool
	DraftDone bool // the teams are made, so the page no longer tells when the draft is
}

// players lists everyone who finished registering, so players can see who they will draft with.
// A level shows only once organizers marked the player checked; an unchecked or suspect one reads as pending.
func (s *Server) players(c fiber.Ctx) error {
	var players []models.Player
	err := s.DB.Where("status = ? AND (removed_at IS NULL OR smurf)", rules.StatusCompleted).
		Order("CASE WHEN review = 'ok' THEN level END DESC NULLS LAST, paid_at, id").
		Find(&players).Error
	if err != nil {
		return err
	}

	me, _ := s.Current(c)
	page := poolPage{LoggedIn: me != nil, Closed: s.closed()}
	draft, err := loadDraft(s.DB)
	if err != nil {
		return err
	}
	page.DraftDone = draft.Done()
	for _, p := range players {
		row := poolRow{
			Name:     shownName(p.DiscordName, p.DiscordUsername),
			Username: p.DiscordUsername,
			Steam:    p.SteamName,
			Avatar:   shownAvatar(p.DiscordAvatar, p.SteamAvatar, p.DiscordID),
			SteamURL: savedSteam(&p),
			Faceit:   faceitURL(p.FaceitNick),
			Captain:  p.Captain,
			Smurf:    p.Smurf,
			Location: rules.RegionLabel(p.Abroad, p.Region, p.Country),
			Me:       me != nil && me.ID == p.ID,
		}
		if p.Review == rules.ReviewOK {
			row.Level = p.Level
		}
		page.Players = append(page.Players, row)
	}

	c.Set("Cache-Control", "no-cache")
	return s.render(c, "players", page)
}
