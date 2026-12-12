package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// VerifyCodexProjectMCP checks tool discovery and one read through the real
// Codex app-server, without starting a model turn or publishing anything.
func VerifyCodexProjectMCP(ctx context.Context, workspace, projectID string, config []string) error {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	binary := ResolveHarnessExecutable(HarnessCodex)
	if binary == "" {
		return errors.New("Codex CLI is unavailable")
	}
	home, err := os.MkdirTemp("", "cuan-codex-mcp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + home}
	var keys []string
	for _, entry := range config {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			keys = append(keys, key)
			env = append(env, entry)
		}
	}
	args := []string{"app-server", "-c", "features.apps=false"}
	args = append(args, CodexMCPArgs(ResolveCuanMCPBinary(), []string{"mcp"}, keys)...)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir, cmd.Env = workspace, env
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	send := json.NewEncoder(input)
	scan := bufio.NewScanner(output)
	scan.Buffer(make([]byte, 16<<10), 2<<20)
	id := 0
	call := func(method string, params, result any) error {
		id++
		if err := send.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for scan.Scan() {
			var response struct {
				ID     json.RawMessage
				Result json.RawMessage
				Error  *struct{ Code int }
			}
			if json.Unmarshal(scan.Bytes(), &response) != nil || string(response.ID) != strconv.Itoa(id) {
				continue
			}
			if response.Error != nil {
				return fmt.Errorf("Codex %s failed (%d)", method, response.Error.Code)
			}
			if result != nil {
				return json.Unmarshal(response.Result, result)
			}
			return nil
		}
		return fmt.Errorf("Codex closed before completing %s", method)
	}
	if err := call("initialize", map[string]any{"clientInfo": map[string]string{"name": "cuan", "version": "1"}}, nil); err != nil {
		return err
	}
	if err := send.Encode(map[string]string{"method": "initialized"}); err != nil {
		return err
	}
	var inventory struct {
		Data []struct {
			Name  string
			Tools map[string]json.RawMessage
		}
	}
	if err := call("mcpServerStatus/list", map[string]string{"serverName": "cuan-inspect"}, &inventory); err != nil {
		return err
	}
	if len(inventory.Data) != 1 || inventory.Data[0].Tools["get_project"] == nil || inventory.Data[0].Tools["push_project_branch"] == nil {
		return errors.New("Codex did not discover the Cuan project tools")
	}
	var started struct{ Thread struct{ ID string } }
	if err := call("thread/start", map[string]any{"cwd": workspace, "ephemeral": true}, &started); err != nil {
		return err
	}
	var receipt struct {
		IsError bool
		Content []struct{ Text string }
	}
	if err := call("mcpServer/tool/call", map[string]any{
		"threadId": started.Thread.ID, "server": "cuan-inspect", "tool": "get_project",
		"arguments": map[string]string{"project_id": projectID},
	}, &receipt); err != nil {
		return err
	}
	for _, item := range receipt.Content {
		var project struct{ ID string }
		if !receipt.IsError && json.Unmarshal([]byte(item.Text), &project) == nil && project.ID == projectID {
			return nil
		}
	}
	return errors.New("Codex MCP did not return the authenticated project")
}
