# jyserver-go · Go 服务端

> **入口文档在 [`../../README.md`](../../README.md)**（进度 / 跑法 / 文档地图）。
> 本文只讲**代码结构与实现约定**，给要改代码的人看。
>
> 旧版 README（含已被删除的「场景剧本回放」等实验开关说明）归档在
> [`../../archive/jyserver-go-README-历史版.md`](../../archive/jyserver-go-README-历史版.md)。

## 目录

```
jyserver-go/
├── cmd/jyserver/            服务端主程序（构建产物 jyserver.exe）
│   ├── config/config.ini    全部可调参数
│   ├── data/                15 张表（14 张静态表 + 刷怪表.csv：本服自建怪物分布）
│   └── *.go                 见下表
├── cmd/jyrelay/             抓包中继（双向解码：S→C 帧 + C→S 上行 `F6 11`）
├── internal/jyproto/        分帧、异或、Big5、0x1E 解析与构造
├── internal/jydata/         CSV 表解析
├── internal/jyevents/       事件脚本引擎
└── internal/jystore/        SQLite 存档
```

## cmd/jyserver 文件职责

| 文件 | 职责 |
|---|---|
| `main.go` | 启动、监听、连接生命周期、**命令分发表 `setup.handlers`**、日志 |
| `handlers.go` | `0x01` 登录、`0x19` 进游戏、`0x6B` 点 NPC/对话、`0x5E` 消点… |
| `attrsend.go` | `0x1E` 打补丁（名字/金钱/位置）、`0x7B` 构造 |
| `vitals.go` / `regen.go` | 精气神内力+饱食饮水记账、定时恢复、饥饿 |
| `itemuse.go` | `0x0B` 吃药（含回声帧）+ `药品.csv` 效果 |
| `rest.go` | `0x57` 客栈三步（询价/开始/结算） |
| `battle.go` | 战斗后半段：`0xD8` 气血 ack、`0xDA` 建战斗、`0xDF` 结算（`settleBattleBatch`）；**`0xD7` 私服不回包**（文档 55 §12） |
| `battle_scene.go` | 战斗前半段（文档 55）：`0x30` 进战斗三连、`0xE3` → `0xD5` 造怪名册、`0xD4` 攻击 ack（单/双怪场严格 1:1）、`0xF9`/`0xE5` 离场四连；`0x6F` 同图不换图 |
| `battle_motion.go` | 战斗格坐标（**文档 55 §14**）：`S→C 0xD4` 尾 2B = 请求 `[4:6]` XOR 本场掩码 K；`battleGridRectFromPool` 求合法矩形、`battleGridAutoMask` 从首条请求自动反推 K 并本场缓存、收到新 `0xD9` 重置；`battle_grid_mask` 可手动固定（默认 `-1`=auto）；`0xD9`/`0xD2`/`0xDB`/`0x83` 静默、`0xEF` 构造；`battle_motion_enabled` 仅控制 ≥3 只怪的额外移动帧，默认 0 |
| `drop.go` | 地面物品、掉落生成、手动/VIP 拾取、`0xC7` 与过滤；`mobForEID` 按 `0xD5` 名册反查怪种 |
| `learn.go` | 消点熟练度模型 |
| `skillsync.go` | `0xAA`(50 槽) / `0x70`(15 槽) 整表下发 |
| `save.go` / `sqlite.go` | 存档：`entered` 守卫、即时落库、位置实时写、登录载入 |
| `shop.go` / `shopcsv.go` | 商人 `0x09` → `0x1B` |
| `tables.go` | 静态表加载与索引；`loadSpawns()` / `parseSpawnCount()` 解析刷怪表（320 行，支持 `*` 通配与 `4-6` 数量区间） |
| `spawn_store.go` | 刷怪表热重载：`atomic.Value` + 2s 轮询 mtime/size，改表存盘即生效，解析失败保留旧表 |
| `spawn_table_test.go` | 刷怪表 5 组单测：实测回放、帮派85+寨类17图公式覆盖、未配置图兜底、三级查找、权重抽取 |
| `servercfg.go` | `config.ini`（含私服 GBK 中文键兼容）；`[battle] spawn_table` 开关 |
| `masters.go` / `mastercsv.go` | 师傅课表、拜师注册 |
| `clicktable.go` / `clickmap.go` | `0x6B` 字段解析与 NPC 对照 |

## 加一条命令

```go
// 1) handlers.go
func handleXxx(c *Conn, args []byte) { ... c.send(0x7B, payload) }

// 2) main.go 的 setup.handlers 里注册
cmdXxx: handleXxx,
```

- 处理器签名是 `func(c *Conn, args []byte)`（`Handler`，`handlers.go:873`），**没有返回值**，错误自己记日志。
- 下行一律 `c.send(cmd, args)`：它负责组帧、按 `c.keyOut` 异或，并在**客户端没有该命令处理函数**时打一次警告
  （`jyproto.S2CHasHandler`）——这是排查「发了包但客户端无反应」的第一入口。
- 上行未知命令会落到默认分支打「未实现 cmd=0xNN（N 字节）」，但 `main.go` 的
  `C->S cmd=0xNN len=N args=…` 流水行**带完整参数**，定案新命令先看它（零成本，不用抓私服）。
- 抓私服包时 `jyrelay` 现在双向都记：上行是 `F6 11 <seq> + (frame ^ t)`、`t = seq ^ key`
  （文档 49 §1），`upDecoder` 会从帧魔数反推掩码，日志/JSONL 直接给 `cmd` 与 `payload`；
  旧版只解下行，`packets.jsonl` 里没有一条 C→S。

## 实现约定

1. **数值真值优先，不猜**：拿不到判据就别写（上限类 `0x7B` attr id 至今故意不发）。
2. 中文一律 `jyproto.SanitizeForBig5` 后再进包。
3. 客户端**本地扣精不上报**，所以精气神必须是「服务端记账 + `0x7B` 绝对值覆盖」；
   **吃药 / 过夜的 `0x7B` 一律全发，不能用 `vChanged` 守**（私服满值吃药也发三条，
   见文档 49 §2 的 2026-11-29 复测补充）。
4. **吃药按 `药品.csv` 的回复量做相对回复**：`当前值 + 回复量 → clamp(上限) → 0x7B`，
   不是整包刷满。当前值由 `spendVitals` 统一扣（移动 `0x06` / 消点 `0x5E` / 攻击 `0xD8`），
   扣精规则未实测，所以 `config.ini [vitals]` 的 `cost_*` 默认全 0；
   `start_jing/qi/shen` 是登录时的调试覆盖（0=不干预存档），可把精压到低于上限验证回复量。
5. 存档键：武学 `player_kv(kind='skill', key=武功id, val=等级)`，熟练度在 `kind='attr'` 的 `熟练度_<id>`；
   精气神在 `vit.*`。**必须走同一个事务**。
6. 写存档前必须 `c.entered`（收到 `0x19` 才置位），否则登录到一半断线会把存档清空（文档 50）。
7. 新增机制就写一份 `逆向分析-5x-*-定案.md`，并在根 `README.md` §5 加一行。
8. **未定案的上行命令只做「解析 + 记账 + 日志」，不虚构回包**：原则不变。
   `equip.go`（灯笼 `0x61`）在 2026-11-29 私服抓包后才定案并回包——确认帧是
   **`0x6E` + 上行 3 字节原样回声**（文档 51 §1.5），`equip_reply_mode` 默认 `6e`；
   `echo`（回 `0x61`）已被实测证伪。登录回填也已定案（§1.6）：私服把 16 槽表放在
   1965 字节 `0x1E` 的 `i=930+s*2`，但**本项目下发的 1413 字节模板是另一套布局，
   偏移不通用、全包搜不到装备表**，所以改用同一张表的 `0x6E` 通道逐槽补发
   （`equip_login_resend=on`）。**不要照抄私服偏移去改 `0x1E`。**
   13:47 Go 服实机日志又把取消包定案为 `<slot> 00 00`（仍回 `0x6E` 原样回声），
   短包不是取消包（文档 51 §1.7）。14:12 收尾（§1.8）：**槽号不绑定装备位置，
   不要按 `武学系数.csv` 做槽位校验**；**`s2c_6e` 槽位上界 14，槽 15 及越界槽
   只落库、不回任何确认帧**（回帧会让客户端抛异常）。灯笼链路至此全部定案、实机验收通过。
9. **消点提升上限（`0x15/0x17/0x19/0x1C`）已于 2026-11-29 17:44 抓包定案**（文档 48 §1.3）：
   私服把「修炼内功」的效果挪到了消点 —— 消 `8006 基本內功` 时 `0x68` 之后连发 4 帧
   **单 attr** `0x7B`（每帧 6 字节），每升 1 级 +400/+400/+400/+5，只抬上限不补当前值，
   没升级也重发；消 `3921 蔣家心法` 一帧上限都没有。私服因此对 `0x62` 零回包 ——
   但**官服会回**（2026-12-02 抓包，文档 64），Go 服已按官服实现 `neigong.go`。
   Go 服走 `[learn] learn_cap_sync=relative`，
   因为 1413 模板基线 260/108/308/1 与私服 210/2000/210/1 不同；`absolute` 才设私服数值。
   ⚠️ 上限帧（逐帧单 attr）与 `sendVitals`（一帧六项当前值）是两种形态，别合并成一帧。
   独立速查手册：**文档 52**（私服广播/文本频道构造）、**文档 53**（`0x7B` 全字段与触发时机）。
10. **升级阈值不是官服的**（2026-12-02 21:25，文档 65）：官服 8006 基本内功 7→8 级实测
    只扣 **415** 熟练度，`skillNeedExp` 的 `(级+1)³×系数` 给 2560（差 6.17 倍）。
    同组样本还正面验证了「精耗 7/点按点计」和「熟练度 = 投点×悟性/2 累计」。
    只有这一个升级点，**默认公式不动**，新增 `[learn] learn_need_pct=100`（百分比缩放）；
    要贴合那份样本可设 16（阈值 409、余 138，官服 415/132），但它是全局缩放，
    会连带改所有武学，先按文档 65 §4 抓「投 1 点直到升级」的样本再决定。
    修炼内功（`neigong.go`）已按官服五帧实现：`0x76` 首值 = 内力上限÷5（两样本 30→6、40→8），
    次值语义未定、发 0。

## 编译与测试

```
set TMP=D:/tmpgo
set TEMP=D:/tmpgo
set GOCACHE=D:/tmpgo/cache
set GOPROXY=https://goproxy.cn,direct
set GOFLAGS=-modcacherw
go build -o jyserver.exe .\cmd\jyserver\
go build -o jyrelay.exe .\cmd\jyrelay\
go test ./... -count=1
```

> C 盘常年 0 空间，`TMP/TEMP/GOCACHE` 必须指到 D 盘，否则编译会报各种莫名其妙的空间错误。
> 编译前先 `tasklist | findstr jyserver`，进程没退干净会导致 exe 写不进去。

## 运行

```
.\jyserver.exe                 :: 默认 6732
.\jyserver.exe -port 6731      :: 登录器(登录器内部 loginp.exe -1)走 6731 时用
```

目录里只保留三个运行产物：`jyserver.exe`（服务端）、`jyrelay.exe`（抓包中继）、
`jypos.exe`（改位置/救卡死，`_re/launcher/server-launcher.ps1` 会调它）。
其余 `cmd/*` 都是实验工具，需要时 `go build` 现编，不要把产物堆在这里；
日志、抓包 jsonl 跑完就删，原始证据统一放 `../_cap-archive/`。

参数只有 `-port` / `-bind` / `-v` / `-config`，**其余全部在 `config.ini`**（解释见根 README §3）。
