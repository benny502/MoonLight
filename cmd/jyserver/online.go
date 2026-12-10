package main

// 在线连接表 —— 私服 `发同一场景人员封包` 的等价物。
//
// Go 服此前每条连接各自独立，没有任何「其他玩家」的概念：客户端本来就是单机
// 登录，绝大多数命令都不需要知道别人。但玩家丢弃/拾取（0x0D/0x0F）必须把
// 「地上多了一件东西 / 这件东西被谁捡走了」告诉同一地图的其他人，否则同屏
// 两个客户端看到的掉落物会互相不一致。
//
// 这里只做最小实现：
//   - accept 后登记、连接结束注销（main.go）；
//   - 广播时按 lastMap 过滤，并排除发起者自己（私服
//     `角色[n].取回客户 != 取回客户` 那条判断）。
//
// 不参与广播的连接：未通过登录校验（authed=false）或还没进入游戏
// （entered=false）—— 它们的 lastMap 还是 0，发过去只会被客户端丢掉。

import "sync"

var online = struct {
	mu    sync.Mutex
	conns map[int]*Conn
}{conns: map[int]*Conn{}}

// onlineAdd 在 accept 之后登记连接。
func onlineAdd(c *Conn) {
	online.mu.Lock()
	online.conns[c.id] = c
	online.mu.Unlock()
}

// onlineRemove 在连接结束时注销。重复注销是安全的。
func onlineRemove(c *Conn) {
	online.mu.Lock()
	delete(online.conns, c.id)
	online.mu.Unlock()
}

// onlineCount 报告当前登记在册的连接数（日志/单测用）。
func onlineCount() int {
	online.mu.Lock()
	defer online.mu.Unlock()
	return len(online.conns)
}

// onlineByAccount 按账号查在线连接（玩家间交易等跨玩家交互用）。
//
// 只返回已通过登录校验且已进入游戏的连接；找不到返回 nil。
// 锁顺序与 broadcastMap 一致：online.mu 内只短暂取目标 o.mu 读字段，不调 send。
func onlineByAccount(account uint32) *Conn {
	if account == 0 {
		return nil
	}
	online.mu.Lock()
	defer online.mu.Unlock()
	for _, o := range online.conns {
		o.mu.Lock()
		ok := o.authed && o.entered && o.account == account
		o.mu.Unlock()
		if ok {
			return o
		}
	}
	return nil
}

// broadcastSameMap 把一帧发给「同一地图的其他玩家」，返回实际发送人数。
//
// 对应私服 `发同一场景人员封包(封包, 地图, 取回客户)`：
//
//	.计次循环首 (在线人数, n)
//	    .如果真 (角色[n].取回客户 != 取回客户 且 角色[n].地图 == 地图)
//	        发送数据 (封包, 角色[n].取回客户)
//
// 锁顺序（必须遵守，否则会死锁）：
//  1. 先取自己的 c.mu 读 lastMap，立刻放掉；
//  2. 持 online.mu 期间只短暂取各目标的 o.mu 读三个字段，不调 send；
//  3. 放掉 online.mu 之后才逐条 send —— send 内部要取 o.mu，且 online.mu
//     是全局唯一的，持着它做网络写会把所有广播串行化。
//
// 绝不能在持有 c.mu 时调用本函数：它会去取别人的 o.mu。
func (c *Conn) broadcastSameMap(cmd byte, payload []byte) int {
	c.mu.Lock()
	mp := c.lastMap
	c.mu.Unlock()
	return broadcastMap(cmd, payload, mp, c)
}

// broadcastMap 是 broadcastSameMap 的显式版本：地图与「排除谁」都传进来。
func broadcastMap(cmd byte, payload []byte, mapID uint16, exclude *Conn) int {
	online.mu.Lock()
	targets := make([]*Conn, 0, len(online.conns))
	for _, o := range online.conns {
		if o == exclude {
			continue
		}
		o.mu.Lock()
		ok := o.authed && o.entered && o.lastMap == mapID
		o.mu.Unlock()
		if ok {
			targets = append(targets, o)
		}
	}
	online.mu.Unlock()

	for _, o := range targets {
		if err := o.send(cmd, payload); err != nil {
			o.log.Debugf("[#%d] 同图广播 0x%02X 失败: %v", o.id, cmd, err)
		}
	}
	return len(targets)
}
