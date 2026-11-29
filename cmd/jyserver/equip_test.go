package main

import (
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
)

// 真实样本：用户 2026-11-29 11:36:07.195 的 Go 服日志
//
//	C->S cmd=0x61 len=3 args=05 51 0F
//
// 51 0F = 0x0F51 = 3921 = 蔣家心法，武学系数.csv 装备位置 {心;}，
// 与灯笼「内」页截图、0xAA 下发的 3921/等级2 一一对应。
var equipSample = []byte{0x05, 0x51, 0x0F}

// withEquipConn 造一个带抓帧 socket 的连接，并返回恢复全局配置/静态表的函数。
func withEquipConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	oldCfg, oldTables := cfg, setup.tables
	cfg = defaultServerConfig()
	setup.tables = &jydata.Tables{Skills: map[uint32]*jydata.SkillCoef{
		3921: {Name: "蔣家心法", EquipPos: "{心;}"},
		3924: {Name: "中鋒刀法", EquipPos: "{刀;格;}"},
	}}
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Skills[3921] = 2
	return c, sock, func() { cfg, setup.tables = oldCfg, oldTables }
}

// TestEquip61ParsesAndStores 回归：3 字节上行解出槽位/武功 id，写进存档状态，
// 且**默认不下发任何 0x61 帧**（确认帧未抓包定案，不猜）。
func TestEquip61ParsesAndStores(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, equipSample)

	if got := equippedSkillOf(c, 0x05); got != 3921 {
		t.Fatalf("槽位 0x05 应装备 3921，得到 %d", got)
	}
	if frames := framesByCmd(sock, cmdEquip61); len(frames) != 0 {
		t.Fatalf("默认 none 模式不该下发 0x61，实际 %d 帧", len(frames))
	}
}

// TestEquip61EchoMode 实验开关：配置 echo 时回一条原样载荷，便于真机试探
// 「客户端是否需要服务端确认帧」。
func TestEquip61EchoMode(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()
	cfg.EquipReplyMode = "echo"

	handleEquip61(c, equipSample)

	frames := framesByCmd(sock, cmdEquip61)
	if len(frames) != 1 {
		t.Fatalf("echo 模式应回 1 帧 0x61，实际 %d", len(frames))
	}
	if string(frames[0]) != string(equipSample) {
		t.Fatalf("回声载荷应为 % X，实际 % X", equipSample, frames[0])
	}
}

// TestEquip61Cancel 取消选择（id=0）应清掉该槽，而不是留下旧武功。
func TestEquip61Cancel(t *testing.T) {
	c, _, done := withEquipConn(t)
	defer done()

	handleEquip61(c, equipSample)
	if got := equippedSkillOf(c, 0x05); got != 3921 {
		t.Fatalf("预置失败，得到 %d", got)
	}
	handleEquip61(c, []byte{0x05, 0x00, 0x00})
	if got := equippedSkillOf(c, 0x05); got != 0 {
		t.Fatalf("取消后槽位应为空，得到 %d", got)
	}
}

// TestEquip61ShortPacket 短包（疑似 UnSelectWu 的另一形态）不能 panic，也不能写状态。
func TestEquip61ShortPacket(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x05, 0x00})

	if got := equippedSkillOf(c, 0x05); got != 0 {
		t.Fatalf("短包不该写槽位，得到 %d", got)
	}
	if frames := framesByCmd(sock, cmdEquip61); len(frames) != 0 {
		t.Fatalf("短包不该回 0x61，实际 %d 帧", len(frames))
	}
}

// TestEquip61ExtraArgs 更长的上行包（切换/多槽位候选形态）也解析前 3 字节，
// 多余部分只进日志，不破坏存档。
func TestEquip61ExtraArgs(t *testing.T) {
	c, _, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x05, 0x51, 0x0F, 0x02, 0x00, 0x00, 0x00})

	if got := equippedSkillOf(c, 0x05); got != 3921 {
		t.Fatalf("长包前 3 字节应解出 3921，得到 %d", got)
	}
}

// TestEquip61RealSession16Slots 用户 2026-11-29 12:00 的真实连续三条：
//
//	args=00 54 0F  槽0  ← 中鋒刀法 3924
//	args=05 51 0F  槽5  ← 蔣家心法 3921
//	args=0D 54 0F  槽13 ← 中鋒刀法 3924（同一门武功占两个槽）
//
// 这条同时钉住「首字节是 16 槽索引，不是武功类别/子命令码」：
// 若是类别，3924 不可能出现在两个不同的首字节上。
func TestEquip61RealSession16Slots(t *testing.T) {
	c, _, done := withEquipConn(t)
	defer done()
	c.evState.Skills[3924] = 1

	for _, raw := range [][]byte{
		{0x00, 0x54, 0x0F},
		{0x05, 0x51, 0x0F},
		{0x0D, 0x54, 0x0F},
	} {
		handleEquip61(c, raw)
	}

	slots := equippedSlots(c)
	if len(slots) != 16 {
		t.Fatalf("装备表应固定 16 槽，得到 %d", len(slots))
	}
	for slot, want := range map[byte]uint16{0: 3924, 5: 3921, 13: 3924} {
		if got := equippedSkillOf(c, slot); got != want {
			t.Fatalf("槽 %d 应为 %d，得到 %d", slot, want, got)
		}
	}
	if got, want := formatEquipSlots(slots), "0:3924 5:3921 13:3924"; got != want {
		t.Fatalf("整表日志应为 %q，得到 %q", want, got)
	}
}
