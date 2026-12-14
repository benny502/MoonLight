package main

// 入门事件（如灵鹫宫 5101/55）写「武功:3600:1 / 武功:3604:1」时，
// 官服会对每门新武功单发一帧 S→C 0x80 = <u16 武功><u16 等级><u32 熟练度>。
// 抓包依据：official_sect_20261215.pcap 45.754s，两门 3600/3604 各一帧，
// 等级 1、熟练度 1；0x68 是消点回执，拜师全程没有。

import (
	"testing"

	"jyserver/internal/jyevents"
)

func TestEntrySkillsSendOfficial80(t *testing.T) {
	sc, err := jyevents.LoadFile("data/事件.csv")
	if err != nil {
		t.Fatalf("载入事件表失败: %v", err)
	}
	oldEvents := setup.events
	setup.events = sc
	defer func() { setup.events = oldEvents }()

	sock := &captureSock{}
	c := &Conn{log: &Logger{}, sock: sock, evState: jyevents.NewState(), moneyNow: 1000, moneyInit: true}

	c.execClickEvent(5101, 55)

	frames := framesByCmd(sock, 0x80)
	if len(frames) != 2 {
		t.Fatalf("入门两门武功应发 2 帧 0x80，实际 %d 帧", len(frames))
	}
	wantSkills := map[uint16]bool{3600: false, 3604: false}
	for _, f := range frames {
		if len(f) != 8 {
			t.Fatalf("0x80 应 8 字节，实际 %d：% X", len(f), f)
		}
		skill := uint16(f[0]) | uint16(f[1])<<8
		level := uint16(f[2]) | uint16(f[3])<<8
		exp := uint32(f[4]) | uint32(f[5])<<8 | uint32(f[6])<<16 | uint32(f[7])<<24
		if _, ok := wantSkills[skill]; !ok {
			t.Fatalf("0x80 武功 %d 不是入门新增的两门之一", skill)
		}
		wantSkills[skill] = true
		if level != 1 {
			t.Fatalf("武功 %d 等级应 1，实际 %d", skill, level)
		}
		if exp != 1 {
			t.Fatalf("武功 %d 官服 0x80 熟练度应为 1，实际 %d", skill, exp)
		}
	}
	for skill, seen := range wantSkills {
		if !seen {
			t.Fatalf("武功 %d 缺 0x80 帧", skill)
		}
	}
	if n := len(framesByCmd(sock, 0x68)); n != 0 {
		t.Fatalf("拜师不应发消点回执 0x68，实际 %d 帧", n)
	}
}
