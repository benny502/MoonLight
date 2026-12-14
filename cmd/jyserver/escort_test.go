package main

import (
	"encoding/binary"
	"testing"

	"jyserver/internal/jyevents"
)

func escortTestConn(t *testing.T) (*Conn, *captureSock, func()) {
	t.Helper()
	c, sock, done := withEquipConn(t)
	c.lastMap = 2804 // 镖局
	c.account = 123456
	c.moneyInit = true
	c.moneyNow = 100
	c.evState = jyevents.NewState()
	c.evState.Attrs["金钱"] = 100
	return c, sock, done
}

// 官服真帧：02 B0 04 00 00 03 00 00 00 A0（包裹 1200）。
var officialEscortPick43 = []byte{0x02, 0xB0, 0x04, 0x00, 0x00, 0x03, 0x00, 0x00, 0x00, 0xA0}

// 官服真帧：FD B7 00 00 1F 36 00 00 00 1F（物品ID 只是客户端随机值）。
var officialEscortTake41 = []byte{0xFD, 0xB7, 0x00, 0x00, 0x1F, 0x36, 0x00, 0x00, 0x00, 0x1F}

// 0x4D = 类型 02 + 5 档 400/300/1200/400/800。
func TestEscortStart40Fee(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	handleEscortStart40(c, []byte{0x02})

	frames := framesByCmd(sock, cmdEscortFee4D)
	if len(frames) != 1 || len(frames[0]) != 21 {
		t.Fatalf("应回 21B 0x4D，实际 % X", frames)
	}
	want := []byte{
		0x02,
		0x90, 0x01, 0, 0, // 400
		0x2C, 0x01, 0, 0, // 300
		0xB0, 0x04, 0, 0, // 1200
		0x90, 0x01, 0, 0, // 400
		0x20, 0x03, 0, 0, // 800
	}
	if string(frames[0]) != string(want) {
		t.Fatalf("0x4D = % X，want % X", frames[0], want)
	}
}

// 第二类「镖车」档位表：3200/1200/1600/4000/3200。
func TestEscortStart40CartWork(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	handleEscortStart40(c, []byte{0x03})

	frames := framesByCmd(sock, cmdEscortFee4D)
	if len(frames) != 1 || frames[0][0] != 0x03 {
		t.Fatalf("应回类型 03 的 0x4D，实际 % X", frames)
	}
	if got := binary.LittleEndian.Uint32(frames[0][13:17]); got != 4000 {
		t.Fatalf("第 4 档应 4000，实际 %d", got)
	}
}

// 护送（第三类）关闭时：0x40 不回档位表，只给提示。
func TestEscortStart40NPCWorkDisabled(t *testing.T) {
	if escortNPCEnabled {
		t.Skip("护送已启用，本测试只覆盖关闭状态")
	}
	c, sock, done := escortTestConn(t)
	defer done()

	handleEscortStart40(c, []byte{escortWorkNPC})

	if len(framesByCmd(sock, cmdEscortFee4D)) != 0 {
		t.Fatal("护送禁用后不应回 0x4D")
	}
	if len(framesByCmd(sock, cmdSysText1A)) != 1 {
		t.Fatal("护送禁用后应回一条 0x1A 提示")
	}
}

func TestEscortStart40OtherWorkRejected(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	handleEscortStart40(c, []byte{0x01})

	if len(framesByCmd(sock, cmdEscortFee4D)) != 0 {
		t.Fatal("未实现的工作类型不应回 0x4D")
	}
}

// 接第 3 档：0x4C 逐字节对齐官服真帧；0x86 先带 cart=0。
func TestEscortPick43Official(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2801 // 官服抓包样本地图，沿用固定镖车号

	handleEscortPick43(c, officialEscortPick43)

	if got := c.evState.Attrs[attrEscortCart]; got != int(escortCartParcelCompat()) {
		t.Fatalf("镖车应 %04X，实际 %04X", escortCartParcelCompat(), got)
	}
	if got := c.evState.Attrs[attrEscortReward]; got != 1200 {
		t.Fatalf("选中报酬应 1200，实际 %d", got)
	}
	frames := framesByCmd(sock, cmdEscortCart4C)
	if len(frames) != 1 || len(frames[0]) != 9 {
		t.Fatalf("应回 9B 0x4C，实际 % X", frames)
	}
	want := []byte{0xFD, 0xB7, 0x00, 0x00, 0x20, 0x64, 0x00, 0x00, 0x00}
	if string(frames[0]) != string(want) {
		t.Fatalf("0x4C = % X，want % X", frames[0], want)
	}
	states := framesByCmd(sock, cmdEscortState86)
	if len(states) != 1 || binary.LittleEndian.Uint16(states[0][4:6]) != 0 {
		t.Fatalf("接镖时应回一帧 0x86 cart=0，实际 % X", states)
	}
}

// escortCartParcelCompat 保持测试与实现常量解耦。
func escortCartParcelCompat() uint16 { return escortCarts[escortWorkParcel] }

// 0x43 @5:9 是客户端随机值（样本 3/5/49/181），改掉不影响接镖。
func TestEscortPick43IgnoresOpaqueTier(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	frame := append([]byte(nil), officialEscortPick43...)
	frame[5] = 0xB5 // 181：官服第四次抓包真值
	handleEscortPick43(c, frame)

	if len(framesByCmd(sock, cmdEscortCart4C)) != 1 {
		t.Fatal("不透明档位值不应影响接镖")
	}
}

// 报酬额不在档位表内才拒绝。
func TestEscortPick43BadReward(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	bad := append([]byte(nil), officialEscortPick43...)
	bad[1], bad[2], bad[3], bad[4] = 0xE7, 0x03, 0, 0 // 999
	handleEscortPick43(c, bad)

	if len(framesByCmd(sock, cmdEscortCart4C)) != 0 {
		t.Fatal("不在档位表的报酬不应接镖")
	}
	if c.evState.Attrs[attrEscortCart] != 0 {
		t.Fatal("拒绝接镖不应写镖车状态")
	}
}

// 第二类接镖：镖车 B821，档位表里的 4000 可接（@5:9=5 不校验）。
func TestEscortPick43CartWork(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2801 // 官服抓包样本地图，沿用 B821

	handleEscortPick43(c, []byte{0x03, 0xA0, 0x0F, 0, 0, 0x05, 0, 0, 0, 0x61})

	frames := framesByCmd(sock, cmdEscortCart4C)
	if len(frames) != 1 || binary.LittleEndian.Uint16(frames[0][0:2]) != 0xB821 {
		t.Fatalf("镖车应 B821，实际 % X", frames)
	}
	if got := c.evState.Attrs[attrEscortReward]; got != 4000 {
		t.Fatalf("报酬应 4000，实际 %d", got)
	}
	states := framesByCmd(sock, cmdEscortState86)
	if len(states) != 1 || binary.LittleEndian.Uint16(states[0][4:6]) != 0xB821 {
		t.Fatalf("镖车工作接镖应回 0x86 cart=B821，实际 % X", states)
	}
}

// 护送启用时：接镖要发 0x4C + 0x86，随后 0x2A 建组 + 6 条 0x2F 加成员。
// 帧结构对齐官服 escort6：0x2A = <u32 组ID><u16 7><"X2">，0x2F = 01 <u32 成员><u32 组>。
func TestEscortPick43NPCSendsParty(t *testing.T) {
	if !escortNPCEnabled {
		t.Skip("护送未启用")
	}
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2804

	handleEscortPick43(c, []byte{escortWorkNPC, 0xB8, 0x0B, 0, 0, 0x69, 0, 0, 0, 0xA3})

	// 护送类 0x4C/0x86 必须带客户端任务表里的认单号，否则物品名为空且不认单。
	want, _ := escortRouteFor(escortWorkNPC, 2804, escortTierIndex(escortWorkNPC, 3000))
	cs := framesByCmd(sock, cmdEscortCart4C)
	if len(cs) != 1 {
		t.Fatal("护送接镖应回 0x4C")
	}
	if got := binary.LittleEndian.Uint16(cs[0][0:2]); got != want {
		t.Fatalf("护送 0x4C 应带认单号 %04X，实际 %04X", want, got)
	}
	ss := framesByCmd(sock, cmdEscortState86)
	if len(ss) != 1 {
		t.Fatal("护送接镖应回 0x86")
	}
	if got := binary.LittleEndian.Uint16(ss[0][4:6]); got != want {
		t.Fatalf("护送 0x86 应带认单号 %04X，实际 %04X", want, got)
	}

	groups := framesByCmd(sock, cmdEscortParty2A)
	if len(groups) != 1 {
		t.Fatalf("护送接镖应发一条 0x2A，实际 %d 条", len(groups))
	}
	p := groups[0]
	if len(p) != 8 {
		t.Fatalf("0x2A 应 8 字节（u32 组ID + u16 成员数 + \"X2\"），实际 %d", len(p))
	}
	if got := binary.LittleEndian.Uint32(p[0:4]); got != escortPartyGroup {
		t.Fatalf("0x2A 组 ID 应 %08X，实际 %08X", escortPartyGroup, got)
	}
	if got := binary.LittleEndian.Uint16(p[4:6]); got != uint16(len(escortPartyMembers)+1) {
		t.Fatalf("0x2A 成员数应 %d（含自己），实际 %d", len(escortPartyMembers)+1, got)
	}
	if string(p[6:]) != escortPartyName {
		t.Fatalf("0x2A 组名应 %q，实际 %q", escortPartyName, string(p[6:]))
	}

	joins := framesByCmd(sock, cmdEscortJoin2F)
	if len(joins) != len(escortPartyMembers) {
		t.Fatalf("0x2F 应 %d 条，实际 %d 条", len(escortPartyMembers), len(joins))
	}
	for i, q := range joins {
		if len(q) != 9 || q[0] != 0x01 {
			t.Fatalf("第 %d 条 0x2F 应为 9 字节且首字节 01，实际 % X", i+1, q)
		}
		if got := binary.LittleEndian.Uint32(q[1:5]); got != escortPartyMembers[i] {
			t.Fatalf("第 %d 条 0x2F 成员应 %08X，实际 %08X", i+1, escortPartyMembers[i], got)
		}
		if got := binary.LittleEndian.Uint32(q[5:9]); got != escortPartyGroup {
			t.Fatalf("第 %d 条 0x2F 组应 %08X，实际 %08X", i+1, escortPartyGroup, got)
		}
	}
}

// 护送（第三类）关闭时：0x43 直接拒绝，不发 0x4C / 0x86。
func TestEscortPick43NPCWorkDisabled(t *testing.T) {
	if escortNPCEnabled {
		t.Skip("护送已启用，本测试只覆盖关闭状态")
	}
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2804

	handleEscortPick43(c, []byte{escortWorkNPC, 0xB8, 0x0B, 0, 0, 0x69, 0, 0, 0, 0xA3})

	if len(framesByCmd(sock, cmdEscortCart4C)) != 0 || len(framesByCmd(sock, cmdEscortState86)) != 0 {
		t.Fatal("护送禁用后不应发 0x4C / 0x86")
	}
	if c.evState.Attrs[attrEscortCart] != 0 {
		t.Fatal("护送禁用后不应记录镖车")
	}
}

func TestEscortTake41WrongMap(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2801 // 官服抓包样本地图，沿用固定镖车号
	handleEscortPick43(c, officialEscortPick43)

	handleEscortTake41(c, officialEscortTake41)

	if len(framesByCmd(sock, cmdEscortReward48)) != 0 || c.moneyNow != 100 {
		t.Fatal("未到目的地不应结算")
	}
}

// 交镖成功：+1200 两、历练/名声各 +500；帧序 0x48 → 0x86，无 0x89/0x7B。
// 同时验证 0x41 物品 ID 随机化后仍能交镖。
func TestEscortTake41Success(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2801 // 官服抓包样本地图，沿用固定镖车号
	handleEscortPick43(c, officialEscortPick43)
	c.lastMap = 1312

	take := append([]byte(nil), officialEscortTake41...)
	take[4], take[5], take[6], take[7] = 0x1B, 0x01, 0, 0 // 官服第四次的随机物品ID
	handleEscortTake41(c, take)

	if c.moneyNow != 1300 || c.evState.Attrs["历练"] != 500 || c.evState.Attrs["名声"] != 500 {
		t.Fatalf("结算错：钱 %d 历练 %d 名声 %d", c.moneyNow,
			c.evState.Attrs["历练"], c.evState.Attrs["名声"])
	}
	if c.evState.Attrs[attrEscortCart] != 0 {
		t.Fatal("镖车应清零")
	}
	frames := framesByCmd(sock, cmdEscortReward48)
	if len(frames) != 1 || len(frames[0]) != 12 {
		t.Fatalf("应回 12B 0x48，实际 % X", frames)
	}
	want := []byte{0x14, 0x05, 0, 0, 0xF4, 0x01, 0, 0, 0xF4, 0x01, 0, 0}
	if string(frames[0]) != string(want) {
		t.Fatalf("0x48 = % X，want % X", frames[0], want)
	}
	states := framesByCmd(sock, cmdEscortState86)
	if len(states) != 2 || binary.LittleEndian.Uint16(states[1][4:6]) != 0 {
		t.Fatalf("接镖+交镖应各发一帧 0x86，交镖后清零，实际 % X", states)
	}
	if len(framesByCmd(sock, 0x89)) != 0 || len(framesByCmd(sock, cmdAttr7B)) != 0 {
		t.Fatal("官服交镖不发 0x89 / 0x7B")
	}
}

// 档位决定目的地：同一座城选不同档位就送不同城市。
// 京城包裹第 1 档 → 西夏，第 2 档 → 大理（报酬 300 落在下标 1）。
func TestEscortTierPicksDifferentCity(t *testing.T) {
	want := escortRoutes[2804][escortWorkParcel]
	if want[0].dest == want[1].dest {
		t.Fatalf("京城包裹前两档应去不同城市，实际都是 %d", want[0].dest)
	}

	c, sock, done := escortTestConn(t)
	defer done()
	c.lastMap = 2804

	// 报酬 300 = 下标 1
	handleEscortPick43(c, []byte{escortWorkParcel, 0x2C, 0x01, 0, 0, 0x69, 0, 0, 0, 0xA3})

	if got := c.evState.Attrs[attrEscortDestMap]; got != want[1].dest {
		t.Fatalf("第 2 档目的地应 %d，实际 %d", want[1].dest, got)
	}
	if got := uint16(c.evState.Attrs[attrEscortCart]); got != want[1].cart {
		t.Fatalf("第 2 档镖车应 %04X，实际 %04X", want[1].cart, got)
	}
	frames := framesByCmd(sock, cmdEscortCart4C)
	if len(frames) != 1 || binary.LittleEndian.Uint16(frames[0][0:2]) != want[1].cart {
		t.Fatalf("0x4C 应带 %04X，实际 % X", want[1].cart, frames)
	}
}

// 每一档都必须能在 0x4C 里回出该档的号，且目的地与表一致。
func TestEscortRouteTablePerTier(t *testing.T) {
	for from, byType := range escortRoutes {
		for workType, routes := range byType {
			if workType == escortWorkNPC && !escortNPCEnabled {
				continue // 护送暂时禁用，逐档校验跳过
			}
			for tier := range routes {
				c, sock, done := escortTestConn(t)
				c.lastMap = from
				reward := escortRewards[workType][tier]
				pick := []byte{workType, byte(reward), byte(reward >> 8), 0, 0, 0x69, 0, 0, 0, 0xA3}
				handleEscortPick43(c, pick)

				// 档位表里有重复报酬时按首次命中，跳过后面的同值档
				gotTier := escortTierIndex(workType, reward)
				exp := routes[gotTier]
				wantCart := exp.cart
				if got := c.evState.Attrs[attrEscortDestMap]; got != exp.dest {
					t.Errorf("地图 %d 类型 %d 档 %d 目的地应 %d，实际 %d", from, workType, tier+1, exp.dest, got)
				}
				if got := uint16(c.evState.Attrs[attrEscortCart]); got != wantCart {
					t.Errorf("地图 %d 类型 %d 档 %d 下发号应 %04X，实际 %04X", from, workType, tier+1, wantCart, got)
				}
				frames := framesByCmd(sock, cmdEscortCart4C)
				if len(frames) != 1 || binary.LittleEndian.Uint16(frames[0][0:2]) != wantCart {
					t.Errorf("地图 %d 类型 %d 档 %d 0x4C 应带 %04X，实际 % X", from, workType, tier+1, wantCart, frames)
				}
				wantScan := wantCart
				if workType == escortWorkParcel { // 包裹接镖当场仍回 cart=0
					wantScan = 0
				}
				states := framesByCmd(sock, cmdEscortState86)
				if len(states) != 1 || binary.LittleEndian.Uint16(states[0][4:6]) != wantScan {
					t.Errorf("地图 %d 类型 %d 档 %d 0x86 应带 %04X，实际 % X", from, workType, tier+1, wantScan, states)
				}
				done()
			}
		}
	}
}

// 护送（类型 04）的号必须落在 loginp.exe 记录表的护送段（tpl=0），
// 否则客户端会按载荷模板生成镖车而不是护送 NPC。
// 下面这份名单是从客户端表里导出的全部护送记录号（少婦/富豪/官紳，含京城↔四地、四地互送、揚州→京城）。
var escortNPCCartTable = map[uint16]string{
	// 官紳：四地互送（C804~C809）+ 京城↔四地两套（C853~C868）
	0xC804: "西夏到大理的官紳", 0xC805: "西夏到華山的官紳", 0xC806: "西夏到衡山的官紳",
	0xC807: "大理到華山的官紳", 0xC808: "大理到衡山的官紳", 0xC809: "大理到西夏的官紳",
	0xC853: "京城到華山的官紳", 0xC854: "京城到衡山的官紳", 0xC855: "京城到西夏的官紳",
	0xC856: "京城到大理的官紳", 0xC857: "華山到京城的官紳", 0xC858: "衡山到京城的官紳",
	0xC859: "西夏到京城的官紳", 0xC85A: "大理到京城的官紳", 0xC85B: "華山到西夏的官紳",
	0xC85C: "華山到大理的官紳", 0xC85D: "華山到衡山的官紳", 0xC85E: "衡山到西夏的官紳",
	0xC85F: "衡山到大理的官紳", 0xC860: "衡山到華山的官紳", 0xC861: "京城到華山的官紳",
	0xC862: "京城到衡山的官紳", 0xC863: "京城到西夏的官紳", 0xC864: "京城到大理的官紳",
	0xC865: "華山到京城的官紳", 0xC866: "衡山到京城的官紳", 0xC867: "西夏到京城的官紳",
	0xC868: "大理到京城的官紳",
	// 富豪：只有京城↔四地
	0xC869: "京城到華山的富豪", 0xC86A: "京城到衡山的富豪", 0xC86B: "京城到西夏的富豪",
	0xC86C: "京城到大理的富豪", 0xC86D: "華山到京城的富豪", 0xC86E: "衡山到京城的富豪",
	0xC86F: "西夏到京城的富豪", 0xC870: "大理到京城的富豪",
	// 少婦：只有京城↔四地
	0xC871: "京城到華山的少婦", 0xC872: "京城到衡山的少婦", 0xC873: "京城到西夏的少婦",
	0xC874: "京城到大理的少婦", 0xC875: "華山到京城的少婦", 0xC876: "衡山到京城的少婦",
	0xC877: "西夏到京城的少婦", 0xC878: "大理到京城的少婦",
	// 揚州：只有到京城
	0xC92D: "揚州到京城的官紳",
}

func TestEscortNPCCartsAreInClientTable(t *testing.T) {
	for from, byType := range escortRoutes {
		for tier, r := range byType[escortWorkNPC] {
			if _, ok := escortNPCCartTable[r.cart]; !ok {
				t.Fatalf("地图 %d 档 %d 的护送号 %04X 不在客户端护送段，客户端会生成镖车", from, tier+1, r.cart)
			}
		}
	}
	if _, ok := escortNPCCartTable[escortCarts[escortWorkNPC]]; !ok {
		t.Fatalf("兜底护送号 %04X 不在客户端护送段", escortCarts[escortWorkNPC])
	}
}

// 四座镖局城市都要有三类 × 五档，且揚州只发京城。
func TestEscortRoutesCoverCities(t *testing.T) {
	for _, from := range []uint16{1312, 2804, 3312, 8107, 2000, 4000} {
		byType, ok := escortRoutes[from]
		if !ok {
			t.Fatalf("地图 %d 缺路线", from)
		}
		for _, workType := range []byte{escortWorkParcel, escortWorkCart, escortWorkNPC} {
			routes, ok := byType[workType]
			if !ok {
				t.Fatalf("地图 %d 类型 %d 缺路线", from, workType)
			}
			for tier, r := range routes {
				if r.cart == 0 || r.dest == 0 {
					t.Fatalf("地图 %d 类型 %d 档 %d 路线不完整：%+v", from, workType, tier+1, r)
				}
			}
		}
	}
	for _, workType := range []byte{escortWorkParcel, escortWorkCart, escortWorkNPC} {
		for tier, r := range escortRoutes[8107][workType] {
			if r.dest != 2804 {
				t.Fatalf("揚州类型 %d 档 %d 目的地应京城 2804，实际 %d", workType, tier+1, r.dest)
			}
		}
	}
}

// 从 1312 接的第三类镖目的地是 3312，在 1312 交镖应被拒。
func TestEscortNPCWrongDestMap(t *testing.T) {
	c, _, done := escortTestConn(t)
	defer done()
	c.lastMap = 1312
	handleEscortPick43(c, []byte{0x04, 0xB8, 0x0B, 0, 0, 0x69, 0, 0, 0, 0xA3})

	cart := uint16(c.evState.Attrs[attrEscortCart])
	handleEscortTake41(c, []byte{byte(cart), byte(cart >> 8), 0, 0, 0x20, 0x93, 0, 0, 0, 0xB9})

	if c.moneyNow != 100 {
		t.Fatal("错误目的地不应结算")
	}
}

// 重登恢复：登录后首次落地要把 0x4C 一起重放（客户端靠它重建「运镖进行中」），
// 包裹类的 0x86 必须发 0 才会被画成包裹而不是镖车；之后换图只补 0x86。
func TestEscortResumeOnLogin(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	c.evState.Attrs[attrEscortWork] = escortWorkParcel
	c.evState.Attrs[attrEscortCart] = 0xB80A
	c.evState.Attrs[attrEscortDestMap] = 2804
	c.moneyNow = 5120545
	c.evState.Attrs["金钱"] = 5120545

	c.sendSceneEntry(3302, 510, 1070, 0x05)

	carts := framesByCmd(sock, cmdEscortCart4C)
	if len(carts) != 1 {
		t.Fatalf("重登首次落地应重放 1 帧 0x4C，实际 %d", len(carts))
	}
	if got := binary.LittleEndian.Uint16(carts[0][0:2]); got != 0xB80A {
		t.Fatalf("0x4C 镖车应为 B80A，实际 %04X", got)
	}
	if carts[0][4] != 0x20 {
		t.Fatalf("0x4C[4] 应为 0x20，实际 %02X", carts[0][4])
	}
	if got := binary.LittleEndian.Uint32(carts[0][5:9]); got != 5120545 {
		t.Fatalf("0x4C 金钱应为 5120545，实际 %d", got)
	}
	states := framesByCmd(sock, cmdEscortState86)
	if len(states) != 1 || binary.LittleEndian.Uint16(states[0][4:6]) != 0 {
		t.Fatalf("包裹类重登 0x86 应发 0，实际 % X", states)
	}

	// 第二次落地（换图）：不再发 0x4C，0x86 带真实镖车号（与官服一致）。
	c.sendSceneEntry(2804, 584, 530, 0x07)
	if n := len(framesByCmd(sock, cmdEscortCart4C)); n != 1 {
		t.Fatalf("换图不该重复 0x4C，实际共 %d 帧", n)
	}
	states = framesByCmd(sock, cmdEscortState86)
	if len(states) != 2 {
		t.Fatalf("换图应补 1 帧 0x86，实际共 %d 帧", len(states))
	}
	if got := binary.LittleEndian.Uint16(states[1][4:6]); got != 0xB80A {
		t.Fatalf("换图 0x86 应带真实镖车 B80A，实际 %04X", got)
	}
}

// 押镖途中换图落地后要补发一帧 0x86（官服每次 0x08 后都跟一条）。
func TestEscortResend86OnSceneEntry(t *testing.T) {
	c, sock, done := escortTestConn(t)
	defer done()

	// 没镖时不发
	c.sendSceneEntry(2801, 4670, 1570, 0x01)
	if n := len(framesByCmd(sock, cmdEscortState86)); n != 0 {
		t.Fatalf("身上没镖时不该发 0x86，实际 %d 帧", n)
	}

	c.evState.Attrs[attrEscortCart] = 0xC86B
	c.sendSceneEntry(2802, 110, 370, 0x05)

	states := framesByCmd(sock, cmdEscortState86)
	if len(states) != 1 || binary.LittleEndian.Uint16(states[0][4:6]) != 0xC86B {
		t.Fatalf("落地后应补发 0x86 cart=C86B，实际 % X", states)
	}
	if binary.LittleEndian.Uint32(states[0][0:4]) != c.account {
		t.Fatalf("0x86 账号字段应为 %d，实际 % X", c.account, states[0])
	}
}
