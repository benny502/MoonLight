package main

// 0x6B 的选项数由事件表「奖励数」列（type）决定 —— 私服 事件程序.ecode 原文：
//
//	.如果 (奖励数 != "")
//	    .计次循环首 (到数值 (奖励数), i)
//	        事件确认 = 封包[长-(i*2+1)] + " " + 封包[长-i*2] + " " + 事件确认
//	    .计次循环尾 ()
//	    发出事件封包 = "F5 B3 07 00 7D " + 事件值16 + " " + 事件确认
//	.否则
//	    事件确认 = 封包[长-3] + " " + 封包[长-2]      ' 默认回 1 个
//	    发出事件封包 = "F5 B3 07 00 7D " + 事件值16 + " " + 事件确认
//	.如果结束
//
// 即从请求列表末尾倒取 type 个（协议尾巴不算），type=0 回零选项，
// 表里没有该行默认回 1 个。
//
// 2026-12-13 用户实测：武当(2500) 页2 表里登记 type=0，旧实现按客户端 PathN
// 回显 `02 00 05 00`（1 个选项）→ 客户端停在本页显示「紛爭連連」；
// 改回零选项后客户端按自己的对话树跳到正确拜师页。少林(2400) 页70 同理。
//
// 本组测试只守机制（type 决定选项数、type=0 回空载荷、表缺项默认 1 个），
// 不依赖具体事件内容 —— 事件表可由非专业人员维护，改表不该牵连测试。

import (
	"bytes"
	"testing"

	"jyserver/internal/jyevents"
)

// 真机帧：少林普知(2400) 页70，层级 -1，已走 8 层，列表 [85 79 80 81 82 90 101 102 105]。
const puzhiProbeClickHex = "DA 07 00 00 60 09 46 00 02 00 00 00 2F 00 85 A6 FF FF 08 55 00 4F 00 50 00 51 00 52 00 5A 00 65 00 66 00 69 00 99 0B"

// 真机帧：武当(2500) 页2，层级 -1，已走 8 层，列表 [4..11]+尾巴 5 → 剩余 [5]。
const wudangProbeClickHex = "24 05 00 00 C4 09 02 00 36 00 00 00 4E 00 E7 A3 FF FF 08 04 00 05 00 06 00 07 00 08 00 09 00 0A 00 0B 00 05 00 00 00"

// withEventTable 载入真实事件表，供 eventByID 查 type。用完恢复全局 setup。
func withEventTable(t *testing.T) {
	t.Helper()
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents := setup.events
	setup.events = sc
	t.Cleanup(func() { setup.events = oldEvents })
}

func newClickConn() (*Conn, *captureSock) {
	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, moneyNow: 100000, moneyInit: true}
	c.evState = jyevents.NewState()
	return c, sock
}

// mkClick6B 按 0x6B 布局造一帧：@4 地图 / @6 页 / @16 层级 / @18 已走层数 /
// @19 起选项表 + 末位 u16 协议尾巴（parseClick6B 会丢掉尾巴）。
func mkClick6B(mapID, pageID uint16, depth int16, pathN int, list []uint16, tail uint16) []byte {
	args := make([]byte, 19+2*(len(list)+1))
	args[4], args[5] = byte(mapID), byte(mapID>>8)
	args[6], args[7] = byte(pageID), byte(pageID>>8)
	args[16], args[17] = byte(depth), byte(depth>>8)
	args[18] = byte(pathN)
	off := 19
	for _, v := range list {
		args[off], args[off+1] = byte(v), byte(v>>8)
		off += 2
	}
	args[off], args[off+1] = byte(tail), byte(tail>>8)
	return args
}

func mustHex(t *testing.T, hexStr string) []byte {
	t.Helper()
	raw, err := parseHex(hexStr)
	if err != nil {
		t.Fatalf("解析真机帧失败: %v", err)
	}
	return raw
}

func onlyFrame7D(t *testing.T, sock *captureSock) []byte {
	t.Helper()
	frames := framesByCmd(sock, 0x7D)
	if len(frames) != 1 {
		t.Fatalf("应回 1 帧 0x7D，实际 %d", len(frames))
	}
	return frames[0]
}

// ---- type=0：分支点 / 拜师探针 → 空载荷 ----

func TestWudangProbeRepliesEmpty(t *testing.T) {
	withEventTable(t)
	c, sock := newClickConn()
	raw := mustHex(t, wudangProbeClickHex)

	req := parseClick6B(raw)
	if req.MapID != 2500 || req.PageID != 2 {
		t.Fatalf("真帧解析错：map=%d page=%d", req.MapID, req.PageID)
	}
	if got := req.pageOptions(); len(got) != 1 || got[0] != 5 {
		t.Fatalf("选项解析错：%v", got)
	}

	handleClick6B(c, raw)
	if got := onlyFrame7D(t, sock); len(got) != 0 {
		t.Fatalf("武当页2（type=0）应回空载荷，实际 % X", got)
	}
}

func TestShaolinProbeRepliesEmptyWithoutMark(t *testing.T) {
	withEventTable(t)
	c, sock := newClickConn()
	handleClick6B(c, mustHex(t, puzhiProbeClickHex))
	if got := onlyFrame7D(t, sock); len(got) != 0 {
		t.Fatalf("少林页70（type=0）应回空载荷，实际 % X", got)
	}
}

func TestShaolinProbeRepliesEmptyWithMark(t *testing.T) {
	// 服务端不按标记给少林页70 分岔：候选页取舍全在客户端 0x9293f8 里
	// （拿玩家状态数组、含标记 ID 逐节点校验）。带标记也回空载荷，交给客户端。
	withEventTable(t)
	c, sock := newClickConn()
	c.evState.Marks[53818] = 1
	c.evState.Marks[53829] = 1

	handleClick6B(c, mustHex(t, puzhiProbeClickHex))
	if got := onlyFrame7D(t, sock); len(got) != 0 {
		t.Fatalf("带标记时少林页70 仍应回空载荷，实际 % X", got)
	}
}

// ---- type>0：倒取末尾 type 个 ----

func TestShaolinPage5RepliesOneOption(t *testing.T) {
	// 2400/5 表里 type=1；官服真帧回 `05 00 06 00`（页5 + 选项 6）。
	withEventTable(t)
	c, sock := newClickConn()

	raw := mkClick6B(2400, 5, -1, 3, []uint16{7, 28, 91, 6}, 0x0B99)
	handleClick6B(c, raw)

	want := []byte{0x05, 0x00, 0x06, 0x00}
	if got := onlyFrame7D(t, sock); !bytes.Equal(got, want) {
		t.Fatalf("少林页5 0x7D = % X，want % X", got, want)
	}
}

func TestEventTypeThreeRepliesThreeOptions(t *testing.T) {
	// 1311/6 表里 type=3，私服真机回 [8,9,10]（列表 [6,7,8,9,10] 倒取 3 个）。
	withEventTable(t)
	c, sock := newClickConn()

	raw := mkClick6B(1311, 6, -1, 2, []uint16{6, 7, 8, 9, 10}, 0)
	handleClick6B(c, raw)

	want := []byte{0x06, 0x00, 0x08, 0x00, 0x09, 0x00, 0x0A, 0x00}
	if got := onlyFrame7D(t, sock); !bytes.Equal(got, want) {
		t.Fatalf("1311/6 0x7D = % X，want % X", got, want)
	}
}

// ---- 表里没有该行：默认回 1 个，不能误判成探针 ----

func TestTableMissRepliesLastOptionOnly(t *testing.T) {
	withEventTable(t)
	c, sock := newClickConn()

	// 2500/999 不在事件表里 → 默认 1 个 = 列表最后一个 5。
	raw := mkClick6B(2500, 999, -1, 8, []uint16{4, 5, 6, 7, 8, 9, 10, 11, 5}, 0)
	handleClick6B(c, raw)

	want := []byte{0xE7, 0x03, 0x05, 0x00}
	if got := onlyFrame7D(t, sock); !bytes.Equal(got, want) {
		t.Fatalf("表缺项应回 1 个选项 % X，实际 % X", want, got)
	}
}
