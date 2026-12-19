const { createApp } = Vue;

createApp({
  data() {
    return {
      session: null,
      login: { account: '', password: '' },
      loginError: '',
      itemError: '',
      itemOK: '',
      ownedItemError: '',
      ownedItemQuery: '',
      ownedItems: [],
      delCounts: {},
      markError: '',
      busy: false,
      items: [],
      sources: ['全部', '装备', '药品', '宝盒'],
      activeSource: '装备',
      selectedItem: 0,
      giveCount: 1,
      itemQuery: '',
      ownedMarks: [],
      allMarks: [],
      markQuery: '',
      vip: { enabled: false, level: 0, secretBook: false, effectiveLevel: 0, online: false, secretBookActive: false },
      vipLevelInput: 6,
      vipError: '',
      vipOK: '',
      recent: [],
    };
  },
  computed: {
    sourceCounts() {
      const out = { 全部: this.items.length, 装备: 0, 药品: 0, 宝盒: 0 };
      for (const it of this.items) {
        for (const tag of it.sources || []) {
          if (out[tag] !== undefined) out[tag]++;
        }
      }
      return out;
    },
    filteredItems() {
      const q = this.itemQuery.trim().toLowerCase();
      let list = this.items;
      if (this.activeSource !== '全部') {
        list = list.filter(it => (it.sources || []).includes(this.activeSource));
      }
      if (q) {
        list = list.filter(it =>
          String(it.id).includes(q) || (it.name || '').toLowerCase().includes(q) || (it.source || '').includes(q));
      }
      return list.slice(0, 300);
    },
    filteredOwnedItems() {
      const q = this.ownedItemQuery.trim().toLowerCase();
      if (!q) return this.ownedItems;
      return this.ownedItems.filter(it =>
        String(it.id).includes(q) || (it.name || '').toLowerCase().includes(q));
    },
    filteredMarks() {
      const q = this.markQuery.trim().toLowerCase();
      let list = this.allMarks;
      if (q) {
        list = list.filter(m =>
          String(m.id).includes(q) || (m.name || '').toLowerCase().includes(q));
      }
      return list.slice(0, 300);
    },
    selectedItemName() {
      const it = this.items.find(x => x.id === Number(this.selectedItem));
      return it ? `${it.name}（${it.source}）` : '';
    },
  },
  mounted() {
    this.loadSession();
  },
  methods: {
    async api(path, options) {
      const res = await fetch(path, Object.assign({ credentials: 'same-origin' }, options || {}));
      let body = {};
      try { body = await res.json(); } catch (e) { /* 空响应 */ }
      if (res.status === 401) {
        this.session = null;
        throw new Error(body.error || '未登录');
      }
      if (!res.ok || !body.ok) {
        throw new Error(body.error || `请求失败（HTTP ${res.status}）`);
      }
      return body.data;
    },
    async loadSession() {
      try {
        this.session = await this.api('/api/session');
        await this.loadData();
      } catch (e) {
        this.session = null;
      }
    },
    async doLogin() {
      this.loginError = '';
      this.busy = true;
      try {
        await this.api('/api/login', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            account: Number(this.login.account),
            password: this.login.password,
          }),
        });
        this.session = await this.api('/api/session');
        this.login.password = '';
        await this.loadData();
        this.push(`登录账号 ${this.session.account}`);
      } catch (e) {
        this.loginError = e.message || '登录失败';
      } finally {
        this.busy = false;
      }
    },
    async doLogout() {
      try { await this.api('/api/logout', { method: 'POST' }); } catch (e) { /* 忽略 */ }
      this.session = null;
      this.items = [];
      this.ownedItems = [];
      this.ownedMarks = [];
      this.allMarks = [];
      this.vip = { enabled: false, level: 0, effectiveLevel: 0, online: false };
    },
    async loadData() {
      const [items, ownedItems, owned, all, vip] = await Promise.all([
        this.api('/api/items'),
        this.api('/api/items/owned'),
        this.api('/api/marks/owned'),
        this.api('/api/marks/all'),
        this.api('/api/vip'),
      ]);
      this.items = items || [];
      this.ownedItems = ownedItems || [];
      this.ownedMarks = owned || [];
      this.allMarks = all || [];
      this.applyVip(vip);
    },
    applyVip(vip) {
      this.vip = vip || { enabled: false, level: 0, secretBook: false, effectiveLevel: 0, online: false, secretBookActive: false };
      this.vipLevelInput = this.vip.level || 0;
    },
    async saveVip() {
      this.vipError = '';
      this.vipOK = '';
      const level = Number(this.vipLevelInput);
      if (!Number.isInteger(level) || level < 0 || level > 255) {
        this.vipError = '等级必须是 0..255 的整数';
        return;
      }
      this.busy = true;
      try {
        const saved = await this.api('/api/vip', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ enabled: !!this.vip.enabled, level, secretBook: !!this.vip.secretBook }),
        });
        this.applyVip(saved);
        this.vipOK = this.vip.enabled
          ? `已开启 VIP${level}（当前生效等级 ${this.vip.effectiveLevel}）`
          : '已关闭 VIP';
        if (this.vip.online) {
          this.vipOK += this.vip.enabled
            ? '；在线角色的等级帧已即时更新，外号前缀下次登录生效'
            : '；在线角色的等级帧已清零，外号前缀下次登录生效';
        }
        this.push(this.vipOK);
      } catch (e) {
        this.vipError = e.message || '保存失败';
      } finally {
        this.busy = false;
      }
    },
    async giveItem() {
      this.itemError = '';
      this.itemOK = '';
      if (!this.selectedItem) {
        this.itemError = '请先选择物品';
        return;
      }
      const count = Number(this.giveCount) || 0;
      if (count < 1 || count > 1000) {
        this.itemError = '数量必须在 1..1000 之间';
        return;
      }
      this.busy = true;
      try {
        await this.api('/api/items/give', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ itemID: Number(this.selectedItem), count }),
        });
        const name = this.selectedItemName || this.selectedItem;
        this.itemOK = `已派发 ${name} ×${count}`;
        this.push(this.itemOK);
      } catch (e) {
        this.itemError = e.message || '派发失败';
      } finally {
        this.busy = false;
      }
    },
    async deleteOwnedItem(item) {
      this.ownedItemError = '';
      const n = Number(this.delCounts[item.id] || 1);
      if (n < 1) {
        this.ownedItemError = '删除数量必须 >= 1';
        return;
      }
      this.busy = true;
      try {
        const res = await this.api('/api/items/delete', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ itemID: Number(item.id), count: n }),
        });
        this.ownedItems = await this.api('/api/items/owned');
        delete this.delCounts[item.id];
        const msg = `已删除 ${item.name} ×${res.removed}`;
        this.push(msg);
      } catch (e) {
        this.ownedItemError = e.message || '删除失败';
      } finally {
        this.busy = false;
      }
    },
    async changeMark(id, add) {
      this.markError = '';
      try {
        await this.api('/api/marks/change', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ markID: Number(id), add }),
        });
        this.ownedMarks = await this.api('/api/marks/owned');
        this.push(`${add ? '添加' : '删除'}标记 ${id}`);
      } catch (e) {
        this.markError = e.message || '操作失败';
      }
    },
    push(text) {
      const d = new Date();
      const hh = String(d.getHours()).padStart(2, '0');
      const mm = String(d.getMinutes()).padStart(2, '0');
      this.recent.unshift({ text, time: `${hh}:${mm}` });
      if (this.recent.length > 12) this.recent.pop();
    },
    notify(text) {
      this.push(text);
    },
  },
}).mount('#app');
