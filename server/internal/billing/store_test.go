package billing

import (
	"testing"
	"time"
)

func TestOrderPaymentDeadlineUsesBonnieExpiry(t *testing.T) {
	expires := time.Now().UTC().Add(30 * time.Minute).Truncate(time.Second)
	bonnieExpiry := expires.Add(-15 * time.Minute)
	order := map[string]any{
		"expires_at": expires.Format(time.RFC3339Nano),
		"data": map[string]any{
			"bonniePaymentExpiresAt": bonnieExpiry.UnixMilli(),
		},
	}
	if got := OrderPaymentDeadline(order); !got.Equal(bonnieExpiry) {
		t.Fatalf("OrderPaymentDeadline = %v, want %v", got, bonnieExpiry)
	}
}

func TestOrderPaymentDeadlineMissingExpiry(t *testing.T) {
	if got := OrderPaymentDeadline(map[string]any{}); !got.IsZero() {
		t.Fatalf("OrderPaymentDeadline = %v, want zero", got)
	}
}
