package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jyserver/internal/jyevents"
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

// 并发回归（2026-11-29 真机 fatal error）：定时存档遍历 evState 的 5 张 map 时，
// 状态 tick / 吃药 / 事件执行正在写同一批 map。修复前是
// `fatal error: concurrent map iteration and map write`，Go 会直接终止进程，
// 连 defer recover 都拦不住；修复后存档只在锁内取私有快照，锁外只碰副本。
func TestPersistConcurrentWithStateWrites(t *testing.T) {
	dir := t.TempDir()
	oldStore, oldDir := setup.store, setup.saveDir
	setup.store, setup.saveDir = nil, dir
	defer func() { setup.store, setup.saveDir = oldStore, oldDir }()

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
		c.persistAs("并发回归")
	}
	wg.Wait()

	sv, ok := loadSave(dir, 101750)
	if !ok {
		t.Fatal("并发下没有写出存档")
	}
	if len(sv.Attrs) == 0 || len(sv.Items) == 0 || len(sv.Skills) == 0 {
		t.Fatalf("存档字段不完整: attrs=%d items=%d skills=%d",
			len(sv.Attrs), len(sv.Items), len(sv.Skills))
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
