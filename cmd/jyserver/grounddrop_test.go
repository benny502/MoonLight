package main

// 玩家丢弃 / 拾取（0x0D / 0x0F）单测。
//
// 基准真值全部来自 jyserver.log 的实测上行帧与私服 `扔物品.ecode`：
//
//	C→S 0x0D  16:56:00.753  A9 AC 00 00 C8 92 22 FD 0B   (item 44201 稻米种子)
//	C→S 0x0D  16:55:30.553  A9 AC 00 00 C8 F0 22 AB 0B   (同一件，另一坐标)

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

// dropTestConn 造一条只带内存 socket 的连接（账号/地图/背包都填好）。
//
// id 必须各不相同：在线表以 id 为键，全给 0 会互相覆盖。
func dropTestConn(t *testing.T, id int, acc uint32, mapID uint16, items map[int]int) (*Conn, *captureSock) {
	t.Helper()
	sock := &captureSock{}
	c := &Conn{id: id, log: &Logger{}, sock: sock, account: acc, lastMap: mapID}
	c.authed = true
	c.entered = true
	c.evState = jyevents.NewState()
	for id, n := range items {
		c.evState.Items[id] = n
	}
	return c, sock
}

// dropTestTables 装一份最小静态表：44201 可交易、99999 不可交易。
func dropTestTables(t *testing.T) {
	t.Helper()
	old := setup.tables
	t.Cleanup(func() { setup.tables = old })
	setup.tables = &jydata.Tables{
		Equipment: map[uint32]*jydata.Equipment{
			44201: {ItemID: 44201, Name: "稻米种子", Durability: 200, Trade: 1},
			99999: {ItemID: 99999, Name: "绑定物", Durability: 1, Trade: 0},
		},
	}
	resetGroundDrops()
}

// TestDrop0DRealFrame 用 16:56:00.753 的真帧走一遍丢弃：
// 背包 -1、地面表 +1、**不给丢弃者回任何帧**（私服也不回，见 dropEchoToSelf 注释）。
func TestDrop0DRealFrame(t *testing.T) {
	dropTestTables(t)
	c, sock := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 3})

	args := []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B}
	handleDrop0D(c, args)

	if got := c.evState.Items[44201]; got != 2 {
		t.Fatalf("丢弃后背包应为 2，得到 %d", got)
	}

	groundMu.Lock()
	n := len(groundDrops)
	var g groundDrop
	if n > 0 {
		g = groundDrops[0]
	}
	groundMu.Unlock()

	if n != 1 {
		t.Fatalf("地面表应有 1 件，得到 %d", n)
	}
	want := groundDrop{ItemID: 44201, State: 0xC8, Coord: 0x0BFD2292, Owner: 1, MapID: 5000}
	if g != want {
		t.Fatalf("地面记录不对：want %+v got %+v", want, g)
	}

	// 地上那件东西由客户端自己画；服务端广播给别人的帧不变。
	// dropNotifySelf 打开时会额外给丢弃者本人发一帧 13 字节 0x0D（对照实验）。
	if dropNotifySelf {
		ok := framesByCmd(sock, cmdDropReq0D)
		if len(ok) != 1 {
			t.Fatalf("dropNotifySelf 打开时应给丢弃者发 1 帧 0x0D，得到 %d 帧", len(ok))
		}
		if len(ok[0]) != groundFrameLen {
			t.Fatalf("发给丢弃者的 0x0D 必须是正牌 13 字节，得到 %d", len(ok[0]))
		}
	} else if n := len(framesByCmd(sock, cmdDropReq0D)); n != 0 {
		t.Fatalf("照私服行为时不该给丢弃者回 0x0D，却发了 %d 帧", n)
	}
}

// TestDrop0DRefusesUntradable 装备数据「交易列 = 0」的物品不能丢：
// 不发 0x0D、不落地面、背包不动，只发一句系统提示。
func TestDrop0DRefusesUntradable(t *testing.T) {
	dropTestTables(t)
	c, sock := dropTestConn(t, 1, 1, 5000, map[int]int{99999: 1})

	args := []byte{0x9F, 0x86, 0x01, 0x00, 0x01, 0x10, 0x20, 0x30, 0x00}
	handleDrop0D(c, args)

	if len(framesByCmd(sock, cmdDropReq0D)) != 0 {
		t.Fatal("不可交易物品不该回 0x0D")
	}
	if c.evState.Items[99999] != 1 {
		t.Fatal("不可交易物品不该从背包扣掉")
	}
	groundMu.Lock()
	n := len(groundDrops)
	groundMu.Unlock()
	if n != 0 {
		t.Fatalf("不可交易物品不该落地面，地面表有 %d 件", n)
	}
	if len(framesByCmd(sock, cmdSysText1A)) != 1 {
		t.Fatal("应给一句「此物品不能丟棄」系统提示")
	}
}

// TestDrop0DAllowsItemMissingFromLedger 账本里查不到也放行（礼盒入包路径没记账）。
// 这条是刻意的宽松策略，回归它避免以后有人「顺手加个拦截」把礼盒物品锁死。
func TestDrop0DAllowsItemMissingFromLedger(t *testing.T) {
	dropTestTables(t)
	c, _ := dropTestConn(t, 1, 1, 5000, nil)

	args := []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B}
	handleDrop0D(c, args)

	groundMu.Lock()
	n := len(groundDrops)
	groundMu.Unlock()
	if n != 1 {
		t.Fatalf("账本没有记录时仍应落地面 1 件，得到 %d", n)
	}
	if _, ok := c.evState.Items[44201]; ok {
		t.Fatalf("不该记成负数或 0 键：%+v", c.evState.Items)
	}
}

// TestPickup0FRealFrame 丢完再捡：只发拾取者一帧 0x10、地面表清空、背包 +1。
func TestPickup0FRealFrame(t *testing.T) {
	dropTestTables(t)
	c, sock := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 1})

	args := []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B}
	handleDrop0D(c, args)
	if c.evState.Items[44201] != 0 {
		t.Fatalf("丢弃后背包应为 0，得到 %d", c.evState.Items[44201])
	}

	sock.frames = nil // 只看拾取这一段
	handlePickup0F(c, args)

	ok := framesByCmd(sock, cmdPickupOK10)
	if len(ok) != 1 {
		t.Fatalf("应发恰好一帧 0x10，得到 %d 帧", len(ok))
	}
	if len(ok[0]) != dropPayloadLen {
		t.Fatalf("0x10 载荷应为 9 字节，得到 %d", len(ok[0]))
	}
	// <u32 itemID><u8 状态><u32 坐标>
	if got := uint32(ok[0][0]) | uint32(ok[0][1])<<8 | uint32(ok[0][2])<<16 | uint32(ok[0][3])<<24; got != 44201 {
		t.Fatalf("0x10 itemID 应为 44201，得到 %d", got)
	}
	if ok[0][4] != 0xC8 {
		t.Fatalf("0x10 状态应为 0xC8，得到 %02X", ok[0][4])
	}
	if got := uint32(ok[0][5]) | uint32(ok[0][6])<<8 | uint32(ok[0][7])<<16 | uint32(ok[0][8])<<24; got != 0x0BFD2292 {
		t.Fatalf("0x10 坐标应为 0x0BFD2292，得到 0x%08X", got)
	}

	if got := c.evState.Items[44201]; got != 1 {
		t.Fatalf("拾取后背包应为 1，得到 %d", got)
	}
	groundMu.Lock()
	n := len(groundDrops)
	groundMu.Unlock()
	if n != 0 {
		t.Fatalf("拾取后地面表应清空，还有 %d 件", n)
	}
}

// TestPickupTombstoneKeepsHighBit 覆盖捡骨回包：itemID 高 16 位的「墓碑物品」
// 标志必须原样回显，否则客户端按普通地面物品找记录，服务端记了账却看不到东西。
// 真帧（jyserver.log 2026-12-15 21:49:38）：
//
//	C->S 0x0F FA 2A 01 00 00 3E 01 32 01 02   （11002，墓碑标志 1，坐标 318,306）
func TestPickupTombstoneKeepsHighBit(t *testing.T) {
	dropTestTables(t)
	resetTombstones()
	t.Cleanup(resetTombstones)
	c, sock := dropTestConn(t, 11, 42, 13016, map[int]int{})
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13016, X: 318, Y: 306,
		Items: []tombItem{{ID: 11002, State: 20}}, Born: time.Now(),
		Permits: map[uint32]bool{},
	})

	pick := []byte{0xFA, 0x2A, 0x01, 0x00, 0x00, 0x3E, 0x01, 0x32, 0x01, 0x02}
	handlePickup0F(c, pick)

	ok := framesByCmd(sock, cmdPickupOK10)
	if len(ok) != 1 {
		t.Fatalf("捡骨应回 1 帧 0x10，得到 %d", len(ok))
	}
	if got := binary.LittleEndian.Uint32(ok[0][0:4]); got != 0x00012AFA {
		t.Errorf("0x10 itemID = %08X，应原样回显 00012AFA（含墓碑高 16 位）", got)
	}
	if ok[0][4] != 0 {
		t.Errorf("0x10 状态应原样回显 0，得到 %d", ok[0][4])
	}
	if c.evState.Items[11002] != 1 {
		t.Errorf("背包应入 1 件 11002，得到 %d", c.evState.Items[11002])
	}
	// 墓碑物品没有客户端本地副本，必须补 0x77 才能让背包 UI 显示。
	if in := framesByCmd(sock, cmdItemIn77); len(in) != 1 {
		t.Errorf("捡骨应补 1 帧 0x77 入包，实际 %d", len(in))
	} else if binary.LittleEndian.Uint16(in[0][0:2]) != 11002 {
		t.Errorf("0x77 入包物品 = %d，应为 11002", binary.LittleEndian.Uint16(in[0][0:2]))
	}
	// 拾骨不再逐件发「获得 <名字> ×1」到账提示，全部结束后只发一条合计 0x14。
	if msgs := framesByCmd(sock, 0x14); len(msgs) != 0 {
		t.Fatalf("单件捡骨不发逐件到账提示，实际 %d 帧", len(msgs))
	}
	if tombSnapshot() != 0 {
		t.Errorf("唯一物品捡走后墓碑应从表里移除，剩余 %d", tombSnapshot())
	}
}

// TestPickup0FTenByteFrame 覆盖客户端真实发出的 10 字节 0x0F。
//
// 真帧（jyserver.log 2026-12-08 17:29:57）：
//
//	C->S cmd=0x0F len=10 args=A9 AC 00 00 C8 0B 23 61 0C 91
//
// 前 9 字节与丢弃帧完全一致，第 10 字节（0x91）是客户端多带的，私服不看。
// 曾经因为把长度校验写成「恰好 9」而整条丢弃，导致拾取永不记账。
// TestPickupTombAllAtOnce 官服/仿真服行为：点骨上任意物品即整骨一次收走。
//
// 真机 0x0F（jyserver.log 22:46:40）：7B AC 01 00 00 1E 01 5E 01 1A
// = itemID 0x0001AC7B（高 16 位墓碑标志）、坐标 (286,350) 骨实体坐标。
func TestPickupTombAllAtOnce(t *testing.T) {
	dropTestTables(t)
	resetTombstones()
	t.Cleanup(resetTombstones)
	c, sock := dropTestConn(t, 12, 42, 13016, map[int]int{})
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13016, X: 286, Y: 350,
		Items: []tombItem{
			{ID: 44155, State: 200, X: 286, Y: 350, HasCoord: true},
			{ID: 44156, State: 200, X: 287, Y: 351, HasCoord: true},
			{ID: 44330, State: 200, X: 288, Y: 352, HasCoord: true},
			{ID: 44330, State: 200, X: 289, Y: 352, HasCoord: true},
		},
		Born: time.Now(), Permits: map[uint32]bool{},
	})

	witnessSock := &captureSock{}
	witness := &Conn{id: 13, log: &Logger{}, sock: witnessSock, account: 77,
		lastMap: 13016, authed: true, entered: true, evState: jyevents.NewState()}
	onlineAdd(witness)
	t.Cleanup(func() { onlineRemove(witness) })

	pick := make([]byte, 10)
	binary.LittleEndian.PutUint32(pick[0:4], 0x0001AC7B)
	pick[4] = 0
	binary.LittleEndian.PutUint32(pick[5:9], 0x015E011E)
	pick[9] = 0x1A
	handlePickup0F(c, pick)

	if tombSnapshot() != 0 {
		t.Errorf("整骨拾取后墓碑应移除，实际 %d 具", tombSnapshot())
	}
	if got := c.evState.Items[44155]; got != 1 {
		t.Errorf("44155 应有 1 件，实际 %d", got)
	}
	if got := c.evState.Items[44156]; got != 1 {
		t.Errorf("44156 应有 1 件，实际 %d", got)
	}
	if got := c.evState.Items[44330]; got != 2 {
		t.Errorf("44330 同物品 2 件应都进包，实际 %d", got)
	}
	ok := framesByCmd(sock, cmdPickupOK10)
	if len(ok) != 4 {
		t.Fatalf("每件物品各回一帧 0x10，实际 %d 帧", len(ok))
	}
	seen := map[uint32]bool{}
	for _, f := range ok {
		id := binary.LittleEndian.Uint32(f[0:4])
		if id&0xFFFF0000 == 0 {
			t.Errorf("0x10 itemID 丢了墓碑高 16 位：%08X", id)
		}
		seen[id&0xFFFF] = true
	}
	if !seen[44155] || !seen[44156] || !seen[44330] {
		t.Errorf("0x10 未覆盖全部物品：%v", seen)
	}
	if in := framesByCmd(sock, cmdItemIn77); len(in) != 4 {
		t.Errorf("每件物品各补一帧 0x77，实际 %d", len(in))
	}
	if got := len(framesByCmd(witnessSock, cmdDropGone11)); got != 4 {
		t.Errorf("旁观者应收 4 帧 0x11，实际 %d", got)
	}
	// 合计提示走 0x1A 左上角滚动讯息，不是 0x14 左中聊天栏。
	if n := len(framesByCmd(sock, 0x14)); n != 0 {
		t.Fatalf("合计提示不应发 0x14 聊天栏信息，实际 %d 帧", n)
	}
	msgs := framesByCmd(sock, cmdSysText1A)
	if len(msgs) != 1 {
		t.Fatalf("不再逐件发到账提示，应只有 1 条 0x1A 合计滚动提示，实际 %d", len(msgs))
	}
	if len(msgs[0]) == 0 || msgs[0][0] != sysTextPrefix {
		t.Fatalf("0x1A 前缀应为 %#x，实际载荷 % X", sysTextPrefix, msgs[0])
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("共計獲得物品4件"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msgs[0][1:], want) {
		t.Errorf("合计提示 = %X，应为 % X", msgs[0][1:], want)
	}
}

// TestPickupTombAllWithScatteredCoord 点被我们打散坐标的单件记录也整骨收走。
// 真机 23:02:37：`2A AD 01 00 00 01 01 46 01` → 坐标 (257,326) 是逐件展示坐标，
// 骨本体在 (249,323)；旧代码因此漏进单件分支，一件件点了 48 次。
func TestPickupTombAllWithScatteredCoord(t *testing.T) {
	dropTestTables(t)
	resetTombstones()
	t.Cleanup(resetTombstones)
	c, sock := dropTestConn(t, 14, 42, 13100, map[int]int{})
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13100, X: 249, Y: 323,
		Items: []tombItem{
			{ID: 44330, State: 200, X: 257, Y: 326, HasCoord: true},
			{ID: 44330, State: 200, X: 258, Y: 326, HasCoord: true},
			{ID: 44155, State: 200, X: 249, Y: 323, HasCoord: true},
		},
		Born: time.Now(), Permits: map[uint32]bool{},
	})

	pick := make([]byte, 10)
	binary.LittleEndian.PutUint32(pick[0:4], 0x0001AD2A) // 44330 + 高16位墓碑标志
	pick[4] = 0
	binary.LittleEndian.PutUint32(pick[5:9], 0x01460101) // (257,326) 逐件坐标
	pick[9] = 0x4E
	handlePickup0F(c, pick)

	if tombSnapshot() != 0 {
		t.Errorf("逐件坐标点击也应整骨取空，剩余 %d 具", tombSnapshot())
	}
	if got := c.evState.Items[44330]; got != 2 {
		t.Errorf("44330 应有 2 件，实际 %d", got)
	}
	if got := c.evState.Items[44155]; got != 1 {
		t.Errorf("44155 应随整骨一起入包，实际 %d", got)
	}
	if got := len(framesByCmd(sock, cmdPickupOK10)); got != 3 {
		t.Errorf("应有 3 帧 0x10，实际 %d", got)
	}
	if got := len(framesByCmd(sock, cmdItemIn77)); got != 3 {
		t.Errorf("应有 3 帧 0x77，实际 %d", got)
	}
}

// TestPickupTombAllSavesAbsoluteCounts 整骨拾取落库必须写累加后的绝对值。
// 回归真机 23:03 后「重登材料变少、堆叠物消失」：旧代码把本次增量当绝对值写库。
func TestPickupTombAllSavesAbsoluteCounts(t *testing.T) {
	dropTestTables(t)
	resetTombstones()
	t.Cleanup(resetTombstones)

	dir := t.TempDir()
	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore := setup.store
	setup.store = st
	t.Cleanup(func() { setup.store = oldStore })

	c, _ := dropTestConn(t, 15, 42, 13100, map[int]int{44330: 5})
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13100, X: 249, Y: 323,
		Items: []tombItem{
			{ID: 44330, State: 200, X: 249, Y: 323, HasCoord: true},
			{ID: 44330, State: 200, X: 250, Y: 324, HasCoord: true},
			{ID: 44330, State: 200, X: 251, Y: 324, HasCoord: true},
		},
		Born: time.Now(), Permits: map[uint32]bool{},
	})

	pick := make([]byte, 10)
	binary.LittleEndian.PutUint32(pick[0:4], 0x0001AD2A)
	binary.LittleEndian.PutUint32(pick[5:9], 0x014301F9) // (249,323) 骨坐标
	handlePickup0F(c, pick)

	if got := c.evState.Items[44330]; got != 8 {
		t.Fatalf("内存背包 44330 = %d，应为 5+3=8", got)
	}
	p, ok, err := st.Load(42)
	if err != nil || !ok {
		t.Fatalf("读回存档失败: ok=%v err=%v", ok, err)
	}
	if got := p.Items["44330"]; got != 8 {
		t.Errorf("存档 44330 = %d，应为绝对值 8（不是本次增量 3）", got)
	}
}

func TestPickup0FTenByteFrame(t *testing.T) {
	dropTestTables(t)
	c, sock := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 1})

	drop := []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x0B, 0x23, 0x61, 0x0C}
	handleDrop0D(c, drop)

	sock.frames = nil
	pick := append(append([]byte{}, drop...), 0x91) // 真帧第 10 字节
	if len(pick) != 10 {
		t.Fatalf("构造的拾取帧应为 10 字节，得到 %d", len(pick))
	}
	handlePickup0F(c, pick)

	if ok := framesByCmd(sock, cmdPickupOK10); len(ok) != 1 {
		t.Fatalf("10 字节拾取帧应发 1 帧 0x10，得到 %d 帧", len(ok))
	}
	if got := c.evState.Items[44201]; got != 1 {
		t.Fatalf("拾取后背包应为 1，得到 %d", got)
	}
	groundMu.Lock()
	n := len(groundDrops)
	groundMu.Unlock()
	if n != 0 {
		t.Fatalf("拾取后地面表应清空，还有 %d 件", n)
	}
}

// TestPickup0FMatchesThreeFields 私服的匹配条件：物品ID + 物品坐标 + 物品地图，
// 三个字段全都要相等，少一个都不命中（照 `扔物品.ecode:99` 原样）。
func TestPickup0FMatchesThreeFields(t *testing.T) {
	dropTestTables(t)
	dropper, _ := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 1})
	handleDrop0D(dropper, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})

	// 坐标不符 → 不命中
	c1, s1 := dropTestConn(t, 2, 2, 5000, nil)
	handlePickup0F(c1, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x00, 0x00, 0x00, 0x00})
	if len(framesByCmd(s1, cmdPickupOK10)) != 0 {
		t.Fatal("坐标不符不该发 0x10")
	}

	// 地图不符 → 不命中
	c2, s2 := dropTestConn(t, 3, 3, 2800, nil)
	handlePickup0F(c2, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})
	if len(framesByCmd(s2, cmdPickupOK10)) != 0 {
		t.Fatal("地图不符不该发 0x10")
	}

	// 物品ID 不符 → 不命中
	c3, s3 := dropTestConn(t, 4, 4, 5000, nil)
	handlePickup0F(c3, []byte{0xCE, 0xAF, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})
	if len(framesByCmd(s3, cmdPickupOK10)) != 0 {
		t.Fatal("物品ID 不符不该发 0x10")
	}

	// 三项全对 → 命中，且只能命中一次
	c4, s4 := dropTestConn(t, 5, 5, 5000, nil)
	handlePickup0F(c4, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})
	if len(framesByCmd(s4, cmdPickupOK10)) != 1 {
		t.Fatal("三字段全对时应命中")
	}
	handlePickup0F(c4, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})
	if len(framesByCmd(s4, cmdPickupOK10)) != 1 {
		t.Fatal("同一件东西不该能捡两次")
	}
}

// TestDropPayloadLengthGuard 长度不是 9 一律当「不是这个协议」，不崩不报错。
func TestDropPayloadLengthGuard(t *testing.T) {
	dropTestTables(t)
	c, sock := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 1})
	handleDrop0D(c, []byte{0xA9, 0xAC, 0x00, 0x00})
	handlePickup0F(c, nil)
	if len(sock.frames) != 0 {
		t.Fatalf("畸形载荷不该产生任何下行帧，得到 %d 帧", len(sock.frames))
	}
}

// TestGroundFrameLayout 13 字节下行布局：<u32 账号><u32 itemID><u8 状态><u32 坐标>。
//
// 真值直接取私服源码注释里留下的那帧整包：
//
//	"F4 44 11 0D 83 06 46 00 CE AF 00 00 3C CF 04 49 04"
//	→ 账号 0x00460683 = 4593027
//	→ itemID 0x0000AFCE = 45006（装备数据里是「钓竿」，耐久 60）
//	→ 状态 0x3C = 60（与钓竿耐久对上，再次说明这个字节是耐久）
//	→ 坐标 0x044904CF
func TestGroundFrameLayout(t *testing.T) {
	b := buildGroundFrame(0x00460683, 0xAFCE, 0x3C, 0x044904CF)
	want := []byte{
		0x83, 0x06, 0x46, 0x00, // 账号
		0xCE, 0xAF, 0x00, 0x00, // itemID
		0x3C,                   // 状态
		0xCF, 0x04, 0x49, 0x04, // 坐标
	}
	if len(b) != groundFrameLen {
		t.Fatalf("载荷应为 %d 字节，得到 %d", groundFrameLen, len(b))
	}
	for i := range want {
		if b[i] != want[i] {
			t.Fatalf("第 %d 字节：want %02X got %02X（整帧 % X）", i, want[i], b[i], b)
		}
	}
}

// TestBroadcastSameMap 同图广播：同图的人收到，不同图/没进游戏的人收不到，
// 发起者自己也不在广播名单里（私服 `取回客户 != 取回客户`）。
func TestBroadcastSameMap(t *testing.T) {
	dropTestTables(t)

	me, _ := dropTestConn(t, 1, 1, 5000, map[int]int{44201: 1})
	same, sameSock := dropTestConn(t, 2, 2, 5000, nil)
	other, otherSock := dropTestConn(t, 3, 3, 2800, nil)
	pending, pendingSock := dropTestConn(t, 4, 4, 5000, nil)
	pending.entered = false // 还没走完登录，不参与广播

	for _, c := range []*Conn{me, same, other, pending} {
		onlineAdd(c)
		t.Cleanup(func() { onlineRemove(c) })
	}

	handleDrop0D(me, []byte{0xA9, 0xAC, 0x00, 0x00, 0xC8, 0x92, 0x22, 0xFD, 0x0B})

	if len(framesByCmd(sameSock, cmdDropReq0D)) != 1 {
		t.Fatal("同图的人应收到 1 帧 0x0D")
	}
	if len(framesByCmd(otherSock, cmdDropReq0D)) != 0 {
		t.Fatal("不同图的人不该收到 0x0D")
	}
	if len(framesByCmd(pendingSock, cmdDropReq0D)) != 0 {
		t.Fatal("还没进游戏的人不该收到 0x0D")
	}
	if len(framesByCmd(sameSock, cmdDropReq0D)) == 1 {
		p := framesByCmd(sameSock, cmdDropReq0D)[0]
		if len(p) != groundFrameLen {
			t.Fatalf("广播载荷应为 13 字节，得到 %d", len(p))
		}
		// 账号 = 1（丢弃者），itemID = 44201
		if p[0] != 1 || p[1] != 0 || p[2] != 0 || p[3] != 0 {
			t.Fatalf("广播账号字段应为 1，得到 % X", p[:4])
		}
	}
}

// TestSendGroundDropsOnlySameMap 进地图补发只发当前地图的丢弃物。
func TestSendGroundDropsOnlySameMap(t *testing.T) {
	dropTestTables(t)
	groundMu.Lock()
	groundDrops = []groundDrop{
		{ItemID: 44201, State: 200, Coord: 0x0BFD2292, Owner: 1, MapID: 5000},
		{ItemID: 45006, State: 60, Coord: 0x044904CF, Owner: 1, MapID: 2800},
	}
	groundMu.Unlock()

	c, sock := dropTestConn(t, 2, 2, 5000, nil)
	if n := c.sendGroundDrops(5000); n != 1 {
		t.Fatalf("地图 5000 应补发 1 件，得到 %d", n)
	}
	if got := len(framesByCmd(sock, cmdDropReq0D)); got != 1 {
		t.Fatalf("应发 1 帧 0x0D，得到 %d", got)
	}
}
