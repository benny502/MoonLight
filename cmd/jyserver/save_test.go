package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// 存档往返：写入 → 读回 → 事件状态一致。
func TestSaveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	sv := &Save{
		Account:     101750,
		Name:        "b4fab8d5aacc",
		Title:       "a46aab4c",
		Map:         2802,
		X:           110,
		Y:           370,
		DramaSeqIdx: 7,
	}
	st := jyevents.NewState()
	st.Marks[50528] = 1
	st.Items[40834] = 2
	st.Attrs["善恶"] = 500
	st.Skills[12] = 3
	sv.fromState(st)

	if err := writeSave(dir, sv); err != nil {
		t.Fatalf("写存档失败: %v", err)
	}
	got, ok := loadSave(dir, 101750)
	if !ok {
		t.Fatal("读不到刚写的存档")
	}
	if got.Map != 2802 || got.X != 110 || got.Y != 370 || got.DramaSeqIdx != 7 {
		t.Fatalf("字段不符: %+v", got)
	}
	st2 := got.toState()
	if st2.Marks[50528] != 1 || st2.Items[40834] != 2 || st2.Attrs["善恶"] != 500 || st2.Skills[12] != 3 {
		t.Fatalf("事件状态没还原: %+v", st2)
	}
	if string(got.nameBytes()) != "\xb4\xfa\xb8\xd5\xaa\xcc" {
		t.Fatalf("名字字节不符: %x", got.nameBytes())
	}
}

// 不同账号互不干扰（多用户）。
func TestSavePerAccountIsolation(t *testing.T) {
	dir := t.TempDir()
	a := &Save{Account: 111, Map: 100, X: 1, Y: 2}
	b := &Save{Account: 222, Map: 200, X: 3, Y: 4}
	if err := writeSave(dir, a); err != nil {
		t.Fatal(err)
	}
	if err := writeSave(dir, b); err != nil {
		t.Fatal(err)
	}

	ga, _ := loadSave(dir, 111)
	gb, _ := loadSave(dir, 222)
	if ga.Map != 100 || gb.Map != 200 {
		t.Fatalf("账号隔离失败: %d %d", ga.Map, gb.Map)
	}
	if _, ok := loadSave(dir, 333); ok {
		t.Fatal("不存在的账号不该读到存档")
	}
	// 目录里应该正好两个文件（没有残留 .tmp）
	files, _ := os.ReadDir(dir)
	n := 0
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".json" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("应只有 2 个存档文件，实际 %d", n)
	}
}

// 并发回归（2026-11-29 真机 fatal error）：旧定时全量存档会遍历 evState 的 5 张 map，
// 与状态 tick 撞出 `fatal error: concurrent map iteration and map write`。
// 现在增量存档入口完全不读 evState，只写调用方传进来的私有值；这条测试钉住这一点。
func TestIncrementalSaveConcurrentWithStateWrites(t *testing.T) {
	dir := t.TempDir()
	st, err := jystore.Open(filepath.Join(dir, "jy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldStore := setup.store
	setup.store = st
	defer func() { setup.store = oldStore }()

	lg, err := NewLogger("", false)
	if err != nil {
		t.Fatal(err)
	}
	c := &Conn{
		id: 9, account: 101750, log: lg, entered: true,
		evState: jyevents.NewState(),
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 3000; i++ {
			c.mu.Lock() // 模拟 storeVitalsLocked / 事件执行的写入，都在 c.mu 下
			c.evState.Attrs["精"] = i
			c.evState.Attrs["熟练度_8006"] = i * 2
			c.evState.Items[40834] = i
			c.evState.Skills[8006] = i % 100
			c.mu.Unlock()
		}
	}()
	for i := 0; i < 80; i++ {
		c.saveAttrs(map[string]int{"精": i})
		c.saveItems(map[int]int{40834: i})
		c.saveSkills(map[int]int{8006: i % 100})
	}
	wg.Wait()

	got, ok, err := st.Load(101750)
	if err != nil || !ok {
		t.Fatalf("读库失败 ok=%v err=%v", ok, err)
	}
	if _, exists := got.Attrs["精"]; !exists {
		t.Fatal("属性域没落库")
	}
	if _, exists := got.Items["40834"]; !exists {
		t.Fatal("物品域没落库")
	}
	if _, exists := got.Skills["8006"]; !exists {
		t.Fatal("武学域没落库")
	}
}

// cloneStateLocked 必须是深拷贝：改原状态不应影响已交给存档的快照。
func TestCloneStateIsDeepCopy(t *testing.T) {
	st := jyevents.NewState()
	st.Attrs["精"] = 100
	st.Skills[8006] = 3
	snap := cloneStateLocked(st)

	st.Attrs["精"] = 200
	st.Skills[8006] = 9
	st.Items[1] = 1
	if snap.Attrs["精"] != 100 || snap.Skills[8006] != 3 || len(snap.Items) != 0 {
		t.Fatalf("快照被原状态改动污染: %+v", snap)
	}
	if cloneStateLocked(nil) != nil {
		t.Fatal("nil 状态应返回 nil 快照")
	}
}

// 旧档两账合并：学习点数(消点账) + 学点(战斗账) → 单一学习点数。
// 合并标记保证旧 DB 行没删干净时不会每次登录重复累加。
func TestMergeLegacyStudyPoints(t *testing.T) {
	attrs := map[string]int{
		attrStudyPoints: 44983,
		attrStudyLegacy: 300,
	}
	if !mergeLegacyStudyPoints(attrs) {
		t.Fatal("应发现旧学点键")
	}
	if attrs[attrStudyPoints] != 45283 {
		t.Fatalf("两账应相加，得到 %d", attrs[attrStudyPoints])
	}
	if _, ok := attrs[attrStudyLegacy]; ok {
		t.Fatal("旧键必须移除")
	}
	if attrs[attrStudyMerged] != 1 {
		t.Fatal("应写入合并标记")
	}

	// 模拟旧行没删掉：标记存在时不得再加一次。
	attrs[attrStudyLegacy] = 300
	if !mergeLegacyStudyPoints(attrs) {
		t.Fatal("仍应发现旧学点键")
	}
	if attrs[attrStudyPoints] != 45283 {
		t.Fatalf("重复迁移不应重复累加，得到 %d", attrs[attrStudyPoints])
	}

	// 只有旧键的更老存档：直接搬过来。
	old := map[string]int{attrStudyLegacy: 1200}
	mergeLegacyStudyPoints(old)
	if old[attrStudyPoints] != 1200 {
		t.Fatalf("旧键单独存在应搬成 %d", old[attrStudyPoints])
	}
	if studyPointsOf(map[string]int{}) != studyPoints {
		t.Fatal("空属性应回退到初始学习点数")
	}
	if studyPointsOf(map[string]int{attrStudyLegacy: 77}) != 77 {
		t.Fatal("未迁移旧档应能读出旧账")
	}
}

// 旧 JSON/DB 载入路径必须把两账并成一账，且不再保留旧键。
func TestLoadStateMergesLegacyStudyPoints(t *testing.T) {
	sv := &Save{Attrs: map[string]int{
		attrStudyPoints: 44983,
		attrStudyLegacy: 300,
		"实战经验":          106695000,
	}}
	st := sv.toState()
	if st.Attrs[attrStudyPoints] != 45283 {
		t.Fatalf("JSON 载入应合并为 45283，实际 %d", st.Attrs[attrStudyPoints])
	}
	if _, ok := st.Attrs[attrStudyLegacy]; ok {
		t.Fatal("JSON 载入后不应残留旧键")
	}
	if sv.Attrs[attrStudyLegacy] != 300 {
		t.Fatal("toState 不应改原始存档 map")
	}

	pl := &jystore.Player{Attrs: map[string]int{
		attrStudyPoints: 44983,
		attrStudyLegacy: 300,
	}}
	st2 := kvToState(pl)
	if st2.Attrs[attrStudyPoints] != 45283 {
		t.Fatalf("SQLite 载入应合并为 45283，实际 %d", st2.Attrs[attrStudyPoints])
	}
	if _, ok := st2.Attrs[attrStudyLegacy]; ok {
		t.Fatal("SQLite 载入后不应残留旧键")
	}
}
