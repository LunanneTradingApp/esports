package handlers

import (
	"html/template"
	"regexp"
	"slices"
	"strings"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// The match room's «Сервер бэлэн» card, as FACEIT's: once a match's veto is done, its players get a Connect
// button that starts the game on the cup's server, and the console line to copy when the button does not work.

var (
	// serverAddress is host:port; nothing that could end the console line or the link.
	serverAddress = regexp.MustCompile(`^[A-Za-z0-9.-]+:[0-9]{2,5}$`)
	// serverPassword keeps to letters, digits and . _ -, which the console line and the steam:// link carry as
	// they are.
	serverPassword = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)
)

// connectInfo is how a match's player joins the server.
type connectInfo struct {
	Address string
	Line    string       // the console line: connect host:port; password …
	Steam   template.URL // steam://connect/host:port/password, which starts CS2 on the server
	Secret  bool         // the line carries a password, so the page writes it hidden
	// Waiting: the veto is done but the server still holds an earlier match; the card says so and carries
	// neither address nor password, since joining now would only get the player kicked.
	Waiting bool
	// Relay is the same server through the relay, offered under the Connect button for a high ping; nil when
	// the organizer set none.
	Relay *connectInfo
}

// newConnect is the card for the cup's server; nil while no server is set.
func newConnect(cup models.Tournament) *connectInfo {
	if cup.ServerAddress == "" {
		return nil
	}
	c := joinAt(cup.ServerAddress, cup.ServerPassword)
	if cup.RelayAddress != "" {
		c.Relay = joinAt(cup.RelayAddress, cup.ServerPassword)
	}
	return c
}

// joinAt is the Connect link and console line for one address of the server.
func joinAt(address, password string) *connectInfo {
	c := &connectInfo{Address: address, Line: "connect " + address, Steam: template.URL("steam://connect/" + address)}
	if password != "" {
		c.Line += "; password " + password
		c.Steam += template.URL("/" + password)
		c.Secret = true
	}
	return c
}

// connectFor is the card viewer sees on match m: only the match's two teams and the organizers, from the veto's
// end until the match is decided. Until the organizer loads the match on the server it only says to wait.
func (s *Server) connectFor(cup models.Tournament, m *matchView, viewer *models.Player) *connectInfo {
	if viewer == nil || m.Status != models.MatchReady || m.Veto == nil || !(m.Veto.Done || m.Veto.Served) {
		return nil
	}
	plays := func(t *bracketTeam) bool {
		return t != nil && slices.ContainsFunc(t.Members, func(d draftMember) bool { return d.PlayerID == viewer.ID })
	}
	if !plays(m.Team1) && !plays(m.Team2) && !s.Admins[viewer.DiscordID] {
		return nil
	}
	c := newConnect(cup)
	if c != nil && !m.Veto.Served {
		return &connectInfo{Waiting: true}
	}
	return c
}

// adminServer saves the cup's server address, password and optional relay address; an empty address takes the
// card off the pages.
func (s *Server) adminServer(c fiber.Ctx) error {
	address, password := strings.TrimSpace(c.FormValue("address")), strings.TrimSpace(c.FormValue("password"))
	relay := strings.TrimSpace(c.FormValue("relay"))
	if address == "" {
		password, relay = "", ""
	} else if !serverAddress.MatchString(address) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Серверийн хаягийг host:port хэлбэрээр бичнэ үү, жишээ нь larkspur.dathost.net:26839.")
	}
	if relay != "" && !serverAddress.MatchString(relay) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Relay-ийн хаягийг host:port хэлбэрээр бичнэ үү, жишээ нь 34.92.238.152:26839.")
	}
	if !serverPassword.MatchString(password) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Нууц үг 64 хүртэл тэмдэгт, зөвхөн латин үсэг, тоо, . _ - байна.")
	}
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		return err
	}
	if err := s.DB.Model(&models.Tournament{}).Where("id = ?", cup.ID).
		Updates(map[string]any{"server_address": address, "server_password": password, "relay_address": relay}).Error; err != nil {
		return err
	}
	log.Info().Str("organizer", organizer(c)).Str("address", address).Str("relay", relay).Bool("password", password != "").Msg("Game server set")
	s.hub.notify(0)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket#server")
}
