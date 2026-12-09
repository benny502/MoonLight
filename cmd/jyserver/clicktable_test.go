package main

import (
	"fmt"
	"strings"
	"testing"

	"jyserver/internal/jyevents"
	"jyserver/internal/jystore"
)

// jyeventsForTest 用最小 CSV 构造事件表。
// 列：地图,_,事件id,名称,类型,需要,排斥,结果,启用（与 jyevents.Load 一致）。
func jyeventsForTest(t *testing.T, rows map[uint16]map[uint32]string) *jyevents.Script {
	t.Helper()
	var b strings.Builder
	b.WriteString("//map,_,eventid,name,type,need,excl,result,enabled\n")
	for mp, evs := range rows {
		for id, name := range evs {
			// 结果字段留空（本测试只验证身份识别/门禁，不执行事件指令）；启用=1。
			b.WriteString(fmt.Sprintf("%d,0,%d,%s,0,,,,1\n", mp, id, name))
		}
	}
	if len(rows) == 0 {
		// Load 要求至少一条事件，给一条绝不命中的占位。
		b.WriteString("9999,0,9999,占位,0,,,,1\n")
	}
	sc, err := jyevents.Load(strings.NewReader(b.String()))
	if err != nil {
		t.Fatalf("构造事件表失败: %v", err)
	}
	return sc
}

// D0 定案判据：权威表解析是纯函数——同一 (地图,末级@6) 连点，结果必须恒定。
func TestResolveClickTargetDeterministic(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()

	setup.masters = []master{
		{Name: "蔣從良", Kind: 1, ItemID: 39023, Map: 2824, EventID: 5},
		{Name: "武官", Kind: 3, ItemID: 0, Map: 2824, EventID: 9},
	}
	setup.events = jyeventsForTest(t, map[uint16]map[uint32]string{
		2824: {9: "医疗"},
	})

	cases := []struct {
		mapID   uint16
		eventID uint32
		wantK   clickKind
		wantID  uint32
		wantSrc string
	}{
		{2824, 5, clickMaster, 39023, "master"},
		{2824, 9, clickMedical, 0, "master"},
		{2824, 999, clickUnknown, 0, ""},
	}
	for _, tc := range cases {
		var first clickTarget
		for i := 0; i < 5; i++ {
			got := resolveClickTarget(tc.mapID, tc.eventID, nil)
			if i == 0 {
				first = got
			} else if got.Kind != first.Kind || got.TargetID != first.TargetID || got.Source != first.Source {
				t.Fatalf("地图%d @6=%d 第%d次解析 %+v，与首次 %+v 不一致",
					tc.mapID, tc.eventID, i+1, got, first)
			}
		}
		if first.Kind != tc.wantK || first.TargetID != tc.wantID || first.Source != tc.wantSrc {
			t.Fatalf("地图%d @6=%d 解析 = kind=%q id=%d src=%q，应为 %q/%d/%q",
				tc.mapID, tc.eventID, first.Kind, first.TargetID, first.Source,
				tc.wantK, tc.wantID, tc.wantSrc)
		}
	}
}

// 显式绑定（jypos）仍优先于数据表；旧 (地图,@8) 自动学习记忆已作废。
func TestResolveClickTargetSavedPriority(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()

	setup.masters = []master{
		{Name: "張三", Kind: 1, ItemID: 111, Map: 2801, EventID: 7},
		{Name: "李四", Kind: 1, ItemID: 222, Map: 2801, EventID: 8},
	}
	setup.events = jyeventsForTest(t, nil)

	// 数据表里 @6=7 是張三，但显式绑定成李四(222) → 必须以绑定为准。
	saved := &jystore.ClickTarget{Map: 2801, ClientID: 7, Kind: "master", TargetID: 222, Label: "李四"}
	got := resolveClickTarget(2801, 7, saved)
	if got.Kind != clickMaster || got.TargetID != 222 || got.Source != "saved" {
		t.Fatalf("显式绑定未优先：kind=%q id=%d src=%q", got.Kind, got.TargetID, got.Source)
	}
	if got.Master == nil || got.Master.Name != "李四" {
		t.Fatalf("显式绑定应解析到李四，实际 %+v", got.Master)
	}
}

// D0 定案 + D3 安全原则：末级事件执行需三层门禁，默认全关。
func TestEventTriggerDisabledByDefault(t *testing.T) {
	savedAllow := eventTriggerAllow
	defer func() { eventTriggerAllow = savedAllow }()
	eventTriggerAllow = map[[2]uint32]bool{}

	// 白名单默认空，任意 (地图,末级@6) 都不放行。
	for _, tc := range [][2]uint32{{2824, 5}, {2824, 9}, {2801, 1}, {2408, 42}} {
		if shouldRunEvent(uint16(tc[0]), tc[1]) {
			t.Fatalf("地图%d @6=%d 默认不应触发事件（防未抓真值误触发）", tc[0], tc[1])
		}
	}

	// 只有显式加入白名单的组合才放行。
	eventTriggerAllow[[2]uint32{2824, 7}] = true
	if !shouldRunEvent(2824, 7) {
		t.Fatal("白名单内的 (2824,7) 应放行")
	}
	if shouldRunEvent(2824, 9) {
		t.Fatal("白名单外的 (2824,9) 不应放行")
	}
}

// 历史门禁（事件表命中 + 白名单）的函数级回归。
// 2026-12-09 起 @16 已不再是门禁：主流程只按 (地图,@6) 查表。
// 本测试仅守 shouldExecuteEvent 这层遗留白名单逻辑仍可独立工作。
func TestShouldExecuteEventThreeLayers(t *testing.T) {
	savedSetup, savedAllow := setup, eventTriggerAllow
	defer func() { setup, eventTriggerAllow = savedSetup, savedAllow }()

	// 京城/西夏/大理/扬州四图的真值事件子集。
	setup.events = jyeventsForTest(t, map[uint16]map[uint32]string{
		2824: {7: "外伤300", 8: "内伤500", 9: "气血800"},
		1311: {6: "拜师300", 10: "外伤300"},
		3311: {24: "拜师300", 18: "外伤300"},
		8118: {6: "拜师300", 15: "拜师标记"},
	})
	eventTriggerAllow = map[[2]uint32]bool{
		{2824, 7}:  true,
		{1311, 6}:  true,
		{3311, 24}: true,
	}

	cases := []struct {
		name    string
		mapID   uint16
		eventID uint32
		off16   int16
		want    bool
	}{
		// 三层全过：末级 + 事件表命中 + 白名单放行。
		{"京城外伤 真值放行", 2824, 7, 0, true},
		{"西夏拜师 真值放行", 1311, 6, 0, true},
		{"大理拜师 真值放行", 3311, 24, 0, true},
		// 缺白名单：末级 + 命中，但没真值 → 不执行（防未抓组合误扣）。
		{"京城气血 未入白名单", 2824, 9, 0, false},
		{"扬州拜师 未入白名单", 8118, 6, 0, false},
		// 缺事件表命中：取消/算了/参观类末级项天然安全。
		{"扬州算了 事件表无16", 8118, 16, 0, false},
		{"参观 事件表无13", 8118, 13, 0, false},
		// 2026-12-09：@16 不再是门禁。同一 (地图,@6) 无论层级值如何，判定一致。
		{"京城 off=-3 与 off=0 判定一致", 2824, 7, -3, true},
		{"京城 off=-6 白名单外仍拒绝", 2824, 8, -6, false},
	}
	for _, tc := range cases {
		if got := shouldExecuteEvent(tc.mapID, tc.eventID, tc.off16); got != tc.want {
			t.Fatalf("%s: shouldExecuteEvent(%d,%d,%d)=%v，应为 %v",
				tc.name, tc.mapID, tc.eventID, tc.off16, got, tc.want)
		}
	}
}

// 历史判据的字段级回归（已废弃，不在主流程使用）。
// 2026-12-09 实测推翻"0=末级"结论：新手点点明整链无 0，且有正值。
func TestIsFinalClickLegacy(t *testing.T) {
	for _, tc := range []struct {
		off  int16
		want bool
	}{{0, true}, {-2, false}, {-3, false}, {-6, false}, {1, false}} {
		if got := isFinalClick(tc.off); got != tc.want {
			t.Fatalf("isFinalClick(%d)=%v，应为 %v", tc.off, got, tc.want)
		}
	}
}

// 认不出（无师傅、无事件、无绑定）时返回 unknown，绝不为 nil 或误认。
func TestResolveClickTargetUnknownNoGuess(t *testing.T) {
	savedSetup := setup
	defer func() { setup = savedSetup }()
	setup.masters = []master{{Name: "王虎", Kind: 1, ItemID: 39023, Map: 2824, EventID: 5}}
	setup.events = jyeventsForTest(t, nil)

	got := resolveClickTarget(2824, 9999, nil)
	if got.Kind != clickUnknown {
		t.Fatalf("无数据应返回 unknown，实际 %q", got.Kind)
	}
	if got.Master != nil || got.Event != nil {
		t.Fatalf("unknown 不该带任何目标：%+v", got)
	}
}
