package gotmuxcc

import "testing"

func TestNewSocketEmptyPath(t *testing.T) {
	if sock := newSocket(""); sock != nil {
		t.Fatalf("expected nil socket for the default path, got %#v", sock)
	}
}

func TestNewSocketRecordsPath(t *testing.T) {
	sock := newSocket("/tmp/tmux-valid")
	if sock == nil || sock.Path != "/tmp/tmux-valid" {
		t.Fatalf("unexpected socket: %#v", sock)
	}
}
