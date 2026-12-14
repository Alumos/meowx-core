package main

// 主控下发的 po0 在本机修改（各端同一份规格 miaomiaowuC/Design/po0-panel-override.md）：可改上报地址、token、槽位、单条开关，
// 只用于本机上报、不回写主控；可一键恢复。
//
//	meowx-core panel po0 panel-set <键> [address=<地址>] [token=<token>] [slot=<0–99 | 空 = 不带槽位>] [enabled=1|0]
//	meowx-core panel po0 panel-reset <键>
//
// 键 = <主控主机名>#<server_id>（server_id 缺失时 <主控主机名>#url:<url>），由 po0 status 的 panel[].key 给出。
// panel-set 没给的字段保持当前有效值（界面只改开关时只传 enabled；token 留空 = 不改——界面拿不到完整 token），
// 填的值与主控相同的字段不记进覆盖，全都相同 = 删掉这条覆盖。两个命令都回 po0 status，另带 report_now：
// 有效上报地址变了（改了地址 / token / 槽位、重新启用、恢复后地址变了）且总开关开着 = 外壳应立刻报一次（同新增自定义 po0）。
//
// 覆盖存在 po0.json 的 panel_overrides（{键: 覆盖}），退出登录、关掉总开关都不清（同自定义 po0）；主控不再下发的那台，
// 覆盖留着、只是不显示。主控原始条目存 panel（server_id / name / address / token / slot / url），有效上报地址照旧写 report_urls。

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// 一台主控下发的 po0 在本机的修改；字段都没有 = 跟随主控
type po0Override struct {
	Address string `json:"address,omitempty"` // 规范化后的 host / host:port
	Token   string `json:"token,omitempty"`   // pgnfw_…，不带 @槽位
	Slot    *int   `json:"slot,omitempty"`    // 0–99 = 用这个槽位；-1 = 不带槽位；没有 = 跟随主控
	Enabled *bool  `json:"enabled,omitempty"` // false = 这一台不报；没有 / true = 报
}

const po0NoSlot = -1

// 改了地址 / token / 槽位（界面的「已修改」看它；只关掉不算）
func (o *po0Override) changesEndpoint() bool {
	return o != nil && (o.Address != "" || o.Token != "" || o.Slot != nil)
}

func (o *po0Override) disabled() bool { return o != nil && o.Enabled != nil && !*o.Enabled }

func (o *po0Override) empty() bool { return !o.changesEndpoint() && !o.disabled() }

// 主控覆盖用的 token：pgnfw_ + 4–200 个 [A-Za-z0-9_-]，不带 @槽位（槽位单独一栏）
var po0SecretPattern = regexp.MustCompile(`^pgnfw_[A-Za-z0-9_-]{4,200}$`)

// 键 = <主控主机名>#<server_id>；server_id 缺失或为 0 时 <主控主机名>#url:<url>。带上主控主机名：换一个主控登录时 ID 不会撞上别家的覆盖
func po0PanelKey(panelHost string, serverID int64, reportURL string) string {
	host := strings.ToLower(panelHost)
	if serverID != 0 {
		return host + "#" + strconv.FormatInt(serverID, 10)
	}
	return host + "#url:" + reportURL
}

// 登录的主控（拉列表用的地址）的主机名，小写、不带端口
func po0PanelHost(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// 上报地址 https://<主机[:端口]>/api/firewall/<token>/add 里的 token（不含 @槽位）；认不出来返回空
func po0TokenFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "pgnfw_") && i+1 < len(parts) && po0SecretPattern.MatchString(p) {
			return p
		}
	}
	return ""
}

// 主控应答的 servers → 本机存的条目（缺 url / url 写坏了的丢掉）。token / slot 主控没给时从 url 里取
func po0ParsePanelServers(servers []any, panelHost string) []po0PanelServer {
	list := make([]po0PanelServer, 0, len(servers))
	for _, it := range servers {
		m, _ := it.(map[string]any)
		u, _ := m["url"].(string)
		u = strings.TrimSpace(u)
		if _, err := url.Parse(u); u == "" || err != nil {
			continue
		}
		s := po0PanelServer{URL: u}
		if id := po0JSONInt(m["server_id"]); id != nil {
			s.ServerID = int64(*id)
		}
		s.Name, _ = m["name"].(string)
		s.Name = strings.TrimSpace(s.Name)
		s.Address, _ = m["address"].(string)
		s.Address = strings.TrimSpace(s.Address)
		s.Token, _ = m["token"].(string)
		if s.Token = strings.TrimSpace(s.Token); s.Token == "" {
			s.Token = po0TokenFromURL(u)
		}
		if s.Slot = po0JSONInt(m["slot"]); s.Slot == nil || *s.Slot < 0 {
			s.Slot = po0SlotFromURL(u)
		}
		s.Key = po0PanelKey(panelHost, s.ServerID, u)
		list = append(list, s)
	}
	return list
}

// 主控给的 主机[:端口]：取自上报地址（加白地址配了端口时 url 里也带着），规范化后的写法；规范化不了原样给
func (s po0PanelServer) originAddress() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	if a := normalizePo0Address(u.Host); a != "" {
		return a
	}
	return u.Host
}

func (s po0PanelServer) originToken() string {
	if s.Token != "" {
		return s.Token
	}
	return po0TokenFromURL(s.URL)
}

func (s po0PanelServer) originSlot() *int {
	if s.Slot != nil {
		return s.Slot
	}
	return po0SlotFromURL(s.URL)
}

// 有效的地址 / token（不带槽位）/ 槽位：覆盖 ?? 主控（槽位覆盖 -1 = 没有）
func po0EffectiveFields(s po0PanelServer, o *po0Override) (address, token string, slot *int) {
	address, token, slot = s.originAddress(), s.originToken(), s.originSlot()
	if o == nil {
		return
	}
	if o.Address != "" {
		address = o.Address
	}
	if o.Token != "" {
		token = o.Token
	}
	if o.Slot != nil {
		if *o.Slot == po0NoSlot {
			slot = nil
		} else {
			n := *o.Slot
			slot = &n
		}
	}
	return
}

// 有效上报地址；关掉了返回 ""。没改地址 / token / 槽位时原样用主控给的 url（不重拼，免得拼法细节和主控不一致），
// 改了时按自定义 po0 同一拼法重拼：https://<地址>/api/firewall/<token>/add[?slot=N]
func po0EffectiveURL(s po0PanelServer, o *po0Override) string {
	if o.disabled() {
		return ""
	}
	if !o.changesEndpoint() {
		return s.URL
	}
	address, token, slot := po0EffectiveFields(s, o)
	return po0ReportURL(address, po0TokenWithSlot(token, slot))
}

func po0TokenWithSlot(token string, slot *int) string {
	if slot == nil {
		return token
	}
	return token + "@" + strconv.Itoa(*slot)
}

func (po *po0State) override(key string) *po0Override {
	if key == "" || po.PanelOverrides == nil {
		return nil
	}
	if o, ok := po.PanelOverrides[key]; ok {
		return &o
	}
	return nil
}

func (po *po0State) setOverride(key string, o *po0Override) {
	if o.empty() {
		delete(po.PanelOverrides, key)
		return
	}
	if po.PanelOverrides == nil {
		po.PanelOverrides = map[string]po0Override{}
	}
	po.PanelOverrides[key] = *o
}

func (po *po0State) panelServer(key string) *po0PanelServer {
	if key == "" {
		return nil
	}
	for i := range po.Panel {
		if po.Panel[i].Key == key {
			return &po.Panel[i]
		}
	}
	return nil
}

// 老版本存的主控条目只有 name / url，没有键：编辑不了，下一次上报时顺带重取一遍列表（见 panelReport）
func (po *po0State) panelLegacy() bool {
	for _, s := range po.Panel {
		if s.Key == "" {
			return true
		}
	}
	return false
}

// 按编辑页提交的字段建覆盖：没给的字段保持当前有效值（token 留空 = 不改），与主控相同的字段不记，全都相同返回 nil（= 删掉覆盖）。
// 校验同自定义 po0：地址规范化、token 格式；槽位 0–99，留空 = 不带槽位
func po0BuildOverride(s po0PanelServer, cur *po0Override, fields []string) (*po0Override, error) {
	address, token, slot := po0EffectiveFields(s, cur)
	enabled := !cur.disabled()
	for _, f := range fields {
		name, value, ok := strings.Cut(f, "=")
		if !ok {
			return nil, fmt.Errorf("参数要写成 名字=值：%q", f)
		}
		value = strings.TrimSpace(value)
		switch name {
		case "address":
			if address = normalizePo0Address(value); address == "" {
				return nil, errors.New("地址不合法：填 IP 或域名，可带端口")
			}
		case "token":
			if value == "" {
				continue // 留空 = 不改（界面只有脱敏写法，拿不到完整 token）
			}
			if !po0SecretPattern.MatchString(value) {
				return nil, errors.New("token 不合法：应为 pgnfw_ 开头，不带 @槽位（槽位单独填）")
			}
			token = value
		case "slot":
			switch value {
			case "", "none", "-1":
				slot = nil
			default:
				n, err := strconv.Atoi(value)
				if err != nil || n < 0 || n > 99 || strings.TrimLeft(value, "0123456789") != "" {
					return nil, errors.New("槽位应为 0–99 的整数，留空 = 不带槽位")
				}
				slot = &n
			}
		case "enabled":
			switch value {
			case "1", "true":
				enabled = true
			case "0", "false":
				enabled = false
			default:
				return nil, errors.New("enabled 只能是 1 或 0")
			}
		default:
			return nil, fmt.Errorf("不认识的参数 %q", name)
		}
	}
	o := &po0Override{}
	if address != s.originAddress() {
		o.Address = address
	}
	if token != s.originToken() {
		o.Token = token
	}
	if origin := s.originSlot(); !po0SameSlot(slot, origin) {
		n := po0NoSlot
		if slot != nil {
			n = *slot
		}
		o.Slot = &n
	}
	if !enabled {
		off := false
		o.Enabled = &off
	}
	if o.empty() {
		return nil, nil
	}
	if o.changesEndpoint() && po0ReportURL(address, po0TokenWithSlot(token, slot)) == "" {
		// 主控没给这台的 token（老主控、url 里也认不出来）时只改地址 / 槽位拼不出上报地址
		return nil, errors.New("拼不出上报地址：请把 token 一起填上")
	}
	return o, nil
}

func po0SameSlot(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// po0 status 里主控登记的一行：有效值（host / token 脱敏 / slot / enabled）、主控原值（origin）、本机覆盖（override，token 脱敏）、
// 「已修改」（modified：改了地址 / token / 槽位）。老条目没有键：不给 key / origin（界面不给编辑）
func po0PanelRow(s po0PanelServer, o *po0Override) map[string]any {
	address, token, slot := po0EffectiveFields(s, o)
	m := map[string]any{"name": s.Name, "host": address, "enabled": !o.disabled(), "modified": o.changesEndpoint()}
	if token != "" {
		m["token"] = maskPo0Token(po0TokenWithSlot(token, slot))
	}
	if s.Key == "" {
		return m
	}
	m["key"] = s.Key
	origin := map[string]any{"address": s.originAddress(), "slot": s.originSlot()}
	if t := s.originToken(); t != "" {
		origin["token"] = maskPo0Token(t)
	}
	m["origin"] = origin
	if o != nil {
		ov := map[string]any{}
		if o.Address != "" {
			ov["address"] = o.Address
		}
		if o.Token != "" {
			ov["token"] = maskPo0Token(o.Token)
		}
		if o.Slot != nil {
			ov["slot"] = *o.Slot
		}
		if o.Enabled != nil {
			ov["enabled"] = *o.Enabled
		}
		m["override"] = ov
	}
	return m
}
