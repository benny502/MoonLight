package jyevents

import (
	"fmt"
	"strconv"
)

// State 是执行事件时需要的玩家状态。
// 对应原版数据库的 biaoji（标记）与 item（物品）两张表。
type State struct {
	Marks  map[int]int // 标记 id -> 值
	Marks2 map[int]int // 标记2 空间
	Items  map[int]int // 物品 id -> 数量
	Attrs  map[string]int
	Skills map[int]int // 武学 id -> 等级
}

// NewState 建一个空状态。
func NewState() *State {
	return &State{
		Marks:  map[int]int{},
		Marks2: map[int]int{},
		Items:  map[int]int{},
		Attrs:  map[string]int{},
		Skills: map[int]int{},
	}
}

// ErrGuard 表示 验证: 指令未通过，事件中止。
var ErrGuard = fmt.Errorf("条件不满足")

// Change 记录一次**结构化状态变更**。
//
// 存档层据此把同一次事件里的标记/物品/属性分别送到各自的保存入口，
// 每个入口只写自己那一格，避免全量快照互相覆盖。
type Change struct {
	Domain string // mark / mark2 / item / attr / skill
	Key    string
	Val    int
	Delete bool
	Delta  int // 本次指令的增减量（仅 item 用于 0x77 发包；存档仍只用 Val/Delete）
}

// Result 记录一次执行的过程与结果。
type Result struct {
	Applied []string // 已执行的指令
	Guard   string   // 未通过的验证（若有）
	Unknown []string // 不认识的指令
	Changes []Change // 结构化变更（存档层消费）
}

// Cond 判断一条 验证: 指令是否通过。
//
// 2026-12-09 定案：语义按私服 事件程序.ecode:389-464 对齐——
//
//	验证:标记:X / 验证:物品:X  →  身上【没有】X 才通过（有则提示「无法接此任务」）
//	验证:时间:N / 验证:实战:N  →  数值 >= N 才通过（不足提示「…不足」）
//	验证:门派:N                →  门派 == N（离散 ID，不是阈值）
//
// 「必须有」的正向条件走事件表「需要条件」列（见 events.go / Event.Check），
// 不在结果字段里自造新的验证类型。
//
// 决定性证据：全表 82 条「验证:X 后发放同一 X」、0 条「验证:X 后消耗 X」。
// 若按「有 X 才能执行」，这 82 条永远触发不了；按「没有 X 才能执行」
// 则是标准的一次性领奖防重，全部自洽。
func (s *State) Cond(a Action) (bool, string) {
	desc := "验证:" + joinArgs(a.Args)
	if len(a.Args) < 2 {
		return false, desc
	}
	name := a.Args[0]
	want, err := strconv.Atoi(a.Args[1])
	if err != nil {
		return false, desc
	}
	switch name {
	case "标记":
		// 私服 事件程序.ecode:422-424 判的是 `查询身上标记(X) > 0` 才拒绝，
		// 也就是「<= 0 即通过」。这里必须用 <= 0 而不是 == 0：
		// 数据里清除标记写的是 `标记:X:-1`（如 9514/2 的 标记:33468:-1），
		// 落库后值是 -1，用 == 0 判会把「已清除」误判成「身上有标记」，
		// 一旦给对应事件补上 验证:标记:X 守卫，任务就永久卡死。
		return s.Marks[want] <= 0, desc
	case "标记2":
		return s.Marks2[want] <= 0, desc
	case "物品":
		return s.Items[want] <= 0, desc
	case "门派":
		return s.Attrs[name] == want, desc
	default:
		return s.Attrs[name] >= want, desc
	}
}

func joinArgs(a []string) string {
	out := ""
	for i, x := range a {
		if i > 0 {
			out += ":"
		}
		out += x
	}
	return out
}

func atoi(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}

// BasicSkillNames 把事件表「基本:」指令里的中文名映射到基本武功 ID。
//
// 依据私服 事件程序.ecode:842-1104：对「基本」逐个比较中文名，写对应武功的
// 熟练度/等级并回 0x68。同时收简繁两体（事件表用简体，武学系数.csv 用繁体），
// 避免异体字漏匹配。交易之道（8016）不在私服这张表里（它走独立的交易之道账本），
// 这里不映射，保留旧的属性累加分支。
var BasicSkillNames = map[string]int{
	"基本刀法": 8001,
	"基本槍法": 8002, "基本枪法": 8002,
	"基本劍法": 8003, "基本剑法": 8003,
	"基本鞭法": 8004,
	"基本棍法": 8005,
	"基本內功": 8006, "基本内功": 8006,
	"基本刺術": 8007, "基本刺术": 8007,
	"基本身法": 8008,
	"基本毒術": 8009, "基本毒术": 8009,
	"基本醫術": 8010, "基本医术": 8010,
	"基本陣法": 8011, "基本阵法": 8011,
	"搏擊格鬥": 8012, "搏击格斗": 8012,
	"閃躲縱躍": 8013, "闪躲纵跃": 8013,
	"基本暗器": 8014,
	"拆招卸力": 8015,
	"讀書識字": 8017, "读书识字": 8017,
}

// BasicSkillID 返回「基本:」指令中文名对应的武功 ID。
func BasicSkillID(name string) (int, bool) {
	id, ok := BasicSkillNames[name]
	return id, ok
}

// Run 按顺序执行事件脚本。遇到未通过的 验证: 立即中止并返回 ErrGuard。
func (s *State) Run(e *Event) (*Result, error) {
	r := &Result{}
	if e == nil {
		return r, fmt.Errorf("事件为空")
	}

	// 私服 事件程序.ecode:770-784 / 1290-1310：`物品:X:-N` 走 事件删除物品，
	// 背包数量不足会置 技能是否获得物品=假，回 0x7D 关框 +「缺少物品：…」并中止整条事件。
	// 所以扣减本身就是条件，不只是一次账本减法。先整体预检，避免中途失败留下半套变更。
	for _, a := range e.Actions {
		if (a.Kind != "物品" && a.Kind != "物品2") || len(a.Args) < 2 {
			continue
		}
		n := atoi(a.Args[1])
		if n >= 0 {
			continue
		}
		id := atoi(a.Args[0])
		if s.Items[id] < -n {
			r.Guard = "缺少物品：" + a.Args[0]
			return r, ErrGuard
		}
	}

	for _, a := range e.Actions {
		switch a.Kind {
		case "验证":
			ok, desc := s.Cond(a)
			if !ok {
				r.Guard = desc
				return r, ErrGuard
			}
			r.Applied = append(r.Applied, "验证通过:"+desc)

		case "标记":
			if len(a.Args) >= 2 {
				id, v := atoi(a.Args[0]), atoi(a.Args[1])
				s.Marks[id] = v
				r.Changes = append(r.Changes, Change{Domain: "mark", Key: a.Args[0], Val: v, Delete: v == 0})
				r.Applied = append(r.Applied, "标记 "+a.Args[0]+"="+a.Args[1])
			}

		case "标记2":
			if len(a.Args) >= 2 {
				id, v := atoi(a.Args[0]), atoi(a.Args[1])
				s.Marks2[id] = v
				r.Changes = append(r.Changes, Change{Domain: "mark2", Key: a.Args[0], Val: v, Delete: v == 0})
				r.Applied = append(r.Applied, "标记2 "+a.Args[0]+"="+a.Args[1])
			}

		case "物品", "物品2":
			if len(a.Args) >= 2 {
				id, n := atoi(a.Args[0]), atoi(a.Args[1])
				s.Items[id] += n
				ch := Change{Domain: "item", Key: a.Args[0], Val: s.Items[id], Delta: n}
				if s.Items[id] <= 0 {
					delete(s.Items, id)
					ch.Delete = true
				}
				r.Changes = append(r.Changes, ch)
				r.Applied = append(r.Applied, "物品 "+a.Args[0]+" "+signed(n))
			}

		case "武功":
			if len(a.Args) >= 2 {
				id, lv := atoi(a.Args[0]), atoi(a.Args[1])
				ch := Change{Domain: "skill", Key: a.Args[0], Val: lv, Delete: lv <= 0}
				if lv <= 0 {
					delete(s.Skills, id)
				} else {
					s.Skills[id] = lv
				}
				r.Changes = append(r.Changes, ch)
				r.Applied = append(r.Applied, "武功 "+a.Args[0]+" 等级 "+a.Args[1])
			}

		case "武功熟练度":
			if len(a.Args) >= 2 {
				key := "熟练度:" + a.Args[0]
				n := atoi(a.Args[1])
				s.Attrs[key] += n
				r.Changes = append(r.Changes, Change{Domain: "attr", Key: key, Val: s.Attrs[key]})
				r.Applied = append(r.Applied, key+" "+a.Args[1])
			}

		case "基本":
			if len(a.Args) >= 2 {
				name, n := a.Args[0], atoi(a.Args[1])
				if id, ok := BasicSkillID(name); ok {
					// 基本:基本内功:500 → 写该基本武功的熟练度键（与消点 0x5E 同一账本），
					// 等级换算在服务端层按武学系数做（事件引擎不读数据表），见
					// cmd/jyserver/handlers.go settleBasicSkillsLocked。
					key := "熟练度_" + strconv.Itoa(id)
					s.Attrs[key] += n
					r.Changes = append(r.Changes, Change{
						Domain: "basic", Key: strconv.Itoa(id), Val: s.Attrs[key], Delta: n,
					})
					r.Applied = append(r.Applied, name+" "+signed(n))
				} else {
					// 表外名字（如 交易之道 有独立账本）保持旧的属性累加行为。
					s.Attrs[name] += n
					r.Changes = append(r.Changes, Change{Domain: "attr", Key: name, Val: s.Attrs[name]})
					r.Applied = append(r.Applied, name+" "+signed(n))
				}
			}

		case "属", "名声", "历练", "金钱", "饱食", "熟练", "技能", "属性":
			if len(a.Args) >= 2 {
				// 属:名声:20  → 属性名在 Args[0]，增量在 Args[1]
				name, n := a.Args[0], atoi(a.Args[1])
				s.Attrs[name] += n
				r.Changes = append(r.Changes, Change{Domain: "attr", Key: name, Val: s.Attrs[name]})
				r.Applied = append(r.Applied, name+" "+signed(n))
			}

		case "反向":
			// 反编译 sf_6b_FUN_0063be2f.c:3022：命中 DAT_00cb2ee8（GBK "反向"）后，
			// 写 DAT_00dd8518[门派ID-1].field_1000 = 1，即置门派反向标记位。
			// 事件表里 22 条全部是 `反向:0:0`，参数恒为 0:0；全表无 `验证:反向`，
			// 该标记不参与事件守卫，服务端用 Attrs["反向"] 承载并可持久化。
			s.Attrs["反向"] = 1
			r.Changes = append(r.Changes, Change{Domain: "attr", Key: "反向", Val: 1})
			r.Applied = append(r.Applied, "反向 标记置位")

		case "输":
			// 唯一一条 3304/116：`输:金钱:-500`，参数形态与属性类一致，
			// 语义是「输掉」= 属性增量（负数为扣除）。
			if len(a.Args) >= 2 {
				name, n := a.Args[0], atoi(a.Args[1])
				s.Attrs[name] += n
				r.Changes = append(r.Changes, Change{Domain: "attr", Key: name, Val: s.Attrs[name]})
				r.Applied = append(r.Applied, name+" 输 "+signed(n))
			}

		default:
			r.Unknown = append(r.Unknown, a.Kind+":"+joinArgs(a.Args))
		}
	}
	return r, nil
}

func signed(n int) string {
	if n >= 0 {
		return "+" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
