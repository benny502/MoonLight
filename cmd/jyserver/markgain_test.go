package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 私服新号首次付费真帧（2026-12-05 14:21:32，map=0x051F 页6）：
//   14 08 b1 6f a8 ec bc d0 b0 4f a1 52 a6 e8 ae 4c aa 5a c0 5d bc d0 b0 4f 20
//   =「得到標記﹕西夏武館標記 」
// 标记表的名字自带尾空格（50058:西夏武馆标记 ），简→繁后正好对上真帧。
func TestSendMarkGainRealWire(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		50058: {ID: 50058, Name: "西夏武馆标记 "},
	}}
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendMarkGain(50058)

	frames := framesByCmd(sock, 0x14)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x14，实际 %d", len(frames))
	}
	want := []byte{
		0x08, 0xb1, 0x6f, 0xa8, 0xec, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52,
		0xa6, 0xe8, 0xae, 0x4c, 0xaa, 0x5a, 0xc0, 0x5d, 0xbc, 0xd0, 0xb0, 0x4f, 0x20,
	}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0x14 载荷与真帧不符：got=% X，want=% X", frames[0], want)
	}
	sub, txt, err := jyproto.ParseDialog14(frames[0])
	if err != nil || sub != jyproto.DialogSubItemChange {
		t.Fatalf("sub 应为 0x08，实际 sub=%02X err=%v", sub, err)
	}
	t.Logf("标记同步文本：%s", string(txt))
}

// 公共发送口必须原样透传 sub：0x08 改写状态、0x03 纯提示，不能混。
func TestSendPossessionChangeKeepsSub(t *testing.T) {
	for _, tc := range []struct {
		name string
		sub  byte
	}{
		{"持有物变更", jyproto.DialogSubItemChange},
		{"系统讯息", jyproto.DialogSubSystem},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := &captureSock{}
			c := &Conn{log: &Logger{}, sock: sock}
			if err := c.sendPossessionChange(tc.sub, "金錢改變﹗"); err != nil {
				t.Fatalf("发送失败: %v", err)
			}
			frames := framesByCmd(sock, 0x14)
			if len(frames) != 1 {
				t.Fatalf("应发 1 帧，实际 %d", len(frames))
			}
			got, _, err := jyproto.ParseDialog14(frames[0])
			if err != nil || got != tc.sub {
				t.Fatalf("sub 应为 %02X，实际 %02X（err=%v）", tc.sub, got, err)
			}
		})
	}
}

// 存档已有标记（本账号重登）必须在登录期同步：客户端本地标记为空时，
// 不发这帧就会继续弹 300 两付款页。用真帧字节钉死 50505 的同步载荷。
func TestSendLoginMarksSyncsSavedMarks(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		50058: {ID: 50058, Name: "西夏武馆标记 "},
		50505: {ID: 50505, Name: "京城武馆标记 "},
	}}
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Marks[50058] = 1
	c.evState.Marks[50505] = 1
	c.evState.Marks[60000] = 0 // 零值不算持有，跳过
	c.sendLoginMarks()

	frames := framesByCmd(sock, 0x14)
	if len(frames) != 2 {
		t.Fatalf("两个非零标记应发 2 帧，实际 %d", len(frames))
	}
	// ids 排序：50058 在前，50505 在后。
	want50058 := []byte{
		0x08, 0xb1, 0x6f, 0xa8, 0xec, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52,
		0xa6, 0xe8, 0xae, 0x4c, 0xaa, 0x5a, 0xc0, 0x5d, 0xbc, 0xd0, 0xb0, 0x4f, 0x20,
	}
	if !bytes.Equal(frames[0], want50058) {
		t.Fatalf("50058 同步帧与真帧不符：got=% X，want=% X", frames[0], want50058)
	}
	// 京城武館標記 的 Big5 载荷（ParseDialog14 返回原始 Big5 字节，不是 UTF-8）。
	want50505 := []byte{
		0x08, 0xb1, 0x6f, 0xa8, 0xec, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52,
		0xa8, 0xca, 0xab, 0xb0, 0xaa, 0x5a, 0xc0, 0x5d, 0xbc, 0xd0, 0xb0, 0x4f, 0x20,
	}
	if !bytes.Equal(frames[1], want50505) {
		t.Fatalf("50505 同步帧不符：got=% X，want=% X", frames[1], want50505)
	}
	sub, _, err := jyproto.ParseDialog14(frames[1])
	if err != nil || sub != jyproto.DialogSubItemChange {
		t.Fatalf("50505 sub 应为 0x08，实际 sub=%02X err=%v", sub, err)
	}
}

// 空状态/无表要安全跳过，不产生任何 0x14。
func TestSendLoginMarksNoop(t *testing.T) {
	oldTables := setup.tables
	setup.tables = nil
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendLoginMarks() // evState 为 nil
	c.evState = jyevents.NewState()
	c.sendLoginMarks() // 空 Marks
	c.evState.Marks[50505] = 1
	c.sendLoginMarks() // 表为 nil

	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("不应发任何 0x14，实际 %d 帧", n)
	}
}

// 标记表里查不到名字时不自造文本，也不发帧。
func TestSendMarkGainUnknownMark(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{}}
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendMarkGain(999999999)
	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("未知标记不应发帧，实际 %d 帧", n)
	}
}

// 收费事件首次写标记要同步给客户端；标记已存在（重复点击）则不再发。
// 用真实事件表（2824/3 = 300 两 + 标记 50505），保证字段组合是线上形态。
func TestPaidEventSyncsMarkOnce(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldMoney, oldTables := setup.events, setup.money, setup.tables
	setup.events, setup.money = sc, 1000
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		50505: {ID: 50505, Name: "京城武馆标记 "},
	}}
	defer func() {
		setup.events, setup.money, setup.tables = oldEvents, oldMoney, oldTables
	}()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(2824, 3)
	frames := framesByCmd(sock, 0x14)
	if len(frames) != 1 {
		t.Fatalf("首次付费应发 1 帧标记同步 0x14，实际 %d", len(frames))
	}
	if c.evState.Marks[50505] != 1 {
		t.Fatalf("标记 50505 应为 1，实际 %d", c.evState.Marks[50505])
	}

	// 客户端已有标记时走另一棵对话树；这里模拟异常重发，不能再同步一次。
	c.execClickEvent(2824, 3)
	if after := len(framesByCmd(sock, 0x14)); after != 1 {
		t.Fatalf("重复点击不应再发标记同步，0x14 帧数 1 → %d", after)
	}
}
