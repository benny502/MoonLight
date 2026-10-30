package main

// 场景剧本：登录成功后按顺序（可选按原始时间轴）回放的一串原始包。
//
// 文件格式：每行一个完整的十六进制包，可选在行尾用 `@<毫秒>` 指定回放时刻。
// `#` 开头为注释，空行忽略。
//
//	# cmd=0x40  85 字节  @1200ms
//	F5 B3 55 00 40 00 B4 C4 ...  @1200
//
// 没写 `@` 的包按「和上一个包同一时刻」处理。
// 加载时会校验每个包的包头与长度字段，不合法直接报错并给出行号。

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"jyserver/internal/jyproto"
)

// ScenePacket 是剧本里的一个包
type ScenePacket struct {
	Raw  []byte // 明文帧（含包头）
	AtMS int    // 相对剧本开始的毫秒偏移
}

// SceneScript 是一串待回放的包
type SceneScript struct {
	Packets []ScenePacket
	Source  string
	SpanMS  int // 整个剧本的时间跨度
}

// LoadSceneScript 从文本文件加载剧本
func LoadSceneScript(path string) (*SceneScript, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	s := &SceneScript{Source: path}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	lineNo := 0
	lastMS := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, "#"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		atMS := -1
		if i := strings.LastIndex(line, "@"); i >= 0 {
			if v, e := strconv.Atoi(strings.TrimSpace(line[i+1:])); e == nil {
				atMS = v
				line = strings.TrimSpace(line[:i])
			}
		}
		raw := strings.NewReplacer(" ", "", "\t", "", "-", "", "【", "", "】", "").Replace(line)
		raw = strings.TrimPrefix(raw, "0x")
		raw = strings.TrimPrefix(raw, "0X")
		if len(raw)%2 != 0 {
			return nil, fmt.Errorf("第 %d 行十六进制位数为奇数", lineNo)
		}
		b, err := hex.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行解析失败: %v", lineNo, err)
		}
		if err := validateFrame(b); err != nil {
			return nil, fmt.Errorf("第 %d 行不是合法包: %v", lineNo, err)
		}
		if atMS < 0 {
			atMS = lastMS
		}
		lastMS = atMS
		s.Packets = append(s.Packets, ScenePacket{Raw: b, AtMS: atMS})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if n := len(s.Packets); n > 0 {
		s.SpanMS = s.Packets[n-1].AtMS
	}
	return s, nil
}

// validateFrame 检查包头与长度字段
func validateFrame(b []byte) error {
	if len(b) < 4 {
		return fmt.Errorf("太短（%d 字节）", len(b))
	}
	switch {
	case b[0] == 0xF4 && b[1] == 0x44:
		if int(b[2]) != len(b) {
			return fmt.Errorf("短包长度字段 %d 与实际 %d 不符", b[2], len(b))
		}
	case b[0] == 0xF5 && b[1] == 0xB3:
		if len(b) < 5 {
			return fmt.Errorf("长包头不完整")
		}
		total := int(b[2]) | int(b[3])<<8
		if total != len(b) {
			return fmt.Errorf("长包长度字段 %d 与实际 %d 不符", total, len(b))
		}
	default:
		return fmt.Errorf("包头不是 F4 44 / F5 B3")
	}
	return nil
}

func cmdOf(b []byte) byte {
	if b[0] == 0xF4 {
		return b[3]
	}
	return b[4]
}

// CmdList 返回前 max 个包的摘要
func (s *SceneScript) CmdList(max int) string {
	if max <= 0 || max > len(s.Packets) {
		max = len(s.Packets)
	}
	var parts []string
	for _, p := range s.Packets[:max] {
		parts = append(parts, fmt.Sprintf("0x%02X(%d)", cmdOf(p.Raw), len(p.Raw)))
	}
	if len(s.Packets) > max {
		parts = append(parts, fmt.Sprintf("…共 %d 个", len(s.Packets)))
	}
	return strings.Join(parts, " ")
}

// sendScene 按剧本回放。剧本带时间戳（SpanMS>0）就按原始时间轴，否则全速发。
// 我们自己要发角色数据时，跳过剧本里的 0x1E（避免发两遍）。
func (c *Conn) sendScene(s *SceneScript) {
	start := time.Now()
	sent, skipped := 0, 0
	for _, p := range s.Packets {
		cmd := cmdOf(p.Raw)
		if cmd == cmdCharData && setup.sendCharData {
			skipped++
			continue
		}
		if s.SpanMS > 0 {
			target := start.Add(time.Duration(p.AtMS) * time.Millisecond)
			if d := time.Until(target); d > 0 {
				time.Sleep(d)
			}
		}
		// 最小包间隔：客户端处理不过来会直接断开（实测 2 秒灌 1345 包会被掐）
		if sceneMinDelayMS > 0 {
			time.Sleep(time.Duration(sceneMinDelayMS) * time.Millisecond)
		}
		frame := jyproto.Xor(p.Raw, c.keyOut)
		c.mu.Lock()
		_, err := c.sock.Write(frame)
		c.mu.Unlock()
		if err != nil {
			c.log.Printf("[#%d] 剧本第 %d 个包（cmd=0x%02X）发送失败: %v",
				c.id, sent+skipped+1, cmd, err)
			return
		}
		sent++
	}
	c.log.Printf("[#%d] 剧本回放完成：%s，%d 个包（跳过 %d 个 0x1E），跨度 %.1f 秒",
		c.id, s.Source, sent, skipped, float64(s.SpanMS)/1000)
}
