package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// The stream setting takes the links a caster pastes from YouTube, with or without their tracking parameters,
// or a channel ID; the page embeds only the ID it found, so nothing else from the setting reaches the iframe.
func TestStreamEmbed(t *testing.T) {
	v := "https://www.youtube.com/embed/dQw4w9WgXcQ?autoplay=1&mute=1&playsinline=1"
	for _, in := range []string{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "youtube.com/watch?v=dQw4w9WgXcQ&t=30s",
		"https://youtu.be/dQw4w9WgXcQ?si=abc", "https://m.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.youtube.com/live/dQw4w9WgXcQ?feature=share",
		"https://www.youtube.com/embed/dQw4w9WgXcQ", " https://youtu.be/dQw4w9WgXcQ "} {
		if got, ok := streamEmbed(in); !ok || string(got) != v {
			t.Errorf("%q → %q %v", in, got, ok)
		}
	}
	ch := "UCabcdefghijklmnopqrstuv"
	if got, ok := streamEmbed(ch); !ok || string(got) != "https://www.youtube.com/embed/live_stream?channel="+ch+"&autoplay=1&mute=1&playsinline=1" {
		t.Errorf("channel → %q %v", got, ok)
	}
	if got, ok := streamEmbed(""); !ok || got != "" {
		t.Error("empty")
	}
	for _, bad := range []string{"javascript:alert(1)", "https://evil.com/watch?v=dQw4w9WgXcQ", `https://youtu.be/dQw4w9WgXc"><script>`,
		"https://www.youtube.com/@lunanne", "UCshort", "https://youtu.be/short", "https://www.youtube.com/watch?v=dQw4w9WgXcQ\"x"} {
		if _, ok := streamEmbed(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

// setStream saves the cup's stream on Admin › Live холболт.
func (ts *testServer) setStream(t *testing.T, cookie *http.Cookie, csrf, stream string) *http.Response {
	t.Helper()
	return ts.post(t, "/admin/live/stream", url.Values{"csrf": {csrf}, "stream": {stream}}, cookie)
}

// The organizer sets the stream once; a link that is not YouTube is refused and keeps what was saved; guests
// cannot set it; an empty one clears it.
func TestStreamSetting(t *testing.T) {
	ts, _, _, cookie, csrf := vetoCup(t, "1")
	if res := ts.setStream(t, cookie, csrf, " https://youtu.be/dQw4w9WgXcQ "); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d %s", res.StatusCode, body(t, res))
	}
	var cup models.Tournament
	ts.DB.First(&cup)
	if cup.StreamURL != "https://youtu.be/dQw4w9WgXcQ" {
		t.Fatalf("saved %q", cup.StreamURL)
	}
	if res := ts.setStream(t, cookie, csrf, "https://evil.com/x"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad link: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/live/stream", url.Values{"stream": {"https://youtu.be/aaaaaaaaaaa"}}, nil); res.StatusCode == http.StatusSeeOther {
		t.Fatal("a guest set the stream")
	}
	ts.DB.First(&cup)
	if cup.StreamURL != "https://youtu.be/dQw4w9WgXcQ" {
		t.Fatalf("a refused form changed it to %q", cup.StreamURL)
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `action="/admin/live/stream"`) || !strings.Contains(page, `value="https://youtu.be/dQw4w9WgXcQ"`) {
		t.Fatal("no stream form on the admin bracket")
	}
	ts.setStream(t, cookie, csrf, "")
	ts.DB.First(&cup)
	if cup.StreamURL != "" {
		t.Fatalf("not cleared: %q", cup.StreamURL)
	}
}

// Once the match goes live its page carries the stream under the score, outside the board that refreshes, so
// the video never restarts; not before, not once decided, never on the overlay, not when no stream is set.
func TestMatchPageStream(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	path := fmt.Sprintf("/matches/%d", m.ID)
	board := fmt.Sprintf("/matches/%d/board", m.ID)
	src := `src="https://www.youtube.com/embed/dQw4w9WgXcQ?autoplay=1&amp;mute=1&amp;playsinline=1"`

	ts.event(t, token, map[string]any{"event": "series_start", "matchid": m.ID, "num_maps": 1})
	ts.event(t, token, map[string]any{"event": "going_live", "matchid": m.ID, "map_number": 0})
	if page := body(t, ts.get(t, path)); strings.Contains(page, `id="mstream"`) {
		t.Fatal("a stream block with no stream set")
	}
	ts.setStream(t, cookie, csrf, "https://youtu.be/dQw4w9WgXcQ")

	page := body(t, ts.get(t, path))
	if !strings.Contains(page, `id="mstream"`) || !strings.Contains(page, "<iframe") || !strings.Contains(page, src) || !strings.Contains(page, `data-live="true"`) {
		t.Fatal("no stream on the live match page")
	}
	// The site sends no referrer; YouTube refuses an embed without one (error 153), so the frame sends the origin.
	if !strings.Contains(page, `referrerpolicy="strict-origin-when-cross-origin"`) {
		t.Fatal("the frame sends no referrer, which YouTube refuses")
	}
	if b := body(t, ts.get(t, board)); strings.Contains(b, "<iframe") || !strings.Contains(b, `data-live="true"`) {
		t.Fatal("the refreshing board carries the video, or does not say it is live")
	}
	if o := body(t, ts.get(t, path+"?obs=1")); strings.Contains(o, `id="mstream"`) || strings.Contains(o, "<iframe") {
		t.Fatal("the overlay carries the stream")
	}

	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if page := body(t, ts.get(t, path)); strings.Contains(page, "<iframe") {
		t.Fatal("the stream stays on a decided match")
	}
}

// Before the match goes live (veto, warmup, knife) the page has the empty block the script fills later.
func TestMatchPageStreamBeforeLive(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.setStream(t, cookie, csrf, "UCabcdefghijklmnopqrstuv")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": m.ID, "num_maps": 1})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if !strings.Contains(page, `id="mstream"`) || strings.Contains(page, "<iframe") || !strings.Contains(page, `data-live="false"`) {
		t.Fatal("before going live: want the empty stream block and a board that says not live")
	}
	if !strings.Contains(page, `data-src="https://www.youtube.com/embed/live_stream?channel=UCabcdefghijklmnopqrstuv&amp;autoplay=1&amp;mute=1&amp;playsinline=1"`) {
		t.Fatal("the block does not carry the embed address for the script")
	}
}
