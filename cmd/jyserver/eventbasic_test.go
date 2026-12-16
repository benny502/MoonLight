package main

// 5101/10「基本:基本内功:500」必须真的涨基本内功熟练度/等级并发 0x68 刷新面板。
// 旧实现只写 Attrs["基本内功"]，客户端面板看不到任何变化。

import (
	"testing"

	"jyserver/internal/jyevents"
)

func TestBasicEventRaisesSkill(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents, oldTables := setup.events, setup.tables
	setup.events, setup.tables = sc, nil // 固定用公式系数 1，避免依赖其它测试留下的表
	defer func() { setup.events, setup.tables = oldEvents, oldTables }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState(), moneyNow: 1000, moneyInit: true}

	c.execClickEvent(5101, 10)

	lv := c.evState.Skills[8006]
	exp := c.evState.Attrs[skillExpKey(8006)]
	if lv <= 0 {
		t.Fatalf("基本内功等级应上升，实际 %d（exp=%d）", lv, exp)
	}
	if _, bad := c.evState.Attrs["基本内功"]; bad {
		t.Fatalf("不应写假属性 基本内功: %v", c.evState.Attrs)
	}

	frames := framesByCmd(sock, 0x68)
	if len(frames) != 1 {
		t.Fatalf("应发 1 帧 0x68，实际 %d", len(frames))
	}
	f := frames[0]
	if len(f) != 12 {
		t.Fatalf("0x68 应 12 字节，实际 %d：% X", len(f), f)
	}
	id := uint16(f[0]) | uint16(f[1])<<8
	flv := uint16(f[2]) | uint16(f[3])<<8
	fexp := uint32(f[4]) | uint32(f[5])<<8 | uint32(f[6])<<16 | uint32(f[7])<<24
	if id != 8006 || int(flv) != lv || int(fexp) != exp {
		t.Fatalf("0x68 = id %d 级 %d 熟练度 %d，状态为 8006/%d/%d", id, flv, fexp, lv, exp)
	}
	if n := len(framesByCmd(sock, 0x80)); n != 0 {
		t.Fatalf("基本武功事件不应发拜师 0x80，实际 %d 帧", n)
	}
	if n := len(framesByCmd(sock, cmdSkillListAA)); n != 0 {
		t.Fatalf("基本武功事件不应重发 0xAA 整表，实际 %d 帧", n)
	}
}
