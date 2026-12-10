package jyproto

// JY Online 协议层：分帧 + 单字节异或 + 登录校验。
//
// 全部结论来自 `逆向分析-04-协议规格.md`（Ghidra 反编译 + 真实抓包双重确认）：
//
//	短包  F4 44 <len8>  <cmd> <args...>     len = 3(包头) + 1(命令字) + len(args) = len(args) + 4
//	长包  F5 B3 <len16> <cmd> <args...>     len = 4(包头) + 1(命令字) + len(args) = len(args) + 5
//	分界  len(args) <= 249 用短包，否则长包
//	加密  整包（含包头）单字节异或，双向初始密钥都是 0x9F
//	换键  客户端收到 0x01 登录应答后自行换键，key = (v + 0xA3) mod 0xD9（范围 0..216）
//	      v 由应答里那 4 字节算出 ⇒ 应答固定则 key 恒定（本服实测恒为 0x7D）。
//	      0x99 04 / 0x99 05 / 待发裸包 7F FF 走的是同一段换键代码，
//	      但**不需要**服务端先发 0x99 —— 客户端登录后必换，见 servercfg.SessionKey。
//
// 推导（对应客户端 FUN_00aca738，那里 Length 算的是「含命令字」的裸包长度）：
//
//	裸包长 = 1 + len(args)；若裸包长 < 0xFB(251) 则走短包，总长 = 裸包长 + 3
//	→ len(args) <= 249 用短包，总长 = len(args) + 4（最大 253）
//	→ len(args) >= 250 用长包，总长 = len(args) + 5
//
// 实证：F4 44 06 01 00 00（len(args)=2 → 6）；F4 44 10 01 ...（len(args)=12 → 0x10=16）。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	magicShort0 = 0xF4
	magicShort1 = 0x44
	magicLong0  = 0xF5
	magicLong1  = 0xB3

	// KeyInit 是双向的初始异或密钥（实证：两个方向都是 0x9F）
	KeyInit = 0x9F

	// shortMaxArgs 短包能装的参数上限（不含命令字那一字节）
	shortMaxArgs = 249
	// bufferLimit 与客户端一致：缓冲超这个还没帧头就丢弃
	bufferLimit = 10000

	CmdLogin = 0x01
	CmdRekey = 0x99
	RekeyTag = 0x04
)

// 登录校验算法常量（对应 FUN_00ab69bc）
const (
	accXor = 0x00044581
	accAdd = 0x000186A0
)

// Packet 是一个已经解密、已经切好的业务包
type Packet struct {
	Cmd     byte
	Payload []byte
	// Raw 是解析出来的**原始明文帧**（含包头，未异或）。
	// 保留它是为了能原样回放：重新组帧时短/长包的判定可能与原包不同。
	Raw []byte
}

func (p Packet) String() string {
	return fmt.Sprintf("cmd=0x%02X payload=%s", p.Cmd, Hex(p.Payload))
}

// Hex 把字节切片格式化成 "AA BB CC"
func Hex(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(b)*3 - 1)
	for i, v := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		fmt.Fprintf(&sb, "%02X", v)
	}
	return sb.String()
}

// Xor 返回 data 与 key 逐字节异或的结果（不改原切片）
func Xor(data []byte, key byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ key
	}
	return out
}

// BuildFrame 构造一个可以整个丢给 socket 的包（含包头，已异或）。
// args 是**命令字之后**的参数，不含命令字本身。
func BuildFrame(cmd byte, args []byte, key byte) ([]byte, error) {
	return BuildFrameMode(cmd, args, key, false)
}

// BuildFrameMode 是 BuildFrame 的显式版本。
//
// forceLong=true 时即使参数很短也走长包（F5 B3），用来逐字节对齐
// 那些私服明确用长包的命令（如 0x1B 新物品标记：9 字节载荷也套 F5）。
// 客户端分帧器两种包头都认，强制长包不影响解析，只是让字节序与参考样本一致。
func BuildFrameMode(cmd byte, args []byte, key byte, forceLong bool) ([]byte, error) {
	n := len(args)
	var plain []byte
	if n <= shortMaxArgs && !forceLong {
		total := n + 4
		if total > 0xFF {
			return nil, fmt.Errorf("短包总长 %d 超过 255", total)
		}
		plain = make([]byte, 0, total)
		plain = append(plain, magicShort0, magicShort1, byte(total), cmd)
		plain = append(plain, args...)
	} else {
		total := n + 5
		if total > 0xFFFF {
			return nil, fmt.Errorf("长包总长 %d 超过 65535", total)
		}
		plain = make([]byte, 0, total)
		plain = append(plain, magicLong0, magicLong1)
		plain = binary.LittleEndian.AppendUint16(plain, uint16(total))
		plain = append(plain, cmd)
		plain = append(plain, args...)
	}
	return Xor(plain, key), nil
}

// Deframer 把 TCP 字节流切成一个个 Packet。
// 喂进来的必须是**已解密**的明文（因为整包连包头一起异或，位置无关）。
type Deframer struct {
	buf     []byte
	Dropped int // 失步丢弃的字节数
	Bad     int // 畸形帧计数
}

func (d *Deframer) Buffered() int { return len(d.buf) }

// Feed 追加数据并返回本次能解析出的所有完整包
func (d *Deframer) Feed(plain []byte) []Packet {
	d.buf = append(d.buf, plain...)
	var out []Packet

	for {
		if len(d.buf) < 4 {
			break
		}
		if d.buf[0] == magicShort0 && d.buf[1] == magicShort1 {
			total := int(d.buf[2])
			if total < 4 {
				d.Bad++
				d.Dropped++
				d.buf = d.buf[1:]
				continue
			}
			if len(d.buf) < total {
				break
			}
			p := Packet{
				Cmd:     d.buf[3],
				Payload: append([]byte(nil), d.buf[4:total]...),
				Raw:     append([]byte(nil), d.buf[:total]...),
			}
			out = append(out, p)
			d.buf = d.buf[total:]
			continue
		}
		if d.buf[0] == magicLong0 && d.buf[1] == magicLong1 {
			if len(d.buf) < 5 {
				break
			}
			total := int(binary.LittleEndian.Uint16(d.buf[2:4]))
			if total < 5 {
				d.Bad++
				d.Dropped++
				d.buf = d.buf[1:]
				continue
			}
			if len(d.buf) < total {
				break
			}
			p := Packet{
				Cmd:     d.buf[4],
				Payload: append([]byte(nil), d.buf[5:total]...),
				Raw:     append([]byte(nil), d.buf[:total]...),
			}
			out = append(out, p)
			d.buf = d.buf[total:]
			continue
		}

		// 失步：找下一个魔数
		skip := -1
		if i := indexFrom(d.buf, magicShort0, magicShort1, 1); i > 0 {
			skip = i
		}
		if i := indexFrom(d.buf, magicLong0, magicLong1, 1); i > 0 {
			if skip < 0 || i < skip {
				skip = i
			}
		}
		if skip > 0 {
			d.Dropped += skip
			d.buf = d.buf[skip:]
		} else {
			// 一个魔数都没有，只留最后 1 字节（跨包的头可能被截断）
			d.Dropped += len(d.buf) - 1
			d.buf = d.buf[len(d.buf)-1:]
			break
		}
	}

	if len(d.buf) > bufferLimit {
		d.Dropped += len(d.buf)
		d.bad()
		d.buf = nil
	}
	return out
}

func (d *Deframer) bad() { d.Bad++ }

// indexFrom 从 from 开始找两字节序列 a,b
func indexFrom(buf []byte, a, b byte, from int) int {
	for i := from; i+1 < len(buf); i++ {
		if buf[i] == a && buf[i+1] == b {
			return i
		}
	}
	return -1
}

// LoginChecksum 复刻 FUN_00ab69bc：
//
//	h = (account ^ 0x44581) + 0x186A0
//	对第 i 个口令字节（i 从 1 开始）：奇数位加 b*i，偶数位减 b*i
func LoginChecksum(account uint32, password []byte) uint32 {
	h := (account ^ accXor) + accAdd
	for i, b := range password {
		idx := uint32(i + 1)
		v := uint32(b) * idx
		if idx%2 == 1 {
			h += v
		} else {
			h -= v
		}
	}
	return h
}

// ParseLogin 解析 cmd=0x01 的载荷：账号 u32 LE + 校验 u32 LE + 口令 ASCII
func ParseLogin(payload []byte) (account, checksum uint32, password string, err error) {
	if len(payload) < 9 {
		return 0, 0, "", fmt.Errorf("登录载荷太短: %d 字节", len(payload))
	}
	account = binary.LittleEndian.Uint32(payload[0:4])
	checksum = binary.LittleEndian.Uint32(payload[4:8])
	password = string(payload[8:])
	return account, checksum, password, nil
}

// BuildLogin 反向构造登录载荷（给测试和模拟客户端用）
func BuildLogin(account uint32, password string) []byte {
	chk := LoginChecksum(account, []byte(password))
	payload := make([]byte, 0, 8+len(password))
	payload = binary.LittleEndian.AppendUint32(payload, account)
	payload = binary.LittleEndian.AppendUint32(payload, chk)
	payload = append(payload, password...)
	return payload
}

// Describe 把包解释成一行人话。
//
// 只对「已经用抓包/反编译确认过结构」的命令做字段拆分；其余保持裸 hex，
// 避免用猜测误导排查。
func Describe(cmd byte, payload []byte) string {
	switch cmd {
	case CmdLogin:
		// 请求：>= 9 字节（账号 4 + 校验 4 + 口令 >= 1）
		// 响应：服务端也用 cmd=0x01，但载荷很短（实测 00 00）
		if len(payload) < 9 {
			return "LOGIN 响应 载荷=" + Hex(payload)
		}
		acc, chk, pw, err := ParseLogin(payload)
		if err != nil {
			return "LOGIN 载荷异常: " + err.Error()
		}
		calc := LoginChecksum(acc, []byte(pw))
		verdict := "校验OK"
		if calc != chk {
			verdict = fmt.Sprintf("校验不符(算得 0x%08X)", calc)
		}
		return fmt.Sprintf("LOGIN 请求 账号=%d(0x%X) 校验=0x%08X %s 口令=%q",
			acc, acc, chk, verdict, pw)
	case CmdRekey:
		if len(payload) > 0 && payload[0] == RekeyTag {
			return "REKEY 密钥材料=" + Hex(payload[1:min(5, len(payload))])
		}
		return "REKEY(其他) " + Hex(payload)

	case 0x5D: // C→S 请求换地图：u16 地图 │ u16 x │ u16 y │ u8 flag
		if len(payload) >= 6 {
			fl := byte(0)
			if len(payload) > 6 {
				fl = payload[6]
			}
			return fmt.Sprintf("换地图请求 → 地图 %d (%d,%d) flag=0x%02X",
				u16at(payload, 0), u16at(payload, 2), u16at(payload, 4), fl)
		}
	case 0x08: // C→S 落地请求（12B） / S→C 设置位置（7B）
		if len(payload) >= 10 {
			return fmt.Sprintf("落地请求 → 地图 %d (%d,%d) flag=0x%02X",
				u16at(payload, 4), u16at(payload, 6), u16at(payload, 8), payload[10])
		}
		if len(payload) >= 7 {
			return fmt.Sprintf("设置位置 → 地图 %d (%d,%d) flag=0x%02X",
				u16at(payload, 0), u16at(payload, 2), u16at(payload, 4), payload[6])
		}
	case 0x6F: // C→S 走到地图边界换图：u32 ? │ u16 地图 │ u16 x │ u16 y
		if len(payload) >= 10 {
			return fmt.Sprintf("边界换图 → 地图 %d (%d,%d)",
				u16at(payload, 4), u16at(payload, 6), u16at(payload, 8))
		}
	case 0x6B: // C→S 点 NPC：u32 实体id │ u16 地图 │ u16 ? │ u32 NPC编号
		if len(payload) >= 12 {
			return fmt.Sprintf("点 NPC 实体=%d 地图=%d NPC编号=%d",
				u32at(payload, 0), u16at(payload, 4), u32at(payload, 8))
		}
	case 0x06: // C→S 移动报点
		if len(payload) >= 8 {
			return fmt.Sprintf("移动 (%d,%d)→(%d,%d) dir=%d",
				u16at(payload, 0), u16at(payload, 2), u16at(payload, 4), u16at(payload, 6),
				payload[10])
		}
	case 0x07: // C→S 7 字节，结构未定。
		// 实测反证：换图后它报的仍是**旧地图坐标**（1309,2609），
		// 而同期 0x06 移动报的是新位置 (670,470) —— 所以它**不是**位置上报。
		// 前 5 字节像 (u8, u16, u16)，先按原始字节展示，别乱命名。
		if len(payload) >= 5 {
			return fmt.Sprintf("0x07(u8=%d, u16@1=%d, u16@3=%d, 尾=%s)",
				payload[0], u16at(payload, 1), u16at(payload, 3), Hex(payload[5:]))
		}
	case 0x71:
		return "点实体请求 " + Hex(payload)
	case 0x24:
		return "界面开关 " + Hex(payload)
	case 0x72:
		return "关闭对话/界面"
	case 0x1A:
		if len(payload) >= 4 {
			return fmt.Sprintf("计数 %d", u32at(payload, 0))
		}
	case 0x1E:
		return fmt.Sprintf("角色数据 %d 字节", len(payload))
	case 0x70: // S→C 武学面板更新
		if len(payload) >= 12 {
			return fmt.Sprintf("武学更新 技能=%d 等级=%d 熟练度=%d",
				u16at(payload, 4), u16at(payload, 6), u32at(payload, 8))
		}
	case 0x7D: // S→C NPC 菜单：[u16 id][N×u16 选项]
		if len(payload) >= 2 {
			opts := make([]int, 0, (len(payload)-2)/2)
			for i := 2; i+1 < len(payload); i += 2 {
				opts = append(opts, int(u16at(payload, i)))
			}
			return fmt.Sprintf("NPC菜单 id=%d 选项=%v", u16at(payload, 0), opts)
		}
	case 0x88:
		return "点实体响应 " + Hex(payload)
	case 0x89:
		return "场景标记 " + Hex(payload)
	case 0x31:
		return "场景就绪/初始化 " + Hex(payload)
	case 0x3D, 0x42:
		return "场景空标记"
	case 0x40:
		return fmt.Sprintf("场景实体名册 %d 字节", len(payload))
	case 0xBA:
		return fmt.Sprintf("实体列表 %d 字节", len(payload))
	case 0xB9:
		return "场景确认 " + Hex(payload)
	}
	return fmt.Sprintf("cmd=0x%02X payload=%s", cmd, Hex(payload))
}

func u16at(b []byte, off int) uint16 {
	if off+1 >= len(b) {
		return 0
	}
	return uint16(b[off]) | uint16(b[off+1])<<8
}

func u32at(b []byte, off int) uint32 {
	if off+3 >= len(b) {
		return 0
	}
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// LooksLikeFrameStart 判断明文前几字节是不是一个合法的包头。
// 这是密钥猜测的判据：解出来的数据必须以 F4 44 / F5 B3 开头，且长度字段自洽。
func LooksLikeFrameStart(plain []byte) bool {
	if len(plain) < 4 {
		return false
	}
	switch {
	case plain[0] == magicShort0 && plain[1] == magicShort1:
		total := int(plain[2])
		return total >= 4 && total <= len(plain)
	case plain[0] == magicLong0 && plain[1] == magicLong1:
		if len(plain) < 5 {
			return false
		}
		total := int(binary.LittleEndian.Uint16(plain[2:4]))
		return total >= 5 && total <= len(plain)
	}
	return false
}

// looksLikeFrameHead 只看包头与长度是否「合理」，**不要求**整个包都在手里。
// 用于猜密钥：TCP 可能只读到半个包，这时不能因为长度不够就否定这个密钥。
func looksLikeFrameHead(plain []byte) bool {
	if len(plain) < 4 {
		return false
	}
	switch {
	case plain[0] == magicShort0 && plain[1] == magicShort1:
		total := int(plain[2])
		return total >= 4
	case plain[0] == magicLong0 && plain[1] == magicLong1:
		if len(plain) < 5 {
			return false
		}
		total := int(binary.LittleEndian.Uint16(plain[2:4]))
		return total >= 5 && total <= 0xFFFF
	}
	return false
}

// GuessKey 猜这一段数据用的异或密钥。
//
// 密钥只有一个字节，所以直接暴力试 256 个值：谁能让数据以合法包头开头就是谁。
// 先试 current，命中就返回它（绝大多数情况，省一次循环）。
// 换键之后 current 会失效，这时就会返回新的密钥并 ok=true、changed=true。
//
// 判据故意放宽（不要求长度字段 ≤ 已读字节数），因为一次 Read 可能只拿到半个包。
func GuessKey(data []byte, current byte) (key byte, changed bool, ok bool) {
	n := min(16, len(data))
	if n < 4 {
		return current, false, false
	}
	if looksLikeFrameHead(Xor(data[:n], current)) {
		return current, false, true
	}
	for k := 0; k < 256; k++ {
		b := byte(k)
		if b == current {
			continue
		}
		if looksLikeFrameHead(Xor(data[:n], b)) {
			return b, true, true
		}
	}
	return current, false, false
}

// checkFrameTotal 给测试用：判断一次是否把整个包吃完了
func checkFrameTotal(plain []byte) error {
	if len(plain) < 4 {
		return errors.New("太短")
	}
	var total int
	switch {
	case plain[0] == magicShort0 && plain[1] == magicShort1:
		total = int(plain[2])
	case plain[0] == magicLong0 && plain[1] == magicLong1:
		total = int(binary.LittleEndian.Uint16(plain[2:4]))
	default:
		return errors.New("没有魔数")
	}
	if total != len(plain) {
		return fmt.Errorf("长度字段 %d 与实际 %d 不符", total, len(plain))
	}
	return nil
}
