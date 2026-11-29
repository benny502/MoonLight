package main

// 战斗单位位置单测（2026-11-30 联调修复）。
// 真值来源：
//   · 逆向分析-55 样本③ L1122–L1177（15 组不同请求坐标，逐字节摘自真服抓包）
//   · 逆向分析-42 / _re/d0/d1_decode_combat.py 10:45:10（C1 大棋盘 7 组）
//   · 玩家 0xD7 的 0xEF 回包：C1 10:41:34.518

import (
	"bytes"
	"testing"
)

func TestBattleGridFromRequestMatchesRealCapture(t *testing.T) {
	// 文档 55 样本③：请求坐标 4..11 → ack 坐标 21..27 / 15..26，15 组零例外。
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
			t.Errorf("请求(%d,%d) → (%d,%d)，真服为 (%d,%d)",
				tc.a, tc.b, gotX, gotY, tc.wantX, tc.wantY)
		}
	}
}

func TestBattleGridFromRequestC1LargeBoard(t *testing.T) {
	// 文档 42 C1 10:45:10：X 恒为请求 −4；Y 多数 −4、少数 +4（随单位朝向）。
	cases := []struct{ a, b, wantX, wantY byte }{
		{0x26, 0x2D, 0x22, 0x29}, // (38,45) → (34,41)
		{0x25, 0x2C, 0x21, 0x28}, // (37,44) → (33,40)
		{0x26, 0x2C, 0x22, 0x28}, // (38,44) → (34,40)
		{0x24, 0x23, 0x20, 0x27}, // (36,35) → (32,39)  Y 为 +4
		{0x25, 0x22, 0x21, 0x26}, // (37,34) → (33,38)  Y 为 +4
		{0x26, 0x2E, 0x22, 0x2A}, // (38,46) → (34,42)
		{0x25, 0x2F, 0x21, 0x2B}, // (37,47) → (33,43)
	}
	for _, tc := range cases {
		gotX, gotY := battleGridFromRequest(tc.a, tc.b)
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
	// 这里保证任意输入都落在 4..0x3F，且实测那组请求不再产生越界值。
	for v := 0; v <= 255; v++ {
		got := battleGridAxis(byte(v))
		if got < battleGridMin || got > battleGridMax {
			t.Fatalf("battleGridAxis(%d) = %d，越出棋盘 [%d,%d]", v, got, battleGridMin, battleGridMax)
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
	// 用户 00:13:45 实战日志：C→S 0xD4 `4B 7D F6 05 32 29 ...`，
	// 首版回了 `4B 7D F6 05 53 AD`（大地图坐标低字节）；修复后应为 (46,37)。
	x, y := battleGridFromRequest(0x32, 0x29)
	got := buildBattleActAck(0x05F67D4B, x, y)
	want := testHex(t, "4B 7D F6 05 2E 25")
	if !bytes.Equal(got, want) {
		t.Errorf("0xD4 ack = %X，应为 %X", got, want)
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
