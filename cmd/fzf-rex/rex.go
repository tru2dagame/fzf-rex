package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

type serverInfo struct {
	HostID      string `json:"host_id"`
	APIRevision int    `json:"api_revision"`
}
type blockInfo struct {
	BlockID     string `json:"block_id"`
	WindowID    string `json:"window_id"`
	HostID      string `json:"host_id"`
	CreatorName string `json:"creator_name"`
	Placement   string `json:"placement"`
	Label       string `json:"label"`
}
type layerInfo struct {
	Blocks []blockInfo `json:"blocks"`
	Kind   string      `json:"kind"`
	Bounds []float64   `json:"bounds"`
}
type windowInfo struct {
	WindowID       string      `json:"window_id"`
	ZoomedBlockID  string      `json:"zoomed_block_id"`
	FocusedBlockID string      `json:"focused_block_id"`
	Layers         []layerInfo `json:"layers"`
}
type sessionView struct {
	Windows []windowInfo `json:"windows"`
}
type clientMetadata struct {
	Kind     string `json:"kind"`
	Platform string `json:"platform"`
}
type clientInfo struct {
	Info            clientMetadata `json:"info"`
	ConnectionState string         `json:"connection_state"`
}
type createdBlocks struct {
	BlockIDs []string `json:"block_ids"`
	LayerID  string   `json:"layer_id"`
}

type apiCaller interface {
	call(string, map[string]any, any) error
}
type rexClient struct{ Binary, Endpoint, Session string }

func (r *rexClient) base() []string {
	return []string{"--autostart=false", "-S", r.Endpoint, "--timeout", "3s"}
}

func (r *rexClient) call(method string, args map[string]any, result any) error {
	if args == nil {
		args = map[string]any{}
	}
	if strings.HasPrefix(method, "session.") || strings.HasPrefix(method, "block.") {
		if _, ok := args["session_id"]; !ok {
			args["session_id"] = r.Session
		}
	}
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Binary, append(r.base(), "api", "call", method, "-")...)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		message := strings.Split(strings.TrimSpace(stderr.String()), "\n")[0]
		if message == "" {
			message = "request failed"
		}
		return fmt.Errorf("%s: %s", method, message)
	}
	if err := json.Unmarshal(output, result); err != nil {
		return fmt.Errorf("invalid Rex response (%s): %w", method, err)
	}
	return nil
}

func eligibleClients(clients []clientInfo) bool {
	found := false
	for _, client := range clients {
		if client.Info.Kind == "cli" || client.ConnectionState == "disconnected" {
			continue
		}
		if client.Info.Kind != "app" || client.Info.Platform != "macos" {
			return false
		}
		found = true
	}
	return found
}

func preflight(mode string) (*rexClient, blockInfo, error) {
	var source blockInfo
	endpoint, session, block := os.Getenv("REX_SERVER"), os.Getenv("REX_SESSION"), os.Getenv("REX_BLOCK")
	fail := func(message string) (*rexClient, blockInfo, error) { return nil, source, errors.New(message) }
	if endpoint == "" || session == "" || block == "" {
		return fail("no complete Rex terminal context")
	}
	address, err := url.Parse(endpoint)
	if err != nil || address.Scheme != "unix" || address.Host != "" {
		return fail("native layouts require a local Unix Rex endpoint")
	}
	info, err := os.Stat(address.Path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return fail("no local Rex socket")
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return fail("no controlling terminal")
	}
	tty.Close()
	binary, err := executable("rex", os.Getenv("FZF_REX_REX"))
	if err != nil {
		return nil, source, err
	}
	r := &rexClient{binary, endpoint, session}
	var status serverInfo
	if err = r.call("server.status", nil, &status); err != nil {
		return nil, source, err
	}
	if status.APIRevision < 11 {
		return fail("native layouts require Rex server API revision 11 or later")
	}
	var described struct {
		Block blockInfo `json:"block"`
	}
	if err = r.call("session.describe_block", map[string]any{"block_id": block}, &described); err != nil {
		return nil, source, err
	}
	source = described.Block
	if source.BlockID != block || source.Placement != "placed" || source.WindowID == "" || source.CreatorName != "com.superlogical.terminal" || status.HostID == "" || source.HostID != status.HostID {
		return fail("source is not a placed terminal on this server's host")
	}
	var view sessionView
	if err = r.call("session.view", nil, &view); err != nil {
		return nil, source, err
	}
	found := false
	for _, window := range view.Windows {
		if window.WindowID == source.WindowID {
			found = true
			if mode == "pane" && window.ZoomedBlockID != "" {
				return fail("using inline to preserve the source window's zoom")
			}
		}
	}
	if !found {
		return fail("source window no longer exists")
	}
	if mode == "auto" {
		var result struct {
			Clients []clientInfo `json:"clients"`
		}
		if err = r.call("session.list_clients", nil, &result); err != nil {
			return nil, source, err
		}
		if !eligibleClients(result.Clients) {
			return fail("session clients are iOS, unknown, or not Mac-only")
		}
	}
	return r, source, nil
}

func resourceAbsent(view sessionView, block string) bool {
	for _, window := range view.Windows {
		for _, layer := range window.Layers {
			for _, item := range layer.Blocks {
				if item.BlockID == block {
					return false
				}
			}
		}
	}
	return true
}

func closeOwned(api apiCaller, created createdBlocks, label string) error {
	if len(created.BlockIDs) == 0 || created.BlockIDs[0] == "" {
		var view sessionView
		if err := api.call("session.view", nil, &view); err != nil {
			return err
		}
		for _, window := range view.Windows {
			for _, layer := range window.Layers {
				for _, block := range layer.Blocks {
					if block.Label == label {
						var result any
						if err := api.call("block.close", map[string]any{"block_id": block.BlockID}, &result); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	}
	block := created.BlockIDs[0]
	var result any
	if err := api.call("block.close", map[string]any{"block_id": block}, &result); err != nil {
		var view sessionView
		if readErr := api.call("session.view", nil, &view); readErr != nil {
			return readErr
		}
		if !resourceAbsent(view, block) {
			return err
		}
	}
	return nil
}
