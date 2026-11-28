package main

import (
	"path/filepath"
	"testing"
	"time"

	"jyserver/internal/jystore"
)

// 端到端：移动报点 → 实时落库 → 新连接（模拟重启后登录）能读回上次位置。
func TestRealtimePositionSurvivesRelogin(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jy.db")
	st, err := jystore.Open(dbPath)
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	defer st.Close()

	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = st, ""
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

	logDir := t.TempDir()
	lg, err := NewLogger(filepath.Join(logDir, "t.log"), false)
	if err != nil {
		t.Fatalf("建日志失败: %v", err)
	}
	defer lg.Close()

	const acc = 41234

	// —— 第一次连接：走两步 ——
	c1 := &Conn{id: 1, account: acc, log: lg, entered: true}
	c1.loadPlayerState() // 没有记录，应当什么都不改
	if c1.lastMap != 0 {
		t.Fatalf("首次登录不该有位置，实际 %d", c1.lastMap)
	}
	c1.lastMap = 2801
	c1.lastX, c1.lastY = 3306, 976
	c1.persistPos(2801, 3306, 976)
	c1.lastPosSave = time.Time{}    // 清掉节流，模拟过了 2 秒
	c1.lastX, c1.lastY = 3313, 1043 // handleMove06 里就是这么更新的
	c1.persistPos(2801, 3313, 1043) // 再走一步 → 实时落库

	// 断线存全量（persist 用 lastX/lastY，把最后位置定下来）
	c1.persist()

	// —— 第二次连接（相当于服务端重启后再登录）——
	c2 := &Conn{id: 2, account: acc, log: lg}
	c2.loadPlayerState()
	if c2.lastMap != 2801 || c2.lastX != 3313 || c2.lastY != 1043 {
		t.Fatalf("没读回上次位置：map=%d (%d,%d)", c2.lastMap, c2.lastX, c2.lastY)
	}
}

// 节流：两次紧接着的移动只落一次库。
func TestPersistPosThrottled(t *testing.T) {
	dir := t.TempDir()
	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore := setup.store
	setup.store = st
	defer func() { setup.store = oldStore }()

	lg, err := NewLogger(filepath.Join(dir, "t.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	c := &Conn{id: 9, account: 555, log: lg, lastMap: 2801}
	c.persistPos(2801, 100, 200) // 第一次写
	c.persistPos(2801, 300, 400) // 立刻第二次 → 应被节流跳过

	pl, ok, err := st.Load(555)
	if err != nil || !ok {
		t.Fatalf("读库失败 ok=%v err=%v", ok, err)
	}
	if pl.X != 100 || pl.Y != 200 {
		t.Fatalf("第二次不该写入，实际 (%d,%d)", pl.X, pl.Y)
	}
}

// 全量状态：名字/称号/标记/物品 都能通过 SQLite 往返。
func TestFullStateThroughSQLite(t *testing.T) {
	dir := t.TempDir()
	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = st, ""
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

	lg, err := NewLogger(filepath.Join(dir, "t.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	c := &Conn{id: 3, account: 777, log: lg, entered: true}
	c.lastMap = 2802
	c.lastX, c.lastY = 4729, 3697
	c.charName = []byte{0xB4, 0xFA, 0xB8, 0xD5, 0xAA, 0xCC}
	c.charTitle = []byte{0xA4, 0x6A, 0xAB, 0x4C}
	c.evState = kvToState(&jystore.Player{
		Marks:  map[string]int{"50528": 1},
		Items:  map[string]int{"40834": 2},
		Attrs:  map[string]int{"善恶": 500},
		Skills: map[string]int{"57501": 1},
	})
	c.persist()

	c2 := &Conn{id: 4, account: 777, log: lg}
	c2.loadPlayerState()
	if c2.lastMap != 2802 || c2.lastX != 4729 {
		t.Fatalf("位置没回来: %d %d,%d", c2.lastMap, c2.lastX, c2.lastY)
	}
	if string(c2.charName) != string(c.charName) {
		t.Fatalf("名字没回来: %x", c2.charName)
	}
	if c2.evState == nil || c2.evState.Marks[50528] != 1 || c2.evState.Items[40834] != 2 {
		t.Fatalf("事件状态没回来: %+v", c2.evState)
	}
	if c2.evState.Attrs["善恶"] != 500 || c2.evState.Skills[57501] != 1 {
		t.Fatal("属性/武学没回来")
	}
}

// TestPersistSkippedBeforeEntered 没走到 0x19 的连接（登录到一半就断）绝不能写存档，
// 否则会把整份存档覆盖成空表 —— 2026-11-28 真机上「已学武学全消失」就可能是这条路径。
func TestPersistSkippedBeforeEntered(t *testing.T) {
	dir := t.TempDir()
	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = st, ""
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

	lg, err := NewLogger(filepath.Join(dir, "t.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	c := &Conn{id: 5, account: 888, log: lg} // entered 未置位
	c.lastMap = 2801
	c.evState = kvToState(&jystore.Player{Skills: map[string]int{"8006": 5}})
	c.persist()

	if pl, ok, err := st.Load(888); err != nil {
		t.Fatalf("读库失败: %v", err)
	} else if ok && (len(pl.Skills) > 0 || pl.Map != 0) {
		t.Fatalf("未进入游戏的连接不该落库，实际 map=%d skills=%v", pl.Map, pl.Skills)
	}
}
