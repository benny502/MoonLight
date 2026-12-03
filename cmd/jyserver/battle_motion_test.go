package main

// 战斗单位位置单测（文档 55 §14，2026-11-30 20:31 复测后重写）。
//
// 【定案】S→C 0xD4 尾 2B = C→S 0xD4[4:6] XOR 本场固定掩码 K。
// 下面 45 组是四场真服抓包 + 文档 42 C1 抓包（带 0xD9）抓包的逐字节真值，零例外；
// 全量核对（真服 30 组 1:1 + C1 8 段 127 组）共 157 组同样零例外。
// C1 每次 0xD9 换一次掩码（K=4/43/10/9/17/21/17/22），故 handleBattleGridD9
// 会清除缓存掩码。之前 §12 的「棋盘平面映射」与 §13 的「clamp 到 0xD9 池边界」已被推翻。
//
// 真值来源：
//   · 样本① 2 只黃狗       L680–L685   K=18
//   · 样本② 陶孟邪         L932–L936   K=6
//   · 样本③ 7 只白羊       L1122–L1199 K=28
//   · 11-30 10:11 真服单怪 L2802–L2821 K=44
//   · 文档 42 C1 抓包（带 0xD9）       10:45:10 K=4 / 10:45:43 K=43 / 10:52:48 K=10 / 11:00:02 K=9

import (
	"bytes"
	"encoding/binary"
	"testing"
)

var gridTruths = []struct {
	name  string
	eid   uint32
	mask  byte
	pairs [][4]byte // {reqX, reqY, ackX, ackY}
}{
	{"样本① 2黃狗", 0x05F67D4B, 18, [][4]byte{
		{25, 25, 11, 11}, {28, 24, 14, 10}, {25, 24, 11, 10},
	}},
	{"样本② 陶孟邪", 0x05F67784, 6, [][4]byte{
		{11, 9, 13, 15}, {22, 23, 16, 17},
	}},
	{"样本③ 7白羊", 0x05F67D8F, 28, [][4]byte{
		{7, 4, 27, 24}, {10, 4, 22, 24}, {5, 5, 25, 25}, {6, 4, 26, 24},
		{9, 9, 21, 21}, {11, 11, 23, 23}, {4, 6, 24, 26}, {4, 10, 24, 22},
		{5, 4, 25, 24}, {5, 5, 25, 25}, {4, 11, 24, 23}, {4, 5, 24, 25},
		{7, 4, 27, 24}, {6, 5, 26, 25}, {4, 10, 24, 22}, {4, 4, 24, 24},
		{11, 5, 23, 25}, {5, 5, 25, 25}, {5, 10, 25, 22}, {5, 4, 25, 24},
	}},
	{"11-30 真服单怪", 0x05F67D4B, 44, [][4]byte{
		{38, 35, 10, 15}, {32, 34, 12, 14}, {38, 34, 10, 14},
		{38, 39, 10, 11}, {39, 39, 11, 11},
	}},
	{"C1 10:45:10", 0x05FB0F91, 4, [][4]byte{
		{38, 45, 34, 41}, {37, 44, 33, 40}, {38, 44, 34, 40},
		{36, 35, 32, 39}, {37, 34, 33, 38}, {38, 46, 34, 42}, {37, 47, 33, 43},
	}},
	{"C1 10:45:43", 0x05F80291, 43, [][4]byte{
		{63, 63, 20, 20}, {36, 62, 15, 21}, {57, 63, 18, 20},
		{63, 56, 20, 19}, {58, 56, 17, 19}, {62, 63, 21, 20},
	}},
	{"C1 10:52:48", 0x05FB0FD0, 10, [][4]byte{
		{24, 25, 18, 19}, {24, 31, 18, 21}, {31, 31, 21, 21},
		{4, 31, 14, 21}, {27, 30, 17, 20}, {31, 25, 21, 19},
	}},
	{"C1 11:00:02", 0x05FB0FCF, 9, [][4]byte{
		{26, 26, 19, 19}, {29, 28, 20, 21}, {27, 29, 18, 20},
	}},
}

func TestBattleGridXORLawMatchesAllRealCaptures(t *testing.T) {
	total := 0
	for _, set := range gridTruths {
		for _, p := range set.pairs {
			total++
			if gotX, gotY := p[0]^set.mask, p[1]^set.mask; gotX != p[2] || gotY != p[3] {
				t.Errorf("%s 请求(%d,%d) XOR %d = (%d,%d)，真服 ack 为 (%d,%d)",
					set.name, p[0], p[1], set.mask, gotX, gotY, p[2], p[3])
			}
			want := append([]byte{}, byte(set.eid), byte(set.eid>>8), byte(set.eid>>16), byte(set.eid>>24), p[2], p[3])
			if got := buildBattleActAck(set.eid, p[2], p[3]); !bytes.Equal(got, want) {
				t.Errorf("%s 0xD4 ack = %X，应为 %X", set.name, got, want)
			}
		}
	}
	if total < 45 {
		t.Errorf("真值样本数 %d，预期 ≥45", total)
	}
}

func TestBattleGridDecodeWithManualMaskReproducesRealServer(t *testing.T) {
	// 手动指定 K=44（battle_grid_mask=44）时，11-30 真服单怪场 5 组逐字节复刻，
	// 且解扰结果本就在默认矩形 4..27 内，不该触发任何 clamp。
	for _, set := range gridTruths {
		if set.mask != 44 {
			continue
		}
		for _, p := range set.pairs {
			x, y, clamped := battleGridDecode(p[0], p[1], set.mask, battleGridDefaultRect)
			if x != p[2] || y != p[3] || clamped {
				t.Errorf("请求(%d,%d) 解扰 = (%d,%d) clamped=%v，真服 (%d,%d)",
					p[0], p[1], x, y, clamped, p[2], p[3])
			}
		}
	}
}

// 20:31 与 14:11 两场 Go 服复测的 0xD9 池（9 组，x8..14 / y8..17）。
var pool1411 = [][2]byte{
	{0x08, 0x08}, {0x09, 0x08}, {0x0A, 0x08}, {0x0B, 0x08}, {0x0A, 0x09},
	{0x0B, 0x11}, {0x0C, 0x11}, {0x0D, 0x11}, {0x0E, 0x11},
}

func TestBattleGridRectFromPool(t *testing.T) {
	r := battleGridRectFromPool(pool1411)
	if r.loX != 8 || r.hiX != 14 || r.loY != 8 || r.hiY != 17 {
		t.Errorf("0xD9 池包围盒 = x%d..%d/y%d..%d，应为 x8..14/y8..17", r.loX, r.hiX, r.loY, r.hiY)
	}
	d := battleGridRectFromPool(nil)
	if d != battleGridDefaultRect {
		t.Errorf("无 0xD9 时应用默认矩形 %+v，得到 %+v", battleGridDefaultRect, d)
	}
}

func TestBattleGridAutoMaskFrom2031Log(t *testing.T) {
	// 20:31 复测：两条 C→S 0xD4 请求 (27,31) 与 (26,1)。
	// §13 的 clamp 到池边界回了 (14,17)→(14,8)，跳 9 格，怪直接飞出棋盘。
	// 按 XOR 定律自动求 K 后，两条解出的格都应落在池内、且相邻变化很小。
	r := battleGridRectFromPool(pool1411)
	mask := battleGridAutoMask(27, 31, r)
	if mask != 16 {
		t.Fatalf("自动掩码 = %d，应为 16", mask)
	}
	got := make([][2]byte, 0, 2)
	for _, p := range [][2]byte{{27, 31}, {26, 1}} {
		x, y, clamped := battleGridDecode(p[0], p[1], mask, r)
		if clamped {
			t.Errorf("请求(%d,%d) 解扰 (%d,%d) 越出合法矩形，说明掩码求得不对", p[0], p[1], x, y)
		}
		if x < r.loX || x > r.hiX || y < r.loY || y > r.hiY {
			t.Errorf("请求(%d,%d) → (%d,%d) 越出 x%d..%d/y%d..%d",
				p[0], p[1], x, y, r.loX, r.hiX, r.loY, r.hiY)
		}
		got = append(got, [2]byte{x, y})
	}
	if got[0] != [2]byte{11, 15} || got[1] != [2]byte{10, 17} {
		t.Errorf("两条 ack 格 = %v，应为 [(11,15) (10,17)]", got)
	}
	delta := absInt(int(got[0][0])-int(got[1][0])) + absInt(int(got[0][1])-int(got[1][1]))
	if delta > 3 {
		t.Errorf("两次攻击间格坐标跳了 %d 格（§13 是 9 格），仍会导致怪瞬移", delta)
	}
}

func TestBattleGridAutoMaskFrom1411Log(t *testing.T) {
	// 14:11 复测：请求 (1,24)。旧实现回 (4,20) / clamp 后 (8,17)，
	// 用户第一次报「黃狗移动到地图外」。新实现应解出池内格且不 clamp。
	r := battleGridRectFromPool(pool1411)
	mask := battleGridAutoMask(1, 24, r)
	if mask != 8 {
		t.Fatalf("自动掩码 = %d，应为 8", mask)
	}
	x, y, clamped := battleGridDecode(1, 24, mask, r)
	if x != 9 || y != 16 || clamped {
		t.Errorf("请求(1,24) 解扰 = (%d,%d) clamped=%v，应为 (9,16) false", x, y, clamped)
	}
}

func TestBattleGridAutoMaskNoPool(t *testing.T) {
	// 纯切磋（无 0xD9）：用默认矩形 4..27，解出的格必须合法。
	r := battleGridDefaultRect
	for _, p := range [][2]byte{{38, 35}, {39, 39}, {7, 4}} {
		mask := battleGridAutoMask(p[0], p[1], r)
		x, y, _ := battleGridDecode(p[0], p[1], mask, r)
		if x < r.loX || x > r.hiX || y < r.loY || y > r.hiY {
			t.Errorf("请求(%d,%d) 掩码 %d 解出 (%d,%d) 越界", p[0], p[1], mask, x, y)
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func TestBuildBattleFxEF(t *testing.T) {
	truth := testHex(t, "B3 11 05 00 23") // C1 10:41:34.518 S→C 0xEF
	if got := buildBattleFxEF(playerJYID, battleFxPlayerState); !bytes.Equal(got, truth) {
		t.Errorf("0xEF = %X，应为 %X", got, truth)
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
	// 格坐标解扰是 bug 修复，不受此开关影响。
	if defaultServerConfig().BattleMotionEnabled {
		t.Error("battle_motion_enabled 默认应为 0（真服单/双怪场严格 1:1）")
	}
	if defaultServerConfig().BattleGridMask != -1 {
		t.Error("battle_grid_mask 默认应为 -1（公式：K=(userid+arandseed+6)%50）")
	}
	x, y, _ := battleGridDecode(0x26, 0x23, 44, battleGridDefaultRect)
	if x != 10 || y != 15 {
		t.Errorf("关闭额外广播不应改变格坐标解扰：得到 (%d,%d)", x, y)
	}
}

// 官服 2026-12-02 20:51 不良少年明雷场（badboy_snapshot.pcapng）10 条 0xD4 真值：
// 两轴零例外 ack = 请求 XOR 46。
//
//	(54,54)→(24,24) (55,50)→(25,28) (52,53)→(26,27) (57,54)→(23,24) (55,57)→(25,23)
//	(61,57)→(19,23) (61,61)→(19,19) (56,61)→(22,19) (55,59)→(25,21) (55,58)→(25,20)
//
// 0xD9 池给出的矩形是 x21..27/y17..31，中心正好 (24,24)，所以 auto 掩码用首条请求
// 就能反推出 K=46 —— 官服链路不需要手配 battle_grid_mask。
func TestBattleGridOfficialBadboyXorAuto(t *testing.T) {
	pool := [][2]byte{
		{0x15, 0x11}, {0x16, 0x11}, {0x17, 0x11}, {0x18, 0x11},
		{0x19, 0x11}, {0x1A, 0x11}, {0x1B, 0x11},
		{0x15, 0x1F}, {0x16, 0x1F}, {0x17, 0x1F}, {0x18, 0x1F},
		{0x19, 0x1F}, {0x1A, 0x1F}, {0x1B, 0x1F},
	}
	rect := battleGridRectFromPool(pool)
	if rect.loX != 0x15 || rect.hiX != 0x1B || rect.loY != 0x11 || rect.hiY != 0x1F {
		t.Fatalf("矩形应为 x21..27/y17..31，实际 x%d..%d/y%d..%d", rect.loX, rect.hiX, rect.loY, rect.hiY)
	}

	pairs := [][4]byte{
		{0x36, 0x36, 0x18, 0x18}, {0x37, 0x32, 0x19, 0x1C}, {0x34, 0x35, 0x1A, 0x1B},
		{0x39, 0x36, 0x17, 0x18}, {0x37, 0x39, 0x19, 0x17}, {0x3D, 0x39, 0x13, 0x17},
		{0x3D, 0x3D, 0x13, 0x13}, {0x38, 0x3D, 0x16, 0x13}, {0x37, 0x3B, 0x19, 0x15},
		{0x37, 0x3A, 0x19, 0x14},
	}

	k := battleGridAutoMask(pairs[0][0], pairs[0][1], rect)
	if k != 46 {
		t.Fatalf("auto 掩码应为 46（官服真值），实际 %d —— 若矩形或算法变了需重新核对", k)
	}
	for _, p := range pairs {
		x, y := battleGridDecodeOpen(p[0], p[1], k)
		if x != p[2] || y != p[3] {
			t.Errorf("请求(%d,%d) XOR %d = (%d,%d)，官服真值 (%d,%d)", p[0], p[1], k, x, y, p[2], p[3])
		}
	}
}

// 默认不按 0xD9 矩形收敛：官服真值 ack x=19 低于矩形下限 21，夹进去就错一格。
func TestBattleGridOpenDecodeKeepsOutOfRect(t *testing.T) {
	rect := battleGridRect{loX: 0x15, hiX: 0x1B, loY: 0x11, hiY: 0x1F}
	const k = 46

	// (61,57) → (19,23)：x=19 < 21，打开收敛才能拿到真值。
	if x, y := battleGridDecodeOpen(0x3D, 0x39, k); x != 19 || y != 23 {
		t.Errorf("open 解码应为 (19,23)，实际 (%d,%d)", x, y)
	}
	// 老函数会把它夹到 21 —— 这就是「怪贴地图边」的来源，默认不该走这条。
	if x, y, clamped := battleGridDecode(0x3D, 0x39, k, rect); !clamped || x != 21 || y != 23 {
		t.Errorf("clamp 版应钳到 (21,23) 且标 clamped，实际 (%d,%d) clamped=%v", x, y, clamped)
	}
}

// 文档 55 §20：K = (userid + 0x30 arandseed + 6) % 50 的官服回归。
//
// 数据源 kmulti_snapshot.log（2026-12-03 12:24–12:27，官服 49.234.105.15:6732，
// userid 101750）。只取「真战斗 0x30」（args 27B 且首 dword=0）的 10 场，
// 每场的 K 是用 C→S 0xD4 与 S→C 0xD4 逐字节反推、双轴一致的实测值。
func TestBattleGridMaskFormulaOfficial(t *testing.T) {
	const uid = int32(101750)
	cases := []struct {
		seed int32
		k    byte
	}{
		{0x06589E1F, 0x31}, {0x05058CDD, 0x1B}, {0x042EC6DC, 0x22},
		{0x00DBFB21, 0x1D}, {0x01803307, 0x2B}, {0x02CE8016, 0x2C},
		{0x0536945F, 0x0D}, {0x04CCDB8A, 0x10}, {0x03CF0802, 0x06},
		{0x059EA156, 0x1A},
	}
	for i, c := range cases {
		if got := battleGridMask(uid, c.seed); got != c.k {
			t.Errorf("#%d seed=0x%08X 公式 K=0x%02X，官服实测 0x%02X", i+1, uint32(c.seed), got, c.k)
		}
	}
}

// 反证：私服不适用这条公式 —— 它分发的是**自己改造过的客户端**，协议编码与官方不同，
// 所以私服抓包既不能当公式真值，也不该为它加任何分支（2026-12-03 用户确认）。
//
// 2026-12-03 17:36 私服六怪场：0x30 arandseed=0x02AEFA22，12 组 0xD4 实测 K=0x20，
// 而公式给 0x2F。历史私服 6 场（lantern_20261129.jsonl）同样场场对不上
// （实测 0x2C/0x12/0x30/0x1B，公式 17/12/23/12）。⇒ 私服 K 由它自己的 RNG 出，
// 公式只对官服/官方客户端成立 —— 那正是我们要复刻的目标。
func TestBattleGridMaskFormulaNotForPrivateServer(t *testing.T) {
	const uid = int32(332211)
	const seed = int32(0x02AEFA22)
	if got := battleGridMask(uid, seed); got != 0x2F {
		t.Fatalf("公式应给 0x2F，实际 0x%02X", got)
	}
	if battleGridMask(uid, seed) == 0x20 {
		t.Errorf("公式竟等于私服实测 0x20，说明样本串了")
	}
}

// 0x30 取种子的形态守卫：真战斗 27B 取 args[14:18]；100B+ 的非战斗 0x30 必须拒绝。
//
// 官服 12:24–12:27 抓包里混着 3 条 100B+ 的 0x30（含 CHINAJOY 名串），
// 其 args[14:18] 不是 arandseed。若照取，整场 K 全错、敌人位置整体偏。
func TestBattleSeedFrom30Shape(t *testing.T) {
	real := make([]byte, 27)
	binary.LittleEndian.PutUint32(real[14:18], 0x02AEFA22)
	if s, ok := battleSeedFrom30(real); !ok || s != int32(0x02AEFA22) {
		t.Errorf("27B 真战斗应取到 0x02AEFA22，实际 %d ok=%v", s, ok)
	}
	for _, n := range []int{0, 17, 33, 104} {
		if s, ok := battleSeedFrom30(make([]byte, n)); ok {
			t.Errorf("%dB 不应取种子，实际取到 %d", n, s)
		}
	}
}
