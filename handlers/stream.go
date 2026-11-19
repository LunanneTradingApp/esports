package handlers

import (
	"html/template"
	"net/url"
	"regexp"
	"strings"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// The cup's YouTube stream, as HLTV shows a match's streams beside its live feed: one setting for the whole
// cup (one server, one broadcast), embedded on a match's page while that match is live.

var (
	youtubeVideo   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	youtubeChannel = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
)

// streamEmbed is the embed address for a pasted YouTube link (watch, youtu.be, live, embed) or a channel ID,
// built from the ID alone: ("", true) for nothing, ("", false) for anything that is not YouTube.
func streamEmbed(raw string) (template.URL, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	const opts = "autoplay=1&mute=1&playsinline=1"
	if youtubeChannel.MatchString(raw) {
		return template.URL("https://www.youtube.com/embed/live_stream?channel=" + raw + "&" + opts), true
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", false
	}
	var id string
	switch strings.ToLower(u.Hostname()) {
	case "youtu.be":
		id = strings.TrimPrefix(u.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		switch {
		case u.Path == "/watch":
			id = u.Query().Get("v")
		case strings.HasPrefix(u.Path, "/live/"):
			id = strings.TrimPrefix(u.Path, "/live/")
		case strings.HasPrefix(u.Path, "/embed/"):
			id = strings.TrimPrefix(u.Path, "/embed/")
		}
	}
	if !youtubeVideo.MatchString(id) {
		return "", false
	}
	return template.URL("https://www.youtube.com/embed/" + id + "?" + opts), true
}

// streamWatch is where the Watch box sends a viewer: the video on YouTube, or the channel's live page; "" for
// nothing or anything that is not YouTube.
func streamWatch(raw string) string {
	embed, ok := streamEmbed(raw)
	if !ok || embed == "" {
		return ""
	}
	e := string(embed)
	if ch, found := strings.CutPrefix(e, "https://www.youtube.com/embed/live_stream?channel="); found {
		return "https://www.youtube.com/channel/" + strings.SplitN(ch, "&", 2)[0] + "/live"
	}
	id := strings.SplitN(strings.TrimPrefix(e, "https://www.youtube.com/embed/"), "?", 2)[0]
	return "https://www.youtube.com/watch?v=" + id
}

// adminStream saves the cup's stream link; an empty one takes the stream off the match pages.
func (s *Server) adminStream(c fiber.Ctx) error {
	stream := strings.TrimSpace(c.FormValue("stream"))
	if _, ok := streamEmbed(stream); !ok {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("YouTube-ийн холбоос (youtube.com/watch?v=…, youtu.be/…, youtube.com/live/…) эсвэл сувгийн ID (UC…) оруулна уу.")
	}
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		return err
	}
	if err := s.DB.Model(&models.Tournament{}).Where("id = ?", cup.ID).Update("stream_url", stream).Error; err != nil {
		return err
	}
	log.Info().Str("organizer", organizer(c)).Str("stream", stream).Msg("Stream set")
	s.hub.notify(0)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket#stream")
}
