package handlers

import (
	"fmt"
	"html/template"
	"regexp"
	"slices"
	"strings"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// Each team has a private voice channel on the LUNANNE Discord server, made by the organizers; a match's
// players get a button to their own team's on the match page.

// voiceLink is a Discord channel link, as the app's «Copy Link» gives it.
var voiceLink = regexp.MustCompile(`^https://(?:ptb\.|canary\.)?discord(?:app)?\.com/channels/[0-9]+/[0-9]+$`)

// teamVoice is one team's voice button.
type teamVoice struct {
	ID   uint
	Team string
	URL  string       // the channel on Discord's website
	App  template.URL // the same channel in the Discord app (discord://-/channels/…), which a web link does not open
}

// voiceApp is a channel link as the Discord app opens it.
func voiceApp(link string) template.URL {
	if _, path, ok := strings.Cut(link, "/channels/"); ok {
		return template.URL("discord://-/channels/" + path)
	}
	return ""
}

// voicesFor are the voice buttons viewer sees on match m: their own team's, or both teams' for an organizer;
// none for anyone else, or once the match is decided.
func (s *Server) voicesFor(m *matchView, viewer *models.Player) ([]teamVoice, error) {
	if viewer == nil || m.Status != models.MatchReady || m.Team1 == nil || m.Team2 == nil {
		return nil, nil
	}
	admin := s.Admins[viewer.DiscordID]
	var ids []uint
	for _, t := range []*bracketTeam{m.Team1, m.Team2} {
		if admin || slices.ContainsFunc(t.Members, func(d draftMember) bool { return d.PlayerID == viewer.ID }) {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var teams []models.Team
	if err := s.DB.Where("id IN ? AND voice_url <> ''", ids).Find(&teams).Error; err != nil {
		return nil, err
	}
	var out []teamVoice
	for _, t := range []*bracketTeam{m.Team1, m.Team2} {
		for _, row := range teams {
			if row.ID == t.ID {
				out = append(out, teamVoice{ID: t.ID, Team: t.Label, URL: row.VoiceURL, App: voiceApp(row.VoiceURL)})
			}
		}
	}
	return out, nil
}

// adminVoice saves the voice links of the teams the form names (voice_<team ID>); an empty field clears one.
// Nothing is saved when any link is not a Discord channel.
func (s *Server) adminVoice(c fiber.Ctx) error {
	b, err := loadBracket(s.DB)
	if err != nil {
		return err
	}
	links := map[uint]string{}
	for _, t := range b.Seeded {
		field := fmt.Sprintf("voice_%d", t.ID)
		if !c.Request().PostArgs().Has(field) {
			continue
		}
		link := strings.TrimSpace(c.FormValue(field))
		if link != "" && !voiceLink.MatchString(link) {
			return c.Status(fiber.StatusUnprocessableEntity).SendString(t.Label + ": Discord дээр voice суваг дээр right-click › Copy Link хийж гарсан холбоосыг тавина уу (https://discord.com/channels/…).")
		}
		links[t.ID] = link
	}
	for id, link := range links {
		if err := s.DB.Model(&models.Team{}).Where("id = ?", id).Update("voice_url", link).Error; err != nil {
			return err
		}
	}
	log.Info().Str("organizer", organizer(c)).Int("teams", len(links)).Msg("Team voice links saved")
	s.hub.notify(0)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket#voice")
}

// teamVoices are the cup's teams with their voice links, for the admin form, in the bracket's order.
func (s *Server) teamVoices(b bracketState) ([]teamVoice, error) {
	var rows []models.Team
	if err := s.DB.Where("tournament_id = ?", b.Tournament.ID).Find(&rows).Error; err != nil {
		return nil, err
	}
	by := map[uint]string{}
	for _, r := range rows {
		by[r.ID] = r.VoiceURL
	}
	var out []teamVoice
	for _, t := range b.Seeded {
		out = append(out, teamVoice{ID: t.ID, Team: t.Label, URL: by[t.ID]})
	}
	return out, nil
}
