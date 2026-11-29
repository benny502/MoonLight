package main

import (
	"bytes"
	"encoding/binary"

	"jyserver/internal/jyproto"
)

// 客户端上行帧（文档 49 §1 定案）：
//
//	线上：F6 11 <seq> <frame ^ t>     t = seq ^ key
//	frame：F4 44 <len8>  <cmd> <args…>  短包，len8  = 整帧长度
//	     | F5 B3 <len16> <cmd> <args…>  长包，len16 = 整帧长度
//
// 与下行同构，但**帧头 F6 11 不加密**，且掩码 t 随 seq 变化，
// 所以不能套用 jyproto.Deframer（它只认 F4 44 / F5 B3 明文头）。
//
// frame[0]/frame[1] 是固定魔数，t 可以直接从密文反推，
// 因此不依赖下行方向的换钥同步：t = cipher[3] ^ 0xF4（短）/ ^ 0xF5（长）。
// 反推出的 key = t ^ seq 会一并记录，可与下行密钥交叉验证。

const (
	upHdr0     = 0xF6
	upHdr1     = 0x11
	upShort0   = 0xF4 // frame 短包魔数第 1 字节
	upShort1   = 0x44 // frame 短包魔数第 2 字节
	upLong0    = 0xF5 // frame 长包魔数第 1 字节
	upLong1    = 0xB3 // frame 长包魔数第 2 字节
	upMaxFrame = 10000
)

// upPacket 是一条已解出的 C->S 上行包。
type upPacket struct {
	jyproto.Packet
	Seq byte // 连接内自增序号
	Key byte // 由 t ^ seq 反推的会话密钥
}

// upDecoder 把 C->S 的 TCP 字节流切成上行包。
// Feed 可以任意分片调用；失步时自动寻找下一个 F6 11 重同步。
type upDecoder struct {
	buf     []byte
	Bad     int // 头部魔数无法解释的次数
	Dropped int // 重同步丢弃的字节数
}

func (u *upDecoder) Buffered() int { return len(u.buf) }

// Feed 追加密文字节（**未异或**），返回本次能解出的所有完整包。
func (u *upDecoder) Feed(data []byte) []upPacket {
	u.buf = append(u.buf, data...)
	var out []upPacket
	for {
		// —— 1. 对齐到 F6 11 ——
		if len(u.buf) < 2 {
			break
		}
		if u.buf[0] != upHdr0 || u.buf[1] != upHdr1 {
			if !u.resync(1) {
				break
			}
			continue
		}
		// 至少要拿到 seq + 两个密文字节，才能判断短/长包
		if len(u.buf) < 5 {
			break
		}
		seq := u.buf[2]
		c0, c1 := u.buf[3], u.buf[4]

		// —— 2. 由魔数反推掩码 t ——
		var t byte
		long := false
		switch {
		case c1^(c0^upShort0) == upShort1:
			t = c0 ^ upShort0
		case c1^(c0^upLong0) == upLong1:
			t = c0 ^ upLong0
			long = true
		default:
			u.Bad++
			if !u.resync(2) {
				break
			}
			continue
		}

		hdr := 4 // frame 头字节数（短包）
		if long {
			hdr = 5
		}
		if len(u.buf) < 3+hdr {
			break // 长度字段还没到齐
		}

		// —— 3. 取整帧长度 ——
		var frameLen int
		if long {
			lo, hi := u.buf[5]^t, u.buf[6]^t
			frameLen = int(binary.LittleEndian.Uint16([]byte{lo, hi}))
		} else {
			frameLen = int(u.buf[5] ^ t)
		}
		if frameLen < hdr || frameLen > upMaxFrame {
			u.Bad++
			if !u.resync(2) {
				break
			}
			continue
		}
		total := 3 + frameLen
		if len(u.buf) < total {
			break // 包没收齐，等下一次 Feed
		}

		// —— 4. 解出明文 frame ——
		frame := make([]byte, frameLen)
		for i := range frame {
			frame[i] = u.buf[3+i] ^ t
		}
		out = append(out, upPacket{
			Packet: jyproto.Packet{
				Cmd:     frame[hdr-1],
				Payload: frame[hdr:],
				Raw:     frame,
			},
			Seq: seq,
			Key: t ^ seq,
		})
		u.buf = u.buf[total:]
	}
	return out
}

// resync 从 skip 处开始找下一个 F6 11；找不到就只保留最后一字节。
// 返回 false 表示需要等待更多数据。
func (u *upDecoder) resync(skip int) bool {
	i := bytes.Index(u.buf[skip:], []byte{upHdr0, upHdr1})
	if i < 0 {
		keep := 1 // 可能是 F6 的前半截
		if len(u.buf) <= keep {
			return false
		}
		u.Dropped += len(u.buf) - keep
		u.buf = u.buf[len(u.buf)-keep:]
		return false
	}
	n := skip + i
	u.Dropped += n
	u.buf = u.buf[n:]
	return true
}
