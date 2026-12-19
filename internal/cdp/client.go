package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type Target struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type ConsoleEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

type NetworkEntry struct {
	RequestID string `json:"-"`
	Time      string `json:"time"`
	Method    string `json:"method"`
	URL       string `json:"url"`
	Status    int    `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
}

type cdpRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type Client struct {
	cdpBase string
	httpCli *http.Client

	mu       sync.Mutex
	activeID string
	conn     *websocket.Conn
	connCtx  context.Context
	connStop context.CancelFunc
	nextID   atomic.Int64
	pending  map[int64]chan cdpMessage
	refs     map[string]int // "@e1" -> backendDOMNodeId
	console  []ConsoleEntry
	network  []NetworkEntry
	netByID  map[string]int
}

func New(cdpPort int) *Client {
	return &Client{
		cdpBase: fmt.Sprintf("http://127.0.0.1:%d", cdpPort),
		httpCli: &http.Client{Timeout: 10 * time.Second},
		pending: make(map[int64]chan cdpMessage),
		refs:    make(map[string]int),
		netByID: make(map[string]int),
	}
}

func (c *Client) ListTargets(ctx context.Context) ([]Target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cdpBase+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var all []Target
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil, err
	}
	var pages []Target
	for _, t := range all {
		if t.Type == "page" && !strings.HasPrefix(t.URL, "devtools://") {
			pages = append(pages, t)
		}
	}
	return pages, nil
}

func (c *Client) ActiveID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activeID
}

func (c *Client) ActiveURL(ctx context.Context) (string, error) {
	if err := c.EnsureAttached(ctx); err != nil {
		return "", err
	}
	targets, err := c.ListTargets(ctx)
	if err != nil {
		return "", err
	}
	aid := c.ActiveID()
	for _, t := range targets {
		if t.ID == aid {
			return t.URL, nil
		}
	}
	return "", nil
}

func (c *Client) OpenURL(ctx context.Context, rawURL string, newTab bool) (*Target, error) {
	if !strings.Contains(rawURL, "://") && rawURL != "about:blank" {
		rawURL = "https://" + rawURL
	}
	if newTab {
		u := fmt.Sprintf("%s/json/new?%s", c.cdpBase, url.QueryEscape(rawURL))
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.httpCli.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var t Target
		if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
			return nil, err
		}
		if err := c.SelectTarget(ctx, t.ID); err != nil {
			return &t, err
		}
		return &t, nil
	}

	if err := c.EnsureAttached(ctx); err != nil {
		return nil, err
	}
	if _, err := c.Call(ctx, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
		return nil, err
	}
	time.Sleep(400 * time.Millisecond)
	targets, err := c.ListTargets(ctx)
	if err != nil {
		return nil, nil
	}
	active := c.ActiveID()
	for i := range targets {
		if targets[i].ID == active {
			return &targets[i], nil
		}
	}
	return nil, nil
}

func (c *Client) CloseTarget(ctx context.Context, targetID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cdpBase+"/json/close/"+targetID, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	c.mu.Lock()
	if c.activeID == targetID {
		c.closeConnLocked()
	}
	c.mu.Unlock()
	return nil
}

func (c *Client) SelectTarget(ctx context.Context, targetID string) error {
	targets, err := c.ListTargets(ctx)
	if err != nil {
		return err
	}
	var found *Target
	for i := range targets {
		if targets[i].ID == targetID || strings.HasPrefix(targets[i].ID, targetID) {
			found = &targets[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("target %q not found", targetID)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.cdpBase+"/json/activate/"+found.ID, nil)
	if resp, err := c.httpCli.Do(req); err == nil {
		_ = resp.Body.Close()
	}
	return c.attachTarget(ctx, *found)
}

func (c *Client) EnsureAttached(ctx context.Context) error {
	c.mu.Lock()
	hasConn := c.conn != nil && c.activeID != ""
	activeID := c.activeID
	c.mu.Unlock()

	targets, err := c.ListTargets(ctx)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		_, err := c.OpenURL(ctx, "about:blank", true)
		return err
	}
	if hasConn {
		for _, t := range targets {
			if t.ID == activeID {
				return nil
			}
		}
	}
	return c.attachTarget(ctx, targets[0])
}

func (c *Client) closeConnLocked() {
	if c.connStop != nil {
		c.connStop()
		c.connStop = nil
	}
	if c.conn != nil {
		_ = c.conn.CloseNow()
		c.conn = nil
	}
	c.activeID = ""
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

func (c *Client) attachTarget(ctx context.Context, t Target) error {
	if t.WebSocketDebuggerURL == "" {
		return fmt.Errorf("target %s has empty webSocketDebuggerUrl", t.ID)
	}
	connCtx, cancel := context.WithCancel(context.Background())
	ws, _, err := websocket.Dial(ctx, t.WebSocketDebuggerURL, nil)
	if err != nil {
		cancel()
		return fmt.Errorf("dial cdp %s: %w", t.WebSocketDebuggerURL, err)
	}
	ws.SetReadLimit(64 << 20)

	c.mu.Lock()
	c.closeConnLocked()
	c.conn = ws
	c.connCtx = connCtx
	c.connStop = cancel
	c.activeID = t.ID
	c.refs = make(map[string]int)
	c.mu.Unlock()

	go c.readLoop(connCtx, ws)

	for _, m := range []string{"Page.enable", "Runtime.enable", "Network.enable", "DOM.enable", "Accessibility.enable"} {
		_, _ = c.Call(ctx, m, nil)
	}
	return nil
}

func (c *Client) readLoop(ctx context.Context, ws *websocket.Conn) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			c.mu.Lock()
			if c.conn == ws {
				c.closeConnLocked()
			}
			c.mu.Unlock()
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[msg.ID]
			if ok {
				delete(c.pending, msg.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		c.handleEvent(msg.Method, msg.Params)
	}
}

func (c *Client) handleEvent(method string, params json.RawMessage) {
	now := time.Now().Format("15:04:05")
	switch method {
	case "Runtime.consoleAPICalled":
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &ev) == nil {
			var parts []string
			for _, a := range ev.Args {
				if a.Description != "" {
					parts = append(parts, a.Description)
				} else if a.Value != nil {
					parts = append(parts, fmt.Sprint(a.Value))
				}
			}
			c.appendConsole(ConsoleEntry{Time: now, Level: ev.Type, Text: strings.Join(parts, " ")})
		}
	case "Runtime.exceptionThrown":
		var ev struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				Exception *struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &ev) == nil {
			txt := ev.ExceptionDetails.Text
			if ev.ExceptionDetails.Exception != nil && ev.ExceptionDetails.Exception.Description != "" {
				txt = ev.ExceptionDetails.Exception.Description
			}
			c.appendConsole(ConsoleEntry{Time: now, Level: "exception", Text: txt})
		}
	case "Network.requestWillBeSent":
		var ev struct {
			RequestID string `json:"requestId"`
			Request   struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if json.Unmarshal(params, &ev) == nil && !strings.HasPrefix(ev.Request.URL, "data:") {
			c.mu.Lock()
			c.network = append(c.network, NetworkEntry{
				RequestID: ev.RequestID,
				Time:      now,
				Method:    ev.Request.Method,
				URL:       ev.Request.URL,
			})
			if len(c.network) > 100 {
				c.network = c.network[len(c.network)-100:]
				c.rebuildNetIndexLocked()
			} else {
				c.netByID[ev.RequestID] = len(c.network) - 1
			}
			c.mu.Unlock()
		}
	case "Network.responseReceived":
		var ev struct {
			RequestID string `json:"requestId"`
			Response  struct {
				Status int `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(params, &ev) == nil {
			c.mu.Lock()
			if idx, ok := c.netByID[ev.RequestID]; ok && idx < len(c.network) {
				c.network[idx].Status = ev.Response.Status
			}
			c.mu.Unlock()
		}
	case "Network.loadingFailed":
		var ev struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(params, &ev) == nil {
			c.mu.Lock()
			if idx, ok := c.netByID[ev.RequestID]; ok && idx < len(c.network) {
				c.network[idx].Error = ev.ErrorText
			}
			c.mu.Unlock()
		}
	}
}

func (c *Client) rebuildNetIndexLocked() {
	c.netByID = make(map[string]int, len(c.network))
	for i, e := range c.network {
		c.netByID[e.RequestID] = i
	}
}

func (c *Client) appendConsole(e ConsoleEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.console = append(c.console, e)
	if len(c.console) > 100 {
		c.console = c.console[len(c.console)-100:]
	}
}

func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	ws := c.conn
	if ws == nil {
		c.mu.Unlock()
		return nil, errors.New("not attached to any browser target")
	}
	id := c.nextID.Add(1)
	ch := make(chan cdpMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	payload, err := json.Marshal(cdpRequest{ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	if err := ws.Write(ctx, websocket.MessageText, payload); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return nil, errors.New("cdp connection closed")
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("cdp %s error %d: %s", method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}
