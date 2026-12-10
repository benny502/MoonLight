package main

import (
	"path/filepath"
	"sync"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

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
		id: 9, account: 123456, log: lg, entered: true,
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

	got, ok, err := st.Load(123456)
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

// 消点余额只读权威账本；没有键时用初始学习点数。
func TestStudyPointsOfUsesCanonicalLedger(t *testing.T) {
	if studyPointsOf(map[string]int{attrStudyPoints: 45283}) != 45283 {
		t.Fatal("应读出权威学点账本")
	}
	if studyPointsOf(map[string]int{}) != studyPoints {
		t.Fatal("空属性应回退到初始学习点数")
	}
}

// 学点到 65200 后不再获得：账本不越界，返回值反映真实增量。
func TestAddStudyPointsCapsAtLimit(t *testing.T) {
	attrs := map[string]int{attrStudyPoints: studyPointsCap - 10}
	if got := addStudyPoints(attrs, 300); got != 10 {
		t.Fatalf("临近上限应只加剩余额度，实际 +%d", got)
	}
	if attrs[attrStudyPoints] != studyPointsCap {
		t.Fatalf("学点应夹在 %d，实际 %d", studyPointsCap, attrs[attrStudyPoints])
	}
	if got := addStudyPoints(attrs, 300); got != 0 {
		t.Fatalf("到顶后不应再获得学点，实际 +%d", got)
	}
	if attrs[attrStudyPoints] != studyPointsCap {
		t.Fatalf("到顶后账本不应变化，实际 %d", attrs[attrStudyPoints])
	}
	if got := addStudyPoints(attrs, -5); got != -5 || attrs[attrStudyPoints] != studyPointsCap-5 {
		t.Fatalf("扣学点不应被上限拦截：+%d / %d", got, attrs[attrStudyPoints])
	}
}

// DB 载入只认权威学点键；历史遗留键直接丢弃，不参与任何计算。
func TestLoadStateKeepsOnlyCanonicalStudyPoints(t *testing.T) {
	pl := &jystore.Player{Attrs: map[string]int{
		attrStudyPoints: 44983,
		"学点":            300,
	}}
	st := kvToState(pl)
	if st.Attrs[attrStudyPoints] != 44983 {
		t.Fatalf("权威学点应原样载入，实际 %d", st.Attrs[attrStudyPoints])
	}
	if _, ok := st.Attrs["学点"]; ok {
		t.Fatal("历史遗留学点键不应进入内存状态")
	}
}
