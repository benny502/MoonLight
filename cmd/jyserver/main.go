package main

// JY Online 最小服务端
//
// 用法：
//   jyserver.exe -port 6731
//   jyserver.exe -port 6731 -v            # 打印每个包的十六进制
//   jyserver.exe -port 6731 -reply-ok "00 01"
//
// 客户端连过来时：
//   登录器(双).exe  ->  maina\loginp.exe -1  ->  端口 = 6732 + (-1) = 6731
//
// 目前只实现了 cmd=0x01（登录）的解析与校验；其余命令先记录不回复。
// 登录成功时的响应格式还未掌握（只抓到过失败响应 F4 44 06 01 00 00），
// 所以 -reply-ok 可以随时改，等拿到真实成功响应再定。

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

// ---------- 日志 ----------

type Logger struct {
	mu sync.Mutex
	f  *os.File
	v  bool
}

func NewLogger(path string, verbose bool) (*Logger, error) {
	l := &Logger{v: verbose}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		l.f = f
	}
	return l, nil
}

func (l *Logger) Printf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	line := time.Now().Format("15:04:05.000") + " " + msg
	l.mu.Lock()
	fmt.Println(line)
	if l.f != nil {
		fmt.Fprintln(l.f, line)
	}
	l.mu.Unlock()
}

func (l *Logger) Verbose() bool { return l.v }

func (l *Logger) Close() {
	if l.f != nil {
		l.f.Close()
	}
}

// ---------- 连接 ----------

type Conn struct {
	id     int
	sock   net.Conn
	keyIn  byte // 解密客户端发来的数据
	keyOut byte // 加密发给客户端的数据
	df     jyproto.Deframer
	log    *Logger
	rec    *os.File // 可选：把包记录成 JSONL

	mu      sync.Mutex
	authed  bool
	account uint32
	rekeyed bool

	dramaPlayed  bool            // 剧情是否已播过（每连接一次）
	dramaSeqIdx  int             // 「点一次播一组」的下一组下标；-1=未开始
	lastX, lastY uint16          // 客户端最近一次 0x06 上报的坐标
	lastMap      uint16          // 当前地图（登录/换图时更新）
	charName     []byte          // 本连接实际使用的名字（Big5），用于存档
	charTitle    []byte          // 同上，称号
	evState      *jyevents.State // 事件状态（标记/物品/属性/武学），每连接一份
	sceneSent    bool            // NPC 场景是否已下发（-npcs-follow 由首个 0x06 触发）
	lastPosSave  time.Time       // 上次实时落库的时间（节流用）
	closed       bool            // 连接是否已关闭（send 直接失败，后台协程据此退出）

	// 传送门防振荡：官服落点离反向触发门只有 60~80 像素，
	// 精确落在门上会导致客户端每 20ms 发一次反向换图，来回弹。
	lastSceneAt time.Time // 上次下发落地序列的时间
	prevMap     uint16    // 上次落地前所在的地图（用于识别「立刻弹回去」）

	// 0x5D 去重：客户端会把同一个换图请求连发两次（实测间隔 120ms），
	// 两次都回整串落地序列会让客户端重载两次场景（看起来像「闪一下」）。
	last5DAt         time.Time
	last5DMap        uint16
	last5DX, last5DY uint16

	// 两步菜单：点 NPC 先发「0 个选项」的 0x7D（客户端播剧情对话），
	// 等客户端发 0x72（对话结束）再把菜单选项发过去。
	pendingMenuID   uint16
	menuSentAt      time.Time // 上次下发 NPC 菜单的时间（关菜单可能触发一次换图）
	pendingMenuOpts []byte
}

var connSeq int64

// s2cWarned 记录已经提示过的「客户端不处理」命令字，避免刷屏。
var s2cWarned sync.Map

// send 组包并加密后写出。args 不含命令字。
//
// 若该命令字在客户端收包分发器里没有真正的分支（见 internal/jyproto/s2c.go，
// 证据来自 loginp_unpacked.exe 的 256 项跳转表），客户端会静默丢弃这个包 —
// 这里提示一次，省得又陷入"客户端卡住但没有任何报错"的排查。
func (c *Conn) send(cmd byte, args []byte) error {
	if !jyproto.S2CHasHandler(cmd) {
		if _, seen := s2cWarned.LoadOrStore(cmd, true); !seen {
			c.log.Printf("[#%d] 注意：客户端对 S2C 0x%02X 没有处理函数（%s），此包会被丢弃",
				c.id, cmd, jyproto.S2CDescribe(cmd))
		}
	}
	frame, err := jyproto.BuildFrame(cmd, args, c.keyOut)
	if err != nil {
		return err
	}
	// 服务端发出的每个包都打一行（带字段注解），方便和客户端的请求逐条对照。
	// 0x01 双向同号：S→C 是登录响应，不能按「登录请求」解析（否则会把状态字读成账号）。
	if cmd == jyproto.CmdLogin {
		c.log.Printf("[#%d] S->C LOGIN 响应 %d 字节 %s", c.id, len(args), jyproto.Hex(args))
	} else {
		c.log.Printf("[#%d] S->C %s", c.id, jyproto.Describe(cmd, args))
	}
	c.record("S2C", cmd, args)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("连接已关闭")
	}
	_, err = c.sock.Write(frame)
	return err
}

// isClosed 报告连接是否已关闭。
func (c *Conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// record 把包写进 JSONL，便于事后分析
func (c *Conn) record(dir string, cmd byte, args []byte) {
	if c.rec == nil {
		return
	}
	rec := map[string]any{
		"t":    time.Now().Format(time.RFC3339Nano),
		"conn": c.id,
		"dir":  dir,
		"cmd":  cmd,
		"args": hex.EncodeToString(args),
		"desc": jyproto.Describe(cmd, args),
	}
	if b, err := json.Marshal(rec); err == nil {
		c.mu.Lock()
		c.rec.Write(append(b, '\n'))
		c.mu.Unlock()
	}
}

func (c *Conn) serve() {
	defer func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.persist() // 断线存档（多用户：一人一份文件）
		c.sock.Close()
		c.log.Printf("[#%d] 连接关闭（%s）", c.id, c.sock.RemoteAddr())
		// 兜底：任何 panic 都只结束这条连接，不能让整个服务端退出
		if r := recover(); r != nil {
			c.log.Printf("[#%d] !! 该连接发生 panic（已隔离，服务端继续运行）: %v", c.id, r)
		}
	}()

	buf := make([]byte, 8192)
	for {
		n, err := c.sock.Read(buf)
		if n > 0 {
			cipher := buf[:n]

			// 客户端登录后会自行更换发送密钥（实测 0x9F → 0x94）。
			// 密钥只有 1 字节，暴力试 256 个值就能跟上。
			if k, changed, ok := jyproto.GuessKey(cipher, c.keyIn); ok && changed {
				// 实证：同一时刻两个方向用的是同一个会话密钥
				//（官服抓包里 C→S 和 S→C 的密钥始终相同），
				// 所以换键后发送方向也必须跟着换，否则客户端收到的是乱码。
				c.log.Printf("[#%d] *** 客户端换密钥：0x%02X → 0x%02X（收发双向都跟随）***",
					c.id, c.keyIn, k)
				c.keyIn = k
				c.keyOut = k
			}

			plain := jyproto.Xor(cipher, c.keyIn)
			if c.log.Verbose() {
				c.log.Printf("[#%d] 收到 %d 字节  密文=%s", c.id, n, truncHex(cipher, 48))
				c.log.Printf("[#%d]               ^%02X = %s", c.id, c.keyIn, truncHex(plain, 48))
			}
			for _, p := range c.df.Feed(plain) {
				c.mu.Lock()
				cm, cx, cy := c.lastMap, c.lastX, c.lastY
				c.mu.Unlock()
				c.log.Printf("[#%d] C->S %s   〔服务端记录：地图 %d (%d,%d)〕",
					c.id, jyproto.Describe(p.Cmd, p.Payload), cm, cx, cy)
				c.record("C2S", p.Cmd, p.Payload)
				c.handle(p)
			}
			if c.df.Bad > 0 {
				c.log.Printf("[#%d] 警告：垃圾/畸形帧累计 %d 个，丢弃字节 %d", c.id, c.df.Bad, c.df.Dropped)
			}
		}
		if err != nil {
			if err != io.EOF {
				c.log.Printf("[#%d] 读错误: %v", c.id, err)
			}
			return
		}
	}
}

// ---------- 启动 ----------

var sceneMinDelayMS int

// parseIDList 解析 "147124,230460" 这种逗号分隔的 id 列表。
func parseIDList(s string) []uint32 {
	var out []uint32
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if v, err := strconv.ParseUint(part, 0, 32); err == nil && v != 0 {
			out = append(out, uint32(v))
		}
	}
	return out
}

// channelDesc 描述剧情走哪条文本通道。
func channelDesc(with14, withA9 bool) string {
	switch {
	case with14 && withA9:
		return "0x14+0xA9（注意：0xA9 会触发「報名失敗」弹窗）"
	case with14:
		return "仅 0x14（系统讯息/公告）"
	case withA9:
		return "仅 0xA9（会弹「報名失敗」，仅供实验）"
	default:
		return "无（不会显示）"
	}
}

func main() {
	port := flag.Int("port", 6731, "监听端口")
	bind := flag.String("bind", "0.0.0.0", "绑定地址")
	keyStr := flag.String("key", "0x9F", "初始异或密钥（双向）")
	logPath := flag.String("log", "jyserver.log", "日志文件，空字符串表示不写文件")
	recordPath := flag.String("record", "", "把收到的包记录到 JSONL 文件")
	replyOK := flag.String("reply-ok",
		"010000000008D0A1C0EEB7C9B5B608C0FDCEDED0E9B7A200000000000000",
		"登录成功时 cmd=0x01 的参数（十六进制）。默认值来自实证：\n"+
			"[u32 1][u8 0][u8 长度][GBK \"小李飞刀\"][u8 长度][GBK \"例无虚发\"][7×00]")
	replyFail := flag.String("reply-fail", "00 00", "登录失败时 cmd=0x01 的参数（十六进制）")
	sendChar := flag.Bool("char", true, "登录成功后下发 cmd=0x1E 角色数据包")
	charName := flag.String("char-name", "", "角色名（空则用模板里的）")
	charTitle := flag.String("char-title", "", "称号（空则用模板里的）")
	charNameHex := flag.String("char-name-hex", "", "角色名的 Big5 原始字节（十六进制），优先于 -char-name")
	charTitleHex := flag.String("char-title-hex", "", "称号的 Big5 原始字节（十六进制）")
	sceneFile := flag.String("scene-file", "", "场景剧本文件：登录后按行回放的原始包（十六进制）")
	sceneDelay := flag.Int("scene-delay", 0, "剧本每包之间的最小间隔（毫秒）。客户端处理不过来会直接断开，实测 2 秒灌 1345 包会被掐")
	npcFile := flag.String("npcs", "", "NPC 表文件：服务端据此自己生成 0x40（名册）+ 0x02（坐标），不再依赖抓包")
	npcAt := flag.String("npcs-at", "", "把 NPC 摆到指定坐标附近，格式 \"x,y\"（客户端左下角显示的就是这个坐标）")
	npcsFollow := flag.Bool("npcs-follow", false, "等客户端第一条移动报点(0x06)后，按真实坐标把 NPC 放到玩家身边（推荐）")
	saveDir := flag.String("save-dir", "saves", "按账号存/读独立存档的目录（空=不存档）")
	dbFile := flag.String("db", "", "SQLite 存档（如 saves/jy.db）：实时存位置 + 全量状态；空=用旧的 JSON")
	forwardFrom := flag.Int("forward-from", 0, "额外监听这个端口并转发到 -port（客户端端口是硬编码的，用它兼容）")
	shopFile := flag.String("shop", "", "商人表（商人.csv）：按商店 id 返回商品列表；空=用内置默认目录")
	xymapFile := flag.String("xymap", "", "板块移动表（xymap.tsv）：把 0x5D 的触发点翻译成落点")
	forcePos := flag.Bool("force-pos", false, "登录后额外发一次 0x08，强制把角色放到存档位置（救卡死用）")
	skill70 := flag.Bool("skill70", true, "点师傅后是否发 0x70 更新武学面板（排查时可关掉做对比）")
	money := flag.Int64("money", 100000, "登录时写进 0x1E 的金钱（偏移 0x126，u32）；-1=不改")
	sceneOrder := flag.String("scene-order", "official", "落地序列包顺序：official（89→08→…→31，默认）或 legacy（08→31→…→89）")
	mastersFile := flag.String("masters", "", "师傅表（masters_tech.tsv）：点 NPC 时按坐标匹配师傅并记下武学")
	masterCSV := flag.String("master-csv", "", "师傅会的武功表（师傅.csv）：配合 -masters 决定学哪些武功")
	selfID := flag.String("self-id", "", "玩家自己的实体 id，可逗号分隔多个候选（如 147124,230460）；空=不发送自身")
	charTemplate := flag.String("char-template", "", "原样发送这个文件作为 0x1E 载荷（用于试新布局，如 testdata/char_1e_official.bin）")
	charPos := flag.String("char-pos", "", "改写 0x1E 里的地图/坐标，格式 \"地图,x,y\"（需配合 -char-template）")
	dramaFile := flag.String("drama", "", "剧情树 JSON（_re/out/drama_tree.json）：登录后播放一组原版台词")
	dramaGroup := flag.Int("drama-group", 0, "播放剧情树的第几组（0 = 第一组）")
	dramaDelay := flag.Int("drama-delay", 300, "剧情每句之间的间隔（毫秒）")
	dramaOnly := flag.String("drama-only", "", "只走一条文本通道：14 或 a9；空 = 两条都发（便于分辨哪条在当前客户端有效）")
	dramaAfter := flag.Int("drama-after", 1500, "0x19 之后等多久还没收到客户端 0x31 就兜底播剧情（毫秒）")
	dramaProbe := flag.Bool("drama-probe", false, "探针模式：同一句台词按 0x14 的每个候选子命令（02/05..0C）各发一遍，用来分辨哪个是对话框")
	reply88Flag := flag.String("reply-88", "", "点实体(0x71)后回 0x88 的载荷（十六进制）；空=官服原样 01 00 00 00 00 00")
	reply88ProbeFlag := flag.Bool("reply-88-probe", false, "探针：每点一次实体就换一个 0x88 载荷（探测文本 id 在哪一位）")
	dramaSeqFlag := flag.Int("drama-seq", -1, "点一次实体播下一组原版台词（值=起始组号，-1=关闭）")
	dramaAutoFlag := flag.Int("drama-auto", 0, "登录后自动连播全部剧情，值=每组间隔毫秒（0=关闭）")
	eventsFile := flag.String("events", "", "事件脚本 CSV（事件.csv）：0x6B 点击时查事件、判断该不该触发")
	eventMap := flag.Int("event-map", 0, "查事件用的地图 id（事件表的 key 是 map+eventid）")
	reply6b := flag.String("reply-6b", "", "对 0x6B 点击实体的应答：空=不回，echo=回显，其它=十六进制参数")
	verbose := flag.Bool("v", false, "打印每个包的十六进制")
	flag.Parse()

	key, err := parseByte(*keyStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "密钥解析失败: %v\n", err)
		os.Exit(2)
	}
	okArgs, err := parseHex(*replyOK)
	if err != nil {
		fmt.Fprintf(os.Stderr, "-reply-ok 解析失败: %v\n", err)
		os.Exit(2)
	}
	failArgs, err := parseHex(*replyFail)
	if err != nil {
		fmt.Fprintf(os.Stderr, "-reply-fail 解析失败: %v\n", err)
		os.Exit(2)
	}

	log, err := NewLogger(*logPath, *verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开日志失败: %v\n", err)
		os.Exit(2)
	}
	defer log.Close()

	var rec *os.File
	if *recordPath != "" {
		rec, err = os.OpenFile(*recordPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "打开记录文件失败: %v\n", err)
			os.Exit(2)
		}
		defer rec.Close()
	}

	setup.handlers = map[byte]Handler{
		jyproto.CmdLogin: handleLogin,
		cmdReady:         handleReady,
		cmdPasswd:        handlePasswd,
		cmdAccount:       handleAccount,
		cmdInfo20:        handleInfo20,
		cmdClick6B:       handleClick6B,
		cmdClick71:       handleClick71,
		cmdDialogDone72:  handleDialogDone72, // 关闭对话 → 弹菜单（两步菜单）    // 实测的「点实体」请求
		cmdMove06:        handleMove06,       // 移动报点（u16 x,y,…）
		cmdTeleport5D:    handleTeleport5D,   // 换地图请求（地图,x,y）
		cmdBoundary6F:    handleBoundary6F,   // 走到地图边界换图（地图,x,y）
		cmdEnter08:       handleEnter08,      // 落地/进入地图请求（选传送目的地后发）
		cmdShop09:        handleShop09,       // 请求商品列表
		cmdBuy0A:         handleBuy0A,        // 购买
		// C->S 0x31：客户端场景初始化完成（与 S2C 0x31 同号，实测带本机 IP + 服务器名）
		cmdSceneOK: handleClientInit,
	}
	setup.replyOK = okArgs
	setup.replyFail = failArgs
	reply6B = *reply6b
	reply88 = *reply88Flag
	reply88Probe = *reply88ProbeFlag
	if *charTemplate != "" {
		b, e := os.ReadFile(*charTemplate)
		if e != nil {
			fmt.Fprintf(os.Stderr, "-char-template 读取失败: %v\n", e)
			os.Exit(2)
		}
		setup.rawCharTemplate = b
		log.Printf("  0x1E 将原样发送 %s（%d 字节）", *charTemplate, len(b))
	}
	setup.npcsFollow = *npcsFollow
	setup.saveDir = *saveDir
	if *dbFile != "" {
		st, e := jystore.Open(*dbFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "-db 打开失败: %v\n", e)
			os.Exit(2)
		}
		defer st.Close()
		setup.store = st
		n, _ := st.Count()
		log.Printf("  SQLite 存档 %s：现有 %d 个玩家（位置实时落库，断线存全量）", *dbFile, n)
	}
	setup.forcePos = *forcePos
	setup.sceneOrder = *sceneOrder
	setup.skill70 = *skill70
	if *mastersFile != "" {
		ms, e := loadMasters(*mastersFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "-masters 读取失败: %v\n", e)
			os.Exit(2)
		}
		setup.masters = ms
		if *masterCSV != "" {
			sk, byMap, e2 := loadMasterSkills(*masterCSV)
			if e2 != nil {
				fmt.Fprintf(os.Stderr, "-master-csv 读取失败: %v\n", e2)
				os.Exit(2)
			}
			setup.masterSkills, setup.masterByMap = sk, byMap
			log.Printf("  师傅武功表 %s：%d 位师傅、%d 张地图", *masterCSV, len(sk), len(byMap))
		}
		nMap := map[uint16]int{}
		for _, x := range ms {
			nMap[x.Map]++
		}
		log.Printf("  师傅表 %s：%d 位师傅，分布在 %d 张地图", *mastersFile, len(ms), len(nMap))
	}
	// 防振荡需要 xymap（落点/反向门坐标）。用户命令里经常忘记写 -xymap，
	// 于是自动在常见相对路径里找一个，找到就用并打日志说明。
	if *xymapFile == "" {
		for _, cand := range []string{
			`..\out\jyk\xymap.tsv`,
			`..\..\out\jyk\xymap.tsv`,
			`out\jyk\xymap.tsv`,
		} {
			if _, err := os.Stat(cand); err == nil {
				*xymapFile = cand
				log.Printf("  未指定 -xymap，自动使用 %s（传送门防振荡需要它）", cand)
				break
			}
		}
	}
	if *xymapFile != "" {
		xm, e := loadXYMap(*xymapFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "-xymap 读取失败: %v\n", e)
			os.Exit(2)
		}
		setup.xymap = xm
		log.Printf("  板块移动表 %s：%d 条（过界会落到表里的落点）", *xymapFile, len(xm))
	}
	if *shopFile != "" {
		sh, nm, e := loadShopCSV(*shopFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "-shop 读取失败: %v\n", e)
			os.Exit(2)
		}
		setup.shops, setup.shopNames = sh, nm
		log.Printf("  商人表 %s：%d 个商人（按商店 id 返回各自商品）", *shopFile, len(sh))
	}
	setup.dramaSeq = *dramaSeqFlag
	setup.dramaAuto = *dramaAutoFlag
	if reply88Probe {
		log.Printf("  点实体响应 0x88：**探针模式**，每点一次换一个载荷（共 %d 个候选）", len(probe88))
	} else if reply88 != "" {
		log.Printf("  点实体响应 0x88：固定载荷 %s", reply88)
	} else {
		log.Printf("  点实体响应 0x88：官服原样 01 00 00 00 00 00")
	}
	setup.sendCharData = *sendChar
	setup.charName = *charName
	setup.charTitle = *charTitle
	setup.sceneFile = *sceneFile
	if *sceneFile != "" {
		sc, e := LoadSceneScript(*sceneFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "剧本加载失败: %v\n", e)
			os.Exit(2)
		}
		sceneMinDelayMS = *sceneDelay
		setup.scene = sc
		log.Printf("  剧本 %s：%d 个包", sc.Source, len(sc.Packets))
		log.Printf("    %s", sc.CmdList(24))
		log.Printf("    时间跨度 %.1f 秒", float64(sc.SpanMS)/1000)
	}
	if *npcFile != "" {
		list, e := loadNPCs(*npcFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "NPC 表加载失败: %v\n", e)
			os.Exit(2)
		}
		if *npcAt != "" {
			var e error
			list, e = applyNpcAnchor(list, *npcAt)
			if e != nil {
				fmt.Fprintf(os.Stderr, "-npcs-at 参数错误: %v\n", e)
				os.Exit(2)
			}
			log.Printf("  NPC 位置已按 -npcs-at=%s 均匀铺开", *npcAt)
		}
		if ids := parseIDList(*selfID); len(ids) > 0 {
			list = withSelfEntity(list, ids, *npcAt)
			log.Printf("  已把玩家自身实体候选 %v 加入下发列表（真身出现即命中）", ids)
		}
		setup.npcs = list
		log.Printf("  NPC 表 %s：%d 个实体（服务端自己生成 0x40 + 0x02）", *npcFile, len(list))
	}
	if *dramaFile != "" {
		list, e := loadDrama(*dramaFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "剧情树加载失败: %v\n", e)
			os.Exit(2)
		}
		if _, e := pickGroup(list, *dramaGroup); e != nil {
			fmt.Fprintf(os.Stderr, "剧情树: %v\n", e)
			os.Exit(2)
		}
		setup.drama = list
		setup.dramaGroup = *dramaGroup
		setup.dramaDelay = *dramaDelay
		setup.dramaAfter = *dramaAfter
		setup.dramaProbe = *dramaProbe
		g := list[*dramaGroup]
		switch strings.ToLower(*dramaOnly) {
		case "14":
			setup.dramaWith14 = true
		case "a9":
			setup.dramaWithA9 = true
		default:
			// 默认**只走 0x14**：0xA9 sub=2 已被实测证伪——
			// 客户端把它当成「报名」请求，每发一次就弹一个「報名失敗！」窗口。
			setup.dramaWith14, setup.dramaWithA9 = true, false
		}
		log.Printf("  剧情树 %s：%d 组，登录后播放第 %d 组「%s」（%d 句，通道 %s）",
			*dramaFile, len(list), *dramaGroup, g.Title, len(g.Nodes),
			channelDesc(setup.dramaWith14, setup.dramaWithA9))
	}
	if *eventsFile != "" {
		sc, e := jyevents.LoadFile(*eventsFile)
		if e != nil {
			fmt.Fprintf(os.Stderr, "事件脚本加载失败: %v\n", e)
			os.Exit(2)
		}
		setup.events = sc
		setup.eventMap = *eventMap
		log.Printf("  事件脚本 %s：%d 条（跳过 %d 行），查表地图 id=%d",
			*eventsFile, sc.Len(), sc.Bad(), *eventMap)
	}
	if *charNameHex != "" {
		if b, e := parseHex(*charNameHex); e == nil {
			setup.charName = string(b)
		} else {
			fmt.Fprintf(os.Stderr, "-char-name-hex 解析失败: %v\\n", e)
			os.Exit(2)
		}
	}
	if *charTitleHex != "" {
		if b, e := parseHex(*charTitleHex); e == nil {
			setup.charTitle = string(b)
		} else {
			fmt.Fprintf(os.Stderr, "-char-title-hex 解析失败: %v\\n", e)
			os.Exit(2)
		}
	}

	// 给了 -char-template 又给了名字/外号/坐标，就在模板上按定宽槽打补丁。
	// 三条约束见 internal/jyproto/chardata_patch.go：总长不变、空余补 0、长度字节要改。
	if setup.rawCharTemplate != nil {
		patch := jyproto.CharPatch{}
		// 注意：槽里存的是 **Big5 原始字节**。
		// -char-name-hex 给的已经是 Big5 字节；-char-name 是 UTF-8，
		// 必须先转 Big5，否则客户端按 Big5 解就是乱码（这个坑踩过）。
		if *charNameHex != "" {
			patch.Name = []byte(setup.charName)
		} else if *charName != "" {
			b, e := jyproto.ToBig5(*charName)
			if e != nil {
				fmt.Fprintf(os.Stderr, "-char-name 转 Big5 失败: %v\n", e)
				os.Exit(2)
			}
			patch.Name = b
		}
		if *charTitleHex != "" {
			patch.Title = []byte(setup.charTitle)
		} else if *charTitle != "" {
			b, e := jyproto.ToBig5(*charTitle)
			if e != nil {
				fmt.Fprintf(os.Stderr, "-char-title 转 Big5 失败: %v\n", e)
				os.Exit(2)
			}
			patch.Title = b
		}
		if *charPos != "" {
			parts := strings.Split(*charPos, ",")
			if len(parts) != 3 {
				fmt.Fprintf(os.Stderr, "-char-pos 格式应为 \"地图,x,y\"，例如 4000,4689,1341\n")
				os.Exit(2)
			}
			vals := make([]uint32, 3)
			for i, t := range parts {
				v, e := strconv.ParseUint(strings.TrimSpace(t), 0, 32)
				if e != nil {
					fmt.Fprintf(os.Stderr, "-char-pos 第 %d 项不是整数: %v\\n", i+1, e)
					os.Exit(2)
				}
				vals[i] = uint32(v)
			}
			patch.Map, patch.X, patch.Y = &vals[0], &vals[1], &vals[2]
		}
		if *money >= 0 {
			mv := uint32(*money)
			patch.Money = &mv
		}
		if !patch.Empty() {
			nb, e := jyproto.PatchCharData(setup.rawCharTemplate, patch)
			if e != nil {
				fmt.Fprintf(os.Stderr, "改写 0x1E 模板失败: %v\\n", e)
				os.Exit(2)
			}
			setup.rawCharTemplate = nb
			nm, tt, mp, cx, cy, _ := jyproto.ReadCharSlots(nb)
			log.Printf("  已改写 0x1E：名字=%q 外号=%q 地图=%d 坐标=(%d,%d) 金钱=%d（偏移 0x126）（总长仍 %d 字节）",
				nm, tt, mp, cx, cy, *money, len(nb))
		}
	}

	log.Printf("=== JY 服务端启动 ===")
	log.Printf("  监听 %s:%d  初始密钥 0x%02X", *bind, *port, key)
	log.Printf("  登录成功响应 cmd=0x01 [%s]，失败响应 [%s]", jyproto.Hex(okArgs), jyproto.Hex(failArgs))
	log.Printf("  客户端请用：登录器(双).exe  →  maina\\loginp.exe -1  →  端口 %d", *port)

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *bind, *port))
	if err != nil {
		log.Printf("!! 监听失败: %v", err)
		os.Exit(1)
	}
	if *forwardFrom > 0 && *forwardFrom != *port {
		if fln, e := startPortForward(fmt.Sprintf("%s:%d", *bind, *forwardFrom), *port, log.Printf); e != nil {
			log.Printf("  !! 转发端口 %d 监听失败: %v", *forwardFrom, e)
		} else {
			defer fln.Close()
		}
	}
	log.Printf("  已就绪，等待客户端……")

	for {
		sock, err := ln.Accept()
		if err != nil {
			log.Printf("accept 失败: %v", err)
			continue
		}
		id := int(atomic.AddInt64(&connSeq, 1))
		c := &Conn{
			id:     id,
			sock:   sock,
			keyIn:  key,
			keyOut: key,
			log:    log,
			rec:    rec,
		}
		log.Printf("[#%d] 新连接来自 %s", id, sock.RemoteAddr())
		go c.serve()
	}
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

// truncHex 只打印前 n 字节，超长的包不刷屏
func truncHex(b []byte, n int) string {
	if len(b) <= n {
		return jyproto.Hex(b)
	}
	return jyproto.Hex(b[:n]) + " …(共 " + itoa(len(b)) + " 字节)"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
