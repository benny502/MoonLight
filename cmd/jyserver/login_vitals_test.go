package main

// 登录时精气神 0x7B 的时序与帧格式回归（文档 72 §20）。
//
// 官服 2026-12-04 17:49 登录抓包（login_full.log）两段式定案：
//
//	#18  t+87ms   0x7B len=24  15/17/19/FB 只有上限三项，无当前值
//	#55  t+212ms  S→C 0x31     ← 补发锚点（服务端场景就绪）
//	#86  t+244ms  0x7B len=48  15 16 17 18 19 1A 1B 1C 八项全量
//	#87  t+244ms  0x7B len=48  与 #86 逐字节相同（吞帧容错）
//	#88  t+244ms  0x7B len=24  16 18 1A 1B 纯当前四项
//	#219 t+668ms  C→S 0x31     客户端回包，比补发晚 424ms
//
// Go 服此前只在 handleClientInit（C→S 0x31）补一帧六项 + 4 帧上限，
// 时序晚 424ms 且帧格式不符，导致用户 20:49 真帧里面板显示 0。

import (
	"bytes"
	"testing"

	"jyserver/internal/jyevents"
)

// withBurstConn 造一个带抓帧 socket 的连接，账本精设为 25、上限 1060（模拟消点抬高）。
func withBurstConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg := cfg
	cfg = defaultServerConfig()
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.addVitals(vitalsDelta{Jing: 25 - defaultVitals().Jing, JingMax: 1060 - defaultVitals().JingMax})
	return c, sock, func() { cfg = oldCfg }
}

// TestLoginVitalsBurstFrames 补发必须是 2×48B 八项全量 + 1×24B 当前，逐字节吻合官服 #86/#87/#88。
func TestLoginVitalsBurstFrames(t *testing.T) {
	c, sock, done := withBurstConn(t)
	defer done()

	c.sendLoginVitalsBurst()

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 3 {
		t.Fatalf("应补发 3 帧 0x7B（2×全量 + 1×当前），实际 %d 帧：% X", len(frames), frames)
	}
	if len(frames[0]) != 48 || len(frames[1]) != 48 || len(frames[2]) != 24 {
		t.Fatalf("帧长应为 48/48/24，实际 %d/%d/%d", len(frames[0]), len(frames[1]), len(frames[2]))
	}
	// 官服 #86 = #87 逐字节相同（吞帧容错）
	if !bytes.Equal(frames[0], frames[1]) {
		t.Fatalf("两帧全量应逐字节相同，实际\n#1 % X\n#2 % X", frames[0], frames[1])
	}

	// 八项 id 必须是 15 16 17 18 19 1A 1B 1C，每项 6 字节 <id><01><u32>。
	wantIDs := []byte{0x15, 0x16, 0x17, 0x18, 0x19, 0x1A, 0x1B, 0x1C}
	for i, id := range wantIDs {
		off := i * 6
		if frames[0][off] != id || frames[0][off+1] != 1 {
			t.Fatalf("全量帧第 %d 项应为 id=0x%02X flag=01，实际 % X", i+1, id, frames[0][off:off+2])
		}
	}
	// 当前四项 id 16/18/1A/1B。
	wantCur := []byte{0x16, 0x18, 0x1A, 0x1B}
	for i, id := range wantCur {
		off := i * 6
		if frames[2][off] != id || frames[2][off+1] != 1 {
			t.Fatalf("当前帧第 %d 项应为 id=0x%02X flag=01，实际 % X", i+1, id, frames[2][off:off+2])
		}
	}
}

// TestLoginVitalsBurstUsesLedger 全量帧里的精=25、精上限=1060 必须取账本，不是 0x1E 模板 260。
func TestLoginVitalsBurstUsesLedger(t *testing.T) {
	c, sock, done := withBurstConn(t)
	defer done()

	c.sendLoginVitalsBurst()

	frames := framesByCmd(sock, cmdAttr7B)
	full := frames[0]
	u32 := func(b []byte) int {
		return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24
	}
	// 第 0 项 = 精上限 0x15，第 1 项 = 精当前 0x16。
	if got := u32(full[2:6]); got != 1060 {
		t.Fatalf("精上限应取账本 1060，实际 %d（帧 % X）", got, full[2:6])
	}
	if got := u32(full[8:12]); got != 25 {
		t.Fatalf("当前精应取账本 25，实际 %d（帧 % X）", got, full[8:12])
	}
	// 当前帧首项 0x16 也必须是 25。
	if got := u32(frames[2][2:6]); got != 25 {
		t.Fatalf("当前帧精应为 25，实际 %d", got)
	}
}

// TestLearnVitalsBurstFrames 消点回填必须复用官服登录 #86/#87/#88 的帧形态：
// 2 帧逐字节相同的 48B 八项全量 + 1 帧 24B 当前，且值取账本（文档 72 §21）。
func TestLearnVitalsBurstFrames(t *testing.T) {
	c, sock, done := withBurstConn(t)
	defer done()

	c.sendLearnVitalsBurst()

	frames := framesByCmd(sock, cmdAttr7B)
	if len(frames) != 3 || len(frames[0]) != 48 || len(frames[1]) != 48 || len(frames[2]) != 24 {
		t.Fatalf("消点回填应为 48/48/24 三帧，实际 %d 帧 %v", len(frames), frameLens(frames))
	}
	if !bytes.Equal(frames[0], frames[1]) {
		t.Fatalf("两帧全量应逐字节相同（吞帧容错），实际\n#1 % X\n#2 % X", frames[0], frames[1])
	}
	u32 := func(b []byte) int {
		return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24
	}
	// 账本精 25、精上限 1060（withBurstConn 设定），全量帧第 0/1 项即上限/当前。
	if got := u32(frames[0][2:6]); got != 1060 {
		t.Fatalf("消点回填精上限应取账本 1060，实际 %d", got)
	}
	if got := u32(frames[0][8:12]); got != 25 {
		t.Fatalf("消点回填当前精应取账本 25，实际 %d", got)
	}
	// 当前帧首项 0x16 也必须是账本当前精。
	if got := u32(frames[2][2:6]); got != 25 {
		t.Fatalf("消点回填当前帧精应为 25，实际 %d", got)
	}
}

// frameLens 仅用于测试失败信息。
func frameLens(frames [][]byte) []int {
	out := make([]int, len(frames))
	for i, f := range frames {
		out[i] = len(f)
	}
	return out
}

// TestLoginVitalsBurstByteExact 用官服 #86 的字节形态钉死：15 01 2F 01 00 00 = 精上限 303。
func TestLoginVitalsBurstByteExact(t *testing.T) {
	c, sock, done := withBurstConn(t)
	defer done()
	// 把账本改成官服样本值：精上限 303、气上限 210、神上限 367、内力上限 10。
	v := c.vSnapshot()
	c.addVitals(vitalsDelta{
		JingMax: 303 - v.JingMax,
		QiMax:   210 - v.QiMax,
		ShenMax: 367 - v.ShenMax,
		NeiMax:  10 - v.NeiMax,
	})

	c.sendLoginVitalsBurst()
	got := framesByCmd(sock, cmdAttr7B)[0]
	want := []byte{
		0x15, 0x01, 0x2F, 0x01, 0x00, 0x00, // 精上限 303
		0x16, 0x01, 0x19, 0x00, 0x00, 0x00, // 当前精 25
		0x17, 0x01, 0xD2, 0x00, 0x00, 0x00, // 气上限 210
		0x18, 0x01, 0x6C, 0x00, 0x00, 0x00, // 当前气 108
		0x19, 0x01, 0x6F, 0x01, 0x00, 0x00, // 神上限 367
		0x1A, 0x01, 0x34, 0x01, 0x00, 0x00, // 当前神 308
		0x1B, 0x01, 0x01, 0x00, 0x00, 0x00, // 当前内力 1
		0x1C, 0x01, 0x0A, 0x00, 0x00, 0x00, // 内力上限 10
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("全量帧与官服字节形态不符\n实际 % X\n期望 % X", got, want)
	}
}
