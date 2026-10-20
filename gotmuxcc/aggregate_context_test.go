package gotmuxcc

import (
	"context"
	"fmt"
	"testing"
)

func aggregateResponse(command string, rows ...string) scriptedResponse {
	lines := append([]string{"%begin 1 1 1"}, rows...)
	return scriptedResponse{match: command, lines: append(lines, "%end 1 1 1")}
}

func aggregateTmux(t *testing.T, responses []scriptedResponse) (*Tmux, *scriptedTransport) {
	t.Helper()
	tr := newScriptedTransport(responses)
	tmux := &Tmux{transport: tr, router: newRouterWithInit(tr, false)}
	t.Cleanup(func() { _ = tmux.Close() })
	return tmux, tr
}

func assertCommandCount(t *testing.T, tr *scriptedTransport, want int) {
	t.Helper()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.sent) != want {
		t.Fatalf("got %d commands, want %d: %v", len(tr.sent), want, tr.sent)
	}
}

func linkedWindowRows() []string {
	vars := newQuery(nil).windowVars().variables
	return []string{
		formatRecord(vars, map[string]string{varWindowId: "@1", varSessionName: "alpha", varWindowIndex: "1", varWindowActive: "1"}),
		formatRecord(vars, map[string]string{varWindowId: "@1", varSessionName: "beta", varWindowIndex: "7", varWindowActive: "0"}),
		formatRecord(vars, map[string]string{varWindowId: "@2", varSessionName: "beta", varWindowIndex: "8", varWindowActive: "1"}),
	}
}

func assertLinkedWindows(t *testing.T, windows []*Window) {
	t.Helper()
	if len(windows) != 3 {
		t.Fatalf("got %d window links, want 3", len(windows))
	}
	want := []string{"alpha:1:@1:true", "beta:7:@1:false", "beta:8:@2:true"}
	for i, w := range windows {
		got := fmt.Sprintf("%s:%d:%s:%t", w.Session, w.Index, w.Id, w.Active)
		if got != want[i] {
			t.Errorf("row %d: got %s, want %s", i, got, want[i])
		}
	}
}

func TestListAllWindowsAggregateSuccess(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty=%t", empty), func(t *testing.T) {
			rows := linkedWindowRows()
			if empty {
				rows = nil
			}
			tmux, tr := aggregateTmux(t, []scriptedResponse{aggregateResponse("list-windows -a", rows...)})
			windows, err := tmux.ListAllWindowsContext(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			assertCommandCount(t, tr, 1)
			if empty {
				if len(windows) != 0 {
					t.Fatalf("expected empty result, got %v", windows)
				}
			} else {
				assertLinkedWindows(t, windows)
			}
		})
	}
}

func TestListAllPanesAggregateSuccess(t *testing.T) {
	vars := newQuery(nil).paneVars().variables
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty=%t", empty), func(t *testing.T) {
			rows := []string{
				formatRecord(vars, map[string]string{varPaneId: "%1", varPaneWindowIndex: "1"}),
				formatRecord(vars, map[string]string{varPaneId: "%1", varPaneWindowIndex: "7"}),
				formatRecord(vars, map[string]string{varPaneId: "%2", varPaneWindowIndex: "8"}),
			}
			if empty {
				rows = nil
			}
			tmux, tr := aggregateTmux(t, []scriptedResponse{aggregateResponse("list-panes -a", rows...)})
			panes, err := tmux.ListAllPanesContext(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			assertCommandCount(t, tr, 1)
			if len(panes) != len(rows) {
				t.Fatalf("got %d rows, want %d", len(panes), len(rows))
			}
			if !empty && (panes[0].WindowIndex != 1 || panes[1].WindowIndex != 7 || panes[2].Id != "%2") {
				t.Fatalf("aggregate pane rows changed: %+v", panes)
			}
		})
	}
}
