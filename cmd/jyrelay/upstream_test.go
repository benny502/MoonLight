package main

import (
	"encoding/binary"
	"encoding/hex"
	"testing"
)

// 2026-11-28 21:48 真服抓包 cap_drug.log 里的 34 个上行包原文（未解密）。
// 期望值来自 逆向分析-49 §1.2「12 个上行包全表」。
var realUpstreamHex = []string{
	"f611016ada8c9f2d8f9b9ea2449c9eadadacacafaf",
	"f611028b3b3e0b7d4bae447f289e667f70e2687fc94d577fd3627e7f2b287d7f1e847e7fcf1a7f7f173e777f8b0d7f7fd8007f7f38977b7f7a99707f02d24f7f4f4c6f7f",
	"f611038a3a3f0a7fd1c7677ee541577e03fc7b7f3f2e3e7ecf777b7e017b7e7eaa15507eac577f7ebd2a417e662a7a7ed9b97f7ebbc34c7e88514c7ef415767efacf737e",
	"f611048d3d6861da797979377c797979dea77c79",
	"f611058c3c7d6179",
	"f611068f3f65517a7a797a787a7f7a7e7a7d7a7c7a737b727a717b707a777a767a",
	"f611078e3e5a5e7d7b7c7b797b7e7b727b707b717b7678777b747875786a7b6b7b687b",
	"f6110881316e442c79444c475b44434d5b445b4d403f2c55261007031007",
	"f61109803072507175",
	"f6110a83337305",
	"f6110b8232730989",
	"f6110cf6460d098e6f0202ca03010202020c",
	"f6110df747130b3e1e03031e063c02b0020469",
	"f6110ef44406240501",
	"f6110ff5450573",
	"f61110ea5a14491d1a1e1e1ecb",
	"f61111eb5b15481e161f1f1f9d",
	"f61112e858164b1e111c1c1c12",
	"f61113e9591862e2",
	"f611145bebbead509e969d819e9997819e81979a",
	"f611155aeaabd151",
	"f6111648f8b9c343",
	"f61117b101403aba",
	"f611189222631999",
	"f6111947f7b6cc4c",
	"f6111ade6e2f55d5",
	"f6111bdf6f2e54d4",
	"f6111ca9195822a2",
	"f6111d43f3b2c848",
	"f6111ef545047efe",
	"f6111ff444057fff",
	"f61120da6a2b51d1",
	"f611216ede9fe565",
	"f61122d8682953d3",
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex 解码失败: %v", err)
	}
	return b
}

// wantUp 是前 18 个包的期望值（文档 49 §1.2 已逐条核对）。
// key 由掩码反推：0x9F（初始）→ 0x7D → 0x0E（换键后）。
type wantUp struct {
	seq byte
	key byte
	cmd byte
	arg string // payload 的 hex，空串表示只校验命令字
}

var wantUpstream = []wantUp{
	{0x01, 0x9F, 0x01, "b31105003cda0200333332323131"}, // 登录
	{0x02, 0x7D, 0x74, ""},
	{0x03, 0x7D, 0x74, ""},
	{0x04, 0x7D, 0x18, ""},
	{0x05, 0x7D, 0x19, "01"}, // 客户端就绪
	{0x06, 0x7D, 0x2A, ""},
	{0x07, 0x7D, 0x24, "070106010301040108010a010b010c020d010e020f02100111011201"},
	{0x08, 0x7D, 0x31, "590c3139322e3136382e312e38354a5920536572766572"},
	{0x09, 0x7D, 0x24, "0501"},
	{0x0A, 0x7D, 0x72, ""},
	{0x0B, 0x7D, 0x7F, "ff"},                     // 换键确认
	{0x0C, 0x0E, 0x0B, "8c6d0000c801030000000e"}, // 吃大还丹
	{0x0D, 0x0E, 0x08, "3d1d00001d053f01b301076a"},
	{0x0E, 0x0E, 0x24, "0501"}, // 关框 + 选第 1 项
	{0x0F, 0x0E, 0x72, ""},
	{0x10, 0x0E, 0x57, "0304000000d5"}, // 客栈询价
	{0x11, 0x0E, 0x57, "010900000082"}, // 客栈确认
	{0x12, 0x0E, 0x57, "020d0000000e"}, // 客栈结算
}

func TestUpstreamDecodeRealCapture(t *testing.T) {
	for i, w := range wantUpstream {
		d := &upDecoder{}
		got := d.Feed(mustHex(t, realUpstreamHex[i]))
		if len(got) != 1 {
			t.Fatalf("包 %d：期望 1 帧，得到 %d", i+1, len(got))
		}
		p := got[0]
		if p.Seq != w.seq || p.Key != w.key || p.Cmd != w.cmd {
			t.Errorf("包 %d：seq/key/cmd = %02X/%02X/%02X，期望 %02X/%02X/%02X",
				i+1, p.Seq, p.Key, p.Cmd, w.seq, w.key, w.cmd)
		}
		if w.arg != "" && hex.EncodeToString(p.Payload) != w.arg {
			t.Errorf("包 %d：args = %x，期望 %s", i+1, p.Payload, w.arg)
		}
		if d.Bad != 0 || d.Dropped != 0 {
			t.Errorf("包 %d：Bad=%d Dropped=%d，正常包不该重同步", i+1, d.Bad, d.Dropped)
		}
	}
}

// 一次 Feed 塞进 34 个包：验证 TCP 黏包时能正确切分。
func TestUpstreamCoalesced(t *testing.T) {
	var all []byte
	for _, s := range realUpstreamHex {
		all = append(all, mustHex(t, s)...)
	}
	d := &upDecoder{}
	got := d.Feed(all)
	if len(got) != len(realUpstreamHex) {
		t.Fatalf("期望 %d 帧，得到 %d（Buffered=%d Bad=%d）",
			len(realUpstreamHex), len(got), d.Buffered(), d.Bad)
	}
	for i, w := range wantUpstream {
		if got[i].Seq != w.seq || got[i].Cmd != w.cmd || got[i].Key != w.key {
			t.Errorf("第 %d 帧 = %02X/%02X/%02X，期望 %02X/%02X/%02X",
				i+1, got[i].Seq, got[i].Key, got[i].Cmd, w.seq, w.key, w.cmd)
		}
	}
}

// 逐字节 Feed：验证 TCP 拆包时能正确缓存。
func TestUpstreamFragmented(t *testing.T) {
	d := &upDecoder{}
	var got []upPacket
	for _, b := range mustHex(t, realUpstreamHex[11]) { // 吃药 0x0B
		got = append(got, d.Feed([]byte{b})...)
	}
	if len(got) != 1 {
		t.Fatalf("期望 1 帧，得到 %d", len(got))
	}
	if got[0].Cmd != 0x0B || got[0].Seq != 0x0C || got[0].Key != 0x0E {
		t.Errorf("分片结果 = seq=%02X key=%02X cmd=%02X", got[0].Seq, got[0].Key, got[0].Cmd)
	}
}

// 垃圾前缀后应能重新对齐到 F6 11。
func TestUpstreamResync(t *testing.T) {
	d := &upDecoder{}
	prefix := d.Feed([]byte{0x00, 0x12, 0x7F, 0xFE})
	if len(prefix) != 0 {
		t.Fatalf("垃圾前缀不该产出帧")
	}
	got := d.Feed(mustHex(t, realUpstreamHex[13])) // seq=0E 0x24 05 01
	if len(got) != 1 || got[0].Cmd != 0x24 {
		t.Fatalf("重同步后期望 0x24，得到 %+v", got)
	}
	if d.Dropped == 0 {
		t.Error("应记录丢弃的垃圾字节")
	}
}

// 构造长包（>249 字节 args），验证 F5 B3 <len16> 分支。
func TestUpstreamLongFrame(t *testing.T) {
	const seq, key, cmd = byte(0x2A), byte(0x0E), byte(0x57)
	args := make([]byte, 300)
	for i := range args {
		args[i] = byte(i)
	}
	total := len(args) + 5
	frame := make([]byte, 0, total)
	frame = append(frame, 0xF5, 0xB3)
	frame = binary.LittleEndian.AppendUint16(frame, uint16(total))
	frame = append(frame, cmd)
	frame = append(frame, args...)

	tmask := seq ^ key
	line := []byte{0xF6, 0x11, seq}
	for _, b := range frame {
		line = append(line, b^tmask)
	}
	d := &upDecoder{}
	got := d.Feed(line)
	if len(got) != 1 {
		t.Fatalf("长包期望 1 帧，得到 %d（Bad=%d）", len(got), d.Bad)
	}
	if got[0].Cmd != cmd || got[0].Key != key || len(got[0].Payload) != len(args) {
		t.Errorf("长包解错：cmd=%02X key=%02X len=%d", got[0].Cmd, got[0].Key, len(got[0].Payload))
	}
	for i := range args {
		if got[0].Payload[i] != args[i] {
			t.Fatalf("长包 payload 第 %d 字节不符", i)
		}
	}
}
