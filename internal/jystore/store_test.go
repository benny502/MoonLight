package jystore

import (
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "jy.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// 全量往返：位置/名字/事件状态都要能存回来。
func TestSaveLoadRoundTrip(t *testing.T) {
	st := openTemp(t)
	p := &Player{
		Account: 101750,
		Name:    []byte{0xB4, 0xFA, 0xB8, 0xD5, 0xAA, 0xCC}, // 測試者（Big5）
		Title:   []byte{0xA4, 0x6A, 0xAB, 0x4C},             // 大俠
		Map:     2802, X: 4729, Y: 3697, DramaSeq: 7,
		Marks:  map[string]int{"50528": 1},
		Marks2: map[string]int{"60046": 2},
		Items:  map[string]int{"40834": 3},
		Attrs:  map[string]int{"善恶": 500},
		Skills: map[string]int{"57501": 1},
	}
	if err := st.Save(p); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	got, ok, err := st.Load(101750)
	if err != nil || !ok {
		t.Fatalf("读取失败 ok=%v err=%v", ok, err)
	}
	if got.Map != 2802 || got.X != 4729 || got.Y != 3697 || got.DramaSeq != 7 {
		t.Fatalf("位置/进度不符: %+v", got)
	}
	if string(got.Name) != string(p.Name) || string(got.Title) != string(p.Title) {
		t.Fatalf("名字不符: %x / %x", got.Name, got.Title)
	}
	if got.Marks["50528"] != 1 || got.Items["40834"] != 3 || got.Attrs["善恶"] != 500 || got.Skills["57501"] != 1 {
		t.Fatalf("事件状态不符: %+v", got)
	}
}

// 实时位置：SavePos 能独立更新，且不影响已有状态。
func TestSavePosKeepsState(t *testing.T) {
	st := openTemp(t)
	p := &Player{Account: 7, Map: 1000, X: 1, Y: 2,
		Marks: map[string]int{"1": 1}, Items: map[string]int{}, Marks2: map[string]int{},
		Attrs: map[string]int{}, Skills: map[string]int{}}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := st.SavePos(7, 2801, uint32(3300+i), 976); err != nil {
			t.Fatalf("第 %d 次 SavePos 失败: %v", i, err)
		}
	}
	got, ok, err := st.Load(7)
	if err != nil || !ok {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Map != 2801 || got.X != 3304 || got.Y != 976 {
		t.Fatalf("位置没更新到最新: map=%d x=%d y=%d", got.Map, got.X, got.Y)
	}
	if got.Marks["1"] != 1 {
		t.Fatal("SavePos 不应破坏已有标记")
	}
}

// 账号隔离 + 不存在的账号。
func TestPerAccountIsolation(t *testing.T) {
	st := openTemp(t)
	if err := st.Save(&Player{Account: 111, Map: 10, X: 1, Y: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(&Player{Account: 222, Map: 20, X: 2, Y: 2}); err != nil {
		t.Fatal(err)
	}
	a, _, _ := st.Load(111)
	b, _, _ := st.Load(222)
	if a.Map != 10 || b.Map != 20 {
		t.Fatalf("账号串档: %d %d", a.Map, b.Map)
	}
	if _, ok, _ := st.Load(333); ok {
		t.Fatal("不存在的账号不该有记录")
	}
	n, err := st.Count()
	if err != nil || n != 2 {
		t.Fatalf("Count 应为 2，实际 %d (err=%v)", n, err)
	}
}

// 只有位置、没有全量记录时也要能存（新玩家先移动）
func TestSavePosCreatesRow(t *testing.T) {
	st := openTemp(t)
	if err := st.SavePos(999, 2801, 3306, 976); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Load(999)
	if err != nil || !ok {
		t.Fatalf("应能读到占位记录: ok=%v err=%v", ok, err)
	}
	if got.Map != 2801 || got.X != 3306 {
		t.Fatalf("位置不符: %+v", got)
	}
}
