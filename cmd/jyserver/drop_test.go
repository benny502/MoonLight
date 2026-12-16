package main

// 掉落/拾取单测：字节模板全部来自 13:27 与 13:31 两次手动拾取真值。

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
)

// TestBuildDropShow 对齐羊毛落地帧 `17 1a 18 ad`（x=23, y=26, item=44312）。
func TestBuildDropShow(t *testing.T) {
	got := buildDropShow(23, 26, 44312)
	want := testHex(t, "17 1a 18 ad")
	if !bytes.Equal(got, want) {
		t.Fatalf("地面出现\n got=% x\nwant=% x", got, want)
	}
}

// TestDropChanceMultiplier 掉落概率 = NPC掉落.csv 掉宝率 × [drop] drop_rate。
// 原表全是 100 ⇒ 默认必掉；配置 50 后每件独立 50%。
func TestDropChanceMultiplier(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()

	cases := []struct {
		name          string
		table, global uint32
		want          uint32
	}{
		{"默认必掉", 100, 100, 100},
		{"总开关50", 100, 50, 50},
		{"总开关0", 100, 0, 0},
		{"表20再乘50", 20, 50, 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg.DropRate = int(tc.global)
			if got := dropChance(tc.table); got != tc.want {
				t.Errorf("表 %d%% × 总开关 %d%% = %d%%，期望 %d%%", tc.table, tc.global, got, tc.want)
			}
		})
	}
}

// TestConfigDropRate 配置解析：只接受 0..100 的整数，越界/非数字不影响当前值。
func TestConfigDropRate(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()
	cfg = defaultServerConfig()
	applyConfig([]byte("[drop]\ndrop_rate=50\n"))
	if cfg.DropRate != 50 {
		t.Fatalf("drop_rate=50 解析为 %d", cfg.DropRate)
	}
	applyConfig([]byte("[drop]\ndrop_rate=150\n"))
	if cfg.DropRate != 50 {
		t.Fatalf("越界值不应覆盖当前配置，实际 %d", cfg.DropRate)
	}
	applyConfig([]byte("[drop]\ndrop_rate=0\n"))
	if cfg.DropRate != 0 {
		t.Fatalf("drop_rate=0 应完全不掉，实际 %d", cfg.DropRate)
	}
}

// TestDropPosUsesBattleGrid 掉落落点必须用战斗格坐标（C→S 0xD3 前 2B），
// 不能拿世界地图 lastX/lastY 再 clamp 成 u8（会恒得 255,255，掉落全部堆到棋盘外）。
func TestDropPosUsesBattleGrid(t *testing.T) {
	c := &Conn{lastX: 8582, lastY: 2978, log: &Logger{}}

	// 未收到 0xD3、无 0xD9 格池：用默认战斗矩形 4..27 中心兜底，不能出现 255。
	for i := 0; i < 50; i++ {
		x, y := c.dropPos()
		if x > 30 || y > 30 {
			t.Fatalf("无 0xD3 时落点应在战斗棋盘内，实际 (%d,%d)", x, y)
		}
	}

	// 收到 0xD3 `17 1A ...` = 玩家战斗格 (23,26) 后，落点应围绕它 ±1。
	handleBattleMiscD3(c, testHex(t, "17 1A A6 25 88 0F 01"))
	for i := 0; i < 200; i++ {
		x, y := c.dropPos()
		if x < 22 || x > 24 || y < 25 || y > 27 {
			t.Fatalf("玩家格(23,26) 的落点越界（应 ±1）(%d,%d)", x, y)
		}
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

// TestSendBackpackOnLogin 回归：存档里的背包物品必须在登录时用 0x77 补发，
// 否则客户端背包是空的（0x1E 物品区只写标记，不写普通物品）。
// 2026-12-08 本服账号存档 19 件、重登后一件都看不到的缺口。
func TestSendBackpackOnLogin(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()

	c.evState.Items = map[int]int{} // 清掉 withItemEquipConn 预置的传家宝
	setup.tables.Equipment[25092] = &jydata.Equipment{ItemID: 25092, Name: "大锅盖", Durability: 200}
	c.evState.Items[25092] = 1
	c.evState.Items[11199] = 2 // 砍柴刀，装备表没定义，耐久退回 1

	before := map[int]int{}
	for id, n := range c.evState.Items {
		before[id] = n
	}

	c.sendBackpackOnLogin()

	frames := framesByCmd(sock, cmdItemIn77)
	if len(frames) != 3 {
		t.Fatalf("补发 0x77 帧数 = %d，期望 1+2=3", len(frames))
	}
	// 按 id 排序：11199 两件、25092 一件
	want11199 := []byte{0xBF, 0x2B, 0x00, 0x00, 0x01, 0x01} // 11199=0x2BBF 耐久退回1
	want25092 := []byte{0x04, 0x62, 0x00, 0x00, 0xC8, 0x01} // 25092=0x6204 耐久200
	for i := 0; i < 2; i++ {
		if string(frames[i]) != string(want11199) {
			t.Fatalf("第%d件砍柴刀帧不符：want % X got % X", i+1, want11199, frames[i])
		}
	}
	if string(frames[2]) != string(want25092) {
		t.Fatalf("大锅盖帧不符：want % X got % X", want25092, frames[2])
	}
	// stateDelta=0：账本不能被补发再入一遍
	for id, n := range before {
		if c.evState.Items[id] != n {
			t.Errorf("补发改动了账本：物品 %d %d→%d", id, n, c.evState.Items[id])
		}
	}
}

// TestSendBackpackOnLoginEmpty 回归：空背包不发任何帧。
func TestSendBackpackOnLoginEmpty(t *testing.T) {
	c, sock, done := withItemEquipConn(t)
	defer done()
	c.evState.Items = map[int]int{}
	c.sendBackpackOnLogin()
	if frames := framesByCmd(sock, cmdItemIn77); len(frames) != 0 {
		t.Fatalf("空背包却发了 %d 帧 0x77", len(frames))
	}
}
