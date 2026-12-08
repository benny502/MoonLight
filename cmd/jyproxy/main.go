// jyproxy：客户端 ↔ 服务端 的透传代理，逐帧记录双向流量。
//
// 用法：
//
//	jyproxy -listen 127.0.0.1:6733 -target 127.0.0.1:6731 -log relay.log
//
// 客户端连到 -listen，代理连到 -target。纯转发，不修改任何字节。
// 帧格式 F4 44 <len:u16le> <cmd> <payload>，整帧逐字节 XOR（0x9F 或 0x91），
// 日志里会自动试这两个密钥并打印解码后的 cmd/长度/payload。
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var connSeq int64

func main() {
	listen := flag.String("listen", "127.0.0.1:6733", "监听地址（客户端连这里）")
	target := flag.String("target", "127.0.0.1:6731", "真实服务端地址")
	logPath := flag.String("log", "relay.log", "日志文件")
	raw := flag.Bool("raw", false, "同时打印每个 TCP 读的原始字节（调试用）")
	flag.Parse()

	f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开日志失败: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	lg := log.New(io.MultiWriter(os.Stdout, f), "", log.LstdFlags|log.Lmicroseconds)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		lg.Fatalf("监听 %s 失败: %v", *listen, err)
	}
	lg.Printf("=== jyproxy 就绪：%s → %s（日志 %s）===", *listen, *target, *logPath)

	for {
		c, err := ln.Accept()
		if err != nil {
			lg.Printf("accept: %v", err)
			continue
		}
		go handle(c, *target, lg, *raw)
	}
}

func handle(client net.Conn, target string, lg *log.Logger, raw bool) {
	id := atomic.AddInt64(&connSeq, 1)
	defer client.Close()

	up, err := net.Dial("tcp", target)
	if err != nil {
		lg.Printf("[#%d] 连 %s 失败: %v", id, target, err)
		return
	}
	defer up.Close()

	lg.Printf("[#%d] 新连接 %s → %s", id, client.RemoteAddr(), target)

	var wg sync.WaitGroup
	wg.Add(2)
	go pump(&wg, id, "C→S", client, up, lg, raw)
	go pump(&wg, id, "S→C", up, client, lg, raw)
	wg.Wait()
	lg.Printf("[#%d] 连接结束", id)
}

// pump 单向转发 + 逐帧解析。
func pump(wg *sync.WaitGroup, id int64, dir string, src, dst net.Conn, lg *log.Logger, raw bool) {
	defer wg.Done()

	buf := make([]byte, 0, 64*1024)
	tmp := make([]byte, 32*1024)
	var total int64

	for {
		n, rerr := src.Read(tmp)
		if n > 0 {
			total += int64(n)
			if raw {
				lg.Printf("[#%d] %s RAW(%d) %s", id, dir, n, hex.EncodeToString(tmp[:n]))
			}
			buf = append(buf, tmp[:n]...)
			buf = drain(id, dir, buf, lg)
		}
		if n > 0 {
			if _, werr := dst.Write(tmp[:n]); werr != nil {
				lg.Printf("[#%d] %s 写入对端失败: %v", id, dir, werr)
				return
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				lg.Printf("[#%d] %s 读取结束: %v（共 %d 字节）", id, dir, rerr, total)
			} else {
				lg.Printf("[#%d] %s 对端关闭（共 %d 字节）", id, dir, total)
			}
			return
		}
	}
}

// drain 从缓冲里切出完整帧并打印；返回剩余字节。
func drain(id int64, dir string, b []byte, lg *log.Logger) []byte {
	for len(b) >= 4 {
		key, ln, cmd, hdr, ok := tryFrame(b)
		if !ok {
			// 不是帧头：保留最后 3 字节（可能是半帧），其余按“未识别”打印
			if len(b) > 3 {
				lg.Printf("[#%d] %s ?? 未识别 %d 字节: %s", id, dir, len(b)-3, hex.EncodeToString(b[:min(len(b)-3, 64)]))
				b = b[len(b)-3:]
			}
			return b
		}
		if len(b) < ln {
			return b // 半帧，等更多数据
		}
		frame := b[:ln]
		plain := xor(frame, key)
		payload := plain[hdr:]
		lg.Printf("[#%d] %s %-5s len=%-4d key=0x%02X payload(%d)=%s%s",
			id, dir, fmt.Sprintf("cmd=0x%02X", cmd), ln, key, len(payload),
			hex.EncodeToString(payload), asciiHint(payload))
		b = b[ln:]
	}
	return b
}

// tryFrame 认出下一帧，返回密钥、整帧长度、命令字与**包头长度**（载荷起点）。
//
// 两种帧并存（见 internal/jyproto/proto.go）：
//
//	短帧  F4 44 <len:u8>  <cmd> <payload>   len = 整帧长（含包头），>= 4
//	长帧  F5 B3 <len:u16le> <cmd> <payload> len = 整帧长（含包头），>= 5
//
// 两个魔数不同（F4 44 / F5 B3），所以不会混淆，不需要猜是哪种。
//
// 密钥不再写死 0x9F/0x91：客户端登录后会自行换键（实测 0x9F → 0x94），
// 官服开局用的也可能是别的值，这里直接暴力试 256 个单字节值。
func tryFrame(b []byte) (key byte, ln int, cmd byte, hdr int, ok bool) {
	if len(b) < 4 {
		return 0, 0, 0, 0, false
	}
	for i := 0; i < 256; i++ {
		k := byte(i)
		if b[0]^k != 0xF4 || b[1]^k != 0x44 {
			if b[0]^k != 0xF5 || b[1]^k != 0xB3 {
				continue
			}
			// 长帧
			if len(b) < 5 {
				return 0, 0, 0, 0, false
			}
			total := int(b[2]^k) | int(b[3]^k)<<8
			if total >= 5 && total <= 0x4000 {
				return k, total, b[4] ^ k, 5, true
			}
			continue
		}
		// 短帧
		total := int(b[2] ^ k)
		if total >= 4 {
			return k, total, b[3] ^ k, 4, true
		}
	}
	return 0, 0, 0, 0, false
}

func xor(b []byte, k byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[i] = b[i] ^ k
	}
	return out
}

// asciiHint 把可打印的 GBK/ASCII 片段摘出来，方便肉眼看。
func asciiHint(p []byte) string {
	var sb strings.Builder
	start := -1
	for i, c := range p {
		printable := c >= 0x20 && c != 0x7F
		if printable {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start >= 3 {
			sb.WriteString("  |")
			sb.WriteString(string(p[start:i]))
			sb.WriteString("|")
		}
		start = -1
	}
	if start >= 0 && len(p)-start >= 3 {
		sb.WriteString("  |")
		sb.WriteString(string(p[start:]))
		sb.WriteString("|")
	}
	return sb.String()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var _ = time.Now
