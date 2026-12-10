package main

// 登录「成绩」基准值回归：0x1E 必须写存档真值 + 登录后补发 0x7B 四项。
//
// 背景（2026-12-07 用户实测）：战斗结算弹窗显示「得到学点：44756」。
// 服务端从头到尾只发绝对值（私服 DFD8.ecode 423 行同样只发绝对值，
// 「本次获得」由客户端用「新绝对值 − 本地记住的旧值」算），
// 所以旧值必须是真值。旧实现 0x1E 里学点槽是模板残留 100，
// 客户端首次结算拿 52768 去减，就弹出天文数字。
//
// 本文件锁死两件事：
//  1. sendCharData 的 0x1E 载荷里，学点/杀气/名声/历练 = 存档值；
//  2. 登录补发帧含 2B 实战 / 28 学点 / 37 杀气 / 3C 金钱，且与私服结算帧同序。

import (
	"testing"

	"jyserver/internal/jyevents"
)

// payloadByCmd 取所有指定命令字的载荷，兼容短包（0xF4 0x44 len cmd）与
// 长包（0xF5 0xB3 u16len cmd）两种帧头。
//
// framesByCmd 只认短包（0x1E 有 1413 字节，走长包头），所以这里单独实现。
func payloadByCmd(s *captureSock, cmd byte) [][]byte {
	var out [][]byte
	for _, f := range s.frames {
		if len(f) < 4 {
			continue
		}
		switch {
		case f[0] == 0xF4 && f[1] == 0x44 && f[3] == cmd:
			out = append(out, f[4:])
		case f[0] == 0xF5 && f[1] == 0xB3 && len(f) >= 5 && f[4] == cmd:
			out = append(out, f[5:])
		}
	}
	return out
}

// scoreConn 造一个带抓帧 socket 的连接，账本写入一组成绩。
func scoreConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg, oldMoney := cfg, setup.money
	cfg = defaultServerConfig()
	setup.money = 100000 // 模板默认值：用来证明我们没在用它的
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Attrs["实战经验"] = 15600
	c.evState.Attrs[attrStudyPoints] = 52768
	c.evState.Attrs["杀气"] = 260
	c.evState.Attrs["金钱"] = 100100
	c.evState.Attrs["名声"] = 12
	c.evState.Attrs["历练"] = 34
	return c, sock, func() { cfg, setup.money = oldCfg, oldMoney }
}

// TestCharDataWritesLedgerScores 0x1E 必须把存档成绩写进去，且落在私服源码核对的槽位。
//
// 学点(2B @ 距尾 829) / 实战(4B @ 819) / 杀气(4B @ 791) / 金钱(4B @ 778) / 名声(4B @ 774)，
// 依据私服 `窗口1程序集.ecode:3330` 的 0x1E 拼接串（见 attrsend.go attrSlots 注释）。
// 用载荷长度反推偏移读取，不写死绝对偏移——标记/装备区会撑长载荷。
func TestCharDataWritesLedgerScores(t *testing.T) {
	c, sock, done := scoreConn(t)
	defer done()

	c.sendCharData()

	frames := payloadByCmd(sock, cmdCharData)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x1E，实际 %d 帧", len(frames))
	}
	payload := frames[0]
	for _, tc := range []struct {
		name string
		want int
	}{
		{attrStudyPoints, 52768},
		{"实战经验", 15600},
		{"杀气", 260},
		{"名声", 12},
		{"历练", 34},
		{"金钱", 100100},
	} {
		slot := attrSlots[tc.name]
		off := len(payload) - slot.FromEnd
		if off < 0 || off+slot.Width > len(payload) {
			t.Fatalf("%s 槽位越界：off=%d 载荷=%d", tc.name, off, len(payload))
		}
		got := readAttrLE(payload[off:], slot.Width, slot.Signed)
		if got != tc.want {
			t.Errorf("%s 槽 = %d，应为存档值 %d（off=%d，载荷 %d 字节）",
				tc.name, got, tc.want, off, len(payload))
		}
	}
}

// TestCharDataScoreSlotSpacing 学点与实战必须相隔 10 字节（2 + 8 个 0）。
//
// 私服拼接串是 `xuedian16 + 00×8 + shizhan16`；这条间距是判断「偏移有没有整体错位」
// 的最硬指标：只要学点写对了而实战差 8，说明中间那段常量被踩了。
func TestCharDataScoreSlotSpacing(t *testing.T) {
	c, sock, done := scoreConn(t)
	defer done()

	c.sendCharData()
	payload := payloadByCmd(sock, cmdCharData)[0]

	study := len(payload) - attrSlots[attrStudyPoints].FromEnd
	combat := len(payload) - attrSlots["实战经验"].FromEnd
	if study+2+8 != combat {
		t.Fatalf("学点 off=%d、实战 off=%d，应相隔 10 字节", study, combat)
	}
	for i := study + 2; i < combat; i++ {
		if payload[i] != 0 {
			t.Fatalf("学点与实战之间的 8 字节应全为 0，off=%d 是 %02X", i, payload[i])
		}
	}
}

// TestLoginScoreBurstFrames 登录补发一帧 0x7B，四条按 2B/28/37/3C 排列。
//
// 顺序不是随便定的：私服 DFD8.ecode 423 行的结算帧就是这个顺序，
// 客户端按 id 取值，顺序错不影响解析，但和真服逐字节对齐便于抓包比对。
func TestLoginScoreBurstFrames(t *testing.T) {
	c, sock, done := scoreConn(t)
	defer done()

	c.sendLoginScoreBurst()

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x7B，实际 %d 帧：% X", len(frames), frames)
	}
	got := frames[0]
	want := []byte{
		0x2B, 0x01, 0xF0, 0x3C, 0x00, 0x00, // 实战 15600
		0x28, 0x01, 0x20, 0xCE, 0x00, 0x00, // 学点 52768
		0x37, 0x01, 0x04, 0x01, 0x00, 0x00, // 杀气 260
		0x3C, 0x01, 0x04, 0x87, 0x01, 0x00, // 金钱 100100
	}
	if len(got) != len(want) {
		t.Fatalf("0x7B 长度 %d，应为 %d：% X", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("0x7B 第 %d 字节 %02X，应为 %02X\n实际：% X\n期望：% X",
				i, got[i], want[i], got, want)
		}
	}
}

// TestLoginScoreBurstEmptyLedger 账本没这些键时一帧都不发（新号登录不刷屏）。
func TestLoginScoreBurstEmptyLedger(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()

	c.sendLoginScoreBurst()

	if frames := framesByCmd(sock, cmdAttr7B); len(frames) != 0 {
		t.Fatalf("空账本不该发 0x7B，实际 %d 帧：% X", len(frames), frames)
	}
}

// TestSettleKillsCapsStudyPoints 学点必须夹在 65200（私服 DFD8.ecode 同值）。
//
// 客户端把学点存在 u16 字段里（运行时 obj+0x86），涨到 65536 会回绕成 0，
// 面板直接从满值跳回零，看起来像「学点被清空」。
func TestSettleKillsCapsStudyPoints(t *testing.T) {
	oldCfg := cfg
	defer func() { cfg = oldCfg }()
	cfg = defaultServerConfig()
	cfg.HitMultiplier = 10

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Attrs[attrStudyPoints] = studyPointsCap - 10
	c.evState.Attrs["实战经验"] = 15600

	c.settleKills(1) // 单杀名义 +300，但到顶前只剩 10 额度，实际到账 +10

	if got := c.evState.Attrs[attrStudyPoints]; got != studyPointsCap {
		t.Fatalf("学点 = %d，应被夹在 %d", got, studyPointsCap)
	}
	// 夹住之后下发的 0x7B 也必须是夹后的值，否则面板又会被推回回绕值。
	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) == 0 {
		t.Fatal("结算应下发 0x7B")
	}
	last := frames[len(frames)-1]
	for i := 0; i+5 < len(last); i += 6 {
		if last[i] == AttrIDStudy {
			got := int(last[i+2]) | int(last[i+3])<<8 | int(last[i+4])<<16 | int(last[i+5])<<24
			if got != studyPointsCap {
				t.Fatalf("0x7B 学点 = %d，应为 %d", got, studyPointsCap)
			}
			return
		}
	}
	t.Fatal("0x7B 里没有 0x28 学点条目")
}
