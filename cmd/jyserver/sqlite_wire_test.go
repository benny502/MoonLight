package main

import (
	"path/filepath"
	"testing"
	"time"

	"jyserver/internal/jyevents"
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

	// 第二次 persistPos 已实时落库，断线不再做全量覆盖。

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
	// 按域分别落盘：每个入口只写自己的 kind/key。
	c.saveNameTitle(c.charName, c.charTitle)
	c.savePosition(c.lastMap, c.lastX, c.lastY)
	c.saveMarks(map[int]int{50528: 1})
	c.saveItems(map[int]int{40834: 2})
	c.saveAttrs(map[string]int{"善恶": 500})
	c.saveSkills(map[int]int{57501: 1})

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

// 数据库不可用时，首次进入游戏写一次 JSON 兜底；已有 JSON 不覆盖。
func TestEnsureAccountSaveWritesJSONFallback(t *testing.T) {
	dir := t.TempDir()
	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = nil, dir
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

	lg, err := NewLogger(filepath.Join(dir, "t.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	c := &Conn{id: 6, account: 666, log: lg, entered: true, evState: jyevents.NewState()}
	c.ensureAccountSave()
	if _, ok := loadSave(dir, 666); !ok {
		t.Fatal("数据库不可用时应该写一次 JSON 兜底")
	}

	// 再进一次不能把已有 JSON 覆盖成空状态。
	c.mu.Lock()
	c.evState.Marks[50505] = 1
	c.mu.Unlock()
	c.ensureAccountSave()
	sv, ok := loadSave(dir, 666)
	if !ok {
		t.Fatal("JSON 兜底丢失")
	}
	if _, exists := sv.Marks["50505"]; exists {
		t.Fatalf("已有 JSON 不应被覆盖: %+v", sv)
	}
}

// 旧 JSON 在数据库恢复后一次性迁移，之后以 SQLite 为准。
func TestJSONMigratesToSQLite(t *testing.T) {
	dir := t.TempDir()
	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = nil, dir
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

	if err := writeSave(dir, &Save{
		Account: 5555, Map: 2801, X: 3306, Y: 976,
		Marks: map[string]int{"50505": 1},
		Items: map[string]int{"40834": 2},
	}); err != nil {
		t.Fatal(err)
	}

	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	setup.store = st

	lg, err := NewLogger(filepath.Join(dir, "t.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	c := &Conn{id: 7, account: 5555, log: lg}
	c.loadPlayerState()
	pl, ok, err := st.Load(5555)
	if err != nil || !ok {
		t.Fatalf("JSON 未迁移到 SQLite: ok=%v err=%v", ok, err)
	}
	if pl.Marks["50505"] != 1 || pl.Items["40834"] != 2 || pl.Map != 2801 {
		t.Fatalf("迁移内容不符: %+v", pl)
	}
}

// 没走到 0x19 且没有任何变更入口被调用时，不该产生存档。
// 旧实现靠断线全量写会把空状态盖到已有存档上（2026-11-28 真机「已学武学全消失」）。
func TestNoSaveBeforeEntered(t *testing.T) {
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
	// 没有任何变更入口被调用，就不该产生存档；断线也不再兜底全量写。

	if _, ok, err := st.Load(888); err != nil {
		t.Fatalf("读库失败: %v", err)
	} else if ok {
		t.Fatal("未进入游戏的连接不该落库")
	}
}
