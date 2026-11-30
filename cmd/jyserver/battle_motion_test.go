package main

// 战斗单位位置单测（2026-11-30 10:11 真服对照后重写）。
// 真值来源：
//   · 逆向分析-55 样本③ L1122–L1177（7 只白羊，15 组）
//   · 逆向分析-55 样本① L676–L686（2 只黃狗，3 组）
//   · 11-30 10:11 真服单只黃狗 L2802–L2821（5 组，lantern_20261129.jsonl）
//   · 逆向分析-42 / _re/d0/d1_decode_combat.py 10:45:10（C1 挂机大棋盘 7 组）
//   · 玩家 0xD7 的 0xEF 回包：C1 10:41:34.518

import (
	"bytes"
	"testing"
)

func TestBattleGridFromRequestMatchesRealCapture(t *testing.T) {
	// 样本③：7 只白羊小格棋盘 origin=4 base=24 mirror，请求 4..11 → ack 20..27，15 组零例外。
	cases := []struct{ a, b, wantX, wantY byte }{
		{7, 4, 27, 24},   // L1122 → L1123
		{10, 4, 22, 24},  // L1125 → L1126
		{5, 5, 25, 25},   // L1128 → L1129
		{6, 4, 26, 24},   // L1131 → L1132
		{9, 9, 21, 21},   // L1134 → L1135
		{11, 11, 23, 23}, // L1136 → L1137
		{4, 6, 24, 26},   // L1138 → L1139
		{4, 10, 24, 22},  // L1140 → L1141
		{5, 4, 25, 24},   // L1142 → L1143
		{5, 5, 25, 25},   // L1144 → L1145
		{4, 11, 24, 23},  // L1146 → L1147
		{4, 5, 24, 25},   // L1150 → L1151
		{7, 4, 27, 24},   // L1156 → L1157
		{6, 5, 26, 25},   // L1159 → L1160
		{4, 10, 24, 22},  // L1161 → L1162
		{4, 4, 24, 24},   // L1170 → L1171
		{11, 5, 23, 25},  // L1172 → L1173
		{5, 10, 25, 22},  // L1176 → L1177
	}
	for _, tc := range cases {
		gotX, gotY := battleGridFromRequest(tc.a, tc.b)
		if gotX != tc.wantX || gotY != tc.wantY {
			t.Errorf("样本③ 请求(%d,%d) → (%d,%d)，真服为 (%d,%d)",
				tc.a, tc.b, gotX, gotY, tc.wantX, tc.wantY)
		}
	}
}

func TestBattleGridFromRequestSingleDogRealCapture(t *testing.T) {
	// 11-30 10:11 真服纯切磋：1 只黃狗 eid=0x05F67D4B，5 次攻击 5 条 ack，严格 1:1。
	// 首版把请求格 38/39 当成「大棋盘 −4」得到 (34,35)，越出真实棋盘上限 27。
	cases := []struct{ a, b, wantX, wantY byte }{
		{0x26, 0x23, 0x0A, 0x0F}, // L2802 → L2803  (38,35) → (10,15)
		{0x20, 0x22, 0x0C, 0x0E}, // L2805 → L2806  (32,34) → (12,14)
		{0x26, 0x22, 0x0A, 0x0E}, // L2807 → L2808  (38,34) → (10,14)
		{0x26, 0x27, 0x0A, 0x0B}, // L2818 → L2819  (38,39) → (10,11)
		{0x27, 0x27, 0x0B, 0x0B}, // L2820 → L2821  (39,39) → (11,11)
	}
	for _, tc := range cases {
		gotX, gotY := battleGridFromRequest(tc.a, tc.b)
		if gotX != tc.wantX || gotY != tc.wantY {
			t.Errorf("11-30 真服 请求(%d,%d) → (%d,%d)，应为 (%d,%d)",
				tc.a, tc.b, gotX, gotY, tc.wantX, tc.wantY)
		}
	}
}

func TestBattleGridFromRequestTwoDogsRealCapture(t *testing.T) {
	// 样本①：2 只黃狗中格棋盘 origin=24 base=10（非镜像），3 组零例外。
	cases := []struct{ a, b, wantX, wantY byte }{
		{25, 25, 11, 11},
		{28, 24, 14, 10},
		{25, 24, 11, 10},
	}
	for _, tc := range cases {
		gotX, gotY := battleGridFromRequest(tc.a, tc.b)
		if gotX != tc.wantX || gotY != tc.wantY {
			t.Errorf("样本① 请求(%d,%d) → (%d,%d)，应为 (%d,%d)",
				tc.a, tc.b, gotX, gotY, tc.wantX, tc.wantY)
		}
	}
}

func TestBattleGridFromRequestC1LargeBoard(t *testing.T) {
	// 文档 42 C1 10:45:10：X 恒为请求 −4；Y 多数 −4、少数 +4（随单位朝向）。
	// 与切磋棋盘请求区间 32..39 重叠但结果完全不同，必须按 0xD9 分流。
	cases := []struct{ a, b, wantX byte }{
		{0x26, 0x2D, 0x22}, // (38,45) → (34,41)
		{0x25, 0x2C, 0x21}, // (37,44) → (33,40)
		{0x26, 0x2C, 0x22}, // (38,44) → (34,40)
		{0x24, 0x23, 0x20}, // (36,35) → (32,39)  Y 为 +4
		{0x25, 0x22, 0x21}, // (37,34) → (33,38)  Y 为 +4
		{0x26, 0x2E, 0x22}, // (38,46) → (34,42)
		{0x25, 0x2F, 0x21}, // (37,47) → (33,43)
	}
	for _, tc := range cases {
		gotX, gotY := battleGridFromRequestC1(tc.a, tc.b)
		if gotX != tc.wantX {
			t.Errorf("C1 请求(%d,%d) 的 X = %d，应为 %d", tc.a, tc.b, gotX, tc.wantX)
		}
		if gotY != tc.b-4 && gotY != tc.b+4 {
			t.Errorf("C1 请求(%d,%d) 的 Y = %d，真服只取 %d 或 %d", tc.a, tc.b, gotY, tc.b-4, tc.b+4)
		}
	}
}

func TestBattleGridAxisNeverOutOfBoard(t *testing.T) {
	// 首版 bug：ack 尾 2B 用了大地图坐标低字节（83,173），彻底越出战斗棋盘。
	// 四场真服 ack 的实际范围是 4..27，任意输入都必须 clamp 回来。
	for v := 0; v <= 255; v++ {
		got := battleGridAxis(byte(v))
		if got < battleGridMin || got > battleGridMax {
			t.Fatalf("battleGridAxis(%d) = %d，越出棋盘 [%d,%d]", v, got, battleGridMin, battleGridMax)
		}
		c1 := battleGridAxisC1(byte(v))
		if c1 < battleGridMin || c1 > battleGridC1Max {
			t.Fatalf("battleGridAxisC1(%d) = %d，越出 C1 棋盘 [%d,%d]", v, c1, battleGridMin, battleGridC1Max)
		}
	}
	if got := battleGridAxis(0xAD); got > battleGridMax {
		t.Errorf("大地图坐标低字节 0xAD 仍越界：%d", got)
	}
}

func TestBuildBattleFxEF(t *testing.T) {
	truth := testHex(t, "B3 11 05 00 23") // C1 10:41:34.518 S→C 0xEF
	if got := buildBattleFxEF(playerJYID, battleFxPlayerState); !bytes.Equal(got, truth) {
		t.Errorf("0xEF = %X，应为 %X", got, truth)
	}
}

func TestBuildBattleActAckUsesGridCoords(t *testing.T) {
	// 用户 00:13:45 实战日志（C1 挂机路径，收到过 0xD9）：
	// C→S 0xD4 `4B 7D F6 05 32 29 ...`，首版回了 `... 53 AD`（大地图坐标低字节）。
	c1x, c1y := battleGridFromRequestC1(0x32, 0x29)
	if got, want := buildBattleActAck(0x05F67D4B, c1x, c1y), testHex(t, "4B 7D F6 05 2E 25"); !bytes.Equal(got, want) {
		t.Errorf("C1 0xD4 ack = %X，应为 %X", got, want)
	}
	// 11-30 10:11 真服 L2802 → L2803：切磋路径逐字节对照。
	x, y := battleGridFromRequest(0x26, 0x23)
	if got, want := buildBattleActAck(0x05F67D4B, x, y), testHex(t, "4B 7D F6 05 0A 0F"); !bytes.Equal(got, want) {
		t.Errorf("切磋 0xD4 ack = %X，应为 %X", got, want)
	}
}

func TestMotionPointStaysInBoardAndVaries(t *testing.T) {
	seen := map[byte]bool{}
	for seq := uint32(0); seq < uint32(len(battleMotionOffsets)); seq++ {
		x, y := motionPoint(24, 24, seq)
		if x < battleGridMin || x > battleGridMax || y < battleGridMin || y > battleGridMax {
			t.Fatalf("seq=%d 位置 (%d,%d) 越界", seq, x, y)
		}
		seen[x] = true
	}
	if len(seen) < 4 {
		t.Errorf("抖动序列应产生至少 4 个不同格坐标，实际 %d 个", len(seen))
	}
}

func TestMultiMonsterBroadcastDisabledByDefault(t *testing.T) {
	// 真服单/双怪场 1:1，额外位置帧默认必须关闭；
	// 坐标映射是 bug 修复，不受此开关影响。
	if defaultServerConfig().BattleMotionEnabled {
		t.Error("battle_motion_enabled 默认应为 0（真服单/双怪场严格 1:1）")
	}
	if x, y := battleGridFromRequest(0x26, 0x23); x != 0x0A || y != 0x0F {
		t.Errorf("关闭额外广播不应改变格坐标映射：得到 (%d,%d)", x, y)
	}
}

// 11-30 14:11 Go 服复测：C→S 0xD9 `01 00 46 08 08 09 08 0A 08 0B 08
// 0A 09 0B 11 0C 11 0D 11 0E 11`，9 组合法格。
var pool1411 = [][2]byte{
	{0x08, 0x08}, {0x09, 0x08}, {0x0A, 0x08}, {0x0B, 0x08}, {0x0A, 0x09},
	{0x0B, 0x11}, {0x0C, 0x11}, {0x0D, 0x11}, {0x0E, 0x11},
}

func TestBattleGridClampToPoolFrom1411Log(t *testing.T) {
	// 该场 0xD4 请求 `4B 7D F6 05 01 18 ...`，C1 棋盘派生 (4,20)，
	// 旧实现直接下发 `4B 7D F6 05 04 14`，x<8 且 y>17 双双越出合法池，
	// 客户端把黃狗插值到棋盘外。收敛后应为 (8,17)。
	x, y := battleGridFromRequestC1(0x01, 0x18)
	if x != 0x04 || y != 0x14 {
		t.Fatalf("C1 派生格 = (%d,%d)，应为 (4,20)", x, y)
	}
	gx, gy := battleGridClampToPool(x, y, pool1411)
	if gx != 0x08 || gy != 0x11 {
		t.Errorf("收敛后 = (%d,%d)，应为 (8,17)", gx, gy)
	}
	got := buildBattleActAck(0x05F67D4B, gx, gy)
	want := testHex(t, "4B 7D F6 05 08 11")
	if !bytes.Equal(got, want) {
		t.Errorf("0xD4 ack = %X，应为 %X", got, want)
	}
	// 同场 0xD3 上报格全部落在池范围内，印证池就是本场合法棋盘。
	for _, p := range [][2]byte{{10, 12}, {9, 15}, {9, 16}, {10, 13}, {10, 8}} {
		cx, cy := battleGridClampToPool(p[0], p[1], pool1411)
		if cx != p[0] || cy != p[1] {
			t.Errorf("0xD3 格 (%d,%d) 被误改成了 (%d,%d)", p[0], p[1], cx, cy)
		}
	}
}

func TestBattleGridClampToPoolKeepsC1Truth(t *testing.T) {
	// 文档 42 C1 10:45:06：0xD9 池 x31..45 / y30..43，
	// 后续 4 条 ack 本就在范围内，绝不能被 clamp 改坏。
	pool := [][2]byte{
		{0x28, 0x1E}, {0x29, 0x1F}, {0x2A, 0x20}, {0x2B, 0x21}, {0x2C, 0x22},
		{0x2D, 0x23}, {0x1F, 0x2B}, {0x20, 0x2B}, {0x21, 0x2B}, {0x22, 0x2B},
	}
	for _, truth := range [][2]byte{{34, 41}, {33, 40}, {34, 40}, {32, 39}} {
		gx, gy := battleGridClampToPool(truth[0], truth[1], pool)
		if gx != truth[0] || gy != truth[1] {
			t.Errorf("C1 真值 ack (%d,%d) 被改成了 (%d,%d)", truth[0], truth[1], gx, gy)
		}
	}
}

func TestBattleGridClampToPoolNoopWithoutD9(t *testing.T) {
	// 纯切磋路径没有 0xD9，§12 的 23 组真值必须原样保留。
	for _, tc := range []struct{ a, b, x, y byte }{
		{0x26, 0x23, 0x0A, 0x0F},
		{0x27, 0x27, 0x0B, 0x0B},
		{7, 4, 27, 24},
		{25, 25, 11, 11},
	} {
		x, y := battleGridFromRequest(tc.a, tc.b)
		gx, gy := battleGridClampToPool(x, y, nil)
		if gx != tc.x || gy != tc.y {
			t.Errorf("无池时请求(%d,%d) 得到 (%d,%d)，应为 (%d,%d)", tc.a, tc.b, gx, gy, tc.x, tc.y)
		}
	}
}
