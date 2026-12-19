package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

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

func orderAXNodesDFS(nodes []axNode) []*axNode {
	byID := make(map[string]*axNode, len(nodes))
	hasParent := make(map[string]bool, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		byID[n.NodeID] = n
		for _, cid := range n.ChildIDs {
			hasParent[cid] = true
		}
	}
	var ordered []*axNode
	visited := make(map[string]bool, len(nodes))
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
	for i := range nodes {
		id := nodes[i].NodeID
		if !hasParent[id] {
			dfs(id)
		}
	}
	for i := range nodes {
		dfs(nodes[i].NodeID)
	}
	return ordered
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

	ordered := orderAXNodesDFS(parsed.Nodes)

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
