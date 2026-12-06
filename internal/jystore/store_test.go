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

// 增量写：只改自己那一格，其它域不能被覆盖。
func TestUpsertKVsKeepsOtherDomains(t *testing.T) {
	st := openTemp(t)
	p := &Player{Account: 42, Map: 2801, X: 10, Y: 20,
		Marks: map[string]int{"50058": 1}, Items: map[string]int{"40834": 3},
		Attrs: map[string]int{"善恶": 500}, Skills: map[string]int{"57501": 1},
		Marks2: map[string]int{}}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}

	changes := []KVChange{
		{Kind: "mark", Key: "50505", Val: 1},
		{Kind: "attr", Key: "金钱", Val: 12345},
		{Kind: "item", Key: "40834", Delete: true},
	}
	if err := st.UpsertKVs(42, changes); err != nil {
		t.Fatalf("增量写失败: %v", err)
	}

	got, ok, err := st.Load(42)
	if err != nil || !ok {
		t.Fatalf("读取失败: ok=%v err=%v", ok, err)
	}
	if got.Marks["50058"] != 1 || got.Marks["50505"] != 1 {
		t.Fatalf("标记被覆盖: %+v", got.Marks)
	}
	if got.Attrs["善恶"] != 500 || got.Attrs["金钱"] != 12345 {
		t.Fatalf("属性被覆盖: %+v", got.Attrs)
	}
	if _, exists := got.Items["40834"]; exists {
		t.Fatalf("归零物品应删除: %+v", got.Items)
	}
	if got.Skills["57501"] != 1 {
		t.Fatalf("武学被覆盖: %+v", got.Skills)
	}
	if got.Map != 2801 || got.X != 10 || got.Y != 20 {
		t.Fatalf("位置被覆盖: map=%d (%d,%d)", got.Map, got.X, got.Y)
	}
}

// 名字/地图增量写互不覆盖。
func TestSaveNameTitleAndMapAreIndependent(t *testing.T) {
	st := openTemp(t)
	if err := st.SavePos(77, 2801, 3306, 976); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNameTitle(77, []byte{0xA2, 0xB3}, []byte{0xA4, 0xB4}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMap(77, 2824); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Load(77)
	if err != nil || !ok {
		t.Fatalf("读取失败: ok=%v err=%v", ok, err)
	}
	if string(got.Name) != string([]byte{0xA2, 0xB3}) || string(got.Title) != string([]byte{0xA4, 0xB4}) {
		t.Fatalf("名字/称号不符: %x / %x", got.Name, got.Title)
	}
	if got.Map != 2824 || got.X != 3306 || got.Y != 976 {
		t.Fatalf("SaveMap 应只改地图: map=%d (%d,%d)", got.Map, got.X, got.Y)
	}
}
