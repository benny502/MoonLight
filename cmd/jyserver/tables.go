package main

// S2 · 私服 14 张数据表接入。
//
// 原 4 张（商人/师傅/masters_tech/事件）由 main.go:loadData 加载；
// 本文件负责其余 10 张 gb18030 表的 UTF-8 副本（s2_convert_tables.py 生成）。
// 加载失败直接报错退出，与现有「数据是必需项」策略一致。
//
// 列一律**按表头名称**取，不再按下标：
//   - 中间插一列不会让后面全部错位
//   - 解析失败带「文件:行号:列名」汇总报出来，不再静默变 0
// 重名列（MOB 的「预留」×3、防挂验证的「等级」×3）用 nth 方法按出现次序取。
// 表头带 BOM 的在 openTable 里统一去掉。
//
// 装备表八项人物属性是增减量，原表含负数减益，必须用 i32() 有符号读取；
// 其余无符号列若出现负数，直接当解析错误报出，不再静默吞成 0。

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"jyserver/internal/jydata"
)

// 10 张新表的文件名（与私服 data/ 同名，本仓库为 UTF-8 副本）。
const (
	equipCSVName     = "装备数据.csv"
	skillCSVName     = "武学系数.csv"
	mobCSVName       = "MOB数据.csv"
	dropCSVName      = "NPC掉落.csv"
	medicineCSVName  = "药品.csv"
	markCSVName      = "标记.csv"
	mallCSVName      = "商城.csv"
	quizCSVName      = "答题.csv"
	exchangeCSVName  = "兑换.csv"
	anticheatCSVName = "防挂验证.csv"
	spawnCSVName     = "刷怪表.csv"  // 本服自建（原版无表可抄，见逆向分析 62）
	giftBoxCSVName   = "宝盒内容.csv" // 本服自建：固定内容宝盒，替代私服 89 个 itemID 硬编码分支
	feitianCSVName   = "飞天行空.csv" // 从客户端 cityportals.dat 导出，序号 1-based（官服 0x99 真帧定案）
)

func readRows(path string) ([][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("空表")
	}
	// 私服原表是 gb18030；若误把原表放进 data/ 会在这里给出明确提示。
	if !utf8.ValidString(rows[0][0]) {
		return nil, fmt.Errorf("不是 UTF-8（请先运行 s2_convert_tables.py 生成副本）")
	}
	return rows, nil
}

func cell(row []string, i int) string {
	if i < 0 || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

// isHeader 判断是否表头行（第一列非数字）。
func isHeader(row []string) bool {
	if len(row) == 0 {
		return true
	}
	s := cell(row, 0)
	return s == "" || (s[0] != '-' && (s[0] < '0' || s[0] > '9'))
}

// ─────────────────────────────────────────────────────────────
// 按列名取值
//
// 解析错误不立刻返回（否则每张表只能报第一个错），而是累计到 table.errs，
// 加载结束时由 finish() 一次报出最多 20 条。启动期仍会 fail-fast。

type csvTable struct {
	file    string
	rows    [][]string
	cols    map[string]int   // 列名 → 首列出下标
	allCols map[string][]int // 列名 → 全部出现下标（重名列）
	missing map[string]bool  // 缺列只报一次，不按行刷屏
	errs    []string
}

type csvRow struct {
	t    *csvTable
	data []string
	line int // CSV 行号，含表头，从 1 起
}

func openTable(path string) (*csvTable, error) {
	rows, err := readRows(path)
	if err != nil {
		return nil, err
	}
	t := &csvTable{
		file:    filepath.Base(path),
		rows:    rows,
		cols:    map[string]int{},
		allCols: map[string][]int{},
		missing: map[string]bool{},
	}
	hdr := append([]string(nil), rows[0]...)
	if len(hdr) > 0 {
		hdr[0] = strings.TrimPrefix(hdr[0], "\ufeff")
	}
	for i, name := range hdr {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := t.cols[name]; !ok {
			t.cols[name] = i
		}
		t.allCols[name] = append(t.allCols[name], i)
	}
	return t, nil
}

func (t *csvTable) row(i int) csvRow { return csvRow{t: t, data: t.rows[i], line: i + 1} }

func (t *csvTable) bad(line int, col, format string, a ...any) {
	t.errs = append(t.errs, fmt.Sprintf("%s:%d 列%q: %s", t.file, line, col,
		fmt.Sprintf(format, a...)))
}

// finish 在整张表加载完后调用：有解析错误就全报出来，没数据行也报错。
func (t *csvTable) finish(n int) error {
	if len(t.errs) > 0 {
		shown := t.errs
		if len(shown) > 20 {
			shown = shown[:20]
		}
		return fmt.Errorf("%s 有 %d 处解析错误（前 %d 条）：\n  %s",
			t.file, len(t.errs), len(shown), strings.Join(shown, "\n  "))
	}
	if n == 0 {
		return fmt.Errorf("%s 没解析出有效行", t.file)
	}
	return nil
}

// index 返回列名对应的下标；重名列取第 nth 次出现（0 起）。
func (r csvRow) index(name string, nth int) int {
	all := r.t.allCols[name]
	if len(all) == 0 {
		if !r.t.missing[name] {
			r.t.missing[name] = true
			r.t.bad(r.line, name, "表里没有这一列（表头：%s）", strings.Join(r.t.rows[0], " | "))
		}
		return -1
	}
	if nth < 0 || nth >= len(all) {
		r.t.bad(r.line, name, "重名列只有 %d 个，取第 %d 个越界", len(all), nth+1)
		return -1
	}
	return all[nth]
}

func (r csvRow) rawAt(name string, nth int) string {
	i := r.index(name, nth)
	if i < 0 || i >= len(r.data) {
		return ""
	}
	return r.data[i]
}

func (r csvRow) raw(name string) string { return r.rawAt(name, 0) }
func (r csvRow) str(name string) string { return strings.TrimSpace(r.raw(name)) }
func (r csvRow) strNth(name string, nth int) string {
	return strings.TrimSpace(r.rawAt(name, nth))
}

// empty 在表里是合法值（可选字段），直接当 0，不报错。
func (r csvRow) number(name string, nth int, bits int, signed bool) int64 {
	s := r.rawAt(name, nth)
	if strings.TrimSpace(s) == "" {
		return 0
	}
	if signed {
		v, err := strconv.ParseInt(strings.TrimSpace(s), 10, bits)
		if err != nil {
			r.t.bad(r.line, name, "不是合法整数: %q", s)
			return 0
		}
		return v
	}
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, bits)
	if err != nil {
		// 负数出现在无符号列里一律报错。装备的八项人物属性已改用 i32()
		// 有符号读取，走不到这里，不会被原表的负数减益误伤。
		r.t.bad(r.line, name, "不是合法非负整数: %q", s)
		return 0
	}
	return int64(v)
}

func (r csvRow) u32(name string) uint32 { return uint32(r.number(name, 0, 32, false)) }
func (r csvRow) i32(name string) int32  { return int32(r.number(name, 0, 32, true)) }
func (r csvRow) u32nth(name string, n int) uint32 {
	return uint32(r.number(name, n, 32, false))
}
func (r csvRow) f64(name string) float64 {
	s := r.raw(name)
	if strings.TrimSpace(s) == "" {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		r.t.bad(r.line, name, "不是合法浮点数: %q", s)
		return 0
	}
	return v
}

// ─────────────────────────────────────────────────────────────
// 各表加载器

func loadEquip(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 24 {
			continue
		}
		e := &jydata.Equipment{
			ItemID: r.u32("itemID"), Type1: r.u32("itemtype1"), Type2: r.u32("itemtype2"),
			Name: r.str("itenae"), Weight: r.f64("weight"), SpecialType: r.u32("specialtype"),
			EffectiveValue: r.u32("effectivevalue"), Attack: r.u32("攻击"), Defense: r.u32("防御"),
			Durability: r.u32("耐久"), Price: r.u32("价格"), Bleed: r.i32("流血"),
			Strength: r.i32("臂力"), Courage: r.i32("胆识"), Comprehension: r.i32("悟性"),
			Fortune: r.i32("富源"), Constancy: r.i32("定力"), Agility: r.i32("机敏"),
			Constitution: r.i32("根骨"), Commodity: r.u32("商品"), Broadcast: r.u32("是否广播"),
			Trade: r.u32("交易"), Escort: r.u32("托镖"), Store: r.u32("存放"),
		}
		if e.ItemID != 0 {
			t.Equipment[e.ItemID] = e
			n++
		}
	}
	return tab.finish(n)
}

func loadSkills(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 19 {
			continue
		}
		s := &jydata.SkillCoef{
			ID: r.u32("ID"), Type: r.u32("武学类型"), BaseSchool: r.u32("基本系别"),
			Name: r.str("武学名称"), GBKName: r.str("GBK"), EquipPos: r.str("装备位置"),
			School: r.str("门派"), MaxLevel: r.u32("最大等级"), Attr: r.str("属性"),
			Gender: r.u32("性别"), Proficiency: r.f64("熟练度"), Attack: r.u32("攻"),
			Defense: r.u32("防"), UseEffect: r.str("使用效果"), PassiveEffect: r.str("被动效果"),
			MartialMaxLevel: r.u32("武曲最大等级"), Gather: r.u32("集气（16-85）"),
			Crit: r.u32("暴击（10-80）"), Dodge: r.u32("闪避（10-80）"),
		}
		if s.ID != 0 {
			t.Skills[s.ID] = s
			n++
		}
	}
	return tab.finish(n)
}

func loadMobs(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 18 {
			continue
		}
		m := &jydata.Mob{
			ID: r.u32("//mob_id"), Big5Name: r.str("BIG5_NAME"), GBKName: r.str("GBK_NAME"),
			Combat: r.u32("实战"), HP: r.u32("HP"), Attack: r.u32("攻"), Defense: r.u32("防"),
			Dodge: r.u32("回避"), Hit: r.u32("命中"), MoveRange: r.u32("移动距离"),
			Gather: r.u32("聚气速度"), School: r.u32("门派"), SkillID: r.u32("武功ID"),
			Level:        r.u32("等级"),
			Reserved:     [3]string{r.strNth("预留", 0), r.strNth("预留", 1), r.strNth("预留", 2)},
			DeathTrigger: r.str("死亡后触发"),
		}
		if m.ID != 0 {
			t.Mobs[m.ID] = m
			n++
		}
	}
	return tab.finish(n)
}

func loadDrops(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 9 {
			continue
		}
		d := &jydata.Drop{
			ID: r.u32("ID"), Name: r.str("名字"), Rate: r.u32("掉宝率"),
			Slots: [6]uint32{r.u32("A"), r.u32("B"), r.u32("C"),
				r.u32("D"), r.u32("E"), r.u32("F")},
		}
		if d.ID != 0 {
			t.Drops[d.ID] = d
			n++
		}
	}
	return tab.finish(n)
}

func loadMedicine(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 44 {
			continue
		}
		m := &jydata.Medicine{
			ID: r.u32("ID"), Name: r.str("名称"),
			Durability: r.u32("耐久"), Weight: r.u32("重量"), Price: r.u32("价格"),
			Jing: r.i32("精"), MaxJing: r.i32("max精"), Qi: r.i32("气"), MaxQi: r.i32("max气"),
			Shen: r.i32("神"), MaxShen: r.i32("max神"), Nei: r.i32("内"), MaxNei: r.i32("max内"),
			Attack: r.i32("攻击"), PermAttack: r.i32("永久攻"), Defense: r.i32("防御"),
			PermDef: r.i32("永久防"), Fame: r.i32("名声"), Exp: r.i32("历练"),
			SkillProf: r.i32("武功熟练度"), TechProf: r.i32("技能熟练度"),
			Poison: r.i32("毒"), Water: r.i32("饮水"), Food: r.i32("饱食"),
			Study: r.i32("学点"), Combat: r.i32("实战"), Killing: r.i32("杀气"),
			Drunk: r.i32("酒醉"), Deviation: r.i32("走火入魔"), InternalInjury: r.i32("内伤"),
			Bleeding: r.i32("流血"), Confusion: r.i32("混乱"), Paralysis: r.i32("麻痹"),
			QiDisorder: r.i32("气血失调"), LovePoison: r.i32("情花毒"), SnakePoison: r.i32("赤练毒"),
			Strength: r.i32("臂力"), Courage: r.i32("胆识"), Comprehension: r.i32("悟性"),
			Fortune: r.i32("富源"), Constancy: r.i32("定力"), Agility: r.i32("机敏"),
			Constitution: r.i32("根骨"), MaxUse: r.i32("最大用量"),
		}
		if m.ID != 0 {
			t.Medicine[m.ID] = m
			n++
		}
	}
	return tab.finish(n)
}

func loadMarks(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if len(r.data) < 2 || isHeader(r.data) {
			continue
		}
		// ⚠️ 名称的尾空格是协议语义的一部分，不能 TrimSpace。
		// 真帧「得到標記﹕西夏武館標記 」末字节是 0x20（文档72 §25，私服新号首次付费 L3），
		// 客户端按整串匹配本地标记表并翻转对话树；丢了尾空格就认不出，重登仍走付款页。
		// r.str() 会 TrimSpace 整格，所以这里用 r.raw("标记")。
		part := strings.SplitN(r.raw("标记"), ":", 2)
		if len(part) < 2 {
			continue
		}
		idText := strings.TrimSpace(part[0])
		id, e := strconv.ParseUint(idText, 10, 32)
		if e != nil {
			if idText != "" {
				tab.bad(r.line, "标记", "ID 不是合法非负整数: %q", part[0])
			}
			continue
		}
		if id == 0 {
			continue
		}
		m := &jydata.Mark{RowID: r.u32("ID"), ID: uint32(id), Name: part[1]}
		if len(r.data) >= 3 {
			m.Type = r.u32("类型")
		}
		t.Marks[m.ID] = m
		n++
	}
	return tab.finish(n)
}

func loadMall(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 3 {
			continue
		}
		m := &jydata.MallItem{ID: r.u32("ID"), Name: r.str("中文名"), Price: r.u32("价格")}
		if m.ID != 0 {
			t.Mall[m.ID] = m
			n++
		}
	}
	return tab.finish(n)
}

// loadGiftBoxes 加载固定内容宝盒表。
//
// 列：boxID / itemID / count / 备注（备注只给人看，不解析）。
// 同一 boxID 的多行按文件顺序 append —— 下发顺序就是行顺序，
// 这样「先武器后防具」的既有帧序能原样保留（用户实测过顺序）。
// count 允许 >1（逐件发 0x77），缺省或 0 按 1 处理。
func loadGiftBoxes(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 2 {
			continue
		}
		boxID := r.u32("boxID")
		itemID := r.u32("itemID")
		if boxID == 0 || itemID == 0 {
			continue
		}
		count := 1
		if c := r.u32("count"); c > 0 && c < 255 {
			count = int(c)
		}
		if name := r.str("宝盒名称"); name != "" && t.GiftBoxNames[boxID] == "" {
			t.GiftBoxNames[boxID] = name
		}
		t.GiftBoxes[boxID] = append(t.GiftBoxes[boxID], jydata.GiftBoxItem{ItemID: itemID, Count: count})
		n++
	}
	return tab.finish(n)
}

func loadQuizzes(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 3 {
			continue
		}
		q := &jydata.Quiz{ID: r.u32("ID"), Question: r.str("题目"), Answer: r.str("答案")}
		if q.ID != 0 {
			t.Quizzes[q.ID] = q
			n++
		}
	}
	return tab.finish(n)
}

const exchangeDescCol = "中文说明（显示在小外挂里面的，说明什么兑换什么）"

func loadExchanges(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 5 {
			continue
		}
		e := &jydata.Exchange{
			Seq: r.u32("序号"), Need: r.str("需要物品"), Give: r.u32("兑换物品"),
			Desc: r.str(exchangeDescCol), Points: r.u32("商城点数"),
		}
		if e.Seq != 0 {
			t.Exchanges[e.Seq] = e
			n++
		}
	}
	return tab.finish(n)
}

func loadAntiCheats(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) || len(r.data) < 19 {
			continue
		}
		a := &jydata.AntiCheat{
			SkillCode: r.u32("武功代码"),
			Cond:      [3]uint32{r.u32("武学条件1"), r.u32("武学条件2"), r.u32("武学条件3")},
			Level:     [3]uint32{r.u32nth("等级", 0), r.u32nth("等级", 1), r.u32nth("等级", 2)},
			Strength:  r.u32("臂力"), Courage: r.u32("胆识"),
			Comprehension: r.u32("悟性"), Fortune: r.u32("福源"),
			Constancy: r.u32("定力"), Agility: r.u32("机敏"),
			Constitution: r.u32("根骨"), Fame: r.u32("名声"),
			Exp: r.u32("历练"), Combat: r.u32("实战"),
			OnlineTime: r.u32("上线时间"), School: r.u32("门派"),
		}
		if a.SkillCode != 0 {
			t.AntiCheats[a.SkillCode] = a
			n++
		}
	}
	return tab.finish(n)
}

// parseSpawnCount 解析数量列：`6` → 6..6，`4-6` → 4..6，`*`/空 → 1..1。
func parseSpawnCount(s string) (int, int) {
	s = strings.TrimSpace(s)
	if s == "" || s == "*" {
		return 1, 1
	}
	if i := strings.IndexAny(s, "-~"); i > 0 {
		lo, err1 := strconv.Atoi(strings.TrimSpace(s[:i]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(s[i+1:]))
		if err1 == nil && err2 == nil {
			if lo < 1 {
				lo = 1
			}
			if hi < lo {
				hi = lo
			}
			return lo, hi
		}
	}
	if v, err := strconv.Atoi(s); err == nil {
		if v < 1 {
			v = 1
		}
		return v, v
	}
	return 1, 1
}

// loadSpawns 载入「刷怪表.csv」：本服自建的怪物分布。
//
//	地图,点号,怪物ID,数量,权重,备注
//	13000,3,39192,6,1,青牛幫幫眾
//	13000,*,39192,4-6,1,该图任意点号
//	*,*,40011,2,1,兜底
//
// 地图 `*` = 任意图；点号 `*` = 该图任意点号；文件不存在不算错误
// （关掉 spawn_table 时就靠 config 的 spawn_mob_id / spawn_count 兜底）。
func loadSpawns(t *jydata.Tables, path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		// 第一列允许 `*`（任意地图），所以不能用 isHeader（它把非数字首列都当表头）。
		if len(r.data) < 3 || strings.HasPrefix(r.str("//地图"), "//") {
			continue
		}
		mob := r.u32("怪物ID")
		if mob == 0 {
			continue
		}
		// 地图列允许 `*`（任意图），不能走 u32()。
		var mapID uint16
		if m := r.str("//地图"); m != "" && m != "*" {
			v, err := strconv.ParseUint(m, 10, 16)
			if err != nil {
				tab.bad(r.line, "//地图", "不是合法地图 ID: %q", m)
			} else {
				mapID = uint16(v)
			}
		}
		e := &jydata.SpawnEntry{Map: mapID, Point: -1,
			MobID: mob, Weight: 1, Note: r.str("备注")}
		if pt := r.str("点号"); pt != "" && pt != "*" && pt != "-" {
			if v, err := strconv.ParseInt(pt, 10, 64); err == nil {
				e.Point = v
			} else {
				tab.bad(r.line, "点号", "不是合法整数: %q", pt)
			}
		}
		e.CountMin, e.CountMax = parseSpawnCount(r.str("数量"))
		if w := r.str("权重"); w != "" {
			if f, err := strconv.ParseFloat(w, 64); err == nil && f > 0 {
				e.Weight = f
			} else if err != nil {
				tab.bad(r.line, "权重", "不是合法浮点数: %q", w)
			}
		}
		t.Spawns = append(t.Spawns, e)
		n++
	}
	return tab.finish(n)
}

// loadFeitianTargets 加载飞天行空目标表。
//
// 列：序号 / 前缀 / 名称 / 地图 / x / y / 尾字段。后三列里只有「地图/x/y」
// 参与协议；「前缀」「尾字段」语义未定案（尾字段恒等于 序号+1），
// 原样导出仅供排查，不要当分类用。
// 序号必须连续且与客户端 cityportals.dat 的记录顺序一一对应 —— 官服
// `0x99 2D <u32 n>` 只发序号，坐标由服务端查表下发（2026-12-09 真帧）。
func loadFeitianTargets(t *jydata.Tables, path string) error {
	tab, err := openTable(path)
	if err != nil {
		return err
	}
	n := 0
	for i := 1; i < len(tab.rows); i++ {
		r := tab.row(i)
		if isHeader(r.data) {
			continue
		}
		seq := r.u32("序号")
		if seq == 0 {
			continue
		}
		mp := r.u32("地图")
		x := r.u32("x")
		y := r.u32("y")
		if mp == 0 || mp > 0xFFFF || x > 0xFFFF || y > 0xFFFF {
			tab.bad(r.line, "地图/x/y", "超出 u16 范围或地图为 0")
			continue
		}
		if _, dup := t.FeitianTargets[seq]; dup {
			tab.bad(r.line, "序号", "重复序号 %d", seq)
			continue
		}
		t.FeitianTargets[seq] = &jydata.FeitianTarget{
			Seq:   seq,
			Name:  r.str("名称"),
			MapID: uint16(mp),
			X:     uint16(x),
			Y:     uint16(y),
		}
		n++
	}
	return tab.finish(n)
}

// loadTables 依次加载 10 张新表，任一失败即返回错误。
func loadTables(dir string) (*jydata.Tables, error) {
	t := jydata.NewTables()
	jobs := []struct {
		name string
		fn   func(*jydata.Tables, string) error
	}{
		{equipCSVName, loadEquip},
		{skillCSVName, loadSkills},
		{mobCSVName, loadMobs},
		{dropCSVName, loadDrops},
		{medicineCSVName, loadMedicine},
		{markCSVName, loadMarks},
		{mallCSVName, loadMall},
		{quizCSVName, loadQuizzes},
		{exchangeCSVName, loadExchanges},
		{anticheatCSVName, loadAntiCheats},
		{spawnCSVName, loadSpawns},
		{giftBoxCSVName, loadGiftBoxes},
		{feitianCSVName, loadFeitianTargets},
	}
	for _, j := range jobs {
		p := filepath.Join(dir, j.name)
		if err := j.fn(t, p); err != nil {
			return nil, fmt.Errorf("%s: %w", j.name, err)
		}
	}
	return t, nil
}
