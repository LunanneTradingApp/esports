package payments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestFetch(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"valid", 200, `[{"uid":"a","amount":"50000.00","description":"x","epoch":5}]`, false},
		{"empty list", 200, `[]`, false},
		{"server error", 500, `{"error":"x"}`, true},
		{"html", 200, `<html>`, true},
		{"null", 200, `null`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/bank/khan/transactions" {
					t.Errorf("path %s", r.URL.Path)
				}
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.body)
			}))
			defer srv.Close()
			txs, err := Fetch(srv.URL)
			if c.wantErr != (err != nil) {
				t.Fatalf("err %v", err)
			}
			if c.name == "valid" && (len(txs) != 1 || txs[0].Epoch != 5 || txs[0].UID != "a") {
				t.Fatalf("txs %+v", txs)
			}
		})
	}
}

func TestMonitor(t *testing.T) {
	var m Monitor
	bad := errors.New("down")
	for i := range 4 {
		if s := m.Record(bad); s != "" {
			t.Fatalf("alert on failure %d", i+1)
		}
	}
	if m.Record(bad) == "" {
		t.Fatal("no alert on fifth failure")
	}
	if m.Record(bad) != "" {
		t.Fatal("repeat alert")
	}
	if m.Record(nil) == "" {
		t.Fatal("no recovery alert")
	}
	if m.Record(nil) != "" {
		t.Fatal("repeat recovery alert")
	}
}

func TestMonitorQuietWithoutOutage(t *testing.T) {
	var m Monitor
	m.Record(errors.New("blip"))
	if m.Record(nil) != "" {
		t.Fatal("recovery alert without an outage alert")
	}
}

func TestRunBadResponseTouchesNothing(t *testing.T) {
	db := testDB(t)
	addPlayer(t, db, "1", "LNABC234", rules.StatusEligible)
	var hits, alerts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(500)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, db, srv.URL, time.Millisecond, func(string) { alerts.Add(1) })
		close(done)
	}()
	deadline := time.After(5 * time.Second)
	for hits.Load() < 7 {
		select {
		case <-deadline:
			t.Fatal("poller stalled")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done

	var count int64
	db.Model(&models.Payment{}).Count(&count)
	if count != 0 {
		t.Fatalf("payments %d", count)
	}
	if alerts.Load() != 1 {
		t.Fatalf("alerts %d", alerts.Load())
	}
}

func TestRunProcessesPayments(t *testing.T) {
	db := testDB(t)
	p := addPlayer(t, db, "1", "LNABC234", rules.StatusEligible)
	body := fmt.Sprintf(`[{"uid":"a","amount":"50,000.00","description":"lnabc234","epoch":%d}]`, tOK.Unix())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	Run(ctx, db, srv.URL, time.Hour, func(string) {})

	db.First(p, p.ID)
	if p.Status != rules.StatusPaid {
		t.Fatalf("status %s", p.Status)
	}
}
