package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

// Account diagnostics use the same authenticated owner boundary as Settings.
// Typed DTOs omit credential contents, profile paths and unknown server fields.
func (c *CuanClient) ListProviderAccounts(ctx context.Context) ([]*agent.ProviderAccount, error) {
	var data struct {
		Accounts []*agent.ProviderAccount `json:"accounts"`
	}
	if err := c.readAccountJSON(ctx, "/api/v1/provider-accounts", &data); err != nil {
		return nil, err
	}
	if data.Accounts == nil {
		data.Accounts = []*agent.ProviderAccount{}
	}
	return data.Accounts, nil
}
func (c *CuanClient) GetProviderAccountUsage(ctx context.Context, id string) (agent.AccountModelUsage, error) {
	var data agent.AccountModelUsage
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "/\\?#") {
		return data, fmt.Errorf("a valid account ID is required")
	}
	err := c.readAccountJSON(ctx, "/api/v1/provider-accounts/"+url.PathEscape(id)+"/usage", &data)
	return data, err
}

func (c *CuanClient) ListProviderAccountModels(ctx context.Context, id string) ([]agent.ModelInfo, error) {
	var data struct {
		Models []agent.ModelInfo `json:"models"`
	}
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "/\\?#") {
		return nil, fmt.Errorf("a valid account ID is required")
	}
	err := c.readAccountJSON(ctx, "/api/v1/provider-accounts/"+url.PathEscape(id)+"/models", &data)
	return data.Models, err
}

// SetProviderAccountModel changes only the saved model selection, preserving
// the account label and its separate readiness/fallback policies.
func (c *CuanClient) SetProviderAccountModel(ctx context.Context, id, model string) (*agent.ProviderAccount, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	accounts, err := c.ListProviderAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var current *agent.ProviderAccount
	for _, account := range accounts {
		if account.ID == id {
			current = account
			break
		}
	}
	if current == nil || !current.CredentialsPresent || current.Legacy {
		return nil, fmt.Errorf("choose an owned connected account")
	}
	if model != "" {
		models, err := c.ListProviderAccountModels(ctx, id)
		if err != nil {
			return nil, err
		}
		found := false
		for _, candidate := range models {
			found = found || candidate.ID == model
		}
		if !found {
			return nil, fmt.Errorf("choose a model from this account's native catalog")
		}
	}
	resp, err := c.doRequest(ctx, http.MethodPatch, "/api/v1/provider-accounts/"+url.PathEscape(id), map[string]string{"label": current.Label, "model_id": model})
	if err != nil {
		return nil, fmt.Errorf("could not update account model")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("account model update failed (HTTP %d)", resp.StatusCode)
	}
	var data struct {
		Account *agent.ProviderAccount `json:"account"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || data.Account == nil || data.Account.ID != id || data.Account.ModelID != model || data.Account.Label != current.Label {
		return nil, fmt.Errorf("account model update could not be confirmed; read account settings before retrying")
	}
	return data.Account, nil
}

func (c *CuanClient) SetProviderAccountFallbackModel(ctx context.Context, id, model string) (*agent.ProviderAccount, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	accounts, err := c.ListProviderAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var current *agent.ProviderAccount
	for _, a := range accounts {
		if a.ID == id {
			current = a
			break
		}
	}
	if current == nil || current.Legacy || !current.CredentialsPresent {
		return nil, fmt.Errorf("choose an owned connected account")
	}
	if model != "" {
		if model == current.ModelID {
			return nil, fmt.Errorf("fallback must differ from the primary model")
		}
		models, err := c.ListProviderAccountModels(ctx, id)
		if err != nil {
			return nil, err
		}
		found := false
		for _, candidate := range models {
			found = found || candidate.ID == model
		}
		if !found {
			return nil, fmt.Errorf("choose a fallback from this account's native catalog")
		}
	}
	resp, err := c.doRequest(ctx, http.MethodPatch, "/api/v1/provider-accounts/"+url.PathEscape(id)+"/model-fallback", map[string]any{"enabled": model != "", "model_id": model})
	if err != nil {
		return nil, fmt.Errorf("could not update fallback; read account settings before retrying")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("account fallback update failed (HTTP %d)", resp.StatusCode)
	}
	var data struct {
		Account *agent.ProviderAccount `json:"account"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || data.Account == nil || data.Account.ID != id || data.Account.FallbackModelID != model || data.Account.AllowModelFallback != (model != "") || data.Account.ModelID != current.ModelID || data.Account.Label != current.Label {
		return nil, fmt.Errorf("fallback update could not be confirmed; read account settings before retrying")
	}
	return data.Account, nil
}

func (c *CuanClient) SetProviderAccountFailover(ctx context.Context, id string, enabled bool) (*agent.ProviderAccount, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	resp, err := c.doRequest(ctx, http.MethodPatch, "/api/v1/provider-accounts/"+url.PathEscape(id)+"/failover", map[string]any{"enabled": enabled})
	if err != nil {
		return nil, fmt.Errorf("could not update failover; read account settings before retrying")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("account failover update failed (HTTP %d)", resp.StatusCode)
	}
	var data struct {
		Account *agent.ProviderAccount `json:"account"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || data.Account == nil || data.Account.ID != id || data.Account.AllowFailover != enabled {
		return nil, fmt.Errorf("failover update could not be confirmed; read account settings before retrying")
	}
	return data.Account, nil
}

func (c *CuanClient) SetProviderAccountRouting(ctx context.Context, id string, freeModel *string, allowMetered *bool) (*agent.ProviderAccount, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	path := "/api/v1/provider-accounts/" + url.PathEscape(id) + "/routing"
	resp, err := c.doRequest(ctx, http.MethodPatch, path, map[string]any{"free_model_id": freeModel, "allow_metered_routing": allowMetered})
	if err != nil {
		return nil, fmt.Errorf("could not update account routing: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("account routing update failed (HTTP %d)", resp.StatusCode)
	}
	var data struct {
		Account *agent.ProviderAccount `json:"account"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || data.Account == nil || data.Account.ID != id ||
		(freeModel != nil && data.Account.FreeModelID != *freeModel) ||
		(allowMetered != nil && data.Account.AllowMeteredRouting != *allowMetered) {
		return nil, fmt.Errorf("account routing update could not be confirmed; read account settings before retrying")
	}
	return data.Account, nil
}

// Verify probes the existing sign-in and updates readiness, never accepting terms or changing policy.
func (c *CuanClient) VerifyProviderAccount(ctx context.Context, id string) (*agent.ProviderAccount, error) {
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "/\\?#") {
		return nil, fmt.Errorf("a valid account ID is required")
	}
	var data struct {
		Account *agent.ProviderAccount `json:"account"`
	}
	err := c.accountJSON(ctx, http.MethodPost, "/api/v1/provider-accounts/"+url.PathEscape(id)+"/verify", &data)
	return data.Account, err
}
func (c *CuanClient) readAccountJSON(ctx context.Context, endpoint string, out any) error {
	return c.accountJSON(ctx, http.MethodGet, endpoint, out)
}

func (c *CuanClient) StartCodexReplyCheck(ctx context.Context, id, roomID, requestID string) (map[string]string, error) {
	if err := taskSessionOwnerWriteError(); err != nil {
		return nil, err
	}
	if requestID == "" {
		requestID = db.GenerateUUID()
	}
	path := "/api/v1/provider-accounts/" + url.PathEscape(id) + "/reply-check"
	resp, err := c.doRequest(ctx, http.MethodPost, path, map[string]string{"room_id": roomID, "request_id": requestID})
	if err != nil {
		return nil, fmt.Errorf("start Codex reply check: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("Codex reply check was not accepted (HTTP %d)", resp.StatusCode)
	}
	var result map[string]string
	err = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result)
	return result, err
}
func (c *CuanClient) accountJSON(ctx context.Context, method, endpoint string, out any) error {
	if !c.IsConfigured() {
		return fmt.Errorf("configure Cuan API URL and auth token first")
	}
	resp, err := c.doRequest(ctx, method, endpoint, nil)
	if err != nil {
		return fmt.Errorf("account diagnostics request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("account diagnostics failed (HTTP %d)", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out); err != nil {
		return fmt.Errorf("invalid account diagnostics response")
	}
	return nil
}
func RunAccountCLI(args []string, out, errOut io.Writer) int {
	const help = `Cuan account diagnostics (authenticated as the configured user)
Usage:
  cuan account list
  cuan account usage ACCOUNT_ID
  cuan account models ACCOUNT_ID
  cuan account model ACCOUNT_ID MODEL_ID|auto
  cuan account fallback ACCOUNT_ID MODEL_ID|off
  cuan account free-model ACCOUNT_ID MODEL_ID|off
  cuan account metered ACCOUNT_ID on|off
  cuan account failover ACCOUNT_ID on|off
  cuan account verify ACCOUNT_ID
  cuan account reply-check ACCOUNT_ID [ROOM_ID [REQUEST_ID]]
Output is JSON metadata only. Credentials and native profile paths are never returned.
Verify probes an existing sign-in and updates readiness without accepting terms.
Usage reads the provider's availability evidence; it does not change model/fallback policy.`
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, help)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result any
	var err error
	switch {
	case args[0] == "list" && len(args) == 1:
		var accounts []*agent.ProviderAccount
		accounts, err = GetCuanClient().ListProviderAccounts(ctx)
		result = map[string]any{"accounts": accounts}
	case args[0] == "usage" && len(args) == 2:
		result, err = GetCuanClient().GetProviderAccountUsage(ctx, args[1])
	case args[0] == "models" && len(args) == 2:
		result, err = GetCuanClient().ListProviderAccountModels(ctx, args[1])
	case args[0] == "model" && len(args) == 3:
		model := args[2]
		if model == "auto" {
			model = ""
		}
		result, err = GetCuanClient().SetProviderAccountModel(ctx, args[1], model)
	case args[0] == "verify" && len(args) == 2:
		result, err = GetCuanClient().VerifyProviderAccount(ctx, args[1])
	case args[0] == "reply-check" && len(args) >= 2 && len(args) <= 4:
		params := [2]string{}
		copy(params[:], args[2:])
		result, err = GetCuanClient().StartCodexReplyCheck(ctx, args[1], params[0], params[1])
	case args[0] == "fallback" && len(args) == 3:
		model := args[2]
		if model == "off" {
			model = ""
		}
		result, err = GetCuanClient().SetProviderAccountFallbackModel(ctx, args[1], model)
	case args[0] == "free-model" && len(args) == 3:
		model := args[2]
		if model == "off" {
			model = ""
		}
		result, err = GetCuanClient().SetProviderAccountRouting(ctx, args[1], &model, nil)
	case args[0] == "metered" && len(args) == 3 && (args[2] == "on" || args[2] == "off"):
		enabled := args[2] == "on"
		result, err = GetCuanClient().SetProviderAccountRouting(ctx, args[1], nil, &enabled)
	case args[0] == "failover" && len(args) == 3:
		enabled := args[2] == "on" || args[2] == "true" || args[2] == "yes" || args[2] == "1"
		result, err = GetCuanClient().SetProviderAccountFailover(ctx, args[1], enabled)
	default:
		fmt.Fprintln(errOut, help)
		return 2
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintln(errOut, "could not write account diagnostics")
		return 1
	}
	return 0
}
