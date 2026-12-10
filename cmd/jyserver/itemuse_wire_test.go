package main

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
)

// captureSock 把 send() 写出的整帧收下来，供单测检查命令字与载荷。
// 带锁：后台协程（如农夫空闲兜底定时器）会在别的 goroutine 里写帧。
type captureSock struct {
	mu     sync.Mutex
	frames [][]byte
}

func (s *captureSock) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.frames = append(s.frames, append([]byte(nil), p...))
	s.mu.Unlock()
	return len(p), nil
}

// snapshot 返回当前已收帧的副本（加锁读，供可能并发的断言使用）。
func (s *captureSock) snapshot() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, len(s.frames))
	copy(out, s.frames)
	return out
}

func (s *captureSock) Read([]byte) (int, error)         { return 0, io.EOF }
func (s *captureSock) Close() error                     { return nil }
func (s *captureSock) LocalAddr() net.Addr              { return nil }
func (s *captureSock) RemoteAddr() net.Addr             { return nil }
func (s *captureSock) SetDeadline(time.Time) error      { return nil }
func (s *captureSock) SetReadDeadline(time.Time) error  { return nil }
func (s *captureSock) SetWriteDeadline(time.Time) error { return nil }

// framesByCmd 取所有指定命令字的载荷（keyOut=0，短包第 4 字节就是 cmd）。
func framesByCmd(s *captureSock, cmd byte) [][]byte {
	var out [][]byte
	for _, f := range s.frames {
		if len(f) >= 4 && f[0] == 0xF4 && f[3] == cmd {
			out = append(out, f[4:])
		}
	}
	return out
}

// TestUseItemAlwaysSends7B 回归：账本已满、吃药效果被 clamp 掉时，
// 仍必须下发 0x7B 把客户端面板刷回服务端真值（文档 49 §2/§3「不看变化，一律全发」）。
// 2026-11-29 实测：旧代码用 if vChanged 守着，吃活力颂后一帧 0x7B 都没有，
// 客户端本地扣的精就一直显示旧值，表现为「吃药没恢复」。
func TestUseItemAlwaysSends7B(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	cfg.ItemUseCheck = false
	setup.tables = &jydata.Tables{Medicine: map[uint32]*jydata.Medicine{
		28042: {ID: 28042, Name: "活力颂", Jing: 50, Qi: 50, Shen: 50},
	}}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()
	c.initVitals() // 精 260/260、气 108/108、神 308/308 —— 已经满

	// 09:35:19 真机上报的 0x0B：活力颂 id=28042，后 5 字节原样回声
	args := []byte{0x8A, 0x6D, 0x00, 0x00, 0xC8, 0x01, 0x03, 0x00, 0x00, 0x00, 0x13}
	handleUseItem(c, args)

	// 账本确实没有变化（这是复现 bug 的前提）
	if v := c.vSnapshot(); v.Jing != 260 || v.Qi != 108 || v.Shen != 308 {
		t.Fatalf("满值吃药账本不该变：%+v", v)
	}

	acks := framesByCmd(sock, cmdAttr7B)
	if len(acks) == 0 {
		t.Fatal("满值吃药也必须下发 0x7B（客户端本地扣精不上报，靠 0x7B 绝对值覆盖）")
	}
	// 载荷里必须有 0x16 精 = 260
	found := false
	for _, p := range acks {
		for i := 0; i+6 <= len(p); i += 6 {
			if p[i] == AttrIDJing && p[i+1] == 0x01 &&
				p[i+2] == 0x04 && p[i+3] == 0x01 && p[i+4] == 0x00 && p[i+5] == 0x00 { // u32 260
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("0x7B 里没有精=260 的绝对值项：%+v", acks)
	}

	// 回声帧必须还在，且是原样前 6 字节
	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || len(echo[0]) != 6 {
		t.Fatalf("0x0B 回声应恰好一帧 6 字节，得到 %+v", echo)
	}
	for i := 0; i < 6; i++ {
		if echo[0][i] != args[i] {
			t.Fatalf("0x0B 回声第 %d 字节不一致", i)
		}
	}
}

// TestUseItemBlessedSetBox 回归：2026-12-08 20:35 真机帧打开神佑套装组 37746。
// 用户实测确认「神佑武器」是 6 把各一把（刀剑杖枪鞭爪），加 7 件防具共 13 件全发。
func TestUseItemBlessedSetBox(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()

	cfg = defaultServerConfig()
	setup.tables = jydata.NewTables()
	for _, id := range blessedGearIDs {
		setup.tables.Equipment[id] = &jydata.Equipment{ItemID: id, Durability: 100}
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()

	// 真机日志：72 93 00 00 C8 01 04 00 00 00 4E（37746，耐久200，数量1）
	args := []byte{0x72, 0x93, 0x00, 0x00, 0xC8, 0x01, 0x04, 0x00, 0x00, 0x00, 0x4E}
	if got := findGiftBoxID(args); got != giftBoxBlessed {
		t.Fatalf("真机帧没识别出神佑套装组：got %d want %d", got, giftBoxBlessed)
	}
	handleUseItem(c, args)

	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || len(echo[0]) != 6 {
		t.Fatalf("0x0B 回声应恰好一帧 6 字节，得到 %+v", echo)
	}
	for i := 0; i < 6; i++ {
		if echo[0][i] != args[i] {
			t.Fatalf("0x0B 回声第 %d 字节不一致：% X", i, echo[0])
		}
	}

	want := blessedGearIDs
	items := framesByCmd(sock, cmdItemIn77)
	if len(items) != len(want) {
		t.Fatalf("应下发 %d 个 0x77，得到 %d", len(want), len(items))
	}
	for i, p := range items {
		if len(p) != 6 {
			t.Fatalf("第 %d 个 0x77 长度应为 6，得到 %d", i+1, len(p))
		}
		gotID := uint32(p[0]) | uint32(p[1])<<8
		if gotID != want[i] {
			t.Fatalf("第 %d 个 0x77 物品 ID：want %d got %d", i+1, want[i], gotID)
		}
		if p[2] != 0 || p[3] != 0 || p[4] != 100 || p[5] != 1 {
			t.Fatalf("第 %d 个 0x77 应为 <00 00><耐久100><数量1>，得到 % X", i+1, p)
		}
		if c.evState.Items[int(want[i])] != 1 {
			t.Fatalf("物品 %d 未写进账本：%+v", want[i], c.evState.Items)
		}
	}
}

// TestUseItemHeirloomBox 回归：传家礼盒 37682 必须先回 0x0B 前 6 字节，
// 再按礼盒清单逐件发 0x77 <u16 id><00 00><耐久><数量1>，并写进 Items 账本。
// 耐久取装备数据.csv（传家宝 20）；不能照搬生活工具宝盒的 `3C 01`。
func TestUseItemHeirloomBox(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	setup.tables = jydata.NewTables()
	for _, id := range heirloomGearIDs {
		setup.tables.Equipment[id] = &jydata.Equipment{ItemID: id, Durability: 20}
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()

	// 37682 = 0x9332；后 5 字节照 37619 宝盒抓包填一份等价样本。
	args := []byte{0x32, 0x93, 0x00, 0x00, 0xC8, 0x01, 0x04, 0x00, 0x00, 0x00, 0x48}
	handleUseItem(c, args)

	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || len(echo[0]) != 6 {
		t.Fatalf("礼盒 0x0B 回声应恰好一帧 6 字节，得到 %+v", echo)
	}
	for i := 0; i < 6; i++ {
		if echo[0][i] != args[i] {
			t.Fatalf("礼盒 0x0B 回声第 %d 字节不一致", i)
		}
	}

	items := framesByCmd(sock, cmdItemIn77)
	if len(items) != len(heirloomGearIDs) {
		t.Fatalf("礼盒应下发 %d 个 0x77，得到 %d", len(heirloomGearIDs), len(items))
	}
	for i, p := range items {
		if len(p) != 6 {
			t.Fatalf("第 %d 个 0x77 长度应为 6，得到 %d", i+1, len(p))
		}
		wantID := heirloomGearIDs[i]
		gotID := uint32(p[0]) | uint32(p[1])<<8
		if gotID != wantID {
			t.Fatalf("第 %d 个 0x77 物品 ID：want %d got %d", i+1, wantID, gotID)
		}
		if p[2] != 0 || p[3] != 0 {
			t.Fatalf("第 %d 个 0x77 第 3/4 字节应为 0，得到 % X", i+1, p)
		}
		if p[4] != 20 || p[5] != 1 {
			t.Fatalf("第 %d 个 0x77 应为耐久20+数量1，得到 % X", i+1, p)
		}
		if c.evState.Items[int(wantID)] != 1 {
			t.Fatalf("物品 %d 未写进账本：%+v", wantID, c.evState.Items)
		}
	}
}

// TestGiftBoxDoesNotSendBagReopenHint 回归：批量入包后**不许**给客户端发「关窗重开」文本。
//
// 背景（2026-12-09 反汇编定案，见 itemrefresh.go 文件头）：
// 客户端物品窗口的格子只在开窗那一刻按当时的物品条数建出来，
// 0x77 只写记录数组、0x1B 只给已有记录打「新物品」位，
// 两者都不会让已打开的窗口重排 —— 这层客户端没给服务端任何入口。
//
// 用户实测私服同样如此，并定案：**只在日志里 info 提醒，不要往游戏里塞文本**。
// 这条断言守的就是这个决定：谁要是又把 bagReopenHint 拼进 sendSysMsg，
// 这里会立刻红。
func TestGiftBoxDoesNotSendBagReopenHint(t *testing.T) {
	oldCfg, oldTables := cfg, setup.tables
	defer func() { cfg, setup.tables = oldCfg, oldTables }()
	cfg = defaultServerConfig()
	setup.tables = jydata.NewTables()
	for _, id := range heirloomGearIDs {
		setup.tables.Equipment[id] = &jydata.Equipment{ItemID: id, Durability: 20}
	}

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock}
	c.evState = jyevents.NewState()

	args := []byte{0x32, 0x93, 0x00, 0x00, 0xC8, 0x01, 0x04, 0x00, 0x00, 0x00, 0x48}
	handleUseItem(c, args)

	// 传家礼盒 8 件 ≥ bagReopenHintMinItems，正好是会被误拼进文本的量级。
	if len(heirloomGearIDs) < bagReopenHintMinItems {
		t.Fatalf("传家礼盒件数 %d 应 ≥ 门槛 %d，否则本测试覆盖不到", len(heirloomGearIDs), bagReopenHintMinItems)
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5(bagReopenHint))
	if err != nil {
		t.Fatalf("提示文本无法转 Big5: %v", err)
	}
	for i, f := range sock.frames {
		if bytes.Contains(f, want) {
			t.Fatalf("第 %d 帧把「关窗重开」文本发给了客户端：% X", i+1, f)
		}
	}

	// 但原来的「获得 N 件物品」提示必须还在（那是礼盒的正当反馈）。
	gain, err := jyproto.ToBig5(jyproto.SanitizeForBig5("你打开了礼盒，获得"))
	if err != nil {
		t.Fatalf("礼盒反馈文本无法转 Big5: %v", err)
	}
	ok := false
	for _, f := range sock.frames {
		if bytes.Contains(f, gain) {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatal("礼盒仍应发「你打开了礼盒，获得 N 件物品。」系统讯息")
	}
}

// TestBagReopenHintMinItems 钉住门槛：件数不到 bagReopenHintMinItems 时日志里不追加说明。
func TestBagReopenHintMinItems(t *testing.T) {
	if bagReopenHintMinItems < 2 {
		t.Fatalf("bagReopenHintMinItems 至少为 2，否则单件入包也会刷日志，实际 %d", bagReopenHintMinItems)
	}
}
