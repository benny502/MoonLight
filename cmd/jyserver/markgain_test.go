package main

import (
	"bytes"
	"encoding/binary"
	"testing"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 私服新号首次付费真帧（2026-12-05 14:21:32，map=0x051F 页6）：
//
//	14 08 b1 6f a8 ec bc d0 b0 4f a1 52 a6 e8 ae 4c aa 5a c0 5d bc d0 b0 4f 20
//	=「得到標記﹕西夏武館標記 」
//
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

// 标记被清掉时要有对称的 0x14 sub=08「失去標記﹕…」，客户端才会翻回
// 对话树的「未领过」那一枝。字节取 Big5 真编码，不用发送侧同一个转换函数。
func TestSendMarkLossRealWire(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		50058: {ID: 50058, Name: "西夏武馆标记 "},
	}}
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.sendMarkLoss(50058)

	frames := framesByCmd(sock, 0x14)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x14，实际 %d", len(frames))
	}
	want := []byte{
		0x08, 0xa5, 0xa2, 0xa5, 0x68, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52,
		0xa6, 0xe8, 0xae, 0x4c, 0xaa, 0x5a, 0xc0, 0x5d, 0xbc, 0xd0, 0xb0, 0x4f, 0x20,
	}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0x14 失去标记载荷不符：got=% X，want=% X", frames[0], want)
	}
	sub, _, err := jyproto.ParseDialog14(frames[0])
	if err != nil || sub != jyproto.DialogSubItemChange {
		t.Fatalf("sub 应为 0x08，实际 sub=%02X err=%v", sub, err)
	}
}

// 新手点点明交收成（9514/2）把标记 33468 写成 -1，必须同步给客户端；
// 只发「得到」不发「失去」会停在已领过那一枝，走不到后面的生活技能。
func TestEventClearMarkSyncsLoss(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldTables := setup.events, setup.tables
	setup.events = sc
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		33468: {ID: 33468, Name: "新手指南9锄头"},
	}}
	defer func() {
		setup.events, setup.tables = oldEvents, oldTables
	}()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Marks[33468] = 1
	c.evState.Items[33441] = 1
	c.evState.Items[44206] = 3 // 交任务要扣 3 个稻米；数量本身就是条件
	c.moneyNow, c.moneyInit = 1000, true

	c.execClickEvent(9514, 2)

	if got := c.evState.Marks[33468]; got != -1 {
		t.Fatalf("标记 33468 应清为 -1，实际 %d", got)
	}
	// 私服清标记先发 0x6B 删物品，客户端本地持有物列表才会摘掉标记。
	// 同一次事件还会删 33441 和 3 个稻米，只看删标记那一帧。
	var markDels int
	for _, f := range framesByCmd(sock, cmdItemDel6B) {
		if len(f) >= 4 && binary.LittleEndian.Uint32(f[0:4]) == 33468 {
			markDels++
		}
	}
	if markDels != 1 {
		t.Fatalf("应发 1 帧 0x6B 删标记 33468，实际 %d", markDels)
	}
	lossPrefix := []byte{0xa5, 0xa2, 0xa5, 0x68, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52} // 失去標記﹕
	gainPrefix := []byte{0xb1, 0x6f, 0xa8, 0xec, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52} // 得到標記﹕
	frames := framesByCmd(sock, 0x14)
	var losses int
	for _, f := range frames {
		if bytes.Contains(f[1:], gainPrefix) {
			t.Fatalf("清标记时不应发「得到標記」：% X", f)
		}
		if bytes.Contains(f[1:], lossPrefix) {
			losses++
		}
	}
	if losses != 1 {
		t.Fatalf("应发 1 帧「失去標記」，实际 %d（全部 0x14=%d）", losses, len(frames))
	}

	// 已清掉的标记不能再发一次，避免事件重复点击时刷屏。
	c.execClickEvent(9514, 2)
	var after int
	for _, f := range framesByCmd(sock, 0x14) {
		if bytes.Contains(f[1:], lossPrefix) {
			after++
		}
	}
	if after != 1 {
		t.Fatalf("重复点击不应再发失去标记，帧数 1 → %d", after)
	}

	// 再领一次（9514/4）必须同步「得到标记」：-1 在账上也是「没有」，
	// 旧判定 old==0 会漏掉这次翻转，客户端同样不会翻回任务枝。
	c.execClickEvent(9514, 4)
	if got := c.evState.Marks[33468]; got != 1 {
		t.Fatalf("重新领任务后标记 33468 应为 1，实际 %d", got)
	}
	var gains int
	for _, f := range framesByCmd(sock, 0x14) {
		if bytes.Contains(f[1:], gainPrefix) {
			gains++
		}
	}
	if gains != 1 {
		t.Fatalf("-1 → 1 应发 1 帧「得到標記」，实际 %d", gains)
	}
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

// 登录标记同步只对**非物品载体**的标记发 0x14 文本（如西夏武馆 50058）。
// 50505 已改由 0x1E 物品区承载（文档72 §35），不再发 0x14。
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
	// 只有 50058 走 0x14；50505 由 0x1E 物品区承载，不应再发文本。
	if len(frames) != 1 {
		t.Fatalf("应只发 1 帧 0x14（50058），实际 %d", len(frames))
	}
	want50058 := []byte{
		0x08, 0xb1, 0x6f, 0xa8, 0xec, 0xbc, 0xd0, 0xb0, 0x4f, 0xa1, 0x52,
		0xa6, 0xe8, 0xae, 0x4c, 0xaa, 0x5a, 0xc0, 0x5d, 0xbc, 0xd0, 0xb0, 0x4f, 0x20,
	}
	if !bytes.Equal(frames[0], want50058) {
		t.Fatalf("50058 同步帧与真帧不符：got=% X，want=% X", frames[0], want50058)
	}
}

// C→S 0x31 后不再补发 50505 的 0x14 文本：它由登录 0x1E 物品区承载。
// 这里断言 handleClientInit 不产生任何 0x14（无其它标记时）。
func TestClientInitResendsSavedMarks(t *testing.T) {
	oldTables := setup.tables
	setup.tables = &jydata.Tables{Marks: map[uint32]*jydata.Mark{
		50505: {ID: 50505, Name: "京城武馆标记 "},
	}}
	defer func() { setup.tables = oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.evState.Marks[50505] = 1
	c.lastMap = 2824
	c.lastX, c.lastY = 670, 470

	handleClientInit(c, []byte{0x00})

	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("50505 不应再走 0x14 文本补发，实际 %d 帧", n)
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
	// 官服首次付费真帧：0x7B 金钱 → 0x77 [50505][C8][01]，无 0x14 文本。
	frames := framesByCmd(sock, 0x77)
	if len(frames) != 1 {
		t.Fatalf("首次付费应发 1 帧 0x77 入包，实际 %d", len(frames))
	}
	want := []byte{0x49, 0xC5, 0x00, 0x00, 0xC8, 0x01}
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("0x77 载荷与官服真帧不符：got=% X，want=% X", frames[0], want)
	}
	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("50505 不应发 0x14 文本，实际 %d 帧", n)
	}
	if c.evState.Marks[50505] != 1 {
		t.Fatalf("标记 50505 应为 1，实际 %d", c.evState.Marks[50505])
	}

	// 客户端已有标记时走另一棵对话树；这里模拟异常重发，不能再发一次 0x77。
	c.execClickEvent(2824, 3)
	if after := len(framesByCmd(sock, 0x77)); after != 1 {
		t.Fatalf("重复点击不应再发 0x77，帧数 1 → %d", after)
	}
}
