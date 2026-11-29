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
// 并按真服实测回 1 帧 S→C 0x6E（不是 0x61）。
func TestEquip61ParsesAndStores(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, equipSample)

	if got := equippedSkillOf(c, 0x05); got != 3921 {
		t.Fatalf("槽位 0x05 应装备 3921，得到 %d", got)
	}
	if frames := framesByCmd(sock, cmdEquip61); len(frames) != 0 {
		t.Fatalf("不该下发 S->C 0x61，实际 %d 帧", len(frames))
	}
	acks := framesByCmd(sock, cmdEquipAck6E)
	if len(acks) != 1 || string(acks[0]) != string(equipSample) {
		t.Fatalf("默认应回 1 帧 0x6E + 原样 3 字节，实际 % X", acks)
	}
}

// TestEquip61EchoMode 旧实验开关（真服抓包已证伪）：echo 回的是 0x61，
// 仅保留做对照，生产配置不该使用。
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

// TestEquip61NoneMode 关掉回包时一帧都不发（复现定案前的旧行为）。
func TestEquip61NoneMode(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()
	cfg.EquipReplyMode = "none"

	handleEquip61(c, equipSample)

	if frames := framesByCmd(sock, cmdEquipAck6E); len(frames) != 0 {
		t.Fatalf("none 不该回 0x6E，实际 %d 帧", len(frames))
	}
	if frames := framesByCmd(sock, cmdEquip61); len(frames) != 0 {
		t.Fatalf("none 不该回 0x61，实际 %d 帧", len(frames))
	}
}

// TestEquip61RealServerAck6E 真服 2026-11-29 13:03 的两条实测样本：
//
//	C->S 0x61 05 E9 03 (槽5/少林九陽功 1001) -> S->C 0x6E 05 E9 03
//	C->S 0x61 05 E8 03 (槽5/少林心法 1000)   -> S->C 0x6E 05 E8 03
//
// 每次切换都要回一帧原样回声，且最终槽位记录最后一次的武功。
func TestEquip61RealServerAck6E(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	samples := [][]byte{{0x05, 0xE9, 0x03}, {0x05, 0xE8, 0x03}}
	for _, raw := range samples {
		handleEquip61(c, raw)
	}

	acks := framesByCmd(sock, cmdEquipAck6E)
	if len(acks) != 2 {
		t.Fatalf("两条上行应回 2 帧 0x6E，实际 %d 帧", len(acks))
	}
	for i, raw := range samples {
		if string(acks[i]) != string(raw) {
			t.Fatalf("第 %d 帧载荷应为 % X，实际 % X", i+1, raw, acks[i])
		}
	}
	if got := equippedSkillOf(c, 0x05); got != 1000 {
		t.Fatalf("槽 5 最终应为 1000(少林心法)，得到 %d", got)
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

// TestEquip61CancelRealSamples 2026-11-29 13:45–13:47 Go 服实机日志（文档 51 §1.7）：
//
//	C->S 0x61 00 00 00  (取消槽 0)  -> S->C 0x6E 00 00 00
//	C->S 0x61 05 00 00  (取消槽 5)  -> S->C 0x6E 05 00 00
//	C->S 0x61 00 00 00  (重登后再取消槽 0)
//
// 取消必须回确认帧，否则客户端本地仍留着旧武功（和「关窗重开回退」同源）。
func TestEquip61CancelRealSamples(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x00, 0x54, 0x0F}) // 槽0 中鋒刀法
	handleEquip61(c, []byte{0x05, 0x51, 0x0F}) // 槽5 蔣家心法

	cancels := [][]byte{{0x00, 0x00, 0x00}, {0x05, 0x00, 0x00}}
	for _, raw := range cancels {
		handleEquip61(c, raw)
	}
	if got := equippedSkillOf(c, 0x00); got != 0 {
		t.Fatalf("取消后槽 0 应为空，得到 %d", got)
	}
	if got := equippedSkillOf(c, 0x05); got != 0 {
		t.Fatalf("取消后槽 5 应为空，得到 %d", got)
	}

	acks := framesByCmd(sock, cmdEquipAck6E)
	if len(acks) != 4 {
		t.Fatalf("2 次勾选 + 2 次取消应回 4 帧 0x6E，实际 %d 帧", len(acks))
	}
	for i, raw := range cancels {
		if string(acks[2+i]) != string(raw) {
			t.Fatalf("第 %d 条取消的确认帧应为 % X，实际 % X", i+1, raw, acks[2+i])
		}
	}
}

// TestEquip61ShortPacket 短包（真机未见过）不能 panic，也不能写状态。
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
	if frames := framesByCmd(sock, cmdEquipAck6E); len(frames) != 0 {
		t.Fatalf("短包不该回 0x6E（取消形态未定案），实际 %d 帧", len(frames))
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

// setEquipSlot 只写状态、不经过 handleEquip61，避免把上行确认帧混进抓帧 socket。
func setEquipSlot(c *Conn, slot byte, id uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.evState.Attrs == nil {
		c.evState.Attrs = map[string]int{}
	}
	c.evState.Attrs[equipAttrKey(slot)] = int(id)
}

// TestEquipLoginResend 登录回填（文档 51 §1.6）：每个非空槽一条 0x6E，
// 载荷 = <u8 槽位><u16 小端武功id>，空槽不下发。
// 槽 5 / 1000 正是真服 13:19 第二次登录 0x1E 里读到的值。
func TestEquipLoginResend(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()
	setEquipSlot(c, 0, 3924)
	setEquipSlot(c, 5, 1000)
	setEquipSlot(c, 13, 3921)

	c.sendEquipSlotsOnLogin()

	acks := framesByCmd(sock, cmdEquipAck6E)
	want := [][]byte{
		{0x00, 0x54, 0x0F}, // 槽0 / 3924 中鋒刀法
		{0x05, 0xE8, 0x03}, // 槽5 / 1000 少林心法（真服样本）
		{0x0D, 0x51, 0x0F}, // 槽13 / 3921 蔣家心法
	}
	if len(acks) != len(want) {
		t.Fatalf("应下发 %d 帧 0x6E，实际 %d 帧 % X", len(want), len(acks), acks)
	}
	for i := range want {
		if string(acks[i]) != string(want[i]) {
			t.Fatalf("第 %d 帧应为 % X，实际 % X", i+1, want[i], acks[i])
		}
	}
}

// TestEquipLoginResendEmpty 全空装备表不该下发任何帧（客户端初值本来就是 0）。
func TestEquipLoginResendEmpty(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	c.sendEquipSlotsOnLogin()

	if frames := framesByCmd(sock, cmdEquipAck6E); len(frames) != 0 {
		t.Fatalf("空装备表不该下发 0x6E，实际 % X", frames)
	}
}

// TestEquipLoginResendOff 配置关掉后一帧不发，但存档仍在（用于对照复现旧行为）。
func TestEquipLoginResendOff(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()
	cfg.EquipLoginResend = false
	setEquipSlot(c, 5, 1000)

	c.sendEquipSlotsOnLogin()

	if frames := framesByCmd(sock, cmdEquipAck6E); len(frames) != 0 {
		t.Fatalf("关闭回填后不该下发 0x6E，实际 % X", frames)
	}
	if got := equippedSkillOf(c, 5); got != 1000 {
		t.Fatalf("关闭回填不应影响存档，槽5 得到 %d", got)
	}
}

// TestEquipLoginResendSkipsSlot15 s2c_6e 静态解析器的槽位上界是 14，
// 槽 15 只落库、不补发，避免下发后客户端抛异常。
func TestEquipLoginResendSkipsSlot15(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()
	setEquipSlot(c, 5, 1000)
	setEquipSlot(c, 15, 3924)

	c.sendEquipSlotsOnLogin()

	acks := framesByCmd(sock, cmdEquipAck6E)
	if len(acks) != 1 || string(acks[0]) != string([]byte{0x05, 0xE8, 0x03}) {
		t.Fatalf("只应补发槽5，实际 % X", acks)
	}
	if got := equippedSkillOf(c, 15); got != 3924 {
		t.Fatalf("槽15 存档应保留 3924，得到 %d", got)
	}
}

// TestEquip61Slot15NoAck 文档 51 §1.8：s2c_6e_FUN_006652c4 的边界是
// `if (0xe < slot) 抛异常`，所以槽 15 的 0x61 只落库、不回任何确认帧，
// 否则客户端会崩。真服该槽没有样本，不臆测。
func TestEquip61Slot15NoAck(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x0F, 0x54, 0x0F})

	if got := equippedSkillOf(c, 15); got != 3924 {
		t.Fatalf("槽15 应照常落库 3924，得到 %d", got)
	}
	if acks := framesByCmd(sock, cmdEquipAck6E); len(acks) != 0 {
		t.Fatalf("槽15 不该回 0x6E，实际 % X", acks)
	}
	if frames := framesByCmd(sock, cmdEquip61); len(frames) != 0 {
		t.Fatalf("槽15 也不该走 echo 回 0x61，实际 % X", frames)
	}
}

// TestEquip61SlotBeyond16NoAck 越界槽位同样只记账、不回帧（回帧必触发客户端异常）。
func TestEquip61SlotBeyond16NoAck(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x10, 0x54, 0x0F})

	if acks := framesByCmd(sock, cmdEquipAck6E); len(acks) != 0 {
		t.Fatalf("越界槽不该回 0x6E，实际 % X", acks)
	}
}

// TestEquip61DoesNotValidateEquipPos 定案「槽号不绑定装备位置」（文档 51 §1.8）：
// 真服槽 13 是 {拳;格;}、Go 服实测槽 13 放 {刀;格;} 的中鋒刀法也正常，
// 所以服务端不能按 武学系数.csv 的「装备位置」拒绝或改写槽位。
func TestEquip61DoesNotValidateEquipPos(t *testing.T) {
	c, sock, done := withEquipConn(t)
	defer done()

	handleEquip61(c, []byte{0x0D, 0x54, 0x0F}) // 槽13 / {刀;格;}
	handleEquip61(c, []byte{0x00, 0x51, 0x0F}) // 槽0  / {心;}

	if got := equippedSkillOf(c, 13); got != 3924 {
		t.Fatalf("槽13 应保留 3924，得到 %d", got)
	}
	if got := equippedSkillOf(c, 0); got != 3921 {
		t.Fatalf("槽0 应保留 3921，得到 %d", got)
	}
	acks := framesByCmd(sock, cmdEquipAck6E)
	if len(acks) != 2 {
		t.Fatalf("两条合法槽位都该回 0x6E，实际 %d 帧", len(acks))
	}
}
