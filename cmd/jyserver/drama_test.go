package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"jyserver/internal/jyproto"
)

func sampleGroup() dramaGroup {
	return dramaGroup{
		Group: 2,
		Title: "書劍江山∼香消玉殞∼",
		Nodes: []dramaNode{
			{A: 10, B: 12, Text: "陳總舵主，地上的字跡是什麼？"},
			{A: 16, B: 19, Text: "你怎麼如此糊塗，竟會去相信皇帝？"},
		},
	}
}

// 每句台词默认发两条通道：0x14(sub3) + 0xA9(sub2)。
func TestBuildDramaStepsBothChannels(t *testing.T) {
	steps, err := buildDramaSteps(sampleGroup(), true, true)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	if len(steps) != 4 {
		t.Fatalf("2 句 × 2 通道应为 4 个包，实际 %d", len(steps))
	}
	wantCmds := []byte{0x14, 0xA9, 0x14, 0xA9}
	for i, st := range steps {
		if st.Cmd != wantCmds[i] {
			t.Errorf("#%d 命令字应为 0x%02X，实际 0x%02X", i, wantCmds[i], st.Cmd)
		}
		if len(st.Payload) < 2 {
			t.Errorf("#%d 载荷太短: %x", i, st.Payload)
		}
	}
	// 逐句核对：第 1 句的两个包能解回同一段 Big5
	_, b14, err := jyproto.ParseDialog14(steps[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	sub, bA9, err := jyproto.ParseTextA9(steps[1].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if sub != jyproto.TextA9SubText {
		t.Errorf("0xA9 子命令应为 2，实际 %d", sub)
	}
	if !bytes.Equal(b14, bA9) {
		t.Errorf("两条通道的文本字节应相同\n0x14: %x\n0xA9: %x", b14, bA9)
	}
	if steps[0].Payload[0] != jyproto.DialogSubSystem {
		t.Errorf("0x14 子命令应为 3，实际 %d", steps[0].Payload[0])
	}
}

// 只开一条通道时只发那一半 —— 用来在客户端上分辨哪条有效。
func TestBuildDramaStepsSingleChannel(t *testing.T) {
	only14, err := buildDramaSteps(sampleGroup(), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(only14) != 2 || only14[0].Cmd != 0x14 || only14[1].Cmd != 0x14 {
		t.Fatalf("只开 0x14 时应有 2 个 0x14，实际 %d 个", len(only14))
	}
	onlyA9, err := buildDramaSteps(sampleGroup(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyA9) != 2 || onlyA9[0].Cmd != 0xA9 || onlyA9[1].Cmd != 0xA9 {
		t.Fatalf("只开 0xA9 时应有 2 个 0xA9，实际 %d 个", len(onlyA9))
	}
	none, err := buildDramaSteps(sampleGroup(), false, false)
	if err != nil || len(none) != 0 {
		t.Fatalf("两条都关时应为 0 个包，实际 %d err=%v", len(none), err)
	}
}

// 转不成 Big5 的字必须报错（而不是发出乱码）。
func TestBuildDramaStepsRejectsUnmappable(t *testing.T) {
	g := dramaGroup{Nodes: []dramaNode{{Text: "\u2603"}}} // ☃
	if _, err := buildDramaSteps(g, true, true); err == nil {
		t.Fatal("表外字符应当报错")
	}
}

func TestLoadDramaAndPickGroup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tree.json")
	list := []dramaGroup{sampleGroup()}
	b, _ := json.Marshal(list)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadDrama(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(got) != 1 || got[0].Title != "書劍江山∼香消玉殞∼" || len(got[0].Nodes) != 2 {
		t.Fatalf("内容不对: %+v", got)
	}
	if _, err := pickGroup(got, 0); err != nil {
		t.Errorf("组号 0 应当有效: %v", err)
	}
	for _, bad := range []int{-1, 1, 99} {
		if _, err := pickGroup(got, bad); err == nil {
			t.Errorf("组号 %d 应当越界报错", bad)
		}
	}
}

// 真正的剧情树（如果仓库里有）必须能加载，且第 2 组能编码成包。
func TestRealDramaTreeLoads(t *testing.T) {
	path := filepath.Join("..", "..", "..", "out", "drama_tree.json")
	if _, err := os.Stat(path); err != nil {
		t.Skip("没有 _re/out/drama_tree.json，跳过")
	}
	list, err := loadDrama(path)
	if err != nil {
		t.Fatalf("加载真实剧情树失败: %v", err)
	}
	if len(list) < 100 {
		t.Errorf("真实剧情树应有上百组，实际 %d", len(list))
	}
	g, err := pickGroup(list, 2)
	if err != nil {
		t.Fatalf("取第 2 组失败: %v", err)
	}
	steps, err := buildDramaSteps(g, true, true)
	if err != nil {
		t.Fatalf("第 2 组编码失败: %v", err)
	}
	if len(steps) == 0 {
		t.Fatal("第 2 组没有编码出任何包")
	}
	t.Logf("真实剧情树：%d 组，第 2 组 %d 句 → %d 个包", len(list), len(g.Nodes), len(steps))
}
