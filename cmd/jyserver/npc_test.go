package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"jyserver/internal/jyproto"
)

// NPC 表 → 两个包 → 解析回来，必须完全对得上。
// 这是「服务端自己造场景」的核心保证：不再依赖抓包字节。
func TestBuildScenePacketsFromNPCs(t *testing.T) {
	defs := []npcDef{
		{ID: 80000100, Map: 2802, X: 400, Y: 300,
			Name: "\xb3\xa2\xb9\x74", Title: "\xab\x4c\xa4\xa7\xa4\x6a\xaa\xcc"},
		{ID: 80000101, Map: 2802, X: 420, Y: 300,
			Name: "\xb6\xc0\xbb\x54", Title: ""},
		{ID: 80000102, Map: 1357, X: 1, Y: 2, Name: "", Title: ""},
	}

	p40, p02, err := buildScenePackets(defs)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}

	// ---- 0x40：名册 ----
	ents, err := jyproto.ParseEntities(p40)
	if err != nil {
		t.Fatalf("0x40 解析失败: %v", err)
	}
	if len(ents) != len(defs) {
		t.Fatalf("0x40 实体数 %d，期望 %d", len(ents), len(defs))
	}
	for i, d := range defs {
		if ents[i].ID != d.ID || ents[i].Name != d.Name || ents[i].Title != d.Title {
			t.Errorf("#%d 0x40 不符：得到 id=%d name=%x title=%x，期望 id=%d name=%x title=%x",
				i, ents[i].ID, ents[i].Name, ents[i].Title, d.ID, d.Name, d.Title)
		}
	}

	// ---- 0x02：坐标 ----
	states, err := jyproto.ParseEntityStates(p02)
	if err != nil {
		t.Fatalf("0x02 解析失败: %v", err)
	}
	if len(states) != len(defs) {
		t.Fatalf("0x02 状态数 %d，期望 %d", len(states), len(defs))
	}
	if len(p02) != len(defs)*96 {
		t.Errorf("0x02 长度应为 %d（96×%d），实际 %d", len(defs)*96, len(defs), len(p02))
	}
	for i, d := range defs {
		s := states[i]
		if s.ID != d.ID || s.Map != d.Map || s.X != d.X || s.Y != d.Y {
			t.Errorf("#%d 0x02 不符：得到 id=%d map=%d (%d,%d)，期望 id=%d map=%d (%d,%d)",
				i, s.ID, s.Map, s.X, s.Y, d.ID, d.Map, d.X, d.Y)
		}
	}

	// 状态块其余字节必须来自内置模板：有名字的只改名字窗口，没名字的一个字节都不动
	tmpl, err := jyproto.ParseEntityStates(jyproto.EntityStateSample())
	if err != nil {
		t.Fatal(err)
	}
	// #2 没有名字/称号 → 整块都应与模板一致
	if states[2].Rest != tmpl[0].Rest {
		t.Error("#2 没给名字，86 字节状态块应完全沿用模板")
	}
	// #0 给了郭靖/俠之大者 → 窗口处应是我们的名字，窗口外仍与模板一致
	win0 := states[0].NameWindow()
	if want := "\xb3\xa2\xb9\x74"; string(win0[:4]) != want {
		t.Errorf("#0 名字窗口应为郭靖(%x)，实际 %x", want, win0[:4])
	}
	if want := "\xab\x4c\xa4\xa7\xa4\x6a\xaa\xcc"; string(win0[8:]) != want {
		t.Errorf("#0 称号窗口应为俠之大者(%x)，实际 %x", want, win0[8:])
	}
	if !bytes.Equal(states[0].Rest[:1], tmpl[0].Rest[:1]) {
		t.Error("#0 的块+4 被改动了（只应改名字窗口）")
	}
	if !bytes.Equal(states[0].Rest[18:], tmpl[0].Rest[18:]) {
		t.Error("#0 名字窗口之后的字节被改动了")
	}
}

func TestLoadNPCs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "npcs.tsv")
	content := "" +
		"# 注释行\n" +
		"80000100\t2802\t400\t300\tB3A2B974\tAB4CA4A7A46AAACC\n" +
		"80000101,2802,420,300,B6C0BB54,\n" + // 逗号分隔 + 空称号
		"80000102\t1357\t0x10\t0x20\n" // 十六进制坐标、无名字
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := loadNPCs(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 条，实际 %d", len(list))
	}
	if list[0].ID != 80000100 || list[0].Map != 2802 || list[0].X != 400 || list[0].Y != 300 {
		t.Errorf("第 1 条数值不对: %+v", list[0])
	}
	if list[0].Name != "\xb3\xa2\xb9\x74" {
		t.Errorf("名字 hex 应转成 Big5 字节，实际 %x", list[0].Name)
	}
	if list[1].Title != "" {
		t.Errorf("空称号应为空，实际 %q", list[1].Title)
	}
	if list[2].X != 16 || list[2].Y != 32 {
		t.Errorf("0x 前缀坐标应能解析，实际 (%d,%d)", list[2].X, list[2].Y)
	}
}

// 带 UTF-8 BOM 的文件（PowerShell/记事本常见）也要能读。
func TestLoadNPCsWithBOM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bom.tsv")
	body := "\ufeff# 注释\n80000100\t2802\t400\t300\tB3A2B974\t\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := loadNPCs(path)
	if err != nil {
		t.Fatalf("带 BOM 的文件应当能读: %v", err)
	}
	if len(list) != 1 || list[0].ID != 80000100 {
		t.Fatalf("解析结果不对: %+v", list)
	}
}

func TestLoadNPCsRejectsBadRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.tsv")
	if err := os.WriteFile(path, []byte("1\t2\t3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNPCs(path); err == nil {
		t.Fatal("列数不足时应当报错")
	}
}

func TestDecodeText(t *testing.T) {
	if got := decodeText("B3A2B974"); got != "\xb3\xa2\xb9\x74" {
		t.Errorf("hex 应转字节，实际 %x", got)
	}
	if got := decodeText("Hero"); got != "Hero" {
		t.Errorf("非 hex 应原样保留，实际 %q", got)
	}
	if got := decodeText(""); got != "" {
		t.Errorf("空串应为空，实际 %q", got)
	}
}
