package jyproto

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 真实样本：MOD 剧本里的 0x40 包（F5 B3 55 00 40 … 共 85 字节，参数 80 字节）。
// 三个实体是 郭靖 / 黃蓉 / 周伯通（Big5），解出来残余 0 字节 —— 结构自洽。
const scene40Hex = "" +
	"00b4c404" + "04" + "b3a2b974" + "08" + "ab4ca4a7a46aaacc" + "8813" + "000001000404" +
	"01b4c404" + "04" + "b6c0bb54" + "0a" + "b3ccb752b974adf4adf4" + "401f" + "000001008484" +
	"02b4c404" + "06" + "a950a742b371" + "06" + "a6d1b978b5a3" + "e50c" + "000001000101"

func scene40(t *testing.T) []byte {
	t.Helper()
	b, err := hex.DecodeString(scene40Hex)
	if err != nil {
		t.Fatalf("样本 hex 非法: %v", err)
	}
	return b
}

func TestParseEntitiesRealSample(t *testing.T) {
	p := scene40(t)
	if len(p) != 80 {
		t.Fatalf("样本参数应为 80 字节，实际 %d", len(p))
	}
	ents, err := ParseEntities(p)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(ents) != 3 {
		t.Fatalf("应解出 3 个实体，实际 %d", len(ents))
	}

	want := []struct {
		id    uint32
		name  string // Big5 原始字节
		title string
	}{
		{80000000, "\xb3\xa2\xb9\x74", "\xab\x4c\xa4\xa7\xa4\x6a\xaa\xcc"},         // 郭靖 / 俠之大者
		{80000001, "\xb6\xc0\xbb\x54", "\xb3\xcc\xb7\x52\xb9\x74\xad\xf4\xad\xf4"}, // 黃蓉 / 最愛靖哥哥
		{80000002, "\xa9\x50\xa7\x42\xb3\x71", "\xa6\xd1\xb9\x78\xb5\xa3"},         // 周伯通 / 老頑童
	}
	for i, w := range want {
		if ents[i].ID != w.id {
			t.Errorf("#%d id 应为 %d，实际 %d", i, w.id, ents[i].ID)
		}
		if ents[i].Name != w.name {
			t.Errorf("#%d 名字应为 %x，实际 %x", i, w.name, ents[i].Name)
		}
		if ents[i].Title != w.title {
			t.Errorf("#%d 串2 应为 %x，实际 %x", i, w.title, ents[i].Title)
		}
	}
	// 固定尾在样本里的取值
	if ents[0].B1 != 0x88 || ents[0].B2 != 0x13 {
		t.Errorf("实体0 的 B1/B2 应为 88/13，实际 %02X/%02X", ents[0].B1, ents[0].B2)
	}
	if ents[0].U1 != 0x0000 || ents[0].U2 != 0x0100 || ents[0].U3 != 0x0404 {
		t.Errorf("实体0 的三个 u16 应为 0000/0100/0404，实际 %04X/%04X/%04X",
			ents[0].U1, ents[0].U2, ents[0].U3)
	}
	if ents[2].U3 != 0x0101 {
		t.Errorf("实体2 的 u3 应为 0101，实际 %04X", ents[2].U3)
	}
}

func TestBuildEntitiesRoundTrip(t *testing.T) {
	p := scene40(t)
	ents, err := ParseEntities(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := BuildEntities(ents)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, p) {
		t.Fatalf("往返后不一致（%d vs %d 字节）\n得到 %x\n期望 %x", len(out), len(p), out, p)
	}
}

func TestBuildEntitiesCanAddNPC(t *testing.T) {
	// 加一个自己的 NPC，应当能拼出合法参数并被解析回来
	ents := []Entity{
		{ID: 80000100, Name: "\xb3\xa2\xb9\x74", Title: "", B1: 0, B2: 0, U1: 0, U2: 0x0100, U3: 0x0404},
	}
	p, err := BuildEntities(ents)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 4+1+4+1+0+8 {
		t.Fatalf("字节数不对: %d", len(p))
	}
	got, err := ParseEntities(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != 80000100 || got[0].Name != ents[0].Name || got[0].Title != "" {
		t.Fatalf("解析回来不对: %+v", got)
	}
}

func TestParseEntitiesEmptyAndTruncated(t *testing.T) {
	if ents, err := ParseEntities(nil); err != nil || len(ents) != 0 {
		t.Fatalf("空参数应返回空切片且无错，实际 %v %v", ents, err)
	}
	p := scene40(t)
	// 砍掉最后一个字节 → 必须报错，而不是静默返回部分结果
	if _, err := ParseEntities(p[:len(p)-1]); err == nil {
		t.Fatal("截断的实体应当报错")
	}
	// 名字长度超过剩余数据
	bad := []byte{1, 0, 0, 0, 0xFF, 'x'}
	if _, err := ParseEntities(bad); err == nil {
		t.Fatal("名字长度越界应当报错")
	}
}

func TestBuildEntitiesRejectsOverlongName(t *testing.T) {
	long := make([]byte, 256)
	for i := range long {
		long[i] = 'A'
	}
	if _, err := BuildEntities([]Entity{{ID: 1, Name: string(long)}}); err == nil {
		t.Fatal("名字超过 255 字节应当报错")
	}
}
