// Package jyevents 实现原版服务端的事件脚本系统。
//
// 数据来源：私服 data\事件.csv（已转 UTF-8）。
// 格式：//地图ID,NPCID,事件id,事件名称,type,需要条件,排斥条件,结果,开关
//
// 实测「需要条件」「排斥条件」两列全为空，所有逻辑都在「结果」里，
// 用 验证: 指令做守卫。结果字段是 `;` 分隔的指令流，形如 动作:参数:值。
package jyevents

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Key 是事件的索引键：地图 ID + 事件 ID。
type Key struct {
	MapID   int
	EventID int
}

// Action 是脚本里的一条指令。
type Action struct {
	Kind string   // 标记 / 物品 / 属 / 验证 / 武功 …
	Args []string // 冒号后的各段
}

// Event 是一条事件。
type Event struct {
	Key       Key
	Name      string
	Type      int
	Enabled   bool
	Actions   []Action
	RawResult string
	// NeedCond / ExclCond 来自原版表头的「需要条件」「排斥条件」两列。
	// 原版数据里这两列全空（10517 行无一使用），判定写在服务端代码里；
	// 我们自己用它来表达「拜师需要 300 两且未入门派」之类的前置条件。
	NeedCond string
	ExclCond string
}

// Script 是整张事件表。
type Script struct {
	events map[Key]*Event
	order  []Key
	bad    int
}

// Len 返回载入的事件数。
func (s *Script) Len() int { return len(s.events) }

// Bad 返回因格式问题被跳过的行数。
func (s *Script) Bad() int { return s.bad }

// Get 按地图与事件 ID 查事件。
func (s *Script) Get(mapID, eventID int) (*Event, bool) {
	e, ok := s.events[Key{mapID, eventID}]
	return e, ok
}

// Order 按文件出现顺序返回所有事件的键，便于遍历与统计。
func (s *Script) Order() []Key { return s.order }

// ParseAction 把 `标记:50528:1` 拆成 Action{Kind:"标记", Args:["50528","1"]}。
func ParseAction(piece string) (Action, bool) {
	piece = strings.TrimSpace(piece)
	if piece == "" {
		return Action{}, false
	}
	parts := strings.Split(piece, ":")
	if len(parts) < 2 {
		return Action{Kind: parts[0]}, true
	}
	return Action{Kind: strings.TrimSpace(parts[0]), Args: parts[1:]}, true
}

// ParseResult 把结果字段拆成指令表。
func ParseResult(s string) []Action {
	var out []Action
	for _, piece := range strings.Split(s, ";") {
		if a, ok := ParseAction(piece); ok {
			out = append(out, a)
		}
	}
	return out
}

// LoadFile 读取事件 CSV。
func LoadFile(path string) (*Script, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Load(f)
}

// Load 从 reader 读取事件 CSV。
func Load(r io.Reader) (*Script, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true

	sc := &Script{events: make(map[Key]*Event)}
	first := true
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			sc.bad++
			continue
		}
		if first {
			first = false
			if len(rec) > 0 && strings.HasPrefix(strings.TrimSpace(rec[0]), "//") {
				continue // 表头
			}
		}
		if len(rec) < 8 {
			sc.bad++
			continue
		}
		mapID, err1 := strconv.Atoi(strings.TrimSpace(rec[0]))
		eventID, err2 := strconv.Atoi(strings.TrimSpace(rec[2]))
		if err1 != nil || err2 != nil {
			sc.bad++
			continue
		}
		typ := 0
		if v, err := strconv.Atoi(strings.TrimSpace(rec[4])); err == nil {
			typ = v
		}
		enabled := strings.TrimSpace(rec[8]) == "1"
		if len(rec) <= 8 {
			enabled = true
		}
		k := Key{mapID, eventID}
		e := &Event{
			Key:       k,
			Name:      strings.TrimSpace(rec[3]),
			Type:      typ,
			Enabled:   enabled,
			RawResult: strings.TrimSpace(rec[7]),
			Actions:   ParseResult(rec[7]),
			NeedCond:  condCol(rec, 5),
			ExclCond:  condCol(rec, 6),
		}
		if _, dup := sc.events[k]; !dup {
			sc.order = append(sc.order, k)
		}
		sc.events[k] = e
	}
	if len(sc.events) == 0 {
		return nil, fmt.Errorf("没有解析到任何事件")
	}
	return sc, nil
}

// condCol 安全取一列条件（去空白）。
func condCol(rec []string, i int) string {
	if i < len(rec) {
		return strings.TrimSpace(rec[i])
	}
	return ""
}

// CondCtx 是求值条件时需要的玩家状态。
type CondCtx struct {
	Money int64
	Marks map[uint32]int32 // 标记 id → 值（0/1 表示有无）
	Sect  int32            // 门派编号，0 = 无门派
}

// Check 判断前置条件（NeedCond）与排斥条件（ExclCond）是否满足。
// 支持的写法（分号分隔，全部满足才算通过）：
//
//	金钱>=300   金钱<=1000   金钱>0   金钱<500
//	标记:50505:1        —— 标记 50505 必须等于 1
//	标记:50505           —— 标记 50505 必须非 0
//	无门派               —— Sect == 0
//	有门派               —— Sect != 0
//
// 返回 (是否通过, 不通过的原因)。
func (e *Event) Check(ctx CondCtx) (bool, string) {
	if why := checkExpr(e.NeedCond, ctx, false); why != "" {
		return false, why
	}
	if why := checkExpr(e.ExclCond, ctx, true); why != "" {
		return false, why
	}
	return true, ""
}

// checkExpr 求值一个条件表达式。negate=true 表示「排斥条件」，
// 即该表达式成立时反而要拒绝。
func checkExpr(expr string, ctx CondCtx, negate bool) string {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return ""
	}
	for _, piece := range strings.Split(expr, ";") {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}
		ok, desc := evalOne(piece, ctx)
		if negate {
			if ok {
				return "排斥条件命中：" + desc
			}
			continue
		}
		if !ok {
			return desc
		}
	}
	return ""
}

func evalOne(term string, ctx CondCtx) (bool, string) {
	switch term {
	case "无门派":
		return ctx.Sect == 0, "需要无门派（当前门派 " + strconv.Itoa(int(ctx.Sect)) + "）"
	case "有门派":
		return ctx.Sect != 0, "需要有门派"
	}
	if strings.HasPrefix(term, "标记:") {
		parts := strings.Split(term, ":")
		id, err := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 32)
		if err != nil {
			return true, "" // 写错的条件不拦人
		}
		cur := ctx.Marks[uint32(id)]
		if len(parts) >= 3 {
			want, err2 := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 32)
			if err2 != nil {
				return true, ""
			}
			return cur == int32(want), "需要标记 " + parts[1] + "=" + parts[2]
		}
		return cur != 0, "需要标记 " + parts[1]
	}
	for _, op := range []string{">=", "<=", "==", ">", "<"} {
		if i := strings.Index(term, op); i > 0 {
			lhs := strings.TrimSpace(term[:i])
			rhs, err := strconv.ParseInt(strings.TrimSpace(term[i+len(op):]), 10, 64)
			if err != nil || lhs != "金钱" {
				return true, ""
			}
			switch op {
			case ">=":
				return ctx.Money >= rhs, "需要金钱>=" + strconv.FormatInt(rhs, 10)
			case "<=":
				return ctx.Money <= rhs, "需要金钱<=" + strconv.FormatInt(rhs, 10)
			case "==":
				return ctx.Money == rhs, "需要金钱==" + strconv.FormatInt(rhs, 10)
			case ">":
				return ctx.Money > rhs, "需要金钱>" + strconv.FormatInt(rhs, 10)
			case "<":
				return ctx.Money < rhs, "需要金钱<" + strconv.FormatInt(rhs, 10)
			}
		}
	}
	return true, "" // 不认识的写法不拦人
}
