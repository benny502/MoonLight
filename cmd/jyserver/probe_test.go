package main

import (
	"bytes"
	"testing"

	"jyserver/internal/jyproto"
)

// 探针：每个候选子命令各一条 0x14，前缀必须能标出子命令号。
func TestBuildProbeSteps(t *testing.T) {
	steps, err := buildProbeSteps("陳總舵主，地上的字跡是什麼？", probeSubs)
	if err != nil {
		t.Fatalf("探针编码失败: %v", err)
	}
	if len(steps) != len(probeSubs) {
		t.Fatalf("应为 %d 条，实际 %d", len(probeSubs), len(steps))
	}
	for i, st := range steps {
		if st.Cmd != 0x14 {
			t.Errorf("#%d 命令字应为 0x14", i)
		}
		if st.Payload[0] != probeSubs[i] {
			t.Errorf("#%d 子命令应为 0x%02X，实际 0x%02X", i, probeSubs[i], st.Payload[0])
		}
		// 前缀 "[05] " 必须是 ASCII，方便截图对照
		if !bytes.HasPrefix(st.Payload[1:], []byte("[")) {
			t.Errorf("#%d 文本没有子命令前缀: %x", i, st.Payload[1:8])
		}
	}
	// 子命令集合必须与 handler 的分支一致（{0x02} ∪ {0x05..0x0C}）
	want := []byte{0x02, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0C}
	if !bytes.Equal(probeSubs, want) {
		t.Errorf("候选子命令集合应为 %v，实际 %v", want, probeSubs)
	}
	// 0x02 那一条不该走"二进制子命令"的拒绝分支（0x02 在 handler 里是文本解析）
	if _, _, err := jyproto.ParseDialog14(steps[0].Payload); err != nil {
		t.Errorf("探针包应当能被解析: %v", err)
	}
}
