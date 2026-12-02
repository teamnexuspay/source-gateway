// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDeliveriesCarryDemoModeOnlyForDemoTraffic(t *testing.T) {
	for _, demo := range []bool{false, true} {
		t.Run(map[bool]string{false: "live", true: "demo"}[demo], func(t *testing.T) {
			t.Setenv("CALLBACK_SECRET", "fake-test-secret")
			got := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("X-Demo-Mode")
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()

			d := &Deliverer{Client: server.Client(), Attempts: 1}
			org := Org{
				MSP:               "FXPMSP",
				Endpoint:          server.URL,
				CallbackKeyID:     "test-key",
				CallbackSecretEnv: "CALLBACK_SECRET",
			}
			ctx := context.Background()
			if err := d.ISO(ctx, Org{Endpoint: server.URL}, "pacs.008", []byte("<xml/>"), demo); err != nil {
				t.Fatal(err)
			}
			if demo && got != "true" || !demo && got != "" {
				t.Fatalf("ISO X-Demo-Mode = %q, demo = %t", got, demo)
			}

			got = ""
			if err := d.NotifyFXPDemo(ctx, org, PaymentCompleted{EventType: "PAYMENT_COMPLETED"}, time.Unix(1, 0), demo); err != nil {
				t.Fatal(err)
			}
			if demo && got != "true" || !demo && got != "" {
				t.Fatalf("FXP X-Demo-Mode = %q, demo = %t", got, demo)
			}
		})
	}
}

func TestSafeLogValueStripsLineBreaksAndControls(t *testing.T) {
	if got, want := SafeLogValue("ref\r\ninjected\x00"), "ref  injected "; got != want {
		t.Fatalf("SafeLogValue() = %q, want %q", got, want)
	}
}
