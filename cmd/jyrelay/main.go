package main

// JY Online 协议中继 + 记录器
//
// 用途：客户端连一个「空闲端口」，本程序转发到真正的服务端，并把双向流量
//       用我们自己的协议代码解出来记录。**不需要改任何游戏文件。**
//
// 为什么需要它：客户端的端口 = 6732 + 命令行参数数字。
//   loginp.exe -1   -> 6731（游戏默认用这个）
//   loginp.exe -11  -> 6721（用这个，让中继占住 6721 去转发到 6731）
//
// 用法：
//   jyrelay.exe -listen 6721 -target 127.0.0.1:6731
//   jyrelay.exe -listen 6721 -target 127.0.0.1:6731 -v -record packets.jsonl
//
// 然后启动客户端：maina\loginp.exe -11

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jyserver/internal/jyproto"
)

type Logger struct {
	mu sync.Mutex
	f  *os.File
	v  bool
}

func (l *Logger) Printf(format string, a ...any) {
	line := time.Now().Format("15:04:05.000") + " " + fmt.Sprintf(format, a...)
	l.mu.Lock()
	fmt.Println(line)
	if l.f != nil {
		fmt.Fprintln(l.f, line)
	}
	l.mu.Unlock()
}

func (l *Logger) Verbose() bool { return l.v }

// direction 表示一条连接上的一个方向
type direction struct {
	name  string   // "C->S" / "S->C"
	scene *os.File // 可选：把 S->C 的明文帧写成场景剧本
	key   byte
	df    jyproto.Deframer
	up    *upDecoder // 非 nil 表示这是 C->S 方向，走上行帧解码
	recv  *os.File   // 可选 JSONL
	log   *Logger
	conn  int
	n     int // 本方向已读字节数
}

// record 把一条已解出的包写进 JSONL。
func (d *direction) record(p jyproto.Packet, key byte, desc string, extra map[string]any) {
	if d.recv == nil {
		return
	}
	rec := map[string]any{
		"t":    time.Now().Format(time.RFC3339Nano),
		"conn": d.conn,
		"dir":  d.name,
		"key":  key,
		"cmd":  p.Cmd,
		"raw":  hex.EncodeToString(p.Payload),
		"desc": desc,
	}
	for k, v := range extra {
		rec[k] = v
	}
	if b, err := json.Marshal(rec); err == nil {
		d.recv.Write(append(b, '\n'))
	}
}

func (d *direction) onData(buf []byte) {
	if d.log.Verbose() {
		d.log.Printf("[#%d %s] %d 字节  密文=%s", d.conn, d.name, len(buf), jyproto.Hex(buf))
	}
	// 上行（C->S）：F6 11 <seq> + (frame ^ t)，掩码随 seq 变，必须单独解。
	// 密钥由每包魔数反推，不依赖下行换钥同步，所以这里不调用 GuessKey。
	if d.up != nil {
		for _, p := range d.up.Feed(buf) {
			desc := fmt.Sprintf("cmd=0x%02X payload=%s", p.Cmd, jyproto.Hex(p.Payload))
			d.log.Printf("[#%d %s] seq=0x%02X key=0x%02X %s", d.conn, d.name, p.Seq, p.Key, desc)
			d.record(p.Packet, p.Key, desc, map[string]any{"seq": p.Seq})
		}
		if d.up.Bad > 0 {
			d.log.Printf("[#%d %s] 警告：上行畸形帧 %d 个，丢弃 %d 字节",
				d.conn, d.name, d.up.Bad, d.up.Dropped)
		}
		d.n += len(buf)
		return
	}

	// 下行（S->C）：先确认密钥还对不对；不对就暴力试出来（单字节，256 个值）
	if k, changed, ok := jyproto.GuessKey(buf, d.key); ok && changed {
		d.log.Printf("[#%d %s] *** 检测到密钥变化：0x%02X → 0x%02X ***", d.conn, d.name, d.key, k)
		d.key = k
	}

	plain := jyproto.Xor(buf, d.key)
	if d.log.Verbose() {
		d.log.Printf("[#%d %s]          ^%02X = %s", d.conn, d.name, d.key, jyproto.Hex(plain))
	}
	for _, p := range d.df.Feed(plain) {
		desc := jyproto.Describe(p.Cmd, p.Payload)
		d.log.Printf("[#%d %s] %s", d.conn, d.name, desc)
		if p.Cmd == jyproto.CmdRekey {
			d.log.Printf("[#%d %s] !! 收到换键包，后续密钥可能变化（已开启自动识别）", d.conn, d.name)
		}
		// 把 S->C 的原始明文帧直接写成场景剧本
		if d.scene != nil && len(p.Raw) > 0 {
			cmd := p.Cmd
			if !(skipSceneCmd(cmd)) {
				fmt.Fprintf(d.scene, "# cmd=0x%02X  %d 字节\n%s\n\n",
					cmd, len(p.Raw), jyproto.Hex(p.Raw))
				d.scene.Sync()
			}
		}
		d.record(p, d.key, desc, nil)
	}
	if d.df.Bad > 0 {
		d.log.Printf("[#%d %s] 警告：畸形帧 %d 个，丢弃 %d 字节",
			d.conn, d.name, d.df.Bad, d.df.Dropped)
	}
	d.n += len(buf)
}

// pump 从一个连接读到另一个，同时解码记录
func pump(dst, src net.Conn, d *direction) {
	defer func() {
		dst.Close()
		src.Close()
	}()
	buf := make([]byte, 8192)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			d.onData(buf[:n])
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				d.log.Printf("[#%d %s] 读错误: %v", d.conn, d.name, err)
			}
			return
		}
	}
}

var connSeq int64

func main() {
	listen := flag.Int("listen", 6721, "本机监听端口（客户端连这个）")
	target := flag.String("target", "127.0.0.1:6731", "真正的服务端地址")
	bind := flag.String("bind", "0.0.0.0", "绑定地址")
	keyStr := flag.String("key", "0x9F", "初始异或密钥（双向）")
	logPath := flag.String("log", "jyrelay.log", "日志文件，空字符串表示不写文件")
	recordPath := flag.String("record", "", "把包记录成 JSONL 文件")
	dialTO := flag.Int("dial-timeout", 10, "连接真正服务端的超时（秒）；跨国/慢服可以调大")
	sceneOut := flag.String("scene-out", "", "把 S->C 的包直接写成场景剧本文件（给小服务端用）")
	sceneKeep1E := flag.Bool("scene-keep-1e", false, "剧本里保留 0x1E（默认跳过）")
	verbose := flag.Bool("v", true, "打印密文与明文十六进制")
	flag.Parse()

	key, err := parseByte(*keyStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "密钥解析失败: %v\n", err)
		os.Exit(2)
	}

	log := &Logger{v: *verbose}
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "打开日志失败: %v\n", err)
			os.Exit(2)
		}
		defer f.Close()
		log.f = f
	}

	var rec *os.File
	if *recordPath != "" {
		rec, err = os.OpenFile(*recordPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "打开记录文件失败: %v\n", err)
			os.Exit(2)
		}
		defer rec.Close()
	}

	var sceneF *os.File
	if *sceneOut != "" {
		sceneF, err = os.OpenFile(*sceneOut, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "打开剧本文件失败: %v\\n", err)
			os.Exit(2)
		}
		defer sceneF.Close()
		sceneSkip1E = !*sceneKeep1E
		fmt.Fprintf(sceneF, "# 由 jyrelay 自动生成\n# 服务端 -> 客户端的原始包（明文）\n\n")
	}

	log.Printf("=== JY 中继启动 ===")
	log.Printf("  监听 %s:%d  →  转发到 %s", *bind, *listen, *target)
	log.Printf("  初始密钥 0x%02X", key)

	// 启动时探一次上游
	up, err := net.DialTimeout("tcp", *target, time.Duration(*dialTO)*time.Second)
	if err != nil {
		log.Printf("  [!!] 连不上服务端 %s: %v", *target, err)
		log.Printf("  [!!] 检查服务端是否在跑；中继仍会继续监听")
	} else {
		up.Close()
		log.Printf("  [OK] 服务端 %s 可达", *target)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *bind, *listen))
	if err != nil {
		log.Printf("!! 监听失败: %v", err)
		os.Exit(1)
	}
	log.Printf("  已就绪。")
	if n := 6732 - *listen; n > 0 && n < 100 {
		log.Printf("  客户端请用：maina\\loginp.exe -%d  （端口 = 6732 - %d = %d）", n, n, *listen)
	} else {
		log.Printf("  客户端端口 = 6732 + 参数；本中继监听 %d，请自行算好参数", *listen)
	}

	for {
		cli, err := ln.Accept()
		if err != nil {
			log.Printf("accept 失败: %v", err)
			continue
		}
		id := int(atomic.AddInt64(&connSeq, 1))
		srv, err := net.DialTimeout("tcp", *target, time.Duration(*dialTO)*time.Second)
		if err != nil {
			log.Printf("[#%d] 连不上服务端 %s: %v", id, *target, err)
			cli.Close()
			continue
		}
		log.Printf("[#%d] 新连接 %s → %s", id, cli.RemoteAddr(), *target)

		c2s := &direction{name: "C->S", key: key, log: log, conn: id, recv: rec, up: &upDecoder{}}
		s2c := &direction{name: "S->C", key: key, log: log, conn: id, recv: rec, scene: sceneF}
		go pump(srv, cli, c2s)
		go pump(cli, srv, s2c)
	}
}

// sceneSkip1E 为 true 时，剧本里不写 0x1E（角色数据由小服务端自己构造）
var sceneSkip1E = true

// skipSceneCmd 判断某个命令字是否不该写进剧本
func skipSceneCmd(cmd byte) bool {
	if cmd == 0x01 { // 登录响应，jyserver 自己会发
		return true
	}
	if cmd == 0x1E && sceneSkip1E {
		return true
	}
	return false
}

func parseByte(s string) (byte, error) {
	v, err := parseHex(s)
	if err != nil {
		return 0, err
	}
	if len(v) != 1 {
		return 0, fmt.Errorf("需要恰好 1 字节，得到 %d", len(v))
	}
	return v[0], nil
}

func parseHex(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "0x")
	s = strings.TrimPrefix(s, "0X")
	if s == "" {
		return nil, nil
	}
	s = strings.NewReplacer(" ", "", "\t", "", "-", "").Replace(s)
	if len(s)%2 != 0 {
		s = "0" + s
	}
	return hex.DecodeString(s)
}
