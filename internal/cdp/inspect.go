package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

func (c *Client) Eval(ctx context.Context, expr string) (string, error) {
	if err := c.EnsureAttached(ctx); err != nil {
		return "", err
	}
	res, err := c.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return string(res), nil
	}
	if out.ExceptionDetails != nil {
		msg := out.ExceptionDetails.Text
		if out.ExceptionDetails.Exception != nil && out.ExceptionDetails.Exception.Description != "" {
			msg = out.ExceptionDetails.Exception.Description
		}
		return "", errors.New(msg)
	}
	if out.Result.Value != nil {
		switch v := out.Result.Value.(type) {
		case string:
			return v, nil
		default:
			b, _ := json.MarshalIndent(v, "", "  ")
			return string(b), nil
		}
	}
	if out.Result.Description != "" {
		return out.Result.Description, nil
	}
	return out.Result.Type, nil
}

func (c *Client) InspectConsole(clear bool) []ConsoleEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]ConsoleEntry(nil), c.console...)
	if clear {
		c.console = nil
	}
	return out
}

func (c *Client) InspectNetwork(clear bool, filter string, onlyErrors bool) []NetworkEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []NetworkEntry
	flt := strings.ToLower(strings.TrimSpace(filter))
	for _, e := range c.network {
		if flt != "" && !strings.Contains(strings.ToLower(e.URL), flt) {
			continue
		}
		if onlyErrors && e.Error == "" && e.Status < 400 {
			continue
		}
		out = append(out, e)
	}
	if clear {
		c.network = nil
		c.netByID = make(map[string]int)
	}
	return out
}
