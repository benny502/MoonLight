package main

// JY Online 最小服务端
//
// 用法：
//   jyserver.exe                    # 监听 6732，日志写 jyserver.log
//   jyserver.exe -port 6731         # 端口 = 6732 + 客户端参数（loginp.exe -1 → 6731）
//   jyserver.exe -v                 # 额外打印原始密文/明文十六进制（并临时开 debug 日志）
//
// 客户端连过来时：
//   登录器(双).exe  ->  maina\loginp.exe -1  ->  端口 = 6732 + (-1) = 6731
//
// 除 -port / -bind / -v / -config 之外没有任何开关：数据文件、存档、日志位置都是固定的，
// 见下面的常量区与 dataDir()。数据文件放在 data/ 下：
//
//	商人.csv          商店 id → 商品列表
//	师傅.csv          师傅 id → 武功清单（级数/代码）
//	masters_tech.tsv  师傅的坐标/事件号/主编号
//	事件.csv          事件表（地图 + 事件 id → 效果）
//
// 日志按 [DEBUG] / [INFO] / [ERROR] 分级：协议收发与帧字段是 DEBUG，
// 业务事件是 INFO，失败与警告是 ERROR。级别写在 config.ini 的
// [log] log_level=debug/info/error（默认 info）；要看 `C->S cmd=..` /
// `S->C cmd=..` 流水把它改成 debug（心跳按 200 条汇总）。

import (
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jyserver/internal/jyevents"
	"jyserver/internal/jyproto"
	"jyserver/internal/jystore"
)

// ---------- 固定配置 ----------
//
// 这些值原来是命令行开关，现已写死；改行为请改这里，不要再加实验用开关。
const (
	serverKey     = 0x9F   // 初始异或密钥（收发双向）
	moneyDefault  = 100000 // 服务端记账基准（与 0x1E 下发的金钱一致）
	menuPoorID    = 12     // 金钱 <300 时的「不满足页」npcId
	admitDialogID = 2      // 拜师付款确认页的对话 id（「要學武不難…300 兩」，选项 [1,2]）
	admitOKID     = 2      // 付款后「武學之道」页的对话 id
	// studyPoints 是「存档里没有学习点数时」的兜底初值。
	// D0 实测（2026-11-26，私服测试角色）：0x68 回执剩余点数
	// 第一组 0xAFC7=44999、第二组 0xAFC6=44998，各消 1 点，倒推基线 0xAFC8=45000，
	// 与 DB study_count=45000 完全一致 → 学习点数就是 study_count，每消 1 点减 1，存 evState.Attrs。
	studyPoints = 45000
	// 0x68 回执末 2 字节曾按「常量 0xDB92」处理（D0 两组实测都是 0xDB92，
	// 官服样本是 0xFD），现已更正：它是**当前精**。
	// D0 那两次消点时角色精正好 56210 = 0xDB92，官服那一次 253 = 0xFD，
	// 两者都是「当时的精」，不是协议常量 —— 硬发 0xDB92 会把面板精顶到 56210。
	// 现在改为发 c.vSnapshot().Jing，见 handleLearn5E。
	// ack82Entity 已删除：D0 实测 0x82 前 4 字节 = 账号 jyid，
	// 旧常量是官服另一次登录的账号，不是协议常量。账号未知时发 0。
	eventMapDefault = 0 // 0x6B 包里没带地图时的查事件兜底地图 id

	// 拜师隐藏事件：地图 2824 的 @8=4 就是「跟蒋从良拜师」。
	// 原来由 -admit-alias 提供，现已写死（客户端 @8 与私服事件表不同源，只能实测）。
	admitMapID  = 2824  // 武馆所在地图
	admitHidden = 4     // 客户端事件编号 @8
	admitMaster = 39023 // 蒋从良在 师傅.csv 里的 ItemID

	logFileName = "jyserver.log" // 日志文件（固定）
	saveDirName = "saves"        // 存档目录（固定）
	dbFileName  = "jy.db"        // 存档库（固定，saves/jy.db）
	dataDirName = "data"         // 数据目录（固定）

	shopCSVName   = "商人.csv"
	masterCSVName = "师傅.csv"
	mastersName   = "masters_tech.tsv"
	eventsCSVName = "事件.csv"
)

// ---------- 日志 ----------

// LogLevel 是日志级别。数值越大越严重，低于当前阈值的日志直接丢弃。
type LogLevel int

const (
	LevelDebug LogLevel = iota // 协议收发、帧字段、包长度等调试流水
	LevelInfo                  // 业务事件、启动摘要、结算结果
	LevelError                 // 失败、异常、警告
)

func (l LogLevel) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelError:
		return "ERROR"
	default:
		return "?"
	}
}

// parseLogLevel 接受 debug/info/error（大小写不敏感），兼容 d/i/e 与 0/1/2。
func parseLogLevel(s string) (LogLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug", "d", "0":
		return LevelDebug, true
	case "info", "i", "1", "":
		return LevelInfo, true
	case "error", "err", "e", "2":
		return LevelError, true
	default:
		return LevelInfo, false
	}
}

// systemLog 供没有 Conn 的后台路径（配置热重载等）使用，由 main 赋值。
// 未赋值时退回标准错误输出，保证测试与早期启动路径也能记日志。
var systemLog *Logger

func systemErrorf(format string, a ...any) {
	if systemLog != nil {
		systemLog.Errorf(format, a...)
		return
	}
	fmt.Fprintf(os.Stderr, "%s [ERROR] %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, a...))
}

func systemInfof(format string, a ...any) {
	if systemLog != nil {
		systemLog.Infof(format, a...)
		return
	}
	fmt.Fprintf(os.Stderr, "%s [INFO] %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, a...))
}

type Logger struct {
	mu    sync.Mutex
	f     *os.File
	v     bool
	level LogLevel
}

func NewLogger(path string, verbose bool) (*Logger, error) {
	l := &Logger{v: verbose, level: LevelInfo}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		l.f = f
	}
	return l, nil
}

// SetLevel 设置输出阈值；-v 会把它降到 LevelDebug。
func (l *Logger) SetLevel(level LogLevel) {
	l.mu.Lock()
	l.level = level
	l.mu.Unlock()
}

func (l *Logger) logf(level LogLevel, format string, a ...any) {
	l.mu.Lock()
	if level < l.level {
		l.mu.Unlock()
		return
	}
	msg := fmt.Sprintf(format, a...)
	line := time.Now().Format("15:04:05.000") + " [" + level.String() + "] " + msg
	fmt.Println(line)
	if l.f != nil {
		fmt.Fprintln(l.f, line)
	}
	l.mu.Unlock()
}

// Debugf 记协议细节：C->S / S->C 帧、字段解析、包长度、心跳汇总。
func (l *Logger) Debugf(format string, a ...any) { l.logf(LevelDebug, format, a...) }

// Infof 记业务事件：登录、换图、战斗结算、装备变更、存档等。
func (l *Logger) Infof(format string, a ...any) { l.logf(LevelInfo, format, a...) }

// Errorf 记失败、异常与警告。
func (l *Logger) Errorf(format string, a ...any) { l.logf(LevelError, format, a...) }

// Printf 等价于 Infof，留作兼容入口。
func (l *Logger) Printf(format string, a ...any) { l.Infof(format, a...) }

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

	mu     sync.Mutex
	authed bool
	// entered 表示已经走到 0x19（登录就绪、存档已载入、0x1E 已下发）。
	// 现在存档由各变更域入口负责，不再依赖这个标志；保留它仅作连接阶段标识。
	entered bool
	account uint32

	lastX, lastY uint16          // 客户端最近一次 0x06 上报的坐标
	lastMap      uint16          // 当前地图（登录/换图时更新）
	charName     []byte          // 本连接实际使用的名字（Big5），用于存档
	charTitle    []byte          // 同上，称号
	evState      *jyevents.State // 事件状态（标记/物品/属性/武学），每连接一份
	lastPosSave  time.Time       // 上次实时落库的时间（节流用）
	closed       bool            // 连接是否已关闭（send 直接失败，后台协程据此退出）

	// 心跳/位置同步类高频包的条数（不逐包打印，每 200 条汇总一行）
	noisyCount int64

	// 0x5D 去重：客户端会把同一个换图请求连发两次（实测间隔 120ms），
	// 两次都回整串落地序列会让客户端重载两次场景（看起来像「闪一下」）。
	last5DAt         time.Time
	last5DMap        uint16
	last5DX, last5DY uint16

	// 0x7D 菜单/对话状态
	uiCloseAt   time.Time // 上次收到「关闭对话框」(0x24 05 02) 的时间
	moneyNow    int       // 服务端自己的金钱账（基准 = moneyDefault）
	moneyInit   bool
	shopID      uint16    // 最近一次 C→S 0x09 打开的商店 id（购买 0x0A 按它的商品表核价）
	newAccount  bool      // 存档里没有角色 → 走建角流程（见 newchar.go）
	last6B      []byte    // 上一条 0x6B 的原始载荷（同载荷重发去重用）
	last6BAt    time.Time // 上一条 0x6B 的时间
	quickMenuAt time.Time // 上次「关框后快速点击」放行的时间（抑制连续补发用）
	dlgStage    int       // 拜师流程：0=无 1=已发菜单 2=已发付款页 3=已完成
	dlgStageAt  time.Time // 进入当前阶段的时间（超时自动复位）
	dlgDoneAt   time.Time // 拜师流程完成的时间（3 秒内屏蔽点击，防自动补发顶掉成功页）
	admitAskAt  time.Time // 上次发「缴付300两」确认对话的时间

	// 战斗与掉落（C1 接入，见 battle.go / drop.go / battle_scene.go）
	battleEids    []uint32          // 旧名册上报路径：C→S 0xDA 上报的敌人 eid 列表
	ground        map[uint16]uint16 // 地面物品：key=x<<8|y → itemID，一格一件
	vipEnabled    bool              // 本角色 VIP 开关（Web 管理端设置，随存档载入）
	vipLevel      int               // 本角色 VIP 等级（0..255）
	vipSecretBook bool              // 自动拾取秘本勾选（官网仅在旧丐帮洞/旧梅庄洞生效；客户端无上行协议，由 Web 端代替）
	vipAuto       bool              // 自动拾取是否开启（等级 >1 初值，C→S 0xC7 可切换）

	// 主动进战斗（文档 55 §8，见 battle_scene.go）。
	// 本场名册由服务端在 0xE3 时用 0xD5 下发并保存在这里，
	// 结算/掉落/清怪长帧一律以它为准（0xDF 载荷里的 eid 是另一套编号）。
	battleActive        bool                     // 是否处于战斗态（0x30 起、0xE5 止）
	battleDefeated      bool                     // 本场血被打到 0：由服务端收尾走战败后续（见 death.go）
	battleLeaveDone     bool                     // 本场离场四连已发（服务端血空主动收尾 / C→S 0xE5，谁先到谁做）
	battleRoster        []battleUnit             // 本场敌方名册（0xD5）
	battleMob           map[uint32]uint32        // 名册 eid → mob_id
	battleEnemyD5Pend   bool                     // 敌方 D5 已延后（等 0xDA 定稿，防先发预置名单再覆盖；0xDB 兜底）
	battleSettled       int                      // 已结算到第几只（支持分批）
	battleSettledEIDs   map[uint32]bool          // 已结算过的敌人 eid（群攻/乱序击杀按 eid 结算，不按名册顺序取）
	battleSurrendered   bool                     // 收到 0xF9 认输 → 离场结果码 02
	battleTargetEid     uint32                   // 0x30 头 4B 的目标 eid（0 = 服务端生成）
	battleHandle        uint16                   // D1 头 2B 战斗句柄（官服按场次递增，客户端在 0xD9/0xD2 原样回传）
	battleFrom6F        bool                     // 0x6F 同图事件触发标记（等 0x30）
	battleMap           uint16                   // 本场战斗的地图（0x30 上报，0 则用 lastMap）
	battleGridPool      [][2]byte                // C→S 0xD9 上报的战斗格坐标池（本场合法矩形）
	battlePlayerGrid    [2]byte                  // 玩家当前战斗格坐标（C→S 0xD3 前 2B），掉落落点用它
	battlePlayerGridSet bool                     // 是否已收到 0xD3 的玩家格坐标
	battleGridMask      byte                     // 本场 0xD4 格坐标 XOR 掩码（§14）
	battleGridMaskSet   bool                     // 本场掩码是否已求出
	battleRandSeed      int32                    // 本场 arandseed（0x30 args[14:18]），算 K 用
	battleRandSeedSet   bool                     // arandseed 是否已拿到（拿到才能套公式）
	battleHP            map[uint32]int32         // 本场各单位**当前**气血（键 = eid；文档 55 §28）
	battleMaxHP         map[uint32]int32         // 本场各单位**最大**气血（扣血不能覆盖它，否则越打越难死）
	battleMotionSeq     uint32                   // 0xD4 位置广播的轮换序号
	battleEnemyHits     map[uint32]enemyHitState // 0xD8 受击者句柄 → 敌人 eid/受击次数（每只独立计数）
	battleHitCursor     int                      // 新句柄按名册顺序轮转分配 eid 的游标

	// 自动练功（见 autopractice.go）：上次进战斗(0x30)或上次成功练功的时间，7 秒防加速基准。
	autoPracticeAt time.Time

	// 玩家最近一次 0xD7 上报的当前招式（见 battle.go / 逆向分析-74 §8.6）。
	// 客户端每击都把「谁用什么招打谁」写进上行包，服务端直接取用，不按武器/灯笼猜。
	//	[0:4] 攻击者 eid  [4] type(02基础/03门派绝技/AE内功)  [6:10] 招式编号=武学ID×100+式序
	battleSkillNo   uint32 // 招式编号，如 801201 = 搏击格斗8012 第1式；0=尚未上报
	battleSkillType byte   // 0xD7[4]，仅 type=02 用于 classic 的基础武功 T/W

	// 状态恢复（见 vitals.go / regen.go）
	vitTickOn bool // 定时器是否已启动（防止重复起协程）
	vitTickN  int  // 定时器累计拍数（只用于日志降噪）
	restKind  int  // 当前休息类型：0=无，1=客栈，2=睡袋（见 rest.go）

	// 游戏时间（见 gametime.go）：0x33 周期广播是否已启动（防重复起协程）
	gameTickOn bool

	// 农夫种地（见 farm.go）：当前种下的种子 + 上次收获时间（防加速）。
	farmSeed        uint16
	farmLastHarvest time.Time
	// farmLoopSeq 每次 0x5C 01（开始锄地）自增，用于判断收获后客户端有没有继续锄地
	// （见 armFarmIdleReset：客户端背包没种子时会静默退出循环，一个包都不发）。
	farmLoopSeq uint32

	// 采集技能（见 gather.go）：伐木/捕鱼/采矿共用的上次采集时间（防加速）。
	collectLastAt time.Time

	// 押镖状态恢复（见 escort.go）：登录后首次落地时重放接镖应答，
	// 把「运镖进行中」重新灌回客户端。只做一次，换图走轻量补发。
	escortResumed bool

	// 存档（见 save.go）：全部按变更域增量写，无定时全量落盘。
}

var connSeq int64

// s2cWarned 记录已经提示过的「客户端不处理」命令字，避免刷屏。
var s2cWarned sync.Map

// noisyCmds 是心跳/位置同步这类高频包：不逐包打印，只计数汇总。
//
// 0xA9 是周期性状态、0xBC/0xBD 是公告广播，其余是位置播报/场景内同步。
var noisyCmds = map[byte]bool{
	0xA9: true,
	0x05: true,
	// 0x32 不是心跳：商店卖出页点「卖出」时客户端就是发它（载荷 N×9 字节物品记录）。
	// 曾把它列进这里导致卖出请求被静默吞掉，界面卡住；见 recycle.go handleSell32。
	0x60: true,
	0x8A: true,
	0xBC: true,
	0xBD: true,
}

// noisyEvery 是心跳/同步包的汇总间隔（条）。
const noisyEvery = 200

// countNoisy 记一个心跳/同步包，每 200 条打一行汇总。
func (c *Conn) countNoisy(cmd byte) {
	n := atomic.AddInt64(&c.noisyCount, 1)
	if n%noisyEvery == 0 {
		c.log.Debugf("[#%d] 心跳/同步包 %d 条（cmd=0x%02X 等）", c.id, n, cmd)
	}
}

// flushNoisy 在连接结束时把不满 200 条的余数补一行（否则短会话看不到汇总）。
func (c *Conn) flushNoisy() {
	n := atomic.SwapInt64(&c.noisyCount, 0)
	if n%noisyEvery == 0 {
		return
	}
	c.log.Debugf("[#%d] 心跳/同步包 %d 条（cmd=0xA9 等）", c.id, n)
}

// s2cSharedButHandled 收集「跳转表里标成 shared、但实测客户端确实会处理」的命令字。
//
// 依据 C1 抓包（逆向分析-44）：0xE4 地面出现、0xE8 地面消失、0xD8 战斗 ack
// 在客户端都有可见行为，走的是共用分支 FUN_00665c50，不是「静默丢弃」。
// 不放进这张表就会在每次掉落时误报一条「客户端没有处理函数」。
// 文档 55 主动进战斗的 5 个同属 S2CShared：0xD1 是 S2CHandler（1780B），
// 0xD4/0xD5/0xDC/0xE6/0xF9 走共用分支，抓包里都有可见行为。
var s2cSharedButHandled = map[byte]bool{
	0xD4: true,
	0xD5: true,
	0xD8: true,
	0xDC: true,
	0xDD: true, // 官服开战帧 14B，客户端处理函数 FUN_00aa5137（文档 55 §12.1）；漏了会误报「无处理函数」
	0xE4: true,
	0xE6: true,
	0xE8: true,
	0xEF: true, // 战斗表现帧：Miss 浮字 / 易筋經绝内浮字（不再由玩家 0xD7 无条件触发）
	0xF9: true,
}

// send 组包并加密后写出。args 不含命令字。
//
// 若该命令字在客户端收包分发器里没有真正的分支（见 internal/jyproto/s2c.go，
// 证据来自 loginp_unpacked.exe 的 256 项跳转表），客户端会静默丢弃这个包 —
// 这里提示一次，省得又陷入"客户端卡住但没有任何报错"的排查。
func (c *Conn) send(cmd byte, args []byte) error {
	return c.sendFrame(cmd, args, false)
}

// sendLong 与 send 相同，但**强制走长包**（F5 B3），不按 249 字节分界自动选。
//
// 只给那些私服明确用长包、且我们想逐字节对齐的场景用（目前只有 0x1B 新物品标记）。
// 客户端分帧器对两种包头都能解析，强制长包纯粹是为了和已验证可用的样本一致。
func (c *Conn) sendLong(cmd byte, args []byte) error {
	return c.sendFrame(cmd, args, true)
}

// sendFrame 是 send / sendLong 的共同实现。forceLong=true 时忽略短包分界。
func (c *Conn) sendFrame(cmd byte, args []byte, forceLong bool) error {
	if c.sock == nil { // 单测里构造的空连接：不组包、不写日志
		return fmt.Errorf("连接未建立")
	}
	if !jyproto.S2CHasHandler(cmd) && !s2cSharedButHandled[cmd] {
		if _, seen := s2cWarned.LoadOrStore(cmd, true); !seen {
			c.log.Infof("[#%d] 注意：客户端对 S2C 0x%02X 没有处理函数（%s），此包会被丢弃",
				c.id, cmd, jyproto.S2CDescribe(cmd))
		}
	}
	frame, err := jyproto.BuildFrameMode(cmd, args, c.keyOut, forceLong)
	if err != nil {
		return err
	}
	if noisyCmds[cmd] {
		c.countNoisy(cmd)
	} else {
		c.log.Debugf("[#%d] S->C cmd=0x%02X len=%d payload=%s",
			c.id, cmd, len(args), jyproto.Hex(args))
	}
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

func (c *Conn) serve() {
	defer func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		c.flushNoisy()
		// 所有状态变更已在各自入口增量落盘，断线不再做全量覆盖。
		c.sock.Close()
		onlineRemove(c) // 从在线表注销，之后不再参与同图广播
		// 掉线时撤销正在进行的交易，否则该账号的交易槽会永久占住，
		// 双方都再也发不起新交易（trade.go）。
		tradeForget(c.account)
		c.log.Infof("[#%d] 连接关闭（%s）", c.id, c.sock.RemoteAddr())
		// 兜底：任何 panic 都只结束这条连接，不能让整个服务端退出
		if r := recover(); r != nil {
			c.log.Infof("[#%d] !! 该连接发生 panic（已隔离，服务端继续运行）: %v", c.id, r)
		}
	}()

	buf := make([]byte, 8192)
	for {
		n, err := c.sock.Read(buf)
		if n > 0 {
			cipher := buf[:n]

			// 兜底：客户端登录后会自行更换收发密钥（初始 0x9F → 登录后换掉）。
			// 换键值由 0x01 应答里那 4 字节决定，应答固定 ⇒ 密钥恒定，
			// 正常情况已在 handleLogin 里由 applyPresetSessionKey 直接切好，
			// 根本走不到这里。只有 config.ini 没配 session_key（=0）
			// 或客户端版本换了导致预设值失效时，才靠这里扫 256 个值跟上。
			if k, changed, ok := jyproto.GuessKey(cipher, c.keyIn); ok && changed {
				// 实证：同一时刻两个方向用的是同一个会话密钥
				//（官服抓包里 C→S 和 S→C 的密钥始终相同），
				// 所以换键后发送方向也必须跟着换，否则客户端收到的是乱码。
				c.log.Infof("[#%d] *** 客户端换密钥：0x%02X → 0x%02X（收发双向都跟随）***",
					c.id, c.keyIn, k)
				c.keyIn = k
				c.keyOut = k
			}

			plain := jyproto.Xor(cipher, c.keyIn)
			if c.log.Verbose() {
				c.log.Debugf("[#%d] 收到 %d 字节  密文=%s", c.id, n, truncHex(cipher, 48))
				c.log.Infof("[#%d]               ^%02X = %s", c.id, c.keyIn, truncHex(plain, 48))
			}
			for _, p := range c.df.Feed(plain) {
				if noisyCmds[p.Cmd] {
					c.countNoisy(p.Cmd)
				} else {
					c.mu.Lock()
					mapNow, x, y := c.lastMap, c.lastX, c.lastY
					c.mu.Unlock()
					c.log.Debugf("[#%d] C->S cmd=0x%02X len=%d args=%s   〔地图 %d (%d,%d)〕",
						c.id, p.Cmd, len(p.Payload), jyproto.Hex(p.Payload), mapNow, x, y)
				}
				c.handle(p)
			}
			if c.df.Bad > 0 {
				c.log.Errorf("[#%d] 警告：垃圾/畸形帧累计 %d 个，丢弃字节 %d", c.id, c.df.Bad, c.df.Dropped)
			}
		}
		if err != nil {
			if err != io.EOF {
				c.log.Errorf("[#%d] 读错误: %v", c.id, err)
			}
			return
		}
	}
}

// ---------- 数据目录 ----------

// dataDir 返回数据目录：先看可执行文件同目录下的 data/，
// 再退回 ./cmd/jyserver/data（仓库内运行）与 ./data。找不到返回 ""。
func dataDir() string {
	var cands []string
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), dataDirName))
	}
	cands = append(cands,
		filepath.Join("cmd", "jyserver", dataDirName),
		dataDirName,
	)
	for _, d := range cands {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	return ""
}

// loadData 从 dir 读全部数据文件，填进 setup。
// 任何一个文件缺失/解析失败都直接报错退出 —— 数据是必需项，不再有「空表兜底」。
func loadData(dir string) error {
	shops, names, err := loadShopCSV(filepath.Join(dir, shopCSVName))
	if err != nil {
		return fmt.Errorf("%s: %w", shopCSVName, err)
	}
	setup.shops, setup.shopNames = shops, names

	masters, err := loadMasters(filepath.Join(dir, mastersName))
	if err != nil {
		return fmt.Errorf("%s: %w", mastersName, err)
	}
	setup.masters = masters

	skills, byMap, err := loadMasterSkills(filepath.Join(dir, masterCSVName))
	if err != nil {
		return fmt.Errorf("%s: %w", masterCSVName, err)
	}
	setup.masterSkills, setup.masterByMap = skills, byMap

	events, err := jyevents.LoadFile(filepath.Join(dir, eventsCSVName))
	if err != nil {
		return fmt.Errorf("%s: %w", eventsCSVName, err)
	}
	setup.events = events

	// S2：其余 10 张静态表（私服 gb18030 原表的 UTF-8 副本）
	tables, err := loadTables(dir)
	if err != nil {
		return fmt.Errorf("静态数据表: %w", err)
	}
	setup.tables = tables

	// 升级阈值实测覆盖表（逆向分析 66）：命中 (武功,等级) 用官服实测值，其余回落公式。
	// 文件缺失/写错都只打日志，不影响启动（回落公式就退回加文档 46 的老行为）。
	if cfg.NeedTableOn {
		rows, err := loadNeedTable(filepath.Join(dir, needCSVName))
		if err != nil {
			fmt.Fprintf(os.Stderr, "警告：%s 读不了（%v），阈值全部按公式算\n", needCSVName, err)
		} else {
			setNeeds(rows)
			startNeedWatcher(dir)
		}
	}
	return nil
}

// ---------- 启动 ----------

// logBuildStamp 把构建对应的 git 提交写进启动日志。
//
// 2026-12-04：曾因为跑了几分钟前的旧 exe，把「0xDA 后不补发 D5 → 敌人不动」
// 当成新问题查了半天，而当前源码早已修好。启动日志带上 revision 后，
// 以后看到异常日志第一件事就能先对版本，不用再靠日志文案猜代码版本。
func logBuildStamp(log *Logger) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return
	}
	rev, dirty, when := "", false, ""
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		case "vcs.time":
			when = s.Value
		}
	}
	if rev == "" {
		log.Infof("  构建 %s（无 VCS 信息）", bi.Main.Version)
		return
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "+dirty"
	}
	log.Infof("  构建 %s  %s", rev, when)
}

func main() {
	port := flag.Int("port", 0, "游戏协议监听端口（0 = 用 config.ini 的 game_port，默认 6732）")
	bind := flag.String("bind", "0.0.0.0", "绑定地址")
	verbose := flag.Bool("v", false, "额外打印原始密文/明文十六进制（同时临时开 debug 日志）")
	configPath := flag.String("config", "", "config.ini 路径（留空则自动查找）")
	flag.Parse()
	gamePort := *port
	if gamePort <= 0 {
		gamePort = cfg.GamePort
	}
	if gamePort <= 0 {
		gamePort = 6732
	}

	// 配置必须在建连之前就绪：vipAuto 的初值取自 cfg.AutoPickup。
	if p := loadServerConfig(configCandidates(*configPath)); p != "" {
		fmt.Fprintf(os.Stderr, "配置：%s（%s）\n", p, describeConfig())
	} else {
		fmt.Fprintf(os.Stderr, "配置：%s\n", describeConfig())
	}

	log, err := NewLogger(logFileName, *verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开日志 %s 失败: %v\n", logFileName, err)
		os.Exit(2)
	}
	defer log.Close()
	systemLog = log

	// 级别来自 config.ini [log] log_level；-v 只临时覆盖成 debug，方便看原始报文。
	level, ok := parseLogLevel(cfg.LogLevel)
	if !ok {
		level = LevelInfo
		fmt.Fprintf(os.Stderr, "config.ini 的 log_level=%q 无效，使用 info（可选 debug/info/error）\n", cfg.LogLevel)
	}
	if *verbose {
		level = LevelDebug
	}
	log.SetLevel(level)
	log.Infof("日志级别：%s", level)

	setup.handlers = map[byte]Handler{
		jyproto.CmdLogin: handleLogin,
		cmdReady:         handleReady,
		cmdPasswd:        handlePasswd,
		cmdAccount:       handleAccount,
		cmdInfo20:        handleInfo20,
		cmdRoll76:        handleRoll76, // 建角页摇属性（回 0x5A，见 newchar.go）
		cmdClick6B:       handleClick6B,
		cmdClick71:       handleClick71,
		cmdDialogDone72:  handleDialogDone72,  // 关闭对话/界面 → 空操作（与私服一致）
		cmdEnvInfo74:     handleEnvInfo74,     // 客户端环境信息上报（61B×2）→ 空操作，别回包
		cmdEnv18:         handleEnv18,         // 客户端版本/环境（13B）→ 空操作，别回包
		cmdSlotFlags2A:   handleSlotFlags2A,   // 槽位开关表（13 对 0/1）→ 空操作，别回包
		cmdInitCount1A:   handleInitCount1A,   // 初始化收尾 u32 计数（4B）→ 空操作，别回包
		cmdClickGround07: handleClickGround07, // 界面收尾坐标上报（7B）→ 空操作，不是位置来源
		cmdLocalIP02:     handleLocalIP02,     // 本机局域网 IP 上报（0xFF+ASCII）→ 空操作
		cmdUI24:          handleUI24,          // 界面开关（05 01 打开 / 05 02 关闭）
		cmdMove06:        handleMove06,        // 移动报点（u16 x,y,…）
		cmdTeleport5D:    handleTeleport5D,    // 换地图请求（地图,x,y）
		cmdFeitian99:     handleFeitian99,     // 飞天行空（22 04 点传送→回B9 / 2D <u32 序号> 落地；开窗选点纯客户端）
		cmdBoundary6F:    handleBoundary6F,    // 走到地图边界换图（地图,x,y）
		cmdEnter08:       handleEnter08,       // 落地/进入地图请求（选传送目的地后发）
		cmdShop09:        handleShop09,        // 请求商品列表
		cmdBuy0A:         handleBuy0A,         // 购买
		cmdSell32:        handleSell32,        // 卖出：官服真帧 N×9B <u32 id><u8 耐久><u32 卖出价>（recycle.go）
		cmdBankMoney21:   handleBankMoney21,   // 钱庄存/取钱：官服 0x21 → 0x26（bank.go）
		cmdBankItem22:    handleBankItem22,    // 钱庄存/取物品：官服 0x22 → 0x27（bank.go）
		cmdBankQuery23:   handleBankQuery23,   // 钱庄查询：官服 0x23 → 0x28（bank.go）
		cmdEscortStart40: handleEscortStart40, // 押镖询问 0x40 → 0x4D（escort.go，官服帧序）
		cmdEscortTake41:  handleEscortTake41,  // 交镖 0x41 → 0x48 + 0x86
		cmdEscortPick43:  handleEscortPick43,  // 接镖 0x43 → 0x4C + 0x86
		cmdLearn5E:       handleLearn5E,       // 消点（向师傅投入学习点数）
		cmdNeigong62:     handleNeigong62,     // 修炼内功（官服五帧回包，文档 64）
		cmdRestReq57:     handleRest57,        // 客栈住店三步握手（03/01/02）
		cmdEquip61:       handleEquip61,       // 武功灯笼：指定使用/切换武功（文档 51，回 0x6E 确认帧）
		// C→S 0x6E 与 S→C 0x6E 上下行同号、语义不同：
		//   下行（equip.go）= 0x61 的 3B 确认帧；上行（minigame.go）= 7B 小游戏上报（月影舞步 / 搏击格斗）。
		cmdMiniGameReport6E: handleMiniGameReport6E,
		// C->S 0x31：客户端场景初始化完成（与 S2C 0x31 同号，实测带本机 IP + 服务器名）
		cmdSceneOK: handleClientInit,
		// C1 战斗/掉落/拾取（逆向分析-42/43/44）
		cmdUnitStateD7:  handleUnitStateD7,  // 单位状态同步 → 真服不回包（文档 55 §12）
		cmdCombatAckD8:  handleAtkReportD8,  // 攻击/结算上报 → 回 0xD8 ack
		cmdBattleInitDA: handleBattleInitDA, // 进战斗：敌人 eid 列表
		cmdKillReportDF: handleKillReportDF, // 攻击/过程上报；结算由服务端血量归零驱动
		cmdDropShowE4:   handlePickupE4,     // 手动拾取（只带坐标）
		cmdVipToggleC7:  handleVipToggleC7,  // 自动拾取开关
		// 主动进战斗 / 战斗场景 / 怪物生成（文档 55，三份真服抓包定案）
		// 注意 0x6F 仍由 handleBoundary6F 处理：同图时改判为「场景事件触发」不发换图帧。
		cmdBattleStart30:  handleBattleStart30,  // 0x30 进战斗 → 0xD1/0x82/0xDC
		cmdBattleRosterE3: handleBattleRosterE3, // 0xE3 要名单 → 0xD5×2
		cmdBattleMiscD3:   handleBattleMiscD3,   // 0xD3 格坐标上报 → 真服不回包
		cmdBattleActD4:    handleBattleActD4,    // 0xD4 攻击 → 6B ack（单/双怪场严格 1:1）
		cmdBattleFleeF9:   handleBattleFleeF9,   // 0xF9 认输 → 01
		cmdBattleLeaveE5:  handleBattleLeaveE5,  // 0xE5 离场 → 四连
		// 站位初始化段（0xE3 之后客户端补发，真服无独立回包；见 battle_motion.go）
		cmdBattleGridD9:  handleBattleGridD9,
		cmdBattleInitD2:  handleBattleInitD2,
		cmdBattleDoneDB:  handleBattleDoneDB,
		cmdStatusQuery82: handleStatusQuery82, // C→S 0x82 状态查询 → 回 0xA1(01)/0xA2（见 status_query.go）
		cmdStatusEnd83:   handleStatusEnd83,   // C→S 0x83 状态结束 → 回 0xA1(03)，真帧已证伪「无回包」
		// 物品装备：0x15 穿 / 0x16 脱（2026-12-07 真帧定案，见 equipment.go）。
		cmdEquipItem15:   handleEquipItem15,
		cmdUnequipItem16: handleUnequipItem16,
		// 使用物品（吃药）：真实命令字 = 0x0B（文档 49，含回声帧）；0x0C/0x0E 仅作兜底保留。
		cmdUseItem0B: handleUseItem,
		cmdUseItem0C: handleUseItem,
		cmdUseItem0E: handleUseItem,
		// 玩家丢弃 / 拾取（2026-12-08，照私服 扔物品.ecode，见 grounddrop.go）。
		// 注意这与 0xE4/0x77/0xE8 的怪物掉落是两套协议。
		cmdDropReq0D:   handleDrop0D,
		cmdPickupReq0F: handlePickup0F,
		// 玩家间交易（2026-12-10，照私服 交易.ecode 的帧格式，结算逻辑重写，见 trade.go）。
		// 四个命令字与私服一致：0x1C 发起 / 0x1E 放物品 / 0x1F 报钱 / 0x1D 确认。
		cmdTradeReq1C:   handleTrade1C,
		cmdTradePut1E:   handleTrade1E,
		cmdTradeMoney1F: handleTrade1F,
		cmdTradeAck1D:   handleTrade1D,
		// 农夫种地（2026-12-10，照私服 农夫程序集.ecode，见 farm.go）。
		// 0x5B 种下 / 0x5C 锄地（01 开始 02 收获）/ 0x5A 停止。
		cmdFarmPlant5B: handleFarm5B,
		cmdFarmHoe5C:   handleFarm5C,
		// 0x5A 由 gather.go 统一分流：13 字节采集技能帧（伐木/捕鱼/采矿）
		// 按子命令处理；5 字节帧仍交 handleFarm5A 做农夫停止。
		cmdFarmStop5A: handleCollect5A,

		// 合成技能（打铁/烧炭/矿类/织布/厨师）：C→S 0x1B，前 2 字节是配方号（见 synth.go）。
		// 与 S→C 0x1B「新物品标记」同号不同方向，互不冲突。
		cmdSynth1B: handleSynth1B,
		// 技能工具上报：客户端使用任一生活技能工具时发 <u32 物品ID><u8 耐久>，服务端只认不处理（见 cmd5F.go）。
		cmdSkillTool5F: handleSkillTool5F,
	}
	// 登录成功的 0x01 应答不再用写死常量：新号/老号两条由 newchar.go 生成。
	setup.replyFail, _ = parseHex("00 00")
	setup.money = moneyDefault
	// 登录换键目标：0 = 自动识别；1..216 任意指定；D9=217 表示 key 0。
	// newchar.go 会按该值反解 0x01 应答前 4 字节，客户端换到的就是它。
	// 见 servercfg.SessionKey / newchar.go 的仿射公式。
	setup.sessionKey = cfg.SessionKey

	dir := dataDir()
	if dir == "" {
		fmt.Fprintf(os.Stderr, "找不到数据目录：需要 %s/（或可执行文件同目录下的 %s/）\n",
			filepath.Join("cmd", "jyserver", dataDirName), dataDirName)
		os.Exit(2)
	}
	if err := loadData(dir); err != nil {
		fmt.Fprintf(os.Stderr, "数据加载失败: %v\n", err)
		os.Exit(2)
	}

	if err := os.MkdirAll(saveDirName, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "建存档目录 %s 失败: %v\n", saveDirName, err)
		os.Exit(2)
	}
	dbPath := filepath.Join(saveDirName, dbFileName)
	st, err := jystore.Open(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开存档库 %s 失败: %v\n", dbPath, err)
		os.Exit(2)
	}
	defer st.Close()
	setup.store = st
	tombLogf = log.Infof
	tombLogErr = log.Errorf
	loadTombstones() // 重启后恢复死亡地点白骨与挂骨物品
	players, _ := st.Count()

	log.Infof("=== JY 服务端启动 ===")
	logBuildStamp(log)
	log.Infof("  监听 %s:%d  初始密钥 0x%02X  记账金钱 %d 两", *bind, gamePort, serverKey, moneyDefault)
	// 登录换键：预设了就直说，配 0 时明确提示走搜索，免得日后看日志的人以为是 bug。
	if setup.sessionKey != 0 {
		log.Infof("  会话密钥 0x%02X（config.ini session_key；0x01 应答后直接切，不搜索）", setup.sessionKey)
	} else {
		log.Infof("  会话密钥 自动识别（config.ini 未配 session_key，每次登录扫 256 个值）")
	}
	if cfg.RecycleEnabled {
		log.Infof("  回收（卖 NPC）开启：每件 +悟性×%d 熟练度，升级 need=L²×%d，上限 %d 级",
			cfg.TradeSkillExpMul, cfg.TradeSkillNeedBase, cfg.TradeSkillMaxLevel)
	} else {
		log.Infof("  回收（卖 NPC）关闭：0x99 23 不处理，交易之道不增长")
	}
	if cfg.CollectEnabled {
		log.Infof("  采集技能（伐木/捕鱼/采矿）开启：0x5A 按子命令分流，采集 +悟性×%d 熟练度，need=L²×%d，间隔 %ds",
			cfg.CollectSkillExpMul, cfg.CollectSkillNeedBase, cfg.CollectMinGap)
	} else {
		log.Infof("  采集技能关闭：0x5A 采集帧不处理（5 字节农夫停止帧仍生效）")
	}
	if cfg.SynthEnabled {
		log.Infof("  合成技能（打铁/铸剑/工匠/烧炭/矿类/织布/裁缝/厨师/猎人）开启：0x1B 前 2 字节配方号，%d 条配方，每次 1 神", len(synthRecipes))
	} else {
		log.Infof("  合成技能关闭：0x1B 不处理")
	}
	log.Infof("  数据 %s：商人 %d 个 / 师傅 %d 位 / 武功 %d 条 / 事件 %d 条",
		dir, len(setup.shops), len(setup.masters), len(setup.masterSkills), setup.events.Len())
	// S2：14/14 表逐表对账（固定顺序，便于人工核对私服原表行数）
	c := setup.tables.Counts()
	log.Infof("  静态表 14/14：装备 %d / 武学系数 %d / MOB %d / 掉落 %d / 药品 %d",
		c["装备数据"], c["武学系数"], c["MOB数据"], c["NPC掉落"], c["药品"])
	log.Infof("              标记 %d / 商城 %d / 答题 %d / 兑换 %d / 防挂验证 %d",
		c["标记"], c["商城"], c["答题"], c["兑换"], c["防挂验证"])
	log.Infof("              飞天行空 %d 个传送目标（官服 0x99 序号表）", c["飞天行空"])
	giftRows, giftItems := 0, 0
	for _, items := range setup.tables.GiftBoxes {
		for _, it := range items {
			giftRows++
			giftItems += it.Count
		}
	}
	log.Infof("              宝盒内容 %d 种 / %d 行（按件展开 %d 件；本服自建，固定内容；随机类另行适配）",
		c["宝盒内容"], giftRows, giftItems)
	log.Infof("              VIP掉落 %d 行（黄金 VIP 山洞秘本/特殊物品，本服自建，概率为工程取值）", c["VIP掉落"])
	log.Infof("              升级阈值实测表 %d 点（[learn] need_table=%v；未命中回落 (级+1)³×系数×%d%%，文档 66）",
		needRowCount(), cfg.NeedTableOn, cfg.LearnNeedPct)
	log.Infof("              敌方名册一律以客户端 0xDA 场景怪 eid 定稿（所有地图统一，无权威图例外）")
	log.Debugf("              开战帧 0xDD 14B（官服）；D1 句柄基数 %d，逐场 +1（官服 20:09 样本句柄 0x17）",
		battleHandleBase)
	log.Infof("              拜师标记载体：0x77 物品入包（付款当场）+ 0x1E 物品区（重登恢复）；itemID=50505，文档72 §34/§35")
	absDB, _ := filepath.Abs(dbPath)
	log.Infof("  存档 %s：现有 %d 个玩家（按变更域增量落盘，无定时兜底）", absDB, players)
	log.Infof("  客户端请用：登录器(双).exe  →  maina\\loginp.exe -%d  →  端口 %d（端口 = 6732 − 参数）",
		6732-gamePort, gamePort)

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *bind, gamePort))
	if err != nil {
		log.Errorf("!! 监听失败: %v", err)
		os.Exit(1)
	}
	log.Infof("  已就绪，等待客户端……")

	// Web 管理工具：与游戏服同进程、同存档、同账号口令。
	// 默认 80 端口，可用 config.ini 的 [web] web_port/web_enabled/web_bind 改。
	if cfg.WebEnabled {
		addr := fmt.Sprintf("%s:%d", cfg.WebBind, cfg.WebPort)
		log.Infof("  %s", describeWebConfig())
		go startWebAdmin(addr)
	} else {
		log.Infof("  %s", describeWebConfig())
	}

	for {
		sock, err := ln.Accept()
		if err != nil {
			log.Errorf("accept 失败: %v", err)
			continue
		}
		id := int(atomic.AddInt64(&connSeq, 1))
		c := &Conn{
			id:      id,
			sock:    sock,
			keyIn:   serverKey,
			keyOut:  serverKey,
			log:     log,
			ground:  map[uint16]uint16{},
			vipAuto: cfg.AutoPickup, // 角色 VIP 等级在 0x01 登录时载入并覆盖该初值
		}
		log.Infof("[#%d] 新连接来自 %s", id, sock.RemoteAddr())
		onlineAdd(c) // 登记进在线表，供同图广播（见 online.go）
		go c.serve()
	}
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

// truncHex 只打印前 n 字节，超长的包不刷屏（-v 用）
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
