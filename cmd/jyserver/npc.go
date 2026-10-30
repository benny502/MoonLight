package main

// 用自己定义的 NPC 表生成场景包（0x40 名册 + 0x02 坐标），
// 替代「重放抓包剧本」。
//
// 这样单机版就能摆自己的 NPC，而不是把官服的场景字节照搬。
// 字段依据见 逆向分析-14（0x40）、逆向分析-15（0x02）。

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"jyserver/internal/jyproto"
)

// npcDef 是 NPC 表里的一行。
type npcDef struct {
	ID    uint32
	Map   uint16
	X, Y  uint16
	Name  string // Big5 原始字节（用 hex 给），或纯 ASCII
	Title string // 同上，可空

	// Look 是 0x40 单实体块里的 B1B2 两字节（u16）。
	//
	// 2010 年原始资料（人物登陆，服务端收发数据解析.txt）里三个 NPC 的真实取值：
	//   郭靖 0x1388(5000)  黃蓉 0x1F40(8000)  周伯通 0x0CE5(3301)
	// 我们之前一直填 0 —— 极可能就是**外观/模型 id**，填 0 的实体在客户端不显示。
	// 0 表示用默认值 defaultLook。
	Look uint16
}

// clampBig5 把 Big5 字节串截到不超过 n 字节（n 为偶数，避免截断半个汉字）。
func clampBig5(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// defaultLook 是没写外观时的默认值，取 2010 资料里郭靖的 0x1388（=5000）。
const defaultLook uint16 = 0x1388

// loadNPCs 读 NPC 表。
//
// 格式：每行 6 列，制表符或逗号分隔，# 开头为注释：
//
//	id   map   x   y   name   title
//
// name/title 用 Big5 的十六进制字节（如 B3A2B974 = 郭靖），
// 纯 ASCII 也可以直接写。这与 -char-name-hex 的口径一致。
func loadNPCs(path string) ([]npcDef, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 去掉 UTF-8 BOM：PowerShell 的 Set-Content/记事本存盘常带 BOM，
	// 否则第一行（哪怕是注释）会被当成数据行，报"列数不足"。
	text := strings.TrimPrefix(string(b), "\ufeff")
	var out []npcDef
	for ln, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := "\t"
		if !strings.Contains(line, "\t") {
			sep = ","
		}
		f := strings.Split(line, sep)
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if len(f) < 4 {
			return nil, fmt.Errorf("%s 第 %d 行：至少要 id/map/x/y 四列", path, ln+1)
		}
		id, err := strconv.ParseUint(f[0], 0, 32)
		if err != nil {
			return nil, fmt.Errorf("%s 第 %d 行：id 非法: %v", path, ln+1, err)
		}
		mp, err := strconv.ParseUint(f[1], 0, 16)
		if err != nil {
			return nil, fmt.Errorf("%s 第 %d 行：map 非法: %v", path, ln+1, err)
		}
		x, err := strconv.ParseUint(f[2], 0, 16)
		if err != nil {
			return nil, fmt.Errorf("%s 第 %d 行：x 非法: %v", path, ln+1, err)
		}
		y, err := strconv.ParseUint(f[3], 0, 16)
		if err != nil {
			return nil, fmt.Errorf("%s 第 %d 行：y 非法: %v", path, ln+1, err)
		}
		d := npcDef{ID: uint32(id), Map: uint16(mp), X: uint16(x), Y: uint16(y)}
		if len(f) > 4 {
			d.Name = decodeText(f[4])
		}
		if len(f) > 5 {
			d.Title = decodeText(f[5])
		}
		if len(f) > 6 && strings.TrimSpace(f[6]) != "" {
			lk, err := strconv.ParseUint(strings.TrimSpace(f[6]), 0, 16)
			if err != nil {
				return nil, fmt.Errorf("%s 第 %d 行：外观 look 非法: %v", path, ln+1, err)
			}
			d.Look = uint16(lk)
		}
		out = append(out, d)
	}
	return out, nil
}

// decodeText 把 "B3A2B974" 这种十六进制转成字节；不是全十六进制就当 ASCII 原样用。
func decodeText(s string) string {
	if s == "" {
		return ""
	}
	if len(s)%2 == 0 {
		clean := strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), "-", "")
		if b, err := strconv.ParseUint(clean, 16, 64); err == nil || isHexish(clean) {
			_ = b
			if out, err := hexToBytes(clean); err == nil {
				return string(out)
			}
		}
	}
	return s
}

func isHexish(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return s != ""
}

func hexToBytes(s string) ([]byte, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		v, err := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		if err != nil {
			return nil, err
		}
		out[i] = byte(v)
	}
	return out, nil
}

// withSelfEntity 把「玩家自己」当成一个实体插到列表首位。
//
// 为什么需要：只发 NPC 时，客户端不会渲染自己的角色（自身实体没人描述）。
// 实测官服进场景时 0xBA 的实体列表里既包含别人也包含自己，
// 所以这里用 -self-id 指定的 id 补一个自身条目。
// withSelfEntity 把「玩家自己」当成实体插到列表最前面。
//
// selfIDs 支持逗号分隔的多个候选 id：因为不知道哪个是真正的自己，
// 一次把几个候选都发出去，真身出现就说明是哪个（其余会多显示成无名实体，无害）。
//
// 为什么需要：只发 NPC 时客户端不会渲染自己的角色；官服进场景时
// 0xBA 的实体列表里既有别人也有自己。
func withSelfEntity(defs []npcDef, selfIDs []uint32, anchor string) []npcDef {
	if len(selfIDs) == 0 {
		return defs
	}
	x, y := 0, 0
	if parts := strings.Split(strings.TrimSpace(anchor), ","); len(parts) == 2 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil {
			x = v
		}
		if v, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
			y = v
		}
	}
	m := uint16(0)
	if len(defs) > 0 {
		m = defs[0].Map
	}
	out := make([]npcDef, 0, len(selfIDs)+len(defs))
	for i, id := range selfIDs {
		if id == 0 {
			continue
		}
		// 候选之间稍微错开，避免完全重叠看不清
		out = append(out, npcDef{ID: id, Map: m, X: uint16(x + i*30), Y: uint16(y)})
	}
	return append(out, defs...)
}

// applyNpcAnchor 把 NPC 摆到指定坐标附近。
//
// 为什么需要：客户端左下角显示的坐标是**客户端本地记住的位置**，
// 每次登录可能都不一样，所以没法在表里写死；用 -npcs-at 把玩家当前
// 坐标传进来，NPC 就会出现在脚下。
//
// 布局：以锚点为原点，按 (0,0) / (-80,0) / (+80,0) / (0,+70) / (-80,+70) … 依次铺开。
func applyNpcAnchor(defs []npcDef, anchor string) ([]npcDef, error) {
	parts := strings.Split(strings.TrimSpace(anchor), ",")
	if len(parts) != 2 {
		return nil, fmt.Errorf("格式应为 \"x,y\"，例如 4670,1570")
	}
	bx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return nil, fmt.Errorf("x 不是整数: %v", err)
	}
	by, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, fmt.Errorf("y 不是整数: %v", err)
	}
	offsets := [][2]int{
		{0, 0}, {-80, 0}, {80, 0}, {0, 70}, {-80, 70}, {80, 70},
		{0, -70}, {-80, -70}, {80, -70},
	}
	out := make([]npcDef, len(defs))
	copy(out, defs)
	for i := range out {
		dx, dy := 0, 0
		if i < len(offsets) {
			dx, dy = offsets[i][0], offsets[i][1]
		} else {
			dx, dy = (i%5)*60-120, (i/5)*60
		}
		out[i].X, out[i].Y = uint16(bx+dx), uint16(by+dy)
	}
	return out, nil
}

// buildScenePackets 生成场景所需的两个包：0x40（名册）+ 0x02（状态/坐标）。
//
// 0x02 的 90 字节状态块用内置真实样本当模板，只替换 id/地图/x/y ——
// 其余字段（名字、外观、数值）保持模板值。
func buildScenePackets(defs []npcDef) (p40 []byte, p02 []byte, err error) {
	ents := make([]jyproto.Entity, 0, len(defs))
	states := make([]jyproto.EntityState, 0, len(defs))

	tmpl, err := jyproto.ParseEntityStates(jyproto.EntityStateSample())
	if err != nil {
		return nil, nil, fmt.Errorf("解析 0x02 模板失败: %v", err)
	}
	base := tmpl[0]

	for _, d := range defs {
		look := d.Look
		if look == 0 {
			look = defaultLook
		}
		ents = append(ents, jyproto.Entity{
			ID:    d.ID,
			Name:  d.Name,
			Title: d.Title,
			// B1B2 = 外观/模型 id（u16），取值见 2010 年原始资料；
			// 填 0 的实体在客户端不显示，这就是之前 NPC 一直看不见的原因。
			B1: byte(look), B2: byte(look >> 8),
			// 后面三个 u16 是**大端**（见 internal/jyproto/entity.go 的注释），
			// 对应 2010 资料里郭靖的尾 8 字节 88 13 00 00 01 00 04 04：
			//   U1=0x0000 → 00 00
			//   U2=0x0100 → 01 00（大端）
			//   U3=0x0404 → 04 04
			U1: 0x0000,
			U2: 0x0100,
			U3: 0x0404,
		})

		st := base
		st.ID, st.Map, st.X, st.Y = d.ID, d.Map, d.X, d.Y
		// 状态块里也带一份名字，客户端会用它覆盖 0x40 设的名字，
		// 所以这里一并写（窗口 16 字节 = 名 8 + 称号 8）。
		//
		// 注意：0x02 的窗口只有 8 字节/半，而 0x40 的名册可以有更长称号。
		// 超长时**截断**并告警，绝不中止整个场景下发——
		// 之前这里 return error，导致一个 NPC 称号过长就把 3 个 NPC 全丢了。
		name := clampBig5(d.Name, 8)
		title := clampBig5(d.Title, 8)
		if name != d.Name || title != d.Title {
			fmt.Fprintf(os.Stderr, "注意：NPC %d 的名字/称号超过 0x02 窗口（8 字节），已截断显示（0x40 里仍是全名）\n", d.ID)
		}
		if name != "" || title != "" {
			if err := st.SetNameWindow([]byte(name), []byte(title)); err != nil {
				// 单条失败也只跳过名字，不中止场景
				fmt.Fprintf(os.Stderr, "注意：NPC %d 写入名字窗口失败: %v（已忽略，继续）\n", d.ID, err)
			}
		}
		states = append(states, st)
	}

	p40, err = jyproto.BuildEntities(ents)
	if err != nil {
		return nil, nil, fmt.Errorf("生成 0x40 失败: %v", err)
	}
	return p40, jyproto.BuildEntityStates(states), nil
}

// sendNPCScene 下发自造场景：先 0x40 建实体，再 0x02 给状态/坐标。
func (c *Conn) sendNPCScene(defs []npcDef) error {
	p40, p02, err := buildScenePackets(defs)
	if err != nil {
		return err
	}
	if err := c.send(cmdSceneEnts, p40); err != nil {
		return err
	}
	c.record("S2C", cmdSceneEnts, p40)
	if err := c.send(cmdEntityStat, p02); err != nil {
		return err
	}
	c.record("S2C", cmdEntityStat, p02)

	// 真服进场景时在 0x02 之后还会发一串（官服抓包 npc_live3 实测）：
	//   0x08 → 0x3D → 0x42 → 0xB9(01) → 0xBA(实体列表) → 0x31
	// 其中 0xBA 才是「本场景有哪些实体」的清单；不发它，客户端即使收到
	// 0x40/0x02 也不会把实体摆出来（这就是之前 NPC 看不见的原因）。
	if err := c.sendSceneEntityList(defs); err != nil {
		return err
	}

	c.log.Printf("[#%d] 已下发自造场景：0x40 %d 字节（%d 个实体）+ 0x02 %d 字节（含坐标）+ 0xBA 实体列表",
		c.id, len(p40), len(defs), len(p02))
	return nil
}

// buildEntityListBA 构造 cmd=0xBA —— 场景实体列表。
//
// 官服实测载荷（6 个实体）：
//
//	52 | 3c 84 03 00 02 | 82 34 05 00 02 | 12 d7 05 00 02 | ...
//
// 即：`u8 首字节(0x52)` 后跟 N × {u32 实体id, u8 0x02}。
// 首字节含义未定（可能是子类型/标志），这里沿用实测值。
func buildEntityListBA(defs []npcDef) []byte {
	out := make([]byte, 0, 1+5*len(defs))
	out = append(out, 0x52)
	for _, d := range defs {
		out = append(out,
			byte(d.ID), byte(d.ID>>8), byte(d.ID>>16), byte(d.ID>>24),
			0x02)
	}
	return out
}

// sendSceneEntityList 发 0x08 / 0x3D / 0x42 / 0xB9 / 0xBA 这一串。
//
// 0x08 的载荷含义未定，先照官服样本的形态发（7 字节）；
// 0x3D / 0x42 是空载荷标记；0xB9 是单字节 0x01。
func (c *Conn) sendSceneEntityList(defs []npcDef) error {
	// 0x08：官服样本 f1 0a 3e 12 22 06 01（含义未定，先用同形态占位）
	if err := c.send(0x08, []byte{0xF1, 0x0A, 0x3E, 0x12, 0x22, 0x06, 0x01}); err != nil {
		return err
	}
	if err := c.send(0x3D, nil); err != nil {
		return err
	}
	if err := c.send(0x42, nil); err != nil {
		return err
	}
	if err := c.send(0xB9, []byte{0x01}); err != nil {
		return err
	}
	if len(defs) > 0 {
		ba := buildEntityListBA(defs)
		if err := c.send(0xBA, ba); err != nil {
			return err
		}
		c.record("S2C", 0xBA, ba)
		c.log.Printf("[#%d] 已下发 0xBA 实体列表：%d 个实体，%d 字节", c.id, len(defs), len(ba))
	}
	return nil
}
