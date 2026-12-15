package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

var codexModelCache = NewModelCatalogCache(time.Minute)

func codexSubscriptionModels(ctx context.Context, owner, accountID string) ([]ModelInfo, error) {
	if models, ok := codexModelCache.Get(accountID); ok {
		return models, nil
	}
	profile, err := ProviderAccountHome(owner, accountID)
	if err != nil {
		return nil, err
	}
	binary := ResolveHarnessExecutable(HarnessCodex)
	if binary == "" {
		return nil, errors.New("Codex CLI is unavailable on this server")
	}
	home, release, err := OpenCodexRunHome(profile)
	if err != nil {
		return nil, err
	}
	defer release()

	models, err := readCodexModels(ctx, binary, profile, home)
	if err != nil {
		return nil, fmt.Errorf("Could not load models from this Codex connection: %w", err)
	}
	codexModelCache.Set(accountID, models)
	return models, nil
}

func readCodexModels(ctx context.Context, binary, profile, home string) ([]ModelInfo, error) {
	var models []ModelInfo
	err := withCodexSubscriptionRPC(ctx, binary, profile, home, func(call codexRPCCall) error {
		seen := make(map[string]bool)
		params := map[string]any{"limit": 100, "includeHidden": false}
		for id := 3; id < 13; id++ {
			var page struct {
				Data []struct {
					Model, ID, DisplayName, Description string
					Hidden, IsDefault                   bool
					InputModalities                     []string
					DefaultReasoningEffort              string
					SupportedReasoningEfforts           []struct{ ReasoningEffort string }
				}
				NextCursor string
			}
			if err := call(id, "model/list", params, &page); err != nil {
				return err
			}
			for _, entry := range page.Data {
				modelID := strings.TrimSpace(entry.Model)
				if modelID == "" {
					modelID = strings.TrimSpace(entry.ID)
				}
				if entry.Hidden || !modelIDPattern.MatchString(modelID) || seen[modelID] {
					continue
				}
				seen[modelID] = true
				vision := entry.InputModalities == nil || slices.Contains(entry.InputModalities, "image")
				efforts := make([]string, 0, len(entry.SupportedReasoningEfforts))
				for _, option := range entry.SupportedReasoningEfforts {
					if option.ReasoningEffort != "" && !slices.Contains(efforts, option.ReasoningEffort) {
						efforts = append(efforts, option.ReasoningEffort)
					}
				}
				models = append(models, ModelInfo{
					ID: modelID, Name: modelID, Provider: HarnessCodex, DisplayName: entry.DisplayName,
					Description: entry.Description, IsDefault: entry.IsDefault, SupportsVision: vision,
					Capabilities:           ModelCapabilities{Vision: vision, SupportsVision: vision},
					DefaultReasoningEffort: entry.DefaultReasoningEffort, SupportedReasoningEfforts: efforts,
				})
			}
			if page.NextCursor == "" {
				if len(models) == 0 {
					return errors.New("Codex returned no selectable models")
				}
				return nil
			}
			params["cursor"] = page.NextCursor
		}
		return errors.New("Codex returned too many model catalog pages")
	})
	if err != nil {
		return nil, err
	}
	return models, nil
}

type codexRPCCall func(id int, method string, params, result any) error

func withCodexSubscriptionRPC(ctx context.Context, binary, profile, home string, use func(codexRPCCall) error) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	args := append(CodexFileAuthArgs(), "app-server", "--listen", "stdio://")
	cmd := codexPrivateCommand(ctx, binary, profile, home, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	send := json.NewEncoder(stdin)
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 16<<10), 1<<20)
	call := func(id int, method string, params, result any) error {
		request := map[string]any{"id": id, "method": method, "params": params}
		if err := send.Encode(request); err != nil {
			return err
		}
		for scan.Scan() {
			var reply struct {
				ID     json.RawMessage `json:"id"`
				Result json.RawMessage `json:"result"`
				Error *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(scan.Bytes(), &reply); err != nil {
				return errors.New("invalid Codex app-server response")
			}
			if string(reply.ID) != strconv.Itoa(id) {
				continue
			}
			if reply.Error != nil {
				if msg := strings.TrimSpace(reply.Error.Message); msg != "" {
					return fmt.Errorf("%s returned Codex error %d: %s", method, reply.Error.Code, msg)
				}
				return fmt.Errorf("%s returned Codex error %d", method, reply.Error.Code)
			}
			if result == nil {
				return nil
			}
			return json.Unmarshal(reply.Result, result)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := scan.Err(); err != nil {
			return err
		}
		return errors.New("Codex closed the app-server connection")
	}
	if err := call(1, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": "cuan", "version": "1.0.0"},
	}, nil); err != nil {
		return err
	}
	if err := send.Encode(map[string]string{"method": "initialized"}); err != nil {
		return err
	}
	var auth struct {
		Account struct{ Type string } `json:"account"`
	}
	if err := call(2, "account/read", map[string]bool{"refreshToken": false}, &auth); err != nil {
		return err
	}
	if auth.Account.Type != "chatgpt" {
		return errors.New("Sign in to ChatGPT again")
	}

	return use(call)
}
