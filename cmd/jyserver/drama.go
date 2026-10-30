package main

// 剧情播放：把 _re/out/drama_tree.json 里的一组原版台词，按顺序推给客户端。
//
// 极简剧情
// ---------
// 每句台词发两个包（两条都是实测过的文本通道）：
//
//	0x14 sub=3  系统讯息（对话框正文）   ← 实测样本：'目前伺服器的時間為…'
//	0xA9 sub=2  文本通道                  ← 按 handler 布局；抓包里未触发过
//
// 这样客户端至少有两条独立通道能显示文字；若某条在当前客户端版本上不显示，
// 另一条仍然有效（用 -drama-only 可以只发其中一条来分辨）。
//
// 真正的原版剧情还带「背景名/动作名」（scene1/scene2/bak001、SAD1），
// 但它们的下发命令字尚未定死，见 逆向分析-21 第四节。

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"jyserver/internal/jyproto"
)

// drama_tree.json 的顶层是一个数组（每组一个对象）。

type dramaGroup struct {
	Group int         `json:"group"`
	Scene string      `json:"scene"`
	Title string      `json:"title"`
	Nodes []dramaNode `json:"nodes"`
}

type dramaNode struct {
	A    int    `json:"a"`
	B    int    `json:"b"`
	Text string `json:"text"`
}

// dramaStep 是一个待发送的包。
type dramaStep struct {
	Cmd     byte
	Payload []byte
	Note    string // 日志用
}

// loadDrama 读剧情树 JSON（顶层是组数组）。
func loadDrama(path string) ([]dramaGroup, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []dramaGroup
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("剧情树 JSON 解析失败: %w", err)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("剧情树里没有组")
	}
	return list, nil
}

// pickGroup 按序号取一组，越界返回错误。
func pickGroup(list []dramaGroup, i int) (dramaGroup, error) {
	if i < 0 || i >= len(list) {
		return dramaGroup{}, fmt.Errorf("组号 %d 越界（共 %d 组）", i, len(list))
	}
	return list[i], nil
}

// buildDramaSteps 把一组台词编成待发包序列。
//
// with14 / withA9 用来选择走哪条文本通道（默认两条都发）。
func buildDramaSteps(g dramaGroup, with14, withA9 bool) ([]dramaStep, error) {
	var out []dramaStep
	for i, n := range g.Nodes {
		if n.Text == "" {
			continue
		}
		if with14 {
			p, err := jyproto.BuildDialog14(jyproto.DialogSubSystem, n.Text)
			if err != nil {
				return nil, fmt.Errorf("第 %d 句 0x14: %w", i, err)
			}
			out = append(out, dramaStep{Cmd: 0x14, Payload: p,
				Note: fmt.Sprintf("%d→%d 0x14", n.A, n.B)})
		}
		if withA9 {
			p, err := jyproto.BuildTextA9(n.Text)
			if err != nil {
				return nil, fmt.Errorf("第 %d 句 0xA9: %w", i, err)
			}
			out = append(out, dramaStep{Cmd: 0xA9, Payload: p,
				Note: fmt.Sprintf("%d→%d 0xA9", n.A, n.B)})
		}
	}
	return out, nil
}

// probeSubs 是 0x14 handler 真正会分支处理的子命令集合。
//
// 依据 FUN_00663258 的反编译：`if (cVar2 == 2 || (byte)(cVar2-5) < 8)` → `switch(cVar2)`，
// 即 {0x02, 0x05..0x0C}。**3 不在其中**，所以 sub=3 走的是默认的"系统讯息"分支
// —— 这就是截图里那三句显示在左上角系统讯息栏的原因。
var probeSubs = []byte{0x02, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0C}

// buildProbeSteps 把同一句台词按每个候选子命令各编一个包，并在文本前缀标出子命令号，
// 这样截一张图就能看出「哪个子命令会把文本显示到对话框里」。
func buildProbeSteps(text string, subs []byte) ([]dramaStep, error) {
	out := make([]dramaStep, 0, len(subs))
	for _, sub := range subs {
		marked := fmt.Sprintf("[%02X] %s", sub, text)
		p, err := jyproto.BuildDialog14(sub, marked)
		if err != nil {
			return nil, fmt.Errorf("子命令 0x%02X: %w", sub, err)
		}
		out = append(out, dramaStep{Cmd: 0x14, Payload: p,
			Note: fmt.Sprintf("探针 0x14 sub=%02X", sub)})
	}
	return out, nil
}

// probeDrama 依次发探针包（每个子命令一条），用于在客户端上分辨子命令语义。
func (c *Conn) probeDrama(text string, delayMS int) {
	steps, err := buildProbeSteps(text, probeSubs)
	if err != nil {
		c.log.Printf("[#%d] 探针编码失败: %v", c.id, err)
		return
	}
	c.log.Printf("[#%d] 子命令探针：%d 条，每条间隔 %d ms", c.id, len(steps), delayMS)
	for i, st := range steps {
		if err := c.send(st.Cmd, st.Payload); err != nil {
			c.log.Printf("[#%d] %s 发送失败: %v", c.id, st.Note, err)
			return
		}
		c.record("S2C", st.Cmd, st.Payload)
		if delayMS > 0 && i < len(steps)-1 {
			time.Sleep(time.Duration(delayMS) * time.Millisecond)
		}
	}
}

// playDrama 按顺序发一组剧情（异步调用，别堵住读循环）。
func (c *Conn) playDrama(g dramaGroup, delayMS int, with14, withA9 bool) {
	steps, err := buildDramaSteps(g, with14, withA9)
	if err != nil {
		c.log.Printf("[#%d] 剧情编码失败: %v", c.id, err)
		return
	}
	if g.Title != "" {
		c.log.Printf("[#%d] 播放剧情：%s（%d 句，%d 个包）",
			c.id, g.Title, len(g.Nodes), len(steps))
	} else {
		c.log.Printf("[#%d] 播放剧情组 %d（%d 句，%d 个包）",
			c.id, g.Group, len(g.Nodes), len(steps))
	}
	for i, st := range steps {
		if err := c.send(st.Cmd, st.Payload); err != nil {
			c.log.Printf("[#%d] 发 0x%02X 失败: %v", c.id, st.Cmd, err)
			return
		}
		c.record("S2C", st.Cmd, st.Payload)
		if delayMS > 0 && i < len(steps)-1 {
			time.Sleep(time.Duration(delayMS) * time.Millisecond)
		}
	}
}
