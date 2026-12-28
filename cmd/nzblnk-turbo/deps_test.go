package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestNoNetwork: nzblnk-turbo is built without the network (it comes with nzblnk-indexer).
func TestNoNetwork(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skip("go list:", err)
	}
	if strings.Contains(string(out), "/internal/p2p") {
		t.Fatal("nzblnk-turbo links the network")
	}
}
