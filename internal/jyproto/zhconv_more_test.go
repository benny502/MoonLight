package jyproto

import "testing"

func TestS2TSomeBasics(t *testing.T) {
	pairs := map[string]string{"内": "內", "术": "術", "尘": "塵", "斗": "鬥"}
	for s, want := range pairs {
		if got := ToTraditional(s); got != want {
			t.Errorf("%s → %s，期望 %s", s, got, want)
		}
	}
	if got := ToTraditional("基本内功"); got != "基本內功" {
		t.Errorf("基本内功 → %s", got)
	}
}
