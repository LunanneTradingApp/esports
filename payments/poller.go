package payments

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const alertAfter = 5

var client = &http.Client{Timeout: 30 * time.Second}

// Fetch reads the transactions worker-api has seen in the last 7 days.
func Fetch(baseURL string) ([]Transaction, error) {
	res, err := client.Get(strings.TrimRight(baseURL, "/") + "/bank/khan/transactions")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("worker-api returned %d", res.StatusCode)
	}

	var txs []Transaction
	if err := json.Unmarshal(body, &txs); err != nil {
		return nil, err
	}
	if txs == nil {
		return nil, fmt.Errorf("worker-api returned no list")
	}

	return txs, nil
}

// Monitor turns poll results into a single alert per outage.
type Monitor struct {
	failures int
	alerted  bool
}

// Record returns the alert text to send, or an empty string.
func (m *Monitor) Record(err error) string {
	if err != nil {
		m.failures++
		if m.failures != alertAfter {
			return ""
		}
		m.alerted = true
		return fmt.Sprintf("esports payment polling failing: %v", err)
	}

	m.failures = 0
	if !m.alerted {
		return ""
	}

	m.alerted = false
	return "esports payment polling recovered"
}

// Run polls until ctx is cancelled.
func Run(ctx context.Context, db *gorm.DB, baseURL string, interval time.Duration, alert func(string)) {
	var monitor Monitor
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Info().Dur("interval", interval).Msg("Payment polling started")

	for {
		log.Info().Msg("Payment poll running")

		err := poll(db, baseURL)

		if err != nil {
			log.Error().Err(err).Msg("Payment poll failed")
		}
		if text := monitor.Record(err); text != "" {
			alert(text)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func poll(db *gorm.DB, baseURL string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("poll panic: %v", r)
		}
	}()

	txs, err := Fetch(baseURL)
	if err != nil {
		return err
	}

	saved, err := Process(db, txs)
	if err != nil {
		return err
	}

	log.Info().Int("fetched", len(txs)).Int("saved", saved).Msg("Payment poll succeeded")
	return nil
}
