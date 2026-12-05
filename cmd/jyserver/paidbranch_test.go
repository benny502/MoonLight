package main

// 文档 72 §34/§35：拜师标记 50505 的真实协议载体。
//
// 旧版 paidBranchPage/stage（0x7D 改写）已推翻：真机证明 0x7D 只改显示文本，
// 客户端点「我想学武」仍发页1；官服服务端根本不改写对话页。
// 真正机制：
//   付款当场 S→C 0x77 [50505][C8][01]  （pay_snapshot.log 18:06:02.779）
//   重登恢复 S→C 0x1E 物品区带 50505   （relogin_snapshot.log 18:10:00.491 @0x214）
// 客户端据此把 50505 当普通物品放进本地持有物列表，自己翻对话树。

import (
	"bytes"
	"strings"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// 用真表形状构造会扣 300 的 (2824,3)。
func paidBranchEvents(t *testing.T) *jyevents.Script {
	t.Helper()
	sc, err := jyevents.Load(strings.NewReader(
		"//map,_,eventid,name,type,need,excl,result,enabled\n" +
			"2824,0,3,拜师,2, , ,属:金钱:-300;标记:50505:1,1\n"))
	if err != nil {
		t.Fatalf("构造 (2824,3) 事件失败: %v", err)
	}
	return sc
}

// 官服付款真帧载荷：itemID=50505 + 00 00 + 耐久200 + 数量1。
var l1MarkItemIn = []byte{0x49, 0xC5, 0x00, 0x00, 0xC8, 0x01}

// 付款末级：官服只发 0x7B 金钱 + 0x77 标记入包，对话树由客户端自己翻。
// 这里同时确认 0x7B 在前、0x77 在后（真帧顺序）。
func TestPaidEventSendsMarkItemIn(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)
	setup.money = 1000

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 1000, moneyInit: true}
	c.evState = jyevents.NewState()

	c.execClickEvent(2824, 3)

	frames := framesByCmd(sock, 0x77)
	if len(frames) != 1 {
		t.Fatalf("首次付费应发 1 帧 0x77，实际 %d", len(frames))
	}
	if !bytes.Equal(frames[0], l1MarkItemIn) {
		t.Fatalf("0x77 = % X，want 官服真帧 % X", frames[0], l1MarkItemIn)
	}
	// 顺序：0x7B（金钱）在前，0x77（标记入包）在后。
	all := sock.frames
	idx7B, idx77 := -1, -1
	for i, f := range all {
		if len(f) < 4 || f[0] != 0xF4 {
			continue
		}
		if f[3] == 0x7B && idx7B < 0 {
			idx7B = i
		}
		if f[3] == 0x77 && idx77 < 0 {
			idx77 = i
		}
	}
	if idx7B < 0 || idx77 < 0 || idx7B >= idx77 {
		t.Fatalf("顺序应为 0x7B 先于 0x77，实际 idx7B=%d idx77=%d", idx7B, idx77)
	}
	if c.evState.Marks[50505] != 1 {
		t.Fatalf("标记 50505 应为 1，实际 %d", c.evState.Marks[50505])
	}
}

// 已持有 50505 时重复点末级：账本侧跳过扣钱，也不再发 0x77（官服只有首次付费才发）。
func TestPaidEventAlreadyHasMarkNoResend(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)
	setup.money = 1000

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 1000, moneyInit: true}
	c.evState = jyevents.NewState()
	c.evState.Marks[50505] = 1

	c.execClickEvent(2824, 3)

	if n := len(framesByCmd(sock, 0x77)); n != 0 {
		t.Fatalf("标记已存在不应再发 0x77，实际 %d 帧", n)
	}
	if c.moneyNow != 1000 {
		t.Fatalf("标记已存在不应重复扣钱，金钱变成 %d", c.moneyNow)
	}
}

// 0x6B 永远原样回显客户端请求的页/选项——服务端不改写对话树。
// 无论客户端本地是付款树（页1/2）还是已付费树（页4/5），都只回显。
func TestClick6BAlwaysEchoesRequestedPage(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.events = paidBranchEvents(t)

	for _, tc := range []struct {
		name string
		hex  string
		want []byte
	}{
		{
			"付款树页1",
			"5B 03 00 00 08 0B 01 00 02 00 00 00 46 00 79 86 FD FF 02 00 00 01 00 01 00 00 00",
			[]byte{0x01, 0x00, 0x01, 0x00},
		},
		{
			// 官服 L1 clearpoint_reference.log #807 真帧。
			"已付费树页4",
			"11 04 00 00 08 0B 04 00 47 00 00 00 7C 00 0B 85 FD FF 01 04 00 06 00 9C 04",
			[]byte{0x04, 0x00, 0x06, 0x00},
		},
		{
			"已付费树页5",
			"C8 02 00 00 08 0B 05 00 4C 00 00 00 D0 01 0A D4 00 00 01 05 00 07 00 08 00 9C 04",
			[]byte{0x05, 0x00, 0x07, 0x00, 0x08, 0x00},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := &captureSock{}
			c := &Conn{log: &Logger{}, sock: sock, moneyNow: 100000, moneyInit: true}
			c.evState = jyevents.NewState()
			c.evState.Marks[50505] = 1

			raw, err := parseHex(tc.hex)
			if err != nil {
				t.Fatal(err)
			}
			handleClick6B(c, raw)

			frames := framesByCmd(sock, 0x7D)
			if len(frames) != 1 {
				t.Fatalf("应回 1 帧 0x7D，实际 %d", len(frames))
			}
			if !bytes.Equal(frames[0], tc.want) {
				t.Fatalf("0x7D = % X，want（原样回显）% X", frames[0], tc.want)
			}
		})
	}
}

// 重登：0x1E 物品区要写入存档已有的 50505。
// 用 Go 1413 模板逐字节验证：写在第一个空槽（0x1C9，idx=90），
// 且只动这 5 字节，其它字段（金钱/名字/属性）保持不变。
func TestCharDataMarksPaidBranch(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	before := append([]byte(nil), raw...)

	st := jyevents.NewState()
	st.Marks[50505] = 1
	n, err := patchCharDataMarks(raw, st)
	if err != nil {
		t.Fatalf("写标记失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应写 1 个标记，实际 %d", n)
	}

	// 定位写入槽：与 before 的差异必须落在同一个 5 字节槽内
	// （原槽全 0，写入 49 C5 00 00 C8 后只有 3 个字节真的变了）。
	diff := []int{}
	for i := range raw {
		if raw[i] != before[i] {
			diff = append(diff, i)
		}
	}
	if len(diff) == 0 {
		t.Fatalf("写入后与模板完全相同，没有改动")
	}
	slotBase := diff[0] - (diff[0]-charItemSlotStart)%charItemSlotStep
	for _, d := range diff {
		if d < slotBase || d >= slotBase+charItemSlotStep {
			t.Fatalf("差异字节 0x%X 不在同一槽 [0x%X,0x%X) 内", d, slotBase, slotBase+charItemSlotStep)
		}
	}
	want := []byte{0x49, 0xC5, 0x00, 0x00, 0xC8}
	if !bytes.Equal(raw[slotBase:slotBase+5], want) {
		t.Fatalf("写入槽 = % X，want % X", raw[slotBase:slotBase+5], want)
	}
	// 槽起点必须落在 0x7 + 5k 上。
	if (slotBase-charItemSlotStart)%charItemSlotStep != 0 {
		t.Fatalf("写入偏移 0x%X 不在物品槽网格上", slotBase)
	}
	t.Logf("50505 写入 Go 1413 模板 @0x%X（idx=%d）", slotBase, (slotBase-charItemSlotStart)/charItemSlotStep)
}

// 重复调用不能写两次；空状态不写；无 L1 证据的标记不写。
func TestCharDataMarksIdempotent(t *testing.T) {
	raw := jyproto.CharTemplateNew()
	st := jyevents.NewState()
	st.Marks[50505] = 1
	st.Marks[50058] = 1 // 西夏武馆标记没有 0x77 入包真帧，不应写 0x1E

	n, err := patchCharDataMarks(raw, st)
	if err != nil || n != 1 {
		t.Fatalf("首次应写 1 个，实际 n=%d err=%v", n, err)
	}
	n2, err := patchCharDataMarks(raw, st)
	if err != nil || n2 != 0 {
		t.Fatalf("重复应写 0 个，实际 n=%d err=%v", n2, err)
	}
	// 确认只有一个 50505 槽。
	cnt := 0
	for off := charItemSlotStart; off+charItemSlotStep <= len(raw); off += charItemSlotStep {
		id := uint16(raw[off]) | uint16(raw[off+1])<<8
		if id == 50505 {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("50505 槽应有 1 个，实际 %d", cnt)
	}
}

// 官服 1493 真帧金标准：0x1E len=1493，物品区 0x7 起步长5，
// 50505 在 idx=105（0x214）；之后的 0x219 起为空槽。
// 这里用真帧的槽字节钉死网格与载荷格式（不依赖抓包文件）。
func TestOfficial1493ItemSlotGrid(t *testing.T) {
	// 真帧 0x214 槽字节 = 49 C5 00 00 C8，与 0x77 入包载荷前 5 字节一致。
	officialSlot := []byte{0x49, 0xC5, 0x00, 0x00, 0xC8}
	if !bytes.Equal(officialSlot, l1MarkItemIn[:5]) {
		t.Fatalf("真帧 0x1E 槽字节与 0x77 载荷前 5 字节不符")
	}
	// idx=105 对应绝对偏移 0x7 + 105*5 = 0x214。
	off := charItemSlotStart + 105*charItemSlotStep
	if off != 0x214 {
		t.Fatalf("idx=105 应落在 0x214，实际 0x%X", off)
	}
	// 50505 是最后一个有效槽；下一个槽 0x219 为空（全 0）。
	if off+charItemSlotStep != 0x219 {
		t.Fatalf("下一槽应为 0x219，实际 0x%X", off+charItemSlotStep)
	}
}
