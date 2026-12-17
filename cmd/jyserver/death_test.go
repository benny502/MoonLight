package main

// 战败链 / 白骨捡骨单测（2026-12-15）。
// 只测机制与帧布局，不依赖具体物品/技能表内容。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"jyserver/internal/jydata"
	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

func TestBuildTombFrames(t *testing.T) {
	// S→C 0xAC 子命令 6：06 <u32 owner> <u8 style> <name>
	p := buildTombEntityAC(0x12345678, 1, []byte{0xA1, 0xA2})
	want := []byte{0x06, 0x78, 0x56, 0x34, 0x12, 0x01, 0xA1, 0xA2}
	if !bytes.Equal(p, want) {
		t.Fatalf("0xAC 子命令6 帧错：want %X got %X", want, p)
	}

	// S→C 0x0D 墓碑物品：itemID 高 16 位必须是 1，坐标低=x 高=y。
	f := buildTombItemFrame(cmdDropReq0D, 0x12345678, 44201, 200, 1240, 484)
	if len(f) != 13 {
		t.Fatalf("墓碑物品帧应 13B，得到 %d", len(f))
	}
	if got := binary.LittleEndian.Uint32(f[0:4]); got != 0x12345678 {
		t.Errorf("owner = %08X", got)
	}
	if got := binary.LittleEndian.Uint32(f[4:8]); got != 0x00010000|44201 {
		t.Errorf("itemID 字段 = %08X，应为 0001AC99", got)
	}
	if f[8] != 200 {
		t.Errorf("状态 = %d", f[8])
	}
	if got := tombCoord(uint16(f[9])|uint16(f[10])<<8, uint16(f[11])|uint16(f[12])<<8); got != tombCoord(1240, 484) {
		t.Errorf("坐标不对：%X %X", f[9:11], f[11:13])
	}

	// 0x29 授权：1=授权 / 2=取消。
	if a := buildTombAuth29(9, true); !bytes.Equal(a, []byte{9, 0, 0, 0, 1}) {
		t.Errorf("授权帧 = %X", a)
	}
	if a := buildTombAuth29(9, false); !bytes.Equal(a, []byte{9, 0, 0, 0, 2}) {
		t.Errorf("取消帧 = %X", a)
	}
}

func TestDefeatSkillDownSkipsBasicsAndTies(t *testing.T) {
	c := &Conn{id: 1, log: &Logger{}, sock: &captureSock{}, account: 7}
	c.evState = jyevents.NewState()
	// 8006 是基本内功（等级最高也不能掉）；1001/1002 同为 3 级取 ID 小的；
	// 2001 只有 1 级不掉。
	c.evState.Skills[8006] = 5
	c.evState.Skills[1001] = 3
	c.evState.Skills[1002] = 3
	c.evState.Skills[2001] = 1

	id, lv, ok := c.defeatSkillDown()
	if !ok || id != 1001 || lv != 2 {
		t.Fatalf("掉级 = (%d,%d,%v)，应为 (1001,2,true)", id, lv, ok)
	}
	if c.evState.Skills[1001] != 2 || c.evState.Skills[8006] != 5 ||
		c.evState.Skills[1002] != 3 || c.evState.Skills[2001] != 1 {
		t.Fatalf("掉级后技能表 = %v", c.evState.Skills)
	}
	frames := framesByCmd(c.sock.(*captureSock), 0x70)
	if len(frames) != 1 {
		t.Fatalf("应发一帧 0x70，得到 %d", len(frames))
	}
	if got := binary.LittleEndian.Uint16(frames[0][4:6]); got != 1001 {
		t.Errorf("0x70 技能号 = %d", got)
	}
	if got := binary.LittleEndian.Uint16(frames[0][6:8]); got != 2 {
		t.Errorf("0x70 等级 = %d", got)
	}

	// 左上角滚动提示（0x1A）必须点名掉级的那门武功，不是左中聊天栏 0x14。
	if n := len(framesByCmd(c.sock.(*captureSock), 0x14)); n != 0 {
		t.Errorf("掉级提示不应发 0x14 聊天栏信息，实际 %d 帧", n)
	}
	msgs := framesByCmd(c.sock.(*captureSock), cmdSysText1A)
	if len(msgs) != 1 {
		t.Fatalf("应发 1 帧 0x1A 滚动提示，实际 %d", len(msgs))
	}
	if len(msgs[0]) == 0 || msgs[0][0] != sysTextPrefix {
		t.Errorf("0x1A 前缀应为 %#x，实际载荷 % X", sysTextPrefix, msgs[0])
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5(
		fmt.Sprintf("%s 等级下降 1 级", skillNameOf(1001))))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msgs[0][1:], want) {
		t.Errorf("滚动提示文本 = %q，应为 %q", msgs[0][1:], want)
	}
}

func TestDefeatSkillDownNoAdvanced(t *testing.T) {
	c := &Conn{id: 2, log: &Logger{}, sock: &captureSock{}, account: 7}
	c.evState = jyevents.NewState()
	c.evState.Skills[8001] = 9
	c.evState.Skills[2001] = 1
	if _, _, ok := c.defeatSkillDown(); ok {
		t.Fatal("只有基本武功和 1 级武功时不应掉级")
	}
	if len(framesByCmd(c.sock.(*captureSock), 0x70)) != 0 {
		t.Fatal("不该发 0x70")
	}
	if n := len(framesByCmd(c.sock.(*captureSock), cmdSysText1A)); n != 0 {
		t.Fatalf("没掉级不该发 0x1A 滚动提示，实际 %d 帧", n)
	}
}

func TestFindTombItemPermissions(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484,
		Items:   []tombItem{{ID: 44201, State: 200}},
		Born:    time.Now(),
		Permits: map[uint32]bool{99: true},
	})

	if findTombForPickup(42, 0x00010000|44201, 1240, 484, 8105) == nil {
		t.Error("骨主本人应能捡")
	}
	if findTombForPickup(99, 0x00010000|44201, 1240, 484, 8105) == nil {
		t.Error("被授权的账号应能捡")
	}
	if findTombForPickup(77, 0x00010000|44201, 1240, 484, 8105) != nil {
		t.Error("无授权外人不应能捡")
	}
	if findTombForPickup(42, 0x00010000|44201, 900, 900, 8105) == nil {
		t.Error("同图有该物品的骨应能兜底命中（统一整骨拾取不再要求坐标等于骨坐标）")
	}

	tombstones[0].Anonymous = true
	if findTombForPickup(77, 0x00010000|44201, 1240, 484, 8105) == nil {
		t.Error("无名骸骨应人人可捡")
	}
}

// TestTombDuplicatesGetDistinctCoords 验证同物品多件会拿到互不相同的下发坐标，
// 服务端能按坐标精确取到指定那一件（客户端记录键不含数量，重复坐标会被合并）。
func TestTombDuplicatesGetDistinctCoords(t *testing.T) {
	items := []tombItem{
		{ID: 44330, State: 200},
		{ID: 11002, State: 20},
		{ID: 44330, State: 200},
		{ID: 44330, State: 200},
	}
	assignTombItemCoords(items, 410, 338)

	seen := map[[3]uint32]bool{}
	for _, it := range items {
		if !it.HasCoord {
			t.Fatal("分配后每件都应有自己的坐标")
		}
		k := [3]uint32{uint32(it.ID), uint32(it.X), uint32(it.Y)}
		if seen[k] {
			t.Fatalf("出现重复的记录键 %v", k)
		}
		seen[k] = true
	}
	if items[0].X != 410 || items[0].Y != 338 {
		t.Errorf("第一件应留在骨坐标，得到 (%d,%d)", items[0].X, items[0].Y)
	}

	resetTombstones()
	t.Cleanup(resetTombstones)
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13016, X: 410, Y: 338, Items: items, Born: time.Now(),
		Permits: map[uint32]bool{},
	})

	for i, it := range items {
		ix, iy := tombstones[0].itemCoord(it)
		if !it.HasCoord || ix != it.X || iy != it.Y {
			t.Errorf("第 %d 件按坐标应保持 (%d,%d)，得到 (%d,%d)", i, it.X, it.Y, ix, iy)
		}
	}
}

// TestDefeatBackpackItemsOnlyTransferable 验证「所有可转移物品挂骨」的判定：
// 装备数据.csv 交易=1 的按件挂骨并逐件发 0x6B 让客户端删包；
// 交易=0（绑定物）留在包里，一件都不动。
func TestDefeatBackpackItemsOnlyTransferable(t *testing.T) {
	oldTables := setup.tables
	t.Cleanup(func() { setup.tables = oldTables })
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		33433: {ItemID: 33433, Trade: 1, Durability: 200},
		31255: {ItemID: 31255, Trade: 0, Durability: 200}, // 绑定，不可转移
	}}

	sock := &captureSock{}
	c := &Conn{id: 9, log: &Logger{}, sock: sock, account: 42}
	c.evState = jyevents.NewState()
	c.evState.Items[33433] = 3
	c.evState.Items[31255] = 51

	items := c.defeatBackpackItems()
	if len(items) != 3 {
		t.Fatalf("可转移物品应挂骨 3 件，得到 %d", len(items))
	}
	for _, it := range items {
		if it.ID != 33433 {
			t.Errorf("挂骨里混进了别的物品：%d", it.ID)
		}
		if it.State != 200 {
			t.Errorf("挂骨耐久应为 200，得到 %d", it.State)
		}
	}
	if c.evState.Items[31255] != 51 {
		t.Errorf("绑定物应原封不动留在包里，得到 %d", c.evState.Items[31255])
	}
	if _, ok := c.evState.Items[33433]; ok {
		t.Error("挂骨的可转移物品应从背包账本删掉")
	}
	if n := len(framesByCmd(sock, cmdItemDel6B)); n != 3 {
		t.Errorf("应逐件发 3 帧 0x6B 删包，实际 %d", n)
	}
}

// TestSpawnTombstoneWithNoItems 验证空装备+空背包也建碑：战败后原地要能看到尸体。
func TestSpawnTombstoneWithNoItems(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	c := &Conn{id: 10, log: &Logger{}, sock: &captureSock{}, account: 42}
	c.spawnTombstone(42, []byte("test"), 8105, 100, 200, nil)
	if tombSnapshot() != 1 {
		t.Errorf("空物品也应留 1 具墓碑，得到 %d", tombSnapshot())
	}
}

// TestOnBattleDefeatIntegration 走完一场战败：血置 1、离场码 02、回出生点、
// 装备挂骨、武功掉级。只测帧序与状态，不测具体表内容。
func TestOnBattleDefeatIntegration(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	oldTables, oldStore := setup.tables, setup.store
	setup.tables = nil
	setup.store = nil
	t.Cleanup(func() { setup.tables, setup.store = oldTables, oldStore })

	sock := &captureSock{}
	c := &Conn{
		id: 5, log: &Logger{}, sock: sock, account: 42,
		battleActive: true, battleMap: 13016, lastMap: 13016,
		lastX: 100, lastY: 200, charName: []byte{0xA4, 0x40},
	}
	c.authed, c.entered = true, true
	c.evState = jyevents.NewState()
	d := defaultVitals()
	c.evState.Attrs[kVitJing], c.evState.Attrs[kVitJingMax] = d.Jing, d.JingMax
	c.evState.Attrs[kVitQi], c.evState.Attrs[kVitQiMax] = d.Qi, d.QiMax
	c.evState.Attrs[kVitShen], c.evState.Attrs[kVitShenMax] = d.Shen, d.ShenMax
	c.evState.Attrs[kVitNei], c.evState.Attrs[kVitNeiMax] = d.Nei, d.NeiMax
	c.evState.Attrs[kVitFood], c.evState.Attrs[kVitFoodMax] = d.Food, d.FoodMax
	c.evState.Attrs[kVitWater], c.evState.Attrs[kVitWaterMax] = d.Water, d.WaterMax
	c.evState.Attrs[attrBirthMap] = 8105
	c.evState.Attrs[kVitQi] = 0
	c.evState.Attrs[itemEquipAttrKey(6)] = 44201
	c.evState.Attrs[itemEquipDuraAttrKey(6)] = 200
	c.evState.Skills[1001] = 4

	// 同图旁观者：掉骨是广播，不给死者本人（他已经回城了）。
	// 必须在血空收尾之前入 online 表，否则广播时还看不到他。
	witnessSock := &captureSock{}
	witness := &Conn{id: 6, log: &Logger{}, sock: witnessSock, account: 77,
		lastMap: 13016, authed: true, entered: true, evState: jyevents.NewState()}
	onlineAdd(witness)
	t.Cleanup(func() { onlineRemove(witness) })

	c.markBattleDefeat(0) // 0 血：服务端主动收尾（离场四连 + 战败后续）

	// 客户端随后补发 0xE5：必须被 battleLeaveDone 幂等拦掉，四连只发一次。
	handleBattleLeaveE5(c, nil)

	if c.battleActive {
		t.Error("战败后 battleActive 必须为 false")
	}
	if got := c.vSnapshot().Qi; got != 1 {
		t.Errorf("战败后气血应为 1，得到 %d", got)
	}
	if got := c.evState.Skills[1001]; got != 3 {
		t.Errorf("武功 1001 应降到 3，得到 %d", got)
	}
	if c.lastMap != 8105 {
		t.Errorf("应回出生地图 8105，得到 %d", c.lastMap)
	}
	if len(framesByCmd(sock, cmdBattleResult81)) != 1 ||
		!bytes.Equal(framesByCmd(sock, cmdBattleResult81)[0], []byte{0x02}) {
		t.Errorf("应发一帧 0x81 02，实际 %X", framesByCmd(sock, cmdBattleResult81))
	}
	if len(framesByCmd(sock, 0x08)) != 1 {
		t.Errorf("回城应发落地 0x08，共 %d 帧", len(framesByCmd(sock, 0x08)))
	}
	if len(framesByCmd(witnessSock, cmdTombSceneAC)) != 1 {
		t.Errorf("同图旁观者应收一帧墓碑实体 0xAC，实际 %d", len(framesByCmd(witnessSock, cmdTombSceneAC)))
	}
	itemFrames := framesByCmd(witnessSock, cmdDropReq0D)
	if len(itemFrames) != 1 {
		t.Fatalf("应有一帧挂骨 0x0D，实际 %d", len(itemFrames))
	}
	if got := binary.LittleEndian.Uint32(itemFrames[0][4:8]); got != 0x00010000|44201 {
		t.Errorf("挂骨物品字段 = %08X", got)
	}
	if got := binary.LittleEndian.Uint16(itemFrames[0][9:11]); got != 100 {
		t.Errorf("挂骨 x = %d，应为死亡点 100", got)
	}
	if tombSnapshot() != 1 {
		t.Errorf("白骨表应留 1 具，得到 %d", tombSnapshot())
	}
}

// TestSubstituteDollWaivesDeathPenalty 背包有替身娃娃时死亡只扣 1 个娃娃：
// 不掉装备/背包物品、不建墓碑、武功不掉级，但仍回记录点。
func TestSubstituteDollWaivesDeathPenalty(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	oldTables, oldStore := setup.tables, setup.store
	setup.tables = nil
	setup.store = nil
	t.Cleanup(func() { setup.tables, setup.store = oldTables, oldStore })

	sock := &captureSock{}
	c := &Conn{
		id: 7, log: &Logger{}, sock: sock, account: 42,
		battleActive: true, battleMap: 13016, lastMap: 13016,
		lastX: 100, lastY: 200, charName: []byte{0xA4, 0x40},
	}
	c.authed, c.entered = true, true
	c.evState = jyevents.NewState()
	d := defaultVitals()
	c.evState.Attrs[kVitJing], c.evState.Attrs[kVitJingMax] = d.Jing, d.JingMax
	c.evState.Attrs[kVitQi], c.evState.Attrs[kVitQiMax] = d.Qi, d.QiMax
	c.evState.Attrs[kVitShen], c.evState.Attrs[kVitShenMax] = d.Shen, d.ShenMax
	c.evState.Attrs[kVitNei], c.evState.Attrs[kVitNeiMax] = d.Nei, d.NeiMax
	c.evState.Attrs[kVitFood], c.evState.Attrs[kVitFoodMax] = d.Food, d.FoodMax
	c.evState.Attrs[kVitWater], c.evState.Attrs[kVitWaterMax] = d.Water, d.WaterMax
	c.evState.Attrs[attrBirthMap] = 8105
	c.evState.Attrs[kVitQi] = 0
	c.evState.Attrs[itemEquipAttrKey(6)] = 44201
	c.evState.Attrs[itemEquipDuraAttrKey(6)] = 200
	c.evState.Items[substituteDollItemID] = 2
	c.evState.Items[44201] = 3
	c.evState.Skills[1001] = 4

	witnessSock := &captureSock{}
	witness := &Conn{id: 8, log: &Logger{}, sock: witnessSock, account: 77,
		lastMap: 13016, authed: true, entered: true, evState: jyevents.NewState()}
	onlineAdd(witness)
	t.Cleanup(func() { onlineRemove(witness) })

	c.markBattleDefeat(0)

	if got := c.evState.Items[substituteDollItemID]; got != 1 {
		t.Errorf("替身娃娃应只扣 1 个，剩 %d", got)
	}
	if got := c.evState.Items[44201]; got != 3 {
		t.Errorf("背包物品不应掉骨，实际 %d", got)
	}
	if got := c.evState.Attrs[itemEquipAttrKey(6)]; got != 44201 {
		t.Errorf("装备不应被卸下，实际 %d", got)
	}
	if got := c.evState.Skills[1001]; got != 4 {
		t.Errorf("武功不应掉级，实际 %d", got)
	}
	if tombSnapshot() != 0 {
		t.Errorf("有替身娃娃不应建墓碑，实际 %d 具", tombSnapshot())
	}
	if len(framesByCmd(witnessSock, cmdTombSceneAC)) != 0 || len(framesByCmd(witnessSock, cmdDropReq0D)) != 0 {
		t.Error("旁观者不应收到任何掉骨广播")
	}
	if len(framesByCmd(sock, 0x70)) != 0 {
		t.Error("不应发武功掉级 0x70")
	}
	dels := framesByCmd(sock, cmdItemDel6B)
	if len(dels) != 1 || binary.LittleEndian.Uint16(dels[0][0:2]) != substituteDollItemID {
		t.Errorf("应只发一帧替身娃娃删包 0x6B，实际 %X", dels)
	}
	if len(framesByCmd(sock, 0x14)) == 0 {
		t.Error("应发替身娃娃生效的下方通知（0x14）")
	}
	if c.lastMap != 8105 {
		t.Errorf("仍应回出生地图 8105，实际 %d", c.lastMap)
	}
	if len(framesByCmd(sock, cmdBattleResult81)) != 1 {
		t.Error("离场四连仍应正常发生")
	}
}

func TestAgeTombstones(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	old := setup.tables
	setup.tables = nil
	t.Cleanup(func() { setup.tables = old })

	accA, accB := &Conn{id: 11, log: &Logger{}, sock: &captureSock{}},
		&Conn{id: 12, log: &Logger{}, sock: &captureSock{}}
	for _, c := range []*Conn{accA, accB} {
		c.authed, c.entered, c.lastMap = true, true, 8105
		c.evState = jyevents.NewState()
		onlineAdd(c)
		t.Cleanup(func() { onlineRemove(c) })
	}
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484,
		Items: []tombItem{{ID: 44201, State: 200}},
		Born:  time.Now().Add(-tombLifetime - time.Second),
	})

	ageTombstones()
	if !tombstones[0].Anonymous {
		t.Fatal("超时应变无名骸骨")
	}
	if len(tombstones[0].Permits) != 0 {
		t.Error("变无名后授权应清空")
	}
	// 0x11 删旧主人 + 0x0D 以账号 0 重建。
	if len(framesByCmd(accA.sock.(*captureSock), cmdDropGone11)) != 1 {
		t.Error("应收 0x11 删除旧骨物品")
	}
	newFrames := framesByCmd(accA.sock.(*captureSock), cmdDropReq0D)
	if len(newFrames) != 1 || binary.LittleEndian.Uint32(newFrames[0][0:4]) != 0 {
		t.Errorf("应收账号 0 的 0x0D 无名骸骨帧，实际 %X", newFrames)
	}
}

// soulRecallTestTables 给追魂令单测装最小装备表：查耐久用，不依赖真实 CSV。
func soulRecallTestTables(t *testing.T) {
	t.Helper()
	old := setup.tables
	t.Cleanup(func() { setup.tables = old })
	setup.tables = &jydata.Tables{Equipment: map[uint32]*jydata.Equipment{
		soulRecallCharmID: {ItemID: soulRecallCharmID, Name: "追魂令", Durability: 200},
		44330:             {ItemID: 44330, Name: "材料", Durability: 200},
	}}
}

// 用户 23:44:08 真帧：61 F8 00 00 C8 01 03 00 00 00 1A。
func soulRecallArgs() []byte {
	return []byte{0x61, 0xF8, 0x00, 0x00, 0xC8, 0x01, 0x03, 0x00, 0x00, 0x00, 0x1A}
}

func TestSoulRecallCharmRecallsOwnTombstone(t *testing.T) {
	resetTombstones()
	t.Cleanup(resetTombstones)
	soulRecallTestTables(t)

	st, err := jystore.Open(filepath.Join(t.TempDir(), "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore := setup.store
	setup.store = st
	t.Cleanup(func() { setup.store = oldStore })

	c, sock := dropTestConn(t, 20, 42, 13100, map[int]int{
		soulRecallCharmID: 2, 44330: 5,
	})
	onlineAdd(c)
	t.Cleanup(func() { onlineRemove(c) })
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 13100, X: 249, Y: 323,
		Items: []tombItem{
			{ID: 44330, State: 200, X: 249, Y: 323, HasCoord: true},
			{ID: 44330, State: 200, X: 250, Y: 324, HasCoord: true},
			{ID: 44330, State: 200, X: 251, Y: 324, HasCoord: true},
		},
		Born: time.Now(), Permits: map[uint32]bool{},
	})

	handleUseItem(c, soulRecallArgs())

	if tombSnapshot() != 0 {
		t.Errorf("召回后骸骨应移除，实际 %d 具", tombSnapshot())
	}
	if got := c.evState.Items[soulRecallCharmID]; got != 1 {
		t.Errorf("追魂令应只扣 1 个，剩 %d", got)
	}
	if got := c.evState.Items[44330]; got != 8 {
		t.Errorf("背包 44330 应为 5+3=8，实际 %d", got)
	}
	p, ok, err := st.Load(42)
	if err != nil || !ok {
		t.Fatalf("读回存档失败: ok=%v err=%v", ok, err)
	}
	if got := p.Items["44330"]; got != 8 {
		t.Errorf("存档 44330 应为绝对值 8，实际 %d", got)
	}
	if got := p.Items[fmt.Sprint(soulRecallCharmID)]; got != 1 {
		t.Errorf("存档追魂令应为 1，实际 %d", got)
	}

	echo := framesByCmd(sock, cmdUseItem0B)
	if len(echo) != 1 || !bytes.Equal(echo[0], soulRecallArgs()[:6]) {
		t.Errorf("0x0B 应原样回声前 6 字节，实际 %X", echo)
	}
	if n := len(framesByCmd(sock, cmdPickupOK10)); n != 3 {
		t.Errorf("骨上 3 件应各回一帧 0x10，实际 %d", n)
	}
	if n := len(framesByCmd(sock, cmdItemIn77)); n != 3 {
		t.Errorf("骨上 3 件应各补一帧 0x77，实际 %d", n)
	}
	delAC := framesByCmd(sock, cmdTombSceneAC)
	if len(delAC) != 1 || len(delAC[0]) < 6 || delAC[0][5] != 0 {
		t.Errorf("应广播 0xAC 样式 0 删墓碑，实际 %X", delAC)
	}
	msgs := framesByCmd(sock, cmdSysText1A)
	if len(msgs) == 0 {
		t.Fatal("应发追魂令生效的 0x1A 滚动提示")
	}
	want, err := jyproto.ToBig5(jyproto.SanitizeForBig5("追魂令已將骸骨上的物品召回。"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(msgs[len(msgs)-1], want) {
		t.Errorf("末条 0x1A = %q，应含 %q", msgs[len(msgs)-1], want)
	}
}

func TestSoulRecallCharmRejectsInvalidTomb(t *testing.T) {
	cases := []struct {
		name     string
		tomb     *tombstone
		wantLeft int
	}{
		{"没有骸骨", nil, 0},
		{"无名骸骨", &tombstone{Owner: 42, MapID: 13100, X: 1, Y: 2,
			Items: []tombItem{{ID: 44330, State: 200}}, Born: time.Now(), Anonymous: true}, 1},
		{"他人骸骨", &tombstone{Owner: 99, MapID: 13100, X: 1, Y: 2,
			Items: []tombItem{{ID: 44330, State: 200}}, Born: time.Now()}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetTombstones()
			t.Cleanup(resetTombstones)
			soulRecallTestTables(t)
			oldStore := setup.store
			setup.store = nil
			t.Cleanup(func() { setup.store = oldStore })

			c, sock := dropTestConn(t, 21, 42, 13100, map[int]int{
				soulRecallCharmID: 1,
			})
			if tc.tomb != nil {
				tombstones = append(tombstones, tc.tomb)
			}

			handleUseItem(c, soulRecallArgs())

			if got := c.evState.Items[soulRecallCharmID]; got != 1 {
				t.Errorf("失败时追魂令不应扣账，实际 %d", got)
			}
			if got := tombSnapshot(); got != tc.wantLeft {
				t.Errorf("骸骨数量 = %d，应为 %d", got, tc.wantLeft)
			}
			if n := len(framesByCmd(sock, cmdPickupOK10)); n != 0 {
				t.Errorf("失败时不应发 0x10，实际 %d", n)
			}
			if n := len(framesByCmd(sock, cmdTombSceneAC)); n != 0 {
				t.Errorf("失败时不应删墓碑，实际 %d", n)
			}
			in := framesByCmd(sock, cmdItemIn77)
			if len(in) != 1 {
				t.Fatalf("客户端本地已消耗，失败时应补一帧 0x77 放回追魂令，实际 %d", len(in))
			}
			if got := binary.LittleEndian.Uint16(in[0][0:2]); got != soulRecallCharmID {
				t.Errorf("放回的物品应为追魂令，实际 %d", got)
			}
			if len(framesByCmd(sock, cmdUseItem0B)) != 1 {
				t.Error("应回一帧 0x0B 确认")
			}
		})
	}
}

// tombExpiryTestConns 建两个在线同图连接（账号 11/12），并清空骨表。
// 定时器在清空时被停表，用例结束再清一次，避免残留 AfterFunc 影响后续用例。
func tombExpiryTestConns(t *testing.T) (*Conn, *Conn) {
	t.Helper()
	resetTombstones()
	t.Cleanup(resetTombstones)
	old := setup.tables
	setup.tables = nil
	t.Cleanup(func() { setup.tables = old })

	accA, accB := &Conn{id: 21, log: &Logger{}, sock: &captureSock{}},
		&Conn{id: 22, log: &Logger{}, sock: &captureSock{}}
	for _, c := range []*Conn{accA, accB} {
		c.authed, c.entered, c.lastMap = true, true, 8105
		c.evState = jyevents.NewState()
		onlineAdd(c)
		t.Cleanup(func() { onlineRemove(c) })
	}
	return accA, accB
}

// 惰性判定：骨刚过期但定时器还没跑（Anonymous 仍为 false）时，
// 非主人拾取入口应先把骨改判无名再判权限，并推 0x11 + 0x0D(账号 0)。
func TestTombExpiryLazyOnPickup(t *testing.T) {
	accA, _ := tombExpiryTestConns(t)
	_ = accA
	tombMu.Lock()
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484,
		Items:   []tombItem{{ID: 44201, State: 200}},
		Born:    time.Now().Add(-tombLifetime - time.Second),
		Permits: map[uint32]bool{77: true},
	})
	tombMu.Unlock()

	// 账号 99 既不是主人也没被授权：过期前捡不到，过期后应能定位到骨。
	if got := findTombForPickup(99, 0x00010000|44201, 1240, 484, 8105); got == nil {
		t.Fatal("已到期的骨应转为无名，任何人都能捡")
	}
	if !tombstones[0].Anonymous {
		t.Fatal("读入口应先惰性改判无名")
	}
	if len(tombstones[0].Permits) != 0 {
		t.Error("变无名后授权应清空")
	}
	if len(framesByCmd(accA.sock.(*captureSock), cmdDropGone11)) != 1 {
		t.Error("惰性转无名也应广播 0x11 删旧主人记录")
	}
	newFrames := framesByCmd(accA.sock.(*captureSock), cmdDropReq0D)
	if len(newFrames) != 1 || binary.LittleEndian.Uint32(newFrames[0][0:4]) != 0 {
		t.Errorf("惰性转无名也应广播账号 0 的 0x0D，实际 %X", newFrames)
	}
}

// 追魂令入口同样先惰性刷新：刚到期的骨不能再被追魂令认领。
func TestTombExpiryLazyOnSoulRecall(t *testing.T) {
	tombExpiryTestConns(t)
	tombMu.Lock()
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484,
		Items: []tombItem{{ID: 44201, State: 200}},
		Born:  time.Now().Add(-tombLifetime - time.Second),
	})
	tombMu.Unlock()

	if got := findOwnTombForRecall(42); got != nil {
		t.Fatal("已过期的骨不该再被追魂令找到")
	}
	if !tombstones[0].Anonymous {
		t.Fatal("追魂令入口应先惰性改判无名")
	}
}

// 未到期的骨仍按有主处理，不能被别人捡，也不能被追魂令误判。
func TestTombExpiryNotDueKeepsOwner(t *testing.T) {
	tombExpiryTestConns(t)
	tombMu.Lock()
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484,
		Items: []tombItem{{ID: 44201, State: 200}},
		Born:  time.Now().Add(-tombLifetime + time.Minute),
	})
	tombMu.Unlock()

	if got := findTombForPickup(99, 0x00010000|44201, 1240, 484, 8105); got != nil {
		t.Fatal("未到期的有主骨，未授权账号不该捡到")
	}
	if got := findOwnTombForRecall(42); got == nil {
		t.Fatal("未到期的骨应能被追魂令找到")
	}
	if tombstones[0].Anonymous {
		t.Fatal("未到期的骨不该被改判无名")
	}
}

// 事件驱动：定时器只朝「最早到期的那具骨」排一次，到点自动转无名并重排。
func TestScheduleTombExpiryFiresAtDueTime(t *testing.T) {
	accA, _ := tombExpiryTestConns(t)
	due := 120 * time.Millisecond
	tombMu.Lock()
	tombstones = append(tombstones,
		&tombstone{
			Owner: 42, MapID: 8105, X: 1240, Y: 484,
			Items: []tombItem{{ID: 44201, State: 200}},
			Born:  time.Now().Add(-tombLifetime + due),
		},
		&tombstone{ // 更晚到期的另一具骨，不该抢在它前面
			Owner: 43, MapID: 8105, X: 1300, Y: 484,
			Items: []tombItem{{ID: 44202, State: 200}},
			Born:  time.Now(),
		})
	tombMu.Unlock()

	scheduleTombExpiry()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tombMu.Lock()
		first, second := tombstones[0].Anonymous, tombstones[1].Anonymous
		tombMu.Unlock()
		if first {
			if second {
				t.Fatal("只该转最早到期的那具骨，晚到期的骨不能提前转无名")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !tombstones[0].Anonymous {
		t.Fatal("定时器到点后应自动转无名")
	}
	if len(framesByCmd(accA.sock.(*captureSock), cmdDropGone11)) != 1 {
		t.Error("到点转无名应广播 0x11 删旧主人记录")
	}
}

// 没有未匿名骨时不排表（tombTimer 为 nil），不留空转唤醒。
func TestScheduleTombExpiryNoTimerWhenNothingPending(t *testing.T) {
	tombExpiryTestConns(t)
	tombMu.Lock()
	tombstones = append(tombstones, &tombstone{
		Owner: 42, MapID: 8105, X: 1240, Y: 484, Anonymous: true,
		Born: time.Now(),
	})
	tombMu.Unlock()
	scheduleTombExpiry()
	tombTimerMu.Lock()
	armed := tombTimer != nil
	tombTimerMu.Unlock()
	if armed {
		t.Fatal("只剩已匿名骨时不该再排定时器")
	}
}
