package main

import "testing"

// 最近邻推断：应挑距离最近的那个，且太远时不返回。
func TestNearestEntity(t *testing.T) {
	oldNPCs := setup.npcs
	defer func() { setup.npcs = oldNPCs }()

	setup.npcs = []npcDef{
		{ID: 111, X: 1000, Y: 1000},
		{ID: 222, X: 1050, Y: 1000}, // 最近
		{ID: 333, X: 2000, Y: 2000},
	}
	c := &Conn{lastX: 1060, lastY: 1010}
	id, ok := c.nearestEntity()
	if !ok || id != 222 {
		t.Fatalf("应推论为 222，实际 ok=%v id=%d", ok, id)
	}

	// 站得很远 → 不给结论
	c2 := &Conn{lastX: 50, lastY: 50}
	if _, ok := c2.nearestEntity(); ok {
		t.Fatal("距离过远时不应返回实体")
	}

	// 没有 NPC 表
	setup.npcs = nil
	if _, ok := c.nearestEntity(); ok {
		t.Fatal("NPC 表为空时不应返回")
	}
}
