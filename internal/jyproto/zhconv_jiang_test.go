package jyproto

import "testing"

func TestS2TJiang(t *testing.T) {
	if got := ToTraditional("蒋从良"); got != "蔣從良" {
		t.Errorf("蒋从良 → %s，期望 蔣從良", got)
	}
}
