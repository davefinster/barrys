package main

// Tests for the cancel gate: force is needed only when cancelling costs
// something. The free-cancel message is the live tenant's, 2026-12-02.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const freeCancelMessage = "By canceling, you will not lose a usage and you will not be charged a fee."

// cancelClient serves one reservation (id 77) with the given penalty answer
// and counts the cancels that reach the API.
func cancelClient(t *testing.T, flagged bool, message string) (*Client, *int) {
	t.Helper()
	cancels := 0
	res := map[string]any{"id": "77", "reservation_type": "standard", "status": "pending"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/customer/v1/me/reservations/77", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("GET /api/customer/v1/me/reservations/77/cancel_penalty", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"is_penalty_cancel": flagged, "message": message})
	})
	mux.HandleFunc("POST /api/customer/v1/me/reservations/77/cancel", func(w http.ResponseWriter, r *http.Request) {
		cancels++
		json.NewEncoder(w).Encode(res)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "test-client")
	c.Token = "test-token"
	return c, &cancels
}

func TestCancelNeedsForceOnlyWhenItCosts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flagged bool
		message string
		refused bool
	}{
		{"not flagged", false, "", false},
		{"flagged but free", true, freeCancelMessage, false},
		{"loses a usage", true, "By canceling, you will lose a usage and you will not be charged a fee.", true},
		{"charged a fee", true, "By canceling, you will not lose a usage and you will be charged a fee.", true},
		{"free sentence plus more", true, freeCancelMessage + " You will lose a guest pass.", true},
		{"documented late cancel", true, "Late cancellation will result in loss of credit.", true},
		{"flagged, no message", true, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, cancels := cancelClient(t, tc.flagged, tc.message)
			_, err := performCancel(c, "77", "", false, nil)
			if tc.refused {
				if !errors.Is(err, errPenaltyCancel) || *cancels != 0 {
					t.Fatalf("err %v, %d cancels sent; want a refusal and none", err, *cancels)
				}
				if strings.HasSuffix(err.Error(), ".") || strings.Contains(err.Error(), "no penalty") {
					t.Errorf("refusal reads %q", err)
				}
				if _, err := performCancel(c, "77", "", true, nil); err != nil {
					t.Fatalf("with force: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if *cancels != 1 {
				t.Fatalf("%d cancels sent, want 1", *cancels)
			}
		})
	}
}
