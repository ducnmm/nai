package boxclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type State struct {
	Box           string   `json:"box"`
	Mode          string   `json:"mode"`
	Message       string   `json:"message,omitempty"`
	Note          string   `json:"note,omitempty"`
	Since         string   `json:"since"`
	Width         int      `json:"width"`
	Height        int      `json:"height"`
	MirroredPorts []string `json:"mirrored_ports,omitempty"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(uiPort int) *Client {
	return &Client{
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", uiPort),
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) Health(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/health", nil)
	if err != nil {
		return false, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

func (c *Client) State(ctx context.Context) (*State, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/state", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var st State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (c *Client) SetMode(ctx context.Context, mode, message, note string) (*State, error) {
	body, _ := json.Marshal(map[string]string{
		"mode":    mode,
		"message": message,
		"note":    note,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/mode", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("set mode failed (%d): %s", resp.StatusCode, string(b))
	}
	var st State
	_ = json.NewDecoder(resp.Body).Decode(&st)
	return &st, nil
}

// WaitForAgent blocks until the box is in "agent" mode (used for human-takeover lock and ask_human).
func (c *Client) WaitForAgent(ctx context.Context, timeoutSec int) (string, error) {
	body, _ := json.Marshal(map[string]int{"timeout_sec": timeoutSec})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/wait-agent", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	// Use a client without short timeout since ask_human may wait minutes
	longHTTP := &http.Client{}
	resp, err := longHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("wait-agent failed (%d): %s", resp.StatusCode, string(b))
	}
	var out struct {
		Mode string `json:"mode"`
		Note string `json:"note"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Note, nil
}

func (c *Client) Screen(ctx context.Context, quality int, scale float64) ([]byte, string, string, error) {
	url := fmt.Sprintf("%s/api/screen?quality=%d&scale=%.2f", c.BaseURL, quality, scale)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", "", err
	}
	if resp.StatusCode >= 400 {
		return nil, "", "", fmt.Errorf("screen failed (%d): %s", resp.StatusCode, string(data))
	}
	return data, resp.Header.Get("X-Nai-Width"), resp.Header.Get("X-Nai-Height"), nil
}

type InputReq struct {
	Op    string `json:"op"`
	X     int    `json:"x,omitempty"`
	Y     int    `json:"y,omitempty"`
	Text  string `json:"text,omitempty"`
	Combo string `json:"combo,omitempty"`
	Delta int    `json:"delta,omitempty"`
}

func (c *Client) Input(ctx context.Context, in InputReq) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/input", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	longHTTP := &http.Client{} // may block briefly if human took over
	resp, err := longHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("input failed (%d): %s", resp.StatusCode, string(b))
	}
	return nil
}

type ShellResp struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

func (c *Client) Shell(ctx context.Context, cmd, cwd string, timeoutSec int) (*ShellResp, error) {
	body, _ := json.Marshal(map[string]any{
		"cmd":         cmd,
		"cwd":         cwd,
		"timeout_sec": timeoutSec,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/shell", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	longHTTP := &http.Client{}
	resp, err := longHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("shell failed (%d): %s", resp.StatusCode, string(b))
	}
	var out ShellResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}
