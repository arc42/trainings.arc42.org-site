// Package regstatus fetches the registration service's /status report.
//
// The types mirror registration-app/internal/web/status.go. They are copied,
// not imported, because the two apps are separate Go modules; the JSON tags
// are the contract.
package regstatus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Report struct {
	Build   Build  `json:"build"`
	Machine string `json:"machine"`
	Store   Store  `json:"store"`
	Feed    Feed   `json:"feed"`
	SheetID string `json:"sheet_id"`
}

type Build struct {
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty"`
	Time   string `json:"time"`
}

type Store struct {
	OK          bool     `json:"ok"`
	Error       string   `json:"error"`
	LatencyMS   int      `json:"latency_ms"`
	Counts      *Counts  `json:"counts"`
	LastSummary *Summary `json:"last_summary"`
}

type Counts struct {
	Pending             int  `json:"pending"`
	ConfirmedUnreported int  `json:"confirmed_unreported"`
	Dropped             int  `json:"dropped"`
	Bounced             int  `json:"bounced"`
	SheetPending        *int `json:"sheet_pending"` // nil: no sheet configured
}

type Summary struct {
	SentAt string `json:"sent_at"`
	Rows   int    `json:"rows"`
}

type Feed struct {
	ReadAt   string `json:"read_at"`
	Bookable int    `json:"bookable"`
	Busy     bool   `json:"busy"`
}

// Fetch reads <baseURL>/status with the bearer token and returns the report
// and the round-trip time. The service answers 404 for a wrong token and when
// /status is not enabled, so both are reported as one error.
func Fetch(ctx context.Context, client *http.Client, baseURL, token string) (Report, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/status", nil)
	if err != nil {
		return Report{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Report{}, 0, err
	}
	defer resp.Body.Close()

	var rep Report
	if resp.StatusCode == http.StatusOK {
		err = json.NewDecoder(resp.Body).Decode(&rep)
	}
	took := time.Since(start)

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return Report{}, took, fmt.Errorf("registration status: 404: token rejected or /status not enabled")
	case resp.StatusCode != http.StatusOK:
		return Report{}, took, fmt.Errorf("registration status: unexpected response %s", resp.Status)
	case err != nil:
		return Report{}, took, fmt.Errorf("registration status: decode: %w", err)
	}
	return rep, took, nil
}
