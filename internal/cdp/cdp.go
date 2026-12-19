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

	mu        sync.Mutex
	activeID  string
	conn      *websocket.Conn
	connCtx   context.Context
	connStop  context.CancelFunc
	nextID    atomic.Int64
	pending   map[int64]chan cdpMessage
	refs      map[string]int // "@e1" -> backendDOMNodeId
	console   []ConsoleEntry
	network   []NetworkEntry
	netByID   map[string]int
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
	// Give page a brief moment to start loading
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
	// Activate tab/window visually inside Chromium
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
		// Create a fresh tab if none open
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
	// Active target closed (e.g., Slush popup auto-closed after Approve) -> attach to first available page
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

	// Enable core domains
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

// --- Snapshot (compact Accessibility Tree with @eN refs) ---

type axValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type axProperty struct {
	Name  string  `json:"name"`
	Value axValue `json:"value"`
}

type axNode struct {
	NodeID           string       `json:"nodeId"`
	Ignored          bool         `json:"ignored"`
	Role             *axValue     `json:"role"`
	Name             *axValue     `json:"name"`
	Description      *axValue     `json:"description"`
	Value            *axValue     `json:"value"`
	Properties       []axProperty `json:"properties"`
	ChildIDs         []string     `json:"childIds"`
	BackendDOMNodeID int          `json:"backendDOMNodeId"`
}

var interactiveRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true,
	"combobox": true, "listbox": true, "option": true, "checkbox": true,
	"radio": true, "switch": true, "tab": true, "menuitem": true,
	"menuitemcheckbox": true, "menuitemradio": true, "slider": true, "spinbutton": true,
}

var contentRoles = map[string]bool{
	"heading": true, "StaticText": true, "alert": true, "status": true,
	"dialog": true, "alertdialog": true, "img": true, "listitem": true,
}

func strVal(v *axValue) string {
	if v == nil || v.Value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v.Value))
}

func (c *Client) Snapshot(ctx context.Context, interactiveOnly bool, waitMs int) (string, error) {
	if err := c.EnsureAttached(ctx); err != nil {
		return "", err
	}
	deadline := time.Now().Add(time.Duration(max(0, waitMs)) * time.Millisecond)
	for {
		out, refCount, err := c.snapshotOnce(ctx, interactiveOnly)
		if err != nil {
			return "", err
		}
		if refCount > 0 || time.Now().After(deadline) {
			return out, nil
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return out, nil
		}
	}
}

func (c *Client) snapshotOnce(ctx context.Context, interactiveOnly bool) (string, int, error) {
	res, err := c.Call(ctx, "Accessibility.getFullAXTree", nil)
	if err != nil {
		return "", 0, err
	}
	var parsed struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := json.Unmarshal(res, &parsed); err != nil {
		return "", 0, err
	}

	// Build node map & traverse in true DOM preorder DFS using ChildIDs
	// so headings and labels always appear right above their matching buttons/inputs!
	byID := make(map[string]*axNode, len(parsed.Nodes))
	hasParent := make(map[string]bool, len(parsed.Nodes))
	for i := range parsed.Nodes {
		n := &parsed.Nodes[i]
		byID[n.NodeID] = n
		for _, cid := range n.ChildIDs {
			hasParent[cid] = true
		}
	}
	var ordered []*axNode
	visited := make(map[string]bool, len(parsed.Nodes))
	var dfs func(id string)
	dfs = func(id string) {
		if visited[id] {
			return
		}
		n, ok := byID[id]
		if !ok {
			return
		}
		visited[id] = true
		ordered = append(ordered, n)
		for _, cid := range n.ChildIDs {
			dfs(cid)
		}
	}
	for i := range parsed.Nodes {
		id := parsed.Nodes[i].NodeID
		if !hasParent[id] {
			dfs(id)
		}
	}
	for i := range parsed.Nodes {
		dfs(parsed.Nodes[i].NodeID)
	}

	// Get page title & url header
	title, pageURL := "", ""
	if targets, err := c.ListTargets(ctx); err == nil {
		aid := c.ActiveID()
		for _, t := range targets {
			if t.ID == aid {
				title, pageURL = t.Title, t.URL
				break
			}
		}
	}

	newRefs := make(map[string]int)
	var b strings.Builder
	fmt.Fprintf(&b, "Page: %s (%s)\n", title, pageURL)

	refIdx := 0
	lineCount := 0
	const maxLines = 260

	for _, n := range ordered {
		if n.Ignored || lineCount >= maxLines {
			continue
		}
		role := strVal(n.Role)
		name := strVal(n.Name)
		desc := strVal(n.Description)
		val := strVal(n.Value)

		isInteractive := interactiveRoles[role]
		isContent := contentRoles[role]

		if interactiveOnly && !isInteractive {
			// Keep headings, dialogs, alerts, status, and short labels in DOM order for clear context!
			if role != "heading" && role != "alert" && role != "status" && role != "dialog" && role != "alertdialog" {
				continue
			}
		}
		if !isInteractive && !isContent {
			continue
		}
		if name == "" && val == "" && !isInteractive {
			continue
		}
		if len(name) > 120 {
			name = name[:120] + "…"
		}

		var attrs []string
		for _, p := range n.Properties {
			switch p.Name {
			case "disabled", "checked", "selected", "expanded", "focused", "required":
				if pv := strVal(&p.Value); pv == "true" || pv == "mixed" {
					attrs = append(attrs, p.Name+"="+pv)
				}
			case "placeholder":
				if pv := strVal(&p.Value); pv != "" && pv != name {
					attrs = append(attrs, fmt.Sprintf("placeholder=%q", pv))
				}
			}
		}

		prefix := "  "
		if isInteractive && n.BackendDOMNodeID != 0 {
			refIdx++
			ref := fmt.Sprintf("@e%d", refIdx)
			newRefs[ref] = n.BackendDOMNodeID
			prefix = ref + " "
		}

		fmt.Fprintf(&b, "%s%s", prefix, role)
		if name != "" {
			fmt.Fprintf(&b, " %q", name)
		} else if desc != "" {
			fmt.Fprintf(&b, " %q", desc)
		}
		if val != "" && val != name {
			if len(val) > 80 {
				val = val[:80] + "…"
			}
			fmt.Fprintf(&b, " value=%q", val)
		}
		if len(attrs) > 0 {
			fmt.Fprintf(&b, " [%s]", strings.Join(attrs, " "))
		}
		b.WriteByte('\n')
		lineCount++
	}

	if lineCount == 0 {
		b.WriteString("(no accessible elements found — try screen() or snapshot(wait_ms=2000))\n")
	}

	c.mu.Lock()
	c.refs = newRefs
	c.mu.Unlock()
	return b.String(), refIdx, nil
}

// --- Act operations ---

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
	// Fallback to JS click if element has no layout box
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
	// Focus and clear existing content cleanly (React-compatible)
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
	// Type text using real CDP Input.insertText so React / wallet inputs receive genuine input events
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

	// Pure delay if no condition specified
	if strings.TrimSpace(value) == "" {
		select {
		case <-time.After(time.Duration(timeoutMs) * time.Millisecond):
			return fmt.Sprintf("waited %dms", timeoutMs), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	// Wait for popup / extension window (e.g. value="popup" or "chrome-extension://")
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

	// Otherwise wait for text to appear on current page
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
