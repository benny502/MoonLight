package jyproto

// 协议层回归测试：用真实抓包得到的字节做黄金样本。
// 抓包见 _re/dump/golden_login_6732.pcap（客户端 1111/1111 打官方服）

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// 真实抓到的字节（未解密）
const (
	goldenClientHex = "6bdb8f9ec89b9f9f8b579a9faeaeaeae"
	goldenServerHex = "6bdb999e9f9f"
)

func TestXorAndDeframe(t *testing.T) {
	cipher, err := hex.DecodeString(goldenClientHex)
	if err != nil {
		t.Fatal(err)
	}
	plain := Xor(cipher, KeyInit)

	want := "F4 44 10 01 57 04 00 00 14 C8 05 00 31 31 31 31"
	if got := Hex(plain); got != want {
		t.Fatalf("解密结果不对\n got=%s\nwant=%s", got, want)
	}

	var d Deframer
	pkts := d.Feed(plain)
	if len(pkts) != 1 {
		t.Fatalf("应该切出 1 个包，实际 %d", len(pkts))
	}
	if pkts[0].Cmd != CmdLogin {
		t.Fatalf("命令字应为 0x01，实际 0x%02X", pkts[0].Cmd)
	}
	if err := checkFrameTotal(plain); err != nil {
		t.Fatalf("长度字段自检失败: %v", err)
	}

	acc, chk, pw, err := ParseLogin(pkts[0].Payload)
	if err != nil {
		t.Fatal(err)
	}
	if acc != 1111 {
		t.Fatalf("账号应为 1111，实际 %d", acc)
	}
	if pw != "1111" {
		t.Fatalf("口令应为 1111，实际 %q", pw)
	}
	if chk != 0x5C814 {
		t.Fatalf("校验值应为 0x5C814，实际 0x%08X", chk)
	}
	if calc := LoginChecksum(acc, []byte(pw)); calc != chk {
		t.Fatalf("校验算法不符：算得 0x%08X，包里是 0x%08X", calc, chk)
	}
}

func TestServerPacketDecodes(t *testing.T) {
	cipher, _ := hex.DecodeString(goldenServerHex)
	plain := Xor(cipher, KeyInit)
	if got, want := Hex(plain), "F4 44 06 01 00 00"; got != want {
		t.Fatalf("服务端包解密不对\n got=%s\nwant=%s", got, want)
	}
	// 反过来构造，应得到原始密文
	frame, err := BuildFrame(CmdLogin, []byte{0x00, 0x00}, KeyInit)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(frame, cipher) {
		t.Fatalf("BuildFrame 不匹配\n got=%X\nwant=%X", frame, cipher)
	}
}

func TestBuildLoginRoundTrip(t *testing.T) {
	payload := BuildLogin(1111, "1111")
	if got, want := Hex(payload), "57 04 00 00 14 C8 05 00 31 31 31 31"; got != want {
		t.Fatalf("登录载荷不匹配\n got=%s\nwant=%s", got, want)
	}
	frame, err := BuildFrame(CmdLogin, payload, KeyInit)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(frame); got != goldenClientHex {
		t.Fatalf("整包不匹配\n got=%s\nwant=%s", got, goldenClientHex)
	}
}

func TestDeframerReassemblyAndResync(t *testing.T) {
	p1, _ := BuildFrame(0x01, []byte{1, 2, 3}, KeyInit)
	p2, _ := BuildFrame(0x02, []byte{9}, KeyInit)
	plain1 := Xor(p1, KeyInit)
	plain2 := Xor(p2, KeyInit)
	stream := append([]byte{0xDE, 0xAD}, plain1...)
	stream = append(stream, plain2...)

	var d Deframer
	var got []Packet
	// 一个字节一个字节喂，模拟 TCP 粘包/分片
	for i := range stream {
		got = append(got, d.Feed(stream[i:i+1])...)
	}
	if len(got) != 2 {
		t.Fatalf("应切出 2 个包，实际 %d（丢弃 %d 字节）", len(got), d.Dropped)
	}
	if got[0].Cmd != 0x01 || !bytes.Equal(got[0].Payload, []byte{1, 2, 3}) {
		t.Fatalf("第 1 个包不对: %v", got[0])
	}
	if got[1].Cmd != 0x02 || !bytes.Equal(got[1].Payload, []byte{9}) {
		t.Fatalf("第 2 个包不对: %v", got[1])
	}
	if d.Dropped != 2 {
		t.Fatalf("应丢弃 2 字节垃圾，实际 %d", d.Dropped)
	}
}

func TestLongPacket(t *testing.T) {
	payload := make([]byte, 300)
	for i := range payload {
		payload[i] = byte(i)
	}
	frame, err := BuildFrame(0xC9, payload, KeyInit)
	if err != nil {
		t.Fatal(err)
	}
	plain := Xor(frame, KeyInit)
	if plain[0] != magicLong0 || plain[1] != magicLong1 {
		t.Fatalf("300 字节载荷应该走长包，实际头 %02X %02X", plain[0], plain[1])
	}
	if err := checkFrameTotal(plain); err != nil {
		t.Fatalf("长包长度字段不对: %v", err)
	}
	var d Deframer
	pkts := d.Feed(plain)
	if len(pkts) != 1 || pkts[0].Cmd != 0xC9 || !bytes.Equal(pkts[0].Payload, payload) {
		t.Fatalf("长包解析失败")
	}
}

func TestShortBoundary(t *testing.T) {
	// 参数 249 应仍是短包，250 应转长包（对应裸包长 250 / 251，阈值 0xFB）
	for _, n := range []int{249, 250} {
		frame, err := BuildFrame(0x10, make([]byte, n), KeyInit)
		if err != nil {
			t.Fatal(err)
		}
		plain := Xor(frame, KeyInit)
		isShort := plain[0] == magicShort0
		if n == 249 && !isShort {
			t.Fatalf("参数=249 应该用短包")
		}
		if n == 250 && isShort {
			t.Fatalf("参数=250 应该用长包")
		}
		if err := checkFrameTotal(plain); err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
	}
}

func TestGuessKey(t *testing.T) {
	// BuildFrame 的输出本身就是密文（内部已异或），不要再异或一次
	cipher, _ := BuildFrame(0x05, []byte{0xAA, 0xBB}, 0x9F)

	// 密钥正确时应识别为「没变」
	k, changed, ok := GuessKey(cipher, 0x9F)
	if !ok || changed || k != 0x9F {
		t.Fatalf("正确密钥应判为未变化: k=0x%02X changed=%v ok=%v", k, changed, ok)
	}

	// 用错密钥应能猜到真密钥
	k, changed, ok = GuessKey(cipher, 0x8C)
	if !ok || !changed || k != 0x9F {
		t.Fatalf("应从 0x8C 猜到 0x9F: k=0x%02X changed=%v ok=%v", k, changed, ok)
	}

	// 各种密钥都要能猜出来
	for _, key := range []byte{0x00, 0x01, 0x7F, 0x8C, 0xA6, 0xFF} {
		c2, _ := BuildFrame(0xC9, []byte{1, 2, 3, 4}, key)
		k, _, ok := GuessKey(c2, 0x9F)
		if !ok || k != key {
			t.Fatalf("从 0x9F 应猜到 0x%02X，实际 0x%02X ok=%v", key, k, ok)
		}
	}
}

// 实测：客户端登录后把发送密钥换成 0x94。这里用一个真实密文片段验证能猜出来，
// 而且只给前 16 字节（故意制造「半个包」的情况）。
func TestGuessKeyPartialChunk(t *testing.T) {
	cipher, _ := hex.DecodeString("60D0D1E096A045AF94C3758D9427E381")
	k, changed, ok := GuessKey(cipher, 0x9F)
	if !ok || !changed {
		t.Fatalf("应该能猜出换键: ok=%v changed=%v", ok, changed)
	}
	if k != 0x94 {
		t.Fatalf("应猜出 0x94，实际 0x%02X", k)
	}
	plain := Xor(cipher, k)
	if plain[0] != magicShort0 || plain[1] != magicShort1 {
		t.Fatalf("解出来包头不对: %02X %02X", plain[0], plain[1])
	}
	if plain[2] != 0x45 {
		t.Fatalf("长度字段应为 0x45(69)，实际 0x%02X", plain[2])
	}
	if plain[3] != 0x74 {
		t.Fatalf("命令字应为 0x74，实际 0x%02X", plain[3])
	}
}
