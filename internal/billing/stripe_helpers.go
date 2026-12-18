package billing

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v82"
)

var promoCodeRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{2,64}$`)

// IsEntitledStatus reports whether a subscription status grants paid plan entitlements.
func IsEntitledStatus(status string) bool {
	return status == "active" || status == "trialing"
}

// IsLiveStatus reports whether a subscription blocks opening a duplicate checkout session.
func IsLiveStatus(status string) bool {
	return status == "active" || status == "trialing" || status == "past_due"
}

// ValidatePromoCode trims and validates an optional Stripe promotion code.
func ValidatePromoCode(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	return trimmed, promoCodeRe.MatchString(trimmed)
}

// ExtractSubscriptionPeriod reads current period start/end from Stripe Basil/Clover
// subscription items first, falling back to top-level fields if present in raw JSON.
func ExtractSubscriptionPeriod(sub *stripe.Subscription) (*time.Time, *time.Time) {
	if sub == nil {
		return nil, nil
	}
	if sub.Items != nil && len(sub.Items.Data) > 0 {
		item := sub.Items.Data[0]
		if item.CurrentPeriodStart > 0 && item.CurrentPeriodEnd > 0 {
			s := time.Unix(item.CurrentPeriodStart, 0).UTC()
			e := time.Unix(item.CurrentPeriodEnd, 0).UTC()
			return &s, &e
		}
	}
	return nil, nil
}

// ExtractInvoiceSubscriptionID supports both Stripe Basil/Clover parent.subscription_details
// and legacy top-level subscription IDs encoded in raw webhook JSON.
func ExtractInvoiceSubscriptionID(inv *stripe.Invoice, rawJSON []byte) string {
	if inv != nil && inv.Parent != nil && inv.Parent.SubscriptionDetails != nil && inv.Parent.SubscriptionDetails.Subscription != nil {
		if inv.Parent.SubscriptionDetails.Subscription.ID != "" {
			return inv.Parent.SubscriptionDetails.Subscription.ID
		}
	}
	if len(rawJSON) > 0 {
		var legacy struct {
			Subscription any `json:"subscription"`
			Parent       *struct {
				SubscriptionDetails *struct {
					Subscription any `json:"subscription"`
				} `json:"subscription_details"`
			} `json:"parent"`
		}
		if json.Unmarshal(rawJSON, &legacy) == nil {
			if id := extractStringOrID(legacy.Subscription); id != "" {
				return id
			}
			if legacy.Parent != nil && legacy.Parent.SubscriptionDetails != nil {
				if id := extractStringOrID(legacy.Parent.SubscriptionDetails.Subscription); id != "" {
					return id
				}
			}
		}
	}
	return ""
}

// ExtractInvoicePaidAt returns the invoice paid timestamp if set.
func ExtractInvoicePaidAt(inv *stripe.Invoice) *time.Time {
	if inv != nil && inv.StatusTransitions != nil && inv.StatusTransitions.PaidAt > 0 {
		t := time.Unix(inv.StatusTransitions.PaidAt, 0).UTC()
		return &t
	}
	return nil
}

// IsDiscountRejectionError identifies Stripe errors caused by an invalid/expired promo code.
func IsDiscountRejectionError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "promotion") ||
		strings.Contains(msg, "coupon") ||
		strings.Contains(msg, "discount")
}

func extractStringOrID(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case map[string]any:
		if id, ok := val["id"].(string); ok {
			return id
		}
	}
	return ""
}
