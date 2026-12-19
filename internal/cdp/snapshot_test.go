package cdp

import "testing"

func TestOrderAXNodesDFS(t *testing.T) {
	// Deliberately out-of-order slice to verify true DOM preorder traversal via ChildIDs
	nodes := []axNode{
		{NodeID: "btn1", Role: &axValue{Value: "button"}, Name: &axValue{Value: "Submit"}},
		{NodeID: "root", Role: &axValue{Value: "RootWebArea"}, ChildIDs: []string{"sec1", "sec2"}},
		{NodeID: "sec2", Role: &axValue{Value: "generic"}, ChildIDs: []string{"btn1"}},
		{NodeID: "sec1", Role: &axValue{Value: "generic"}, ChildIDs: []string{"h1"}},
		{NodeID: "h1", Role: &axValue{Value: "heading"}, Name: &axValue{Value: "Title"}},
	}
	ordered := orderAXNodesDFS(nodes)
	want := []string{"root", "sec1", "h1", "sec2", "btn1"}
	if len(ordered) != len(want) {
		t.Fatalf("expected %d nodes, got %d", len(want), len(ordered))
	}
	for i, id := range want {
		if ordered[i].NodeID != id {
			t.Fatalf("at index %d: want %s, got %s", i, id, ordered[i].NodeID)
		}
	}
}
