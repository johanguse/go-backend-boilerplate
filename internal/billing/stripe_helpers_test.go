package billing

import (
	"errors"
	"testing"

	"github.com/stripe/stripe-go/v82"
)

func TestSubscriptionStatusHelpers(t *testing.T) {
	cases := []struct {
		status   string
		entitled bool
		live     bool
	}{
		{"active", true, true},
		{"trialing", true, true},
		{"past_due", false, true},
		{"canceled", false, false},
		{"unpaid", false, false},
		{"incomplete", false, false},
	}
	for _, tc := range cases {
		if got := IsEntitledStatus(tc.status); got != tc.entitled {
			t.Errorf("IsEntitledStatus(%q) = %v, want %v", tc.status, got, tc.entitled)
		}
		if got := IsLiveStatus(tc.status); got != tc.live {
			t.Errorf("IsLiveStatus(%q) = %v, want %v", tc.status, got, tc.live)
		}
	}
}

func TestStripeCloverAndBasilHelpers(t *testing.T) {
	sub := &stripe.Subscription{
		Items: &stripe.SubscriptionItemList{
			Data: []*stripe.SubscriptionItem{
				{CurrentPeriodStart: 1700000000, CurrentPeriodEnd: 1702592000},
			},
		},
	}
	start, end := ExtractSubscriptionPeriod(sub)
	if start == nil || end == nil || start.Unix() != 1700000000 || end.Unix() != 1702592000 {
		t.Fatalf("unexpected period: start=%v end=%v", start, end)
	}

	// Basil parent.subscription_details shape
	basilInv := &stripe.Invoice{
		Parent: &stripe.InvoiceParent{
			SubscriptionDetails: &stripe.InvoiceParentSubscriptionDetails{
				Subscription: &stripe.Subscription{ID: "sub_basil_123"},
			},
		},
	}
	if got := ExtractInvoiceSubscriptionID(basilInv, nil); got != "sub_basil_123" {
		t.Fatalf("expected sub_basil_123, got %q", got)
	}

	// Legacy raw JSON fallback
	legacyJSON := []byte(`{"id":"in_1","subscription":"sub_legacy_456"}`)
	if got := ExtractInvoiceSubscriptionID(&stripe.Invoice{}, legacyJSON); got != "sub_legacy_456" {
		t.Fatalf("expected sub_legacy_456, got %q", got)
	}

	// Promo validation & discount rejection check
	if code, ok := ValidatePromoCode(" LAUNCH_20 "); !ok || code != "LAUNCH_20" {
		t.Fatalf("expected valid promo LAUNCH_20, got %q (%v)", code, ok)
	}
	if _, ok := ValidatePromoCode("bad!code"); ok {
		t.Fatal("expected invalid promo code to be rejected")
	}
	if !IsDiscountRejectionError(errors.New("No such promotion code")) {
		t.Fatal("expected promotion code error to match IsDiscountRejectionError")
	}
}
