package main

// 掉落/拾取单测：字节模板全部来自 13:27 与 13:31 两次手动拾取真值。

import (
	"bytes"
	"testing"
)

// TestBuildDropShow 对齐羊毛落地帧 `17 1a 18 ad`（x=23, y=26, item=44312）。
func TestBuildDropShow(t *testing.T) {
	got := buildDropShow(23, 26, 44312)
	want := testHex(t, "17 1a 18 ad")
	if !bytes.Equal(got, want) {
		t.Fatalf("地面出现\n got=% x\nwant=% x", got, want)
	}
}

// TestBuildItemIn 对齐羊毛入包 `18 ad 00 00 c8 01`（耐久 200）与生虎肉（耐久 40）。
func TestBuildItemIn(t *testing.T) {
	cases := []struct {
		name   string
		itemID uint16
		dura   byte
		hex    string
	}{
		{"羊毛_44312_耐久200", 44312, 200, "18 ad 00 00 c8 01"},
		{"生虎肉_44263_耐久40", 44263, 40, "e7 ac 00 00 28 01"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildItemIn(tc.itemID, tc.dura, 1)
			want := testHex(t, tc.hex)
			if !bytes.Equal(got, want) {
				t.Fatalf("入包\n got=% x\nwant=% x", got, want)
			}
		})
	}
}

// TestBuildDropGone 对齐地面消失 `b3 11 05 00 1a 1a`（jyid=332211）。
func TestBuildDropGone(t *testing.T) {
	got := buildDropGone(332211, 26, 26)
	want := testHex(t, "b3 11 05 00 1a 1a")
	if !bytes.Equal(got, want) {
		t.Fatalf("地面消失\n got=% x\nwant=% x", got, want)
	}
}

// TestGroundPutGet 验证按格存取，以及目标格被占时改放邻近空格。
func TestGroundPutGet(t *testing.T) {
	c := &Conn{ground: map[uint16]uint16{}}

	x, y := c.groundPut(10, 10, 44263)
	if x != 10 || y != 10 {
		t.Fatalf("空格应原地放置，got (%d,%d)", x, y)
	}
	if id, ok := c.groundGet(10, 10); !ok || id != 44263 {
		t.Fatalf("取回 = %d,%v，want 44263,true", id, ok)
	}

	// 同一格再放一件 → 必须挪到别处，且原格不变
	nx, ny := c.groundPut(10, 10, 44308)
	if nx == 10 && ny == 10 {
		t.Fatal("同格再放应换格子")
	}
	if id, _ := c.groundGet(10, 10); id != 44263 {
		t.Fatalf("原格被覆盖了：%d", id)
	}
	if id, ok := c.groundGet(nx, ny); !ok || id != 44308 {
		t.Fatalf("新格 = %d,%v，want 44308,true", id, ok)
	}
}

// TestGroundGetMiss 空格返回 false，手动拾取应静默失败。
func TestGroundGetMiss(t *testing.T) {
	c := &Conn{ground: map[uint16]uint16{}}
	if _, ok := c.groundGet(1, 2); ok {
		t.Fatal("空格不该返回 ok")
	}
}

// TestPickupAllowed 验证三种过滤模式。
func TestPickupAllowed(t *testing.T) {
	items := map[uint32]bool{44263: true}

	if !(serverConfig{PickupMode: pickupAll}).pickupAllowed(1) {
		t.Error("不过滤应放行任意物品")
	}
	if (serverConfig{PickupMode: pickupBlack, PickupItems: items}).pickupAllowed(44263) {
		t.Error("黑名单命中的物品不该自动捡")
	}
	if !(serverConfig{PickupMode: pickupBlack, PickupItems: items}).pickupAllowed(44308) {
		t.Error("黑名单未命中的物品应自动捡")
	}
	if !(serverConfig{PickupMode: pickupWhite, PickupItems: items}).pickupAllowed(44263) {
		t.Error("白名单命中的物品应自动捡")
	}
	if (serverConfig{PickupMode: pickupWhite, PickupItems: items}).pickupAllowed(44308) {
		t.Error("白名单未命中的物品不该自动捡")
	}
}

// TestDropRoll 掉宝率语义：0 不掉、>=100 必掉。
func TestDropRoll(t *testing.T) {
	if dropRoll(0) {
		t.Error("掉宝率 0 不该掉")
	}
	for i := 0; i < 50; i++ {
		if !dropRoll(100) {
			t.Fatal("掉宝率 100 必须必掉")
		}
	}
	_ = dropRoll(30) // 随机档只验证不 panic
}
