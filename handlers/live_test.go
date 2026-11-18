package handlers

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// recv waits a moment for one change on ch.
func recv(t *testing.T, ch chan uint) (uint, bool) {
	t.Helper()
	select {
	case id := <-ch:
		return id, true
	case <-time.After(2 * time.Second):
		return 0, false
	}
}

func TestLiveHub(t *testing.T) {
	var h liveHub
	a, b := h.subscribe(), h.subscribe()
	h.notify(7)
	if id, ok := recv(t, a); !ok || id != 7 {
		t.Fatalf("a got %d %v", id, ok)
	}
	if id, ok := recv(t, b); !ok || id != 7 {
		t.Fatalf("b got %d %v", id, ok)
	}
	h.unsubscribe(a)
	h.notify(8)
	h.notify(9) // a slow page misses a change rather than blocking the sender
	if _, ok := recv(t, b); !ok {
		t.Fatal("b missed the change")
	}
}

func TestVetoMoveNotifies(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	_, cookie, csrf := ts.captain(t, m, 1)
	ch := ts.hub.subscribe()
	defer ts.hub.unsubscribe(ch)
	ts.ban(t, m.ID, cookie, csrf, 0, "first")
	if id, ok := recv(t, ch); !ok || id != m.ID {
		t.Fatalf("no change for the match: %d %v", id, ok)
	}
}

func TestMatchzyEventNotifies(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ch := ts.hub.subscribe()
	defer ts.hub.unsubscribe(ch)
	ts.event(t, token, map[string]any{"event": "series_start", "matchid": m.ID, "num_maps": 1, "team1": map[string]any{"name": "a"}, "team2": map[string]any{"name": "b"}})
	if id, ok := recv(t, ch); !ok || id != m.ID {
		t.Fatalf("no change for the match: %d %v", id, ok)
	}
}

// The watcher notices changes nobody announced (a deadline's random steps, an organizer's edit).
func TestLiveWatch(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ch := ts.hub.subscribe()
	defer ts.hub.unsubscribe(ch)
	var last string
	ts.checkLive(&last) // the first look only remembers
	select {
	case <-ch:
		t.Fatal("notified on the first look")
	default:
	}
	ts.checkLive(&last)
	select {
	case <-ch:
		t.Fatal("notified without a change")
	default:
	}
	ts.moves(t, m.ID, 0, bo1Bans[0])
	ts.checkLive(&last)
	if id, ok := recv(t, ch); !ok || id != 0 {
		t.Fatalf("watcher: %d %v", id, ok)
	}
}

// A page's stream: a comment to open it, then an event for each change to its match (or to anything).
func TestLiveStream(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go ts.app.Listener(ln)
	defer ts.app.ShutdownWithTimeout(time.Second)
	res, err := http.Get(fmt.Sprintf("http://%s/live?match=%d", ln.Addr(), m.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	waitFor := func(want string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream closed before %q", want)
				}
				if l == want {
					return
				}
			case <-deadline:
				t.Fatalf("no %q", want)
			}
		}
	}
	waitFor(": open")
	time.Sleep(50 * time.Millisecond) // the handler subscribes before it writes; give the hub a moment
	ts.hub.notify(m.ID + 1)           // another match: not sent
	ts.hub.notify(m.ID)
	waitFor(fmt.Sprintf("data: %d", m.ID))
}

// htmx posts get the board back in place of a redirect, so the page swaps without reloading.
func TestVetoCaptainPostHtmx(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	_, cookie, csrf := ts.captain(t, m, 1)
	post := func(n int, choice string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://localhost/matches/%d/veto", m.ID),
			strings.NewReader(url.Values{"csrf": {csrf}, "n": {fmt.Sprint(n)}, "choice": {choice}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(cookie)
		return ts.do(t, req)
	}
	ts.moves(t, m.ID, 0, bo1Bans[0]) // the higher seed's order choice
	res := post(1, "de_ancient")
	page := body(t, res)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, `id="mboard"`) || !strings.Contains(page, "Хассан") {
		t.Fatalf("htmx ban: %d\n%s", res.StatusCode, page)
	}
	if res := post(1, "de_anubis"); res.StatusCode != http.StatusOK || !strings.Contains(body(t, res), `id="mboard"`) {
		t.Fatalf("htmx stale step: %d", res.StatusCode)
	}
}
