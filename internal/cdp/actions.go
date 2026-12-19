package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (c *Client) resolveRef(ref string) (int, error) {
	if !strings.HasPrefix(ref, "@") {
		ref = "@" + ref
	}
	c.mu.Lock()
	id, ok := c.refs[ref]
	c.mu.Unlock()
	if !ok {
		return 0, fmt.Errorf("ref %q not found — call snapshot first", ref)
	}
	return id, nil
}

func (c *Client) resolveObjectID(ctx context.Context, backendID int) (string, error) {
	res, err := c.Call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": backendID})
	if err != nil {
		return "", err
	}
	var out struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := json.Unmarshal(res, &out); err != nil || out.Object.ObjectID == "" {
		return "", errors.New("could not resolve DOM node")
	}
	return out.Object.ObjectID, nil
}

func (c *Client) nodeCenter(ctx context.Context, backendID int) (float64, float64, error) {
	_, _ = c.Call(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": backendID})
	res, err := c.Call(ctx, "DOM.getBoxModel", map[string]any{"backendNodeId": backendID})
	if err != nil {
		return 0, 0, err
	}
	var out struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := json.Unmarshal(res, &out); err != nil || len(out.Model.Content) < 8 {
		return 0, 0, errors.New("empty box model")
	}
	q := out.Model.Content
	cx := (q[0] + q[2] + q[4] + q[6]) / 4.0
	cy := (q[1] + q[3] + q[5] + q[7]) / 4.0
	return cx, cy, nil
}

func (c *Client) ClickRef(ctx context.Context, ref string) error {
	if err := c.EnsureAttached(ctx); err != nil {
		return err
	}
	backendID, err := c.resolveRef(ref)
	if err != nil {
		return err
	}
	x, y, err := c.nodeCenter(ctx, backendID)
	if err == nil {
		_, _ = c.Call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y})
		_, _ = c.Call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1})
		_, err = c.Call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1})
		return err
	}
	objID, err := c.resolveObjectID(ctx, backendID)
	if err != nil {
		return err
	}
	_, err = c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            objID,
		"functionDeclaration": "function() { this.click(); }",
	})
	return err
}

// IsPasswordRef returns true if the element referenced by ref is an <input type="password">.
func (c *Client) IsPasswordRef(ctx context.Context, ref string) (bool, string, error) {
	if err := c.EnsureAttached(ctx); err != nil {
		return false, "", err
	}
	backendID, err := c.resolveRef(ref)
	if err != nil {
		return false, "", err
	}
	objID, err := c.resolveObjectID(ctx, backendID)
	if err != nil {
		return false, "", err
	}
	res, err := c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":      objID,
		"returnByValue": true,
		"functionDeclaration": `function() {
			const tag = (this.tagName || '').toLowerCase();
			const typ = (this.type || '').toLowerCase();
			return tag + ':' + typ;
		}`,
	})
	if err != nil {
		return false, "", err
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(res, &out)
	return out.Result.Value == "input:password", out.Result.Value, nil
}

func (c *Client) FillRef(ctx context.Context, ref, value string) error {
	if err := c.EnsureAttached(ctx); err != nil {
		return err
	}
	backendID, err := c.resolveRef(ref)
	if err != nil {
		return err
	}
	objID, err := c.resolveObjectID(ctx, backendID)
	if err != nil {
		return err
	}
	_, err = c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId": objID,
		"functionDeclaration": `function() {
			this.focus();
			if ('select' in this && typeof this.select === 'function') this.select();
			const proto = this instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
			const desc = Object.getOwnPropertyDescriptor(proto, 'value');
			if (desc && desc.set) { desc.set.call(this, ''); } else if ('value' in this) { this.value = ''; }
			this.dispatchEvent(new Event('input', { bubbles: true }));
		}`,
	})
	if err != nil {
		return err
	}
	if _, err := c.Call(ctx, "Input.insertText", map[string]any{"text": value}); err != nil {
		return err
	}
	_, _ = c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            objID,
		"functionDeclaration": `function() { this.dispatchEvent(new Event('change', { bubbles: true })); }`,
	})
	return nil
}

func (c *Client) SelectOptionRef(ctx context.Context, ref, value string) error {
	if err := c.EnsureAttached(ctx); err != nil {
		return err
	}
	backendID, err := c.resolveRef(ref)
	if err != nil {
		return err
	}
	objID, err := c.resolveObjectID(ctx, backendID)
	if err != nil {
		return err
	}
	_, err = c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":  objID,
		"arguments": []map[string]any{{"value": value}},
		"functionDeclaration": `function(v) {
			for (const opt of this.options || []) {
				if (opt.value === v || opt.text === v) { this.value = opt.value; break; }
			}
			this.dispatchEvent(new Event('input', { bubbles: true }));
			this.dispatchEvent(new Event('change', { bubbles: true }));
		}`,
	})
	return err
}

func (c *Client) PressKey(ctx context.Context, key string) error {
	if err := c.EnsureAttached(ctx); err != nil {
		return err
	}
	keyMap := map[string]struct {
		key  string
		code string
		vk   int
		text string
	}{
		"Enter":     {"Enter", "Enter", 13, "\r"},
		"Escape":    {"Escape", "Escape", 27, ""},
		"Tab":       {"Tab", "Tab", 9, ""},
		"Backspace": {"Backspace", "Backspace", 8, ""},
		"Space":     {" ", "Space", 32, " "},
		"ArrowDown": {"ArrowDown", "ArrowDown", 40, ""},
		"ArrowUp":   {"ArrowUp", "ArrowUp", 38, ""},
	}
	info, ok := keyMap[key]
	if !ok {
		info.key = key
		info.code = key
		if len(key) == 1 {
			info.text = key
		}
	}
	down := map[string]any{"type": "keyDown", "key": info.key, "code": info.code}
	if info.vk != 0 {
		down["windowsVirtualKeyCode"] = info.vk
		down["nativeVirtualKeyCode"] = info.vk
	}
	if info.text != "" {
		down["text"] = info.text
	}
	if _, err := c.Call(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	up := map[string]any{"type": "keyUp", "key": info.key, "code": info.code}
	if info.vk != 0 {
		up["windowsVirtualKeyCode"] = info.vk
	}
	_, err := c.Call(ctx, "Input.dispatchKeyEvent", up)
	return err
}

func (c *Client) Scroll(ctx context.Context, deltaY int) error {
	if err := c.EnsureAttached(ctx); err != nil {
		return err
	}
	if deltaY == 0 {
		deltaY = 400
	}
	_, err := c.Eval(ctx, fmt.Sprintf("window.scrollBy(0, %d)", deltaY))
	return err
}

func (c *Client) Wait(ctx context.Context, value string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)

	if strings.TrimSpace(value) == "" {
		select {
		case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
			return fmt.Sprintf("waited %dms", timeoutMs), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	if value == "popup" || strings.HasPrefix(value, "chrome-extension://") {
		initial, _ := c.ListTargets(ctx)
		known := make(map[string]bool, len(initial))
		for _, t := range initial {
			known[t.ID] = true
		}
		for time.Now().Before(deadline) {
			targets, err := c.ListTargets(ctx)
			if err == nil {
				for _, t := range targets {
					if strings.HasPrefix(value, "chrome-extension://") && strings.HasPrefix(t.URL, value) {
						return fmt.Sprintf("found extension target %s (%s)", t.ID, t.URL), nil
					}
					if value == "popup" && (!known[t.ID] || strings.HasPrefix(t.URL, "chrome-extension://")) {
						return fmt.Sprintf("popup ready: %s (%s — %s)", t.ID, t.Title, t.URL), nil
					}
				}
			}
			select {
			case <-time.After(250 * time.Millisecond):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "", fmt.Errorf("timed out waiting for %q after %dms", value, timeoutMs)
	}

	if err := c.EnsureAttached(ctx); err != nil {
		return "", err
	}
	for time.Now().Before(deadline) {
		out, err := c.Eval(ctx, fmt.Sprintf("document.body && document.body.innerText.includes(%q)", value))
		if err == nil && out == "true" {
			return fmt.Sprintf("text %q appeared", value), nil
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("timed out waiting for text %q after %dms", value, timeoutMs)
}
