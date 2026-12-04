package main

// 定时消耗饱食度、恢复精气神。
//
// 设计取舍（文档 48 §3）：
//   - 服务端**自己记账**，不依赖客户端上报。客户端在战斗时会本地扣「精」，
//     但它只影响显示；服务端每次变更都用 0x7B 把绝对值推回去，以服务端为准。
//   - 饱食 > 0 才恢复；饱食 = 0 时不恢复。官服无「饿肚子掉精」规则，不自造。
//   - 饮水影响「气」的恢复：没水喝时气不涨。
//
// 触发器是每个连接一个 ticker，连接关闭后自行退出（不泄漏）。

import (
	"time"
)

// startVitalsTick 启动这个连接的定时器。重复调用无副作用。
func (c *Conn) startVitalsTick() {
	if cfg.TickSeconds <= 0 {
		return
	}
	c.mu.Lock()
	if c.vitTickOn {
		c.mu.Unlock()
		return
	}
	c.vitTickOn = true
	c.mu.Unlock()

	go func() {
		t := time.NewTicker(time.Duration(cfg.TickSeconds) * time.Second)
		defer t.Stop()
		for range t.C {
			if c.isClosed() {
				return
			}
			c.vitalsTick()
		}
	}()
}

// vitalsTick 走一拍：扣饱食/饮水，按饱食状态恢复。
func (c *Conn) vitalsTick() {
	b := c.vSnapshot()

	var d vitalsDelta
	// 饱食/饮水按时递减（到底就停）
	if b.Food > 0 {
		d.Food = -cfg.FoodDrain
	}
	if b.Water > 0 {
		d.Water = -cfg.WaterDrain
	}

	if b.Food > 0 {
		// 有饭吃：精气神内慢回
		if b.Jing < b.JingMax {
			d.Jing += cfg.JingRegen
		}
		if b.Qi < b.QiMax && b.Water > 0 {
			d.Qi += cfg.QiRegen
		}
		if b.Shen < b.ShenMax {
			d.Shen += cfg.ShenRegen
		}
		if b.Nei < b.NeiMax {
			d.Nei += cfg.NeiRegen
		}
	}

	if d == (vitalsDelta{}) {
		return
	}
	v, changed := c.addVitals(d)
	if !changed {
		return
	}

	// 0x7B 只有 48 字节，一拍一条完全不算刷屏；关键是让玩家立刻看到精气回升。
	c.mu.Lock()
	c.vitTickN++
	n := c.vitTickN
	c.mu.Unlock()

	if err := c.sendVitals(v); err != nil {
		c.log.Printf("[#%d] 定时恢复下发 0x7B 失败: %v", c.id, err)
	}
	if n%12 == 0 {
		c.log.Printf("[#%d] 状态tick：%s", c.id, describeVitals(v))
	}
}
