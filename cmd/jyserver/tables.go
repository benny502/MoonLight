package main

// S2 · 私服 14 张数据表接入。
//
// 原 4 张（商人/师傅/masters_tech/事件）由 main.go:loadData 加载；
// 本文件负责其余 10 张 gb18030 表的 UTF-8 副本（s2_convert_tables.py 生成）。
// 加载失败直接报错退出，与现有「数据是必需项」策略一致。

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
	spawnCSVName     = "刷怪表.csv" // 本服自建（原版无表可抄，见逆向分析 62）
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

func u32(s string) uint32 {
	v, _ := strconv.ParseUint(s, 10, 32)
	return uint32(v)
}

func i32(s string) int32 {
	v, _ := strconv.ParseInt(s, 10, 32)
	return int32(v)
}

func f64(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// isHeader 判断是否表头行（第一列非数字）。
func isHeader(row []string) bool {
	if len(row) == 0 {
		return true
	}
	s := cell(row, 0)
	return s == "" || (s[0] != '-' && (s[0] < '0' || s[0] > '9'))
}

func loadEquip(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 24 {
			continue
		}
		e := &jydata.Equipment{
			ItemID: u32(cell(row, 0)), Type1: u32(cell(row, 1)), Type2: u32(cell(row, 2)),
			Name: cell(row, 3), Weight: f64(cell(row, 4)), SpecialType: u32(cell(row, 5)),
			EffectiveValue: u32(cell(row, 6)), Attack: u32(cell(row, 7)), Defense: u32(cell(row, 8)),
			Durability: u32(cell(row, 9)), Price: u32(cell(row, 10)), Bleed: u32(cell(row, 11)),
			Strength: u32(cell(row, 12)), Courage: u32(cell(row, 13)), Comprehension: u32(cell(row, 14)),
			Fortune: u32(cell(row, 15)), Constancy: u32(cell(row, 16)), Agility: u32(cell(row, 17)),
			Constitution: u32(cell(row, 18)), Commodity: u32(cell(row, 19)), Broadcast: u32(cell(row, 20)),
			Trade: u32(cell(row, 21)), Escort: u32(cell(row, 22)), Store: u32(cell(row, 23)),
		}
		if e.ItemID != 0 {
			t.Equipment[e.ItemID] = e
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出装备")
	}
	return nil
}

func loadSkills(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 19 {
			continue
		}
		s := &jydata.SkillCoef{
			ID: u32(cell(row, 0)), Type: u32(cell(row, 1)), BaseSchool: u32(cell(row, 2)),
			Name: cell(row, 3), GBKName: cell(row, 4), EquipPos: cell(row, 5), School: cell(row, 6),
			MaxLevel: u32(cell(row, 7)), Attr: cell(row, 8), Gender: u32(cell(row, 9)),
			Proficiency: f64(cell(row, 10)), Attack: u32(cell(row, 11)), Defense: u32(cell(row, 12)),
			UseEffect: cell(row, 13), PassiveEffect: cell(row, 14), MartialMaxLevel: u32(cell(row, 15)),
			Gather: u32(cell(row, 16)), Crit: u32(cell(row, 17)), Dodge: u32(cell(row, 18)),
		}
		if s.ID != 0 {
			t.Skills[s.ID] = s
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出武学系数")
	}
	return nil
}

func loadMobs(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 18 {
			continue
		}
		m := &jydata.Mob{
			ID: u32(cell(row, 0)), Big5Name: cell(row, 1), GBKName: cell(row, 2),
			Combat: u32(cell(row, 3)), HP: u32(cell(row, 4)), Attack: u32(cell(row, 5)),
			Defense: u32(cell(row, 6)), Dodge: u32(cell(row, 7)), Hit: u32(cell(row, 8)),
			MoveRange: u32(cell(row, 9)), Gather: u32(cell(row, 10)), School: u32(cell(row, 11)),
			SkillID: u32(cell(row, 12)), Level: u32(cell(row, 13)),
			Reserved:     [3]string{cell(row, 14), cell(row, 15), cell(row, 16)},
			DeathTrigger: cell(row, 17),
		}
		if m.ID != 0 {
			t.Mobs[m.ID] = m
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出 MOB")
	}
	return nil
}

func loadDrops(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 9 {
			continue
		}
		d := &jydata.Drop{
			ID: u32(cell(row, 0)), Name: cell(row, 1), Rate: u32(cell(row, 8)),
			Slots: [6]uint32{u32(cell(row, 2)), u32(cell(row, 3)), u32(cell(row, 4)),
				u32(cell(row, 5)), u32(cell(row, 6)), u32(cell(row, 7))},
		}
		if d.ID != 0 {
			t.Drops[d.ID] = d
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出掉落")
	}
	return nil
}

func loadMedicine(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 44 {
			continue
		}
		m := &jydata.Medicine{
			ID: u32(cell(row, 0)), Name: cell(row, 1),
			Durability: u32(cell(row, 2)), Weight: u32(cell(row, 3)), Price: u32(cell(row, 4)),
			Jing: i32(cell(row, 5)), MaxJing: i32(cell(row, 6)), Qi: i32(cell(row, 7)), MaxQi: i32(cell(row, 8)),
			Shen: i32(cell(row, 9)), MaxShen: i32(cell(row, 10)), Nei: i32(cell(row, 11)), MaxNei: i32(cell(row, 12)),
			Attack: i32(cell(row, 13)), PermAttack: i32(cell(row, 14)), Defense: i32(cell(row, 15)), PermDef: i32(cell(row, 16)),
			Fame: i32(cell(row, 17)), Exp: i32(cell(row, 18)), SkillProf: i32(cell(row, 19)), TechProf: i32(cell(row, 20)),
			Poison: i32(cell(row, 21)), Water: i32(cell(row, 22)), Food: i32(cell(row, 23)), Study: i32(cell(row, 24)),
			Combat: i32(cell(row, 25)), Killing: i32(cell(row, 26)), Drunk: i32(cell(row, 27)),
			Deviation: i32(cell(row, 28)), InternalInjury: i32(cell(row, 29)), Bleeding: i32(cell(row, 30)),
			Confusion: i32(cell(row, 31)), Paralysis: i32(cell(row, 32)), QiDisorder: i32(cell(row, 33)),
			LovePoison: i32(cell(row, 34)), SnakePoison: i32(cell(row, 35)), Strength: i32(cell(row, 36)),
			Courage: i32(cell(row, 37)), Comprehension: i32(cell(row, 38)), Fortune: i32(cell(row, 39)),
			Constancy: i32(cell(row, 40)), Agility: i32(cell(row, 41)), Constitution: i32(cell(row, 42)),
			MaxUse: i32(cell(row, 43)),
		}
		if m.ID != 0 {
			t.Medicine[m.ID] = m
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出药品")
	}
	return nil
}

func loadMarks(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if len(row) < 2 || isHeader(row) {
			continue
		}
		// ⚠️ 名称的尾空格是协议语义的一部分，不能 TrimSpace。
		// 真帧「得到標記﹕西夏武館標記 」末字节是 0x20（文档72 §25，私服新号首次付费 L3），
		// 客户端按整串匹配本地标记表并翻转对话树；丢了尾空格就认不出，重登仍走付款页。
		// cell() 会 TrimSpace 整格，所以这里直接取 row[1]，只对 id 部分做 trim。
		part := strings.SplitN(row[1], ":", 2)
		if len(part) < 2 || u32(strings.TrimSpace(part[0])) == 0 {
			continue
		}
		m := &jydata.Mark{RowID: u32(cell(row, 0)), ID: u32(strings.TrimSpace(part[0])), Name: part[1]}
		if len(row) >= 3 {
			m.Type = u32(cell(row, 2))
		}
		if m.ID != 0 {
			t.Marks[m.ID] = m
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出标记")
	}
	return nil
}

func loadMall(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 3 {
			continue
		}
		m := &jydata.MallItem{ID: u32(cell(row, 0)), Name: cell(row, 1), Price: u32(cell(row, 2))}
		if m.ID != 0 {
			t.Mall[m.ID] = m
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出商城")
	}
	return nil
}

func loadQuizzes(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 3 {
			continue
		}
		q := &jydata.Quiz{ID: u32(cell(row, 0)), Question: cell(row, 1), Answer: cell(row, 2)}
		if q.ID != 0 {
			t.Quizzes[q.ID] = q
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出答题")
	}
	return nil
}

func loadExchanges(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 5 {
			continue
		}
		e := &jydata.Exchange{
			Seq: u32(cell(row, 0)), Need: cell(row, 1), Give: u32(cell(row, 2)),
			Desc: cell(row, 3), Points: u32(cell(row, 4)),
		}
		if e.Seq != 0 {
			t.Exchanges[e.Seq] = e
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出兑换")
	}
	return nil
}

func loadAntiCheats(t *jydata.Tables, path string) error {
	rows, err := readRows(path)
	if err != nil {
		return err
	}
	n := 0
	for _, row := range rows {
		if isHeader(row) || len(row) < 19 {
			continue
		}
		a := &jydata.AntiCheat{
			SkillCode: u32(cell(row, 0)),
			Cond:      [3]uint32{u32(cell(row, 1)), u32(cell(row, 3)), u32(cell(row, 5))},
			Level:     [3]uint32{u32(cell(row, 2)), u32(cell(row, 4)), u32(cell(row, 6))},
			Strength:  u32(cell(row, 7)), Courage: u32(cell(row, 8)),
			Comprehension: u32(cell(row, 9)), Fortune: u32(cell(row, 10)),
			Constancy: u32(cell(row, 11)), Agility: u32(cell(row, 12)),
			Constitution: u32(cell(row, 13)), Fame: u32(cell(row, 14)),
			Exp: u32(cell(row, 15)), Combat: u32(cell(row, 16)),
			OnlineTime: u32(cell(row, 17)), School: u32(cell(row, 18)),
		}
		if a.SkillCode != 0 {
			t.AntiCheats[a.SkillCode] = a
			n++
		}
	}
	if n == 0 {
		return fmt.Errorf("没解析出防挂验证")
	}
	return nil
}

// loadTables 依次加载 10 张新表，任一失败即返回错误。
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
	rows, err := readRows(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	n := 0
	for _, row := range rows {
		// 第一列允许 `*`（任意地图），所以不能用 isHeader（它把非数字首列都当表头）。
		if len(row) < 3 || strings.HasPrefix(strings.TrimSpace(cell(row, 0)), "//") {
			continue
		}
		mob := u32(cell(row, 2))
		if mob == 0 {
			continue
		}
		e := &jydata.SpawnEntry{Map: uint16(u32(cell(row, 0))), Point: -1,
			MobID: mob, Weight: 1, Note: cell(row, 5)}
		if pt := strings.TrimSpace(cell(row, 1)); pt != "" && pt != "*" && pt != "-" {
			if v, err := strconv.ParseInt(pt, 10, 64); err == nil {
				e.Point = v
			}
		}
		e.CountMin, e.CountMax = parseSpawnCount(cell(row, 3))
		if w := strings.TrimSpace(cell(row, 4)); w != "" {
			if f, err := strconv.ParseFloat(w, 64); err == nil && f > 0 {
				e.Weight = f
			}
		}
		t.Spawns = append(t.Spawns, e)
		n++
	}
	if n == 0 {
		return fmt.Errorf("刷怪表没有有效行")
	}
	return nil
}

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
	}
	for _, j := range jobs {
		p := filepath.Join(dir, j.name)
		if err := j.fn(t, p); err != nil {
			return nil, fmt.Errorf("%s: %w", j.name, err)
		}
	}
	return t, nil
}
