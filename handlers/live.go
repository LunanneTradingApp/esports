package handlers

import (
	"bufio"
	"fmt"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// Live pages (a match, the bracket) keep one stream open to /live; when something they show changes, the
// server sends an event and the page fetches its board at once. Their polling stays on, slower, as a fallback
// for a stream a proxy cut.

// liveHub hands each change to every open stream. A change carries the match it concerns, or 0 for anything.
type liveHub struct {
	mu   sync.Mutex
	subs map[chan uint]struct{}
}

func (h *liveHub) subscribe() chan uint {
	ch := make(chan uint, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[chan uint]struct{}{}
	}
	h.subs[ch] = struct{}{}
	return ch
}

func (h *liveHub) unsubscribe(ch chan uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, ch)
}

// notify never waits: a stream that has not taken the last change yet will refresh for it anyway.
func (h *liveHub) notify(match uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- match:
		default:
		}
	}
}

// liveStream is a page's event stream: ?match=<id> for a match page, none for the bracket.
func (s *Server) liveStream(c fiber.Ctx) error {
	want := fiber.Query[uint](c, "match")
	c.Set("Content-Type", "text/event-stream")
	c.Set("Cache-Control", "no-store")
	c.Set("X-Accel-Buffering", "no") // nginx: pass events through as they come
	ch := s.hub.subscribe()
	return c.SendStreamWriter(func(w *bufio.Writer) {
		defer s.hub.unsubscribe(ch)
		ping := time.NewTicker(15 * time.Second) // also how soon a closed page frees its stream
		defer ping.Stop()
		fmt.Fprint(w, "retry: 3000\n: open\n\n")
		for {
			if w.Flush() != nil {
				return // the page went away
			}
			select {
			case id := <-ch:
				if want != 0 && id != 0 && id != want {
					continue
				}
				fmt.Fprintf(w, "event: change\ndata: %d\n\n", id)
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
			}
		}
	})
}

// checkLive compares the bracket's version with the last one seen and tells every page when it moved. Reading
// the bracket also makes any veto steps a deadline has made due.
func (s *Server) checkLive(last *string) {
	b, err := s.liveBracket()
	if err != nil {
		log.Warn().Err(err).Msg("Live check failed")
		return
	}
	if *last != "" && b.Version != *last {
		s.hub.notify(0)
	}
	*last = b.Version
}

// WatchLive checks the bracket every few seconds for changes no handler announced: results an organizer
// typed, a veto finished at its deadline, a live state gone quiet.
func (s *Server) WatchLive() {
	var last string
	for {
		s.checkLive(&last)
		time.Sleep(5 * time.Second)
	}
}
