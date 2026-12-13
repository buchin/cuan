package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// CommandCode publishes its subscription billing state over the same API the
// CLI's own usage view reads (verified against command-code v1.96.1,
// fetchUsageData in the installed CLI bundle):
//
//	GET /v1/whoami?limits=1                    -> {org:{id}}
//	GET /v1/billing/credits?orgId=             -> {credits:{monthlyCredits,purchasedCredits,freeCredits}}
//	GET /v1/billing/subscriptions?orgId=       -> {data:{planId,status,currentPeriodStart,currentPeriodEnd}}
//	GET /v1/usage/summary?orgId=&since=        -> {totalCost}
//
// The three credit fields are REMAINING amounts; totalCost is spend since
// the current period started. Remaining percent mirrors the CLI's own
// computation: capacity is max(planTotal, monthlyRemaining)+purchased+free
// for an active subscription, else used+remaining. Reading usage never
// runs a model.
var commandCodeAPIBaseURL = "https://api.commandcode.ai"

var commandCodeClient = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// commandCodePlanCredits mirrors the CLI bundle's plan table (monthly
// credits per plan). Plan ids are matched normalized (lowercase, "_"->"-")
// by longest prefix, exactly like getPlanInfo in the CLI.
var commandCodePlanCredits = map[string]float64{
	"individual-go":       10,
	"individual-go-v1":    10,
	"individual-goat":     70,
	"individual-pro":      30,
	"individual-pro-v1":   80,
	"individual-provider": 15,
	"individual-max":      150,
	"individual-ultra":    300,
	"teams-pro":           40,
}

func commandCodePlanMonthlyCredits(planID string) (float64, bool) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(planID)), "_", "-")
	if normalized == "" {
		return 0, false
	}
	keys := make([]string, 0, len(commandCodePlanCredits))
	for key := range commandCodePlanCredits {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, key := range keys {
		if strings.HasPrefix(normalized, key) {
			return commandCodePlanCredits[key], true
		}
	}
	return 0, false
}

// FetchCommandCodeSubscriptionUsage is a read-only settings/lease check for a
// CLI-sign-in CommandCode brain. The billing-period remaining percent is
// returned both as an account window (like Codex subscription usage) and,
// when the brain names a model, as that model's remaining figure, because
// the plan window binds every model on the account equally.
func FetchCommandCodeSubscriptionUsage(ctx context.Context, owner string, account *ProviderAccount) AccountModelUsage {
	result := AccountModelUsage{Models: []ModelUsage{}, Message: "CommandCode subscription usage is unavailable."}
	result.CheckedAt = time.Now().UTC()
	if !account.IsCommandCodeSubscription() || !account.CredentialsPresent || account.Legacy {
		return result
	}
	home, err := ProviderAccountHome(owner, account.ID)
	if err != nil {
		return result
	}
	apiKey := strings.TrimSpace(readCommandCodeAuth(home).APIKey)
	if apiKey == "" {
		return result
	}
	base := strings.TrimRight(commandCodeAPIBaseURL, "/")
	get := func(path string, query url.Values) ([]byte, bool) {
		endpoint := base + path
		if encoded := query.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, false
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("Accept", "application/json")
		resp, err := commandCodeClient.Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, false
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return raw, err == nil
	}

	orgID := ""
	withOrg := func() url.Values {
		values := url.Values{}
		if orgID != "" {
			values.Set("orgId", orgID)
		}
		return values
	}

	if raw, ok := get("/v1/whoami", url.Values{"limits": {"1"}}); ok {
		var whoami struct {
			Org *struct {
				ID string `json:"id"`
			} `json:"org"`
		}
		if json.Unmarshal(raw, &whoami) == nil && whoami.Org != nil {
			orgID = whoami.Org.ID
		}
	}

	rawCredits, ok := get("/v1/billing/credits", withOrg())
	if !ok {
		return result
	}
	var creditsResp struct {
		Credits *struct {
			MonthlyCredits   *float64 `json:"monthlyCredits"`
			PurchasedCredits *float64 `json:"purchasedCredits"`
			FreeCredits      *float64 `json:"freeCredits"`
		} `json:"credits"`
		Data *struct {
			Credits *struct {
				MonthlyCredits   *float64 `json:"monthlyCredits"`
				PurchasedCredits *float64 `json:"purchasedCredits"`
				FreeCredits      *float64 `json:"freeCredits"`
			} `json:"credits"`
		} `json:"data"`
	}
	if json.Unmarshal(rawCredits, &creditsResp) != nil {
		return result
	}
	credits := creditsResp.Credits
	if credits == nil && creditsResp.Data != nil {
		credits = creditsResp.Data.Credits
	}
	if credits == nil {
		return result
	}
	creditValue := func(v *float64) float64 {
		if v == nil || *v < 0 {
			return 0
		}
		return *v
	}
	monthlyRemaining := creditValue(credits.MonthlyCredits)
	purchased := creditValue(credits.PurchasedCredits)
	free := creditValue(credits.FreeCredits)
	remainingCredits := monthlyRemaining + purchased + free

	var subscription struct {
		PlanID             string `json:"planId"`
		Status             string `json:"status"`
		CurrentPeriodStart string `json:"currentPeriodStart"`
		CurrentPeriodEnd   string `json:"currentPeriodEnd"`
	}
	subscriptionOK := false
	if raw, ok := get("/v1/billing/subscriptions", withOrg()); ok {
		var subResp struct {
			Data *struct {
				PlanID             string `json:"planId"`
				Status             string `json:"status"`
				CurrentPeriodStart string `json:"currentPeriodStart"`
				CurrentPeriodEnd   string `json:"currentPeriodEnd"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &subResp) == nil && subResp.Data != nil {
			subscription = *subResp.Data
			subscriptionOK = true
		}
	}

	var usedCredits *float64
	summaryQuery := withOrg()
	if subscriptionOK && subscription.CurrentPeriodStart != "" {
		summaryQuery.Set("since", subscription.CurrentPeriodStart)
	}
	if raw, ok := get("/v1/usage/summary", summaryQuery); ok {
		var summaryResp struct {
			TotalCost *float64 `json:"totalCost"`
			Data      *struct {
				TotalCost *float64 `json:"totalCost"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &summaryResp) == nil {
			if summaryResp.TotalCost != nil {
				usedCredits = summaryResp.TotalCost
			} else if summaryResp.Data != nil {
				usedCredits = summaryResp.Data.TotalCost
			}
		}
	}
	if usedCredits != nil && *usedCredits < 0 {
		zero := 0.0
		usedCredits = &zero
	}

	var capacity float64
	capacityKnown := false
	if subscriptionOK && subscription.Status == "active" {
		if planTotal, known := commandCodePlanMonthlyCredits(subscription.PlanID); known {
			capacity = max(planTotal, monthlyRemaining) + purchased + free
			capacityKnown = true
		}
	}
	if !capacityKnown && usedCredits != nil {
		capacity = *usedCredits + remainingCredits
		capacityKnown = true
	}
	if !capacityKnown || capacity <= 0 {
		return result
	}
	remainingPercent := remainingCredits / capacity * 100
	if remainingPercent < 0 {
		remainingPercent = 0
	}
	if remainingPercent > 100 {
		remainingPercent = 100
	}

	var periodEnd *time.Time
	if subscriptionOK && subscription.CurrentPeriodEnd != "" {
		if parsed, err := time.Parse(time.RFC3339, subscription.CurrentPeriodEnd); err == nil {
			periodEnd = &parsed
		}
	}
	result.CheckedAt = time.Now().UTC()
	result.Available = true
	result.Message = ""
	result.Windows = []AccountUsageWindow{{
		Bucket: "commandcode", Name: "CommandCode", Window: "primary",
		Remaining: remainingPercent, ResetAt: periodEnd,
	}}
	if account.ModelID != "" {
		result.Models = []ModelUsage{{Model: account.ModelID, Remaining: remainingPercent, ResetAt: periodEnd}}
	}
	return result
}
